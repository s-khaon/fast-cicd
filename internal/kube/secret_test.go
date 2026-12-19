// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// newSecretAPIServer 模拟 namespace 级 Secret CRUD。
func newSecretAPIServer(t *testing.T, initial *corev1.Secret) (*httptest.Server, func() *corev1.Secret) {
	t.Helper()
	var mu sync.Mutex
	var stored *corev1.Secret
	if initial != nil {
		cp := initial.DeepCopy()
		stored = cp
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		const collection = "/api/v1/namespaces/app-a/secrets"
		const item = collection + "/fast-cicd-registry"
		if r.URL.Path != item && r.URL.Path != collection {
			writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			if stored == nil {
				writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
				return
			}
			writeJSONTest(w, http.StatusOK, stored)
		case http.MethodPost, http.MethodPut:
			if r.URL.Path == collection && r.Method != http.MethodPost {
				writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
				return
			}
			if r.URL.Path == item && r.Method != http.MethodPut {
				writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
				return
			}
			var secret corev1.Secret
			if err := json.NewDecoder(r.Body).Decode(&secret); err != nil {
				writeStatus(w, http.StatusBadRequest, metav1.StatusReasonBadRequest)
				return
			}
			if r.Method == http.MethodPost && stored != nil {
				writeStatus(w, http.StatusConflict, metav1.StatusReasonAlreadyExists)
				return
			}
			if r.Method == http.MethodPut && stored == nil {
				writeStatus(w, http.StatusNotFound, metav1.StatusReasonNotFound)
				return
			}
			secret.ResourceVersion = "2"
			stored = secret.DeepCopy()
			writeJSONTest(w, http.StatusOK, stored)
		default:
			writeStatus(w, http.StatusMethodNotAllowed, metav1.StatusReasonMethodNotAllowed)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() *corev1.Secret {
		mu.Lock()
		defer mu.Unlock()
		if stored == nil {
			return nil
		}
		return stored.DeepCopy()
	}
}

func authPayloadForTest(t *testing.T, server *httptest.Server) AuthPayload {
	t.Helper()
	raw := kubeconfigFor(server.URL, "sa-good", certPEM(server.Certificate().Raw))
	quoted, _ := json.Marshal(raw)
	payload, err := ParseAuthPayload([]byte(`{"auth_type":"kubeconfig","kubeconfig":` + string(quoted) + `}`))
	if err != nil {
		t.Fatalf("ParseAuthPayload: %v", err)
	}
	return payload
}

func TestEnsureImagePullSecretCreatesAndUpdates(t *testing.T) {
	srv, snapshot := newSecretAPIServer(t, nil)
	payload := authPayloadForTest(t, srv)

	if err := EnsureImagePullSecret(context.Background(), payload, "app-a", "fast-cicd-registry",
		"https://harbor.example.com/", "robot$team", "robot-pw"); err != nil {
		t.Fatalf("create: %v", err)
	}
	created := snapshot()
	if created == nil {
		t.Fatal("secret not created")
	}
	if created.Type != corev1.SecretTypeDockerConfigJson {
		t.Fatalf("type = %q", created.Type)
	}
	if created.Labels["app.kubernetes.io/managed-by"] != "fast-cicd" {
		t.Fatalf("labels = %v", created.Labels)
	}
	var cfg struct {
		Auths map[string]struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Auth     string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(created.Data[corev1.DockerConfigJsonKey], &cfg); err != nil {
		t.Fatalf("dockerconfigjson: %v", err)
	}
	entry, ok := cfg.Auths["harbor.example.com"]
	if !ok {
		t.Fatalf("registry key normalized wrong: %v", cfg.Auths)
	}
	if entry.Username != "robot$team" || entry.Password != "robot-pw" {
		t.Fatalf("auth entry = %+v", entry)
	}
	if entry.Auth != base64.StdEncoding.EncodeToString([]byte("robot$team:robot-pw")) {
		t.Fatalf("auth = %q", entry.Auth)
	}

	// 第二次调用应更新已有 Secret（凭证轮换）。
	if err := EnsureImagePullSecret(context.Background(), payload, "app-a", "fast-cicd-registry",
		"harbor.example.com", "robot$team", "rotated-pw"); err != nil {
		t.Fatalf("update: %v", err)
	}
	updated := snapshot()
	if updated == nil || updated.ResourceVersion != "2" {
		t.Fatalf("updated secret = %+v", updated)
	}
	if err := json.Unmarshal(updated.Data[corev1.DockerConfigJsonKey], &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Auths["harbor.example.com"].Password != "rotated-pw" {
		t.Fatal("password not rotated")
	}
}

func TestEnsureImagePullSecretValidatesInput(t *testing.T) {
	srv, _ := newSecretAPIServer(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name: "fast-cicd-registry", Namespace: "app-a",
	}})
	payload := authPayloadForTest(t, srv)

	if err := EnsureImagePullSecret(context.Background(), payload, "Bad_NS", "fast-cicd-registry",
		"harbor.example.com", "u", "p"); err == nil {
		t.Fatal("invalid namespace should fail")
	}
	if err := EnsureImagePullSecret(context.Background(), payload, "app-a", "bad name",
		"harbor.example.com", "u", "p"); err == nil {
		t.Fatal("invalid secret name should fail")
	}
	if err := EnsureImagePullSecret(context.Background(), payload, "app-a", "fast-cicd-registry",
		"", "u", "p"); err == nil {
		t.Fatal("empty registry should fail")
	}
}

func TestEnsureImagePullSecretServerErrors(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeStatus(w, http.StatusInternalServerError, metav1.StatusReasonInternalError)
	}))
	t.Cleanup(srv.Close)
	payload := authPayloadForTest(t, srv)
	if err := EnsureImagePullSecret(context.Background(), payload, "app-a", "fast-cicd-registry",
		"harbor.example.com", "u", "p"); err == nil {
		t.Fatal("server error should propagate")
	}
}
