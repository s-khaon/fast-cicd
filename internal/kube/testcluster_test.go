// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// newFakeCluster 启动一个最小 Kubernetes API 假服务，用于验证 SSAR 自检逻辑。
func newFakeCluster(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			var ssar authorizationv1.SelfSubjectAccessReview
			if err := json.NewDecoder(r.Body).Decode(&ssar); err != nil {
				writeStatus(w, http.StatusBadRequest, metav1.StatusReasonBadRequest)
				return
			}
			ssar.TypeMeta = metav1.TypeMeta{APIVersion: "authorization.k8s.io/v1", Kind: "SelfSubjectAccessReview"}
			ssar.Status.Allowed = decide(token, ssar.Spec.ResourceAttributes)
			writeJSONTest(w, http.StatusOK, &ssar)

		case r.Method == http.MethodPost && r.URL.Path == "/apis/authentication.k8s.io/v1/selfsubjectreviews":
			ns := "app-a"
			if strings.Contains(token, "other") {
				ns = "app-b"
			}
			writeJSONTest(w, http.StatusOK, &authenticationv1.SelfSubjectReview{
				TypeMeta: metav1.TypeMeta{APIVersion: "authentication.k8s.io/v1", Kind: "SelfSubjectReview"},
				Status: authenticationv1.SelfSubjectReviewStatus{
					UserInfo: authenticationv1.UserInfo{Username: "system:serviceaccount:" + ns + ":deployer"},
				},
			})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/") && strings.HasSuffix(r.URL.Path, "/deployments"):
			ns := strings.Split(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/apis/apps/v1/namespaces/"), "/deployments"), "/")[0]
			if ns == "missing" {
				writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
				return
			}
			writeJSONTest(w, http.StatusOK, &appsv1.DeploymentList{
				TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "DeploymentList"},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces":
			if token == "sa-good" || token == "sa-missing-secret" || token == "sa-missing-pvc" {
				writeStatus(w, http.StatusForbidden, metav1.StatusReasonForbidden)
				return
			}
			writeJSONTest(w, http.StatusOK, &corev1.NamespaceList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "NamespaceList"},
				Items:    []corev1.Namespace{{ObjectMeta: metav1.ObjectMeta{Name: "app-a"}}},
			})

		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/resourcequotas"):
			writeJSONTest(w, http.StatusOK, &corev1.ResourceQuotaList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ResourceQuotaList"},
				Items: []corev1.ResourceQuota{{
					ObjectMeta: metav1.ObjectMeta{Name: "default"},
					Status: corev1.ResourceQuotaStatus{
						Hard: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("10")},
						Used: corev1.ResourceList{corev1.ResourcePods: resource.MustParse("2")},
					},
				}},
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/limitranges"):
			writeJSONTest(w, http.StatusOK, &corev1.LimitRangeList{
				TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "LimitRangeList"},
				Items: []corev1.LimitRange{{
					ObjectMeta: metav1.ObjectMeta{Name: "default-limits"},
					Spec: corev1.LimitRangeSpec{Limits: []corev1.LimitRangeItem{{
						Type: corev1.LimitTypeContainer,
						Default: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("500m"),
							corev1.ResourceMemory: resource.MustParse("512Mi"),
						},
						DefaultRequest: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("100m"),
							corev1.ResourceMemory: resource.MustParse("128Mi"),
						},
					}}},
				}},
			})

		default:
			writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	caPEM := certPEM(srv.Certificate().Raw)
	return srv, caPEM
}

func certPEM(der []byte) string {
	return "-----BEGIN CERTIFICATE-----\n" + base64.StdEncoding.EncodeToString(der) + "\n-----END CERTIFICATE-----\n"
}

func decide(token string, ra *authorizationv1.ResourceAttributes) bool {
	if ra == nil {
		return false
	}
	if token == "sa-admin" {
		return true
	}
	if token == "sa-ns-writer" {
		if ra.Resource == "namespaces" && ra.Verb == "create" {
			return true
		}
		return false
	}
	if token != "sa-good" && token != "sa-missing-secret" && token != "sa-missing-pvc" {
		return false
	}
	// namespace 级 SA 不具备 cluster 级权限。
	if ra.Namespace == "" {
		return false
	}
	required := map[string]string{
		"deployments":            "apps",
		"services":               "",
		"ingresses":              "networking.k8s.io",
		"configmaps":             "",
		"secrets":                "",
		"pods":                   "",
		"persistentvolumeclaims": "",
	}
	group, ok := required[ra.Resource]
	if !ok || group != ra.Group {
		return false
	}
	if token == "sa-missing-secret" && ra.Resource == "secrets" && ra.Verb == "create" {
		return false
	}
	if token == "sa-missing-pvc" && ra.Resource == "persistentvolumeclaims" {
		return false
	}
	return true
}

func writeJSONTest(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStatus(w http.ResponseWriter, code int, reason metav1.StatusReason) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(&metav1.Status{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"},
		Status:   metav1.StatusFailure,
		Code:     int32(code),
		Reason:   reason,
		Message:  string(reason),
	})
}

func kubeconfigFor(server, token, caPEM string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: deployer
  user:
    token: %s
contexts:
- name: test
  context:
    cluster: test
    user: deployer
    namespace: app-a
current-context: test
`, server, base64.StdEncoding.EncodeToString([]byte(caPEM)), token)
}
