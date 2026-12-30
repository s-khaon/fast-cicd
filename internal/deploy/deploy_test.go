// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

func TestCheckQuota(t *testing.T) {
	ctx := context.Background()
	hard := corev1.ResourceList{
		corev1.ResourceRequestsCPU:    resource.MustParse("1"),
		corev1.ResourceRequestsMemory: resource.MustParse("1Gi"),
	}
	quotas := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "q", Namespace: "app-a"},
		Status: corev1.ResourceQuotaStatus{
			Hard: hard,
			Used: corev1.ResourceList{
				corev1.ResourceRequestsCPU:    resource.MustParse("100m"),
				corev1.ResourceRequestsMemory: resource.MustParse("128Mi"),
			},
		},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(quotas)}
	in := PreflightInput{
		Namespace: "app-a", AppName: "web", Replicas: 2,
		Requests: appspec.ResourceList{CPU: "400m", Memory: "256Mi"},
	}
	if _, err := cluster.checkQuota(ctx, in); err != nil {
		t.Fatalf("quota should pass: %v", err)
	}
	in.Requests.CPU = "600m"
	_, err := cluster.checkQuota(ctx, in)
	if err == nil || AsError(err).Code != ErrQuotaExceeded {
		t.Fatalf("quota error = %v", err)
	}
}

func TestCheckQuotaSubtractsExistingDeployment(t *testing.T) {
	ctx := context.Background()
	replicas := int32(2)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
				Name: "web",
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse("200m")},
				},
			}}}},
		},
	}
	quota := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "q", Namespace: "app-a"},
		Status: corev1.ResourceQuotaStatus{
			Hard: corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse("1")},
			Used: corev1.ResourceList{corev1.ResourceRequestsCPU: resource.MustParse("400m")},
		},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(dep, quota)}
	in := PreflightInput{Namespace: "app-a", AppName: "web", Replicas: 2, Requests: appspec.ResourceList{CPU: "300m"}}
	if _, err := cluster.checkQuota(ctx, in); err != nil {
		t.Fatalf("existing usage should be subtracted: %v", err)
	}
}

func TestCheckHostConflict(t *testing.T) {
	pathType := networkingv1.PathTypePrefix
	existing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "app-a"},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			Host: "web.apps.example.com",
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &pathType}},
			}},
		}}},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(existing)}
	err := cluster.checkHostConflict(context.Background(), PreflightInput{
		Namespace: "app-a", AppName: "web", Hosts: []string{"web.apps.example.com"},
	})
	if err == nil || AsError(err).Code != ErrHostConflict {
		t.Fatalf("host conflict = %v", err)
	}
	// 同名 Ingress 的 host 允许复用（滚动更新）。
	if err := cluster.checkHostConflict(context.Background(), PreflightInput{
		Namespace: "app-a", AppName: "other", Hosts: []string{"web.apps.example.com"},
	}); err != nil {
		t.Fatalf("same ingress should be allowed: %v", err)
	}
}

func TestCheckDeploymentSelector(t *testing.T) {
	ctx := context.Background()
	expected := map[string]string{
		"app.kubernetes.io/name":     "web",
		"app.kubernetes.io/instance": "web",
	}
	legacy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "img:1"}}},
			},
		},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(legacy)}
	in := PreflightInput{Namespace: "app-a", AppName: "web", ExpectedSelector: expected}
	if err := cluster.checkDeploymentSelector(ctx, in); err == nil || AsError(err).Code != ErrSelectorImmutable {
		t.Fatalf("legacy selector should fail with SELECTOR_IMMUTABLE: %v", err)
	}
	managed := legacy.DeepCopy()
	managed.Name = "web2"
	managed.Spec.Selector.MatchLabels = expected
	cluster = &KubeCluster{cs: fake.NewSimpleClientset(managed)}
	if err := cluster.checkDeploymentSelector(ctx, PreflightInput{Namespace: "app-a", AppName: "web2", ExpectedSelector: expected}); err != nil {
		t.Fatalf("managed selector should pass: %v", err)
	}
	if err := cluster.checkDeploymentSelector(ctx, PreflightInput{Namespace: "app-a", AppName: "missing", ExpectedSelector: expected}); err != nil {
		t.Fatalf("missing deployment should pass: %v", err)
	}
}

func TestPlanWarnings(t *testing.T) {
	pathType := networkingv1.PathTypePrefix
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy-ing", Namespace: "app-a"},
		Spec: networkingv1.IngressSpec{Rules: []networkingv1.IngressRule{{
			Host: "mini.petpat.top",
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &pathType}},
			}},
		}}},
	}
	legacyDep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "web", Image: "img:1"}}},
			},
		},
	}
	legacySvc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "web"}},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(ing, legacyDep, legacySvc)}
	expected := map[string]string{
		"app.kubernetes.io/name":     "web",
		"app.kubernetes.io/instance": "web",
	}
	warnings, err := cluster.PlanWarnings(context.Background(), PreflightInput{
		Namespace: "app-a", AppName: "web", Hosts: []string{"mini.petpat.top"}, ExpectedSelector: expected,
	})
	if err != nil {
		t.Fatal(err)
	}
	codes := map[string]bool{}
	for _, w := range warnings {
		codes[w.Code] = true
	}
	for _, want := range []string{ErrHostConflict, ErrSelectorImmutable, "SERVICE_SELECTOR_MISMATCH"} {
		if !codes[want] {
			t.Fatalf("missing warning %s in %+v", want, warnings)
		}
	}

	cleanDep := legacyDep.DeepCopy()
	cleanDep.Name = "clean"
	cleanDep.Spec.Selector.MatchLabels = expected
	cleanSvc := legacySvc.DeepCopy()
	cleanSvc.Name = "clean"
	cleanSvc.Spec.Selector = expected
	cleanCluster := &KubeCluster{cs: fake.NewSimpleClientset(cleanDep, cleanSvc)}
	warnings, err = cleanCluster.PlanWarnings(context.Background(), PreflightInput{
		Namespace: "app-a", AppName: "clean", ExpectedSelector: expected,
	})
	if err != nil || len(warnings) != 0 {
		t.Fatalf("clean cluster should have no warnings: warnings=%+v err=%v", warnings, err)
	}
}

func TestInspectDeployment(t *testing.T) {
	replicas := int32(2)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Generation: 3},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 3,
			UpdatedReplicas:    2,
			AvailableReplicas:  2,
		},
	}
	result, fatal := inspectDeployment(dep)
	if fatal != nil || !result.Ready {
		t.Fatalf("result=%+v fatal=%v", result, fatal)
	}
	dep.Status.AvailableReplicas = 1
	result, fatal = inspectDeployment(dep)
	if fatal != nil || result.Ready {
		t.Fatalf("not ready result=%+v", result)
	}
	dep.Status.Conditions = []appsv1.DeploymentCondition{{
		Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded",
	}}
	if _, fatal := inspectDeployment(dep); fatal == nil || fatal.Code != ErrRolloutTimeout {
		t.Fatalf("progress deadline = %v", fatal)
	}
	// controller 尚未观测到新 generation 时，上一轮的失败条件应被忽略。
	dep.Generation = 4
	if _, fatal := inspectDeployment(dep); fatal != nil {
		t.Fatalf("stale progress deadline should be ignored: %v", fatal)
	}
}

func TestPodFatalError(t *testing.T) {
	cases := []struct {
		reason string
		code   string
	}{
		{"ImagePullBackOff", ErrImagePullBackOff},
		{"CrashLoopBackOff", ErrCrashLoopBackOff},
		{"CreateContainerConfigError", ErrCreateContainer},
	}
	for _, tc := range cases {
		err := podFatalError([]PodStatus{{Name: "web", Containers: []ContainerStatus{{Reason: tc.reason}}}})
		if err == nil || err.Code != tc.code {
			t.Fatalf("%s => %v", tc.reason, err)
		}
	}
	if err := podFatalError([]PodStatus{{Name: "web", Containers: []ContainerStatus{{Reason: "Running"}}}}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWaitRolloutSuccess(t *testing.T) {
	replicas := int32(1)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1,
		},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(dep)}
	result, err := cluster.WaitRollout(context.Background(), "app-a", "web", 2*time.Second, 10*time.Millisecond)
	if err != nil || !result.Ready {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

func TestWaitRolloutImagePullBackOff(t *testing.T) {
	replicas := int32(1)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "app-a", Generation: 1},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-0", Namespace: "app-a",
			Labels: map[string]string{"app.kubernetes.io/instance": "web"},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "web", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
		}}},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(dep, pod)}
	_, err := cluster.WaitRollout(context.Background(), "app-a", "web", time.Second, 10*time.Millisecond)
	if err == nil || AsError(err).Code != ErrImagePullBackOff {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(AsError(err).Message, "imagePullSecret") {
		t.Fatalf("message should hint imagePullSecret: %s", AsError(err).Message)
	}
}

// 上一 revision 残留的失败 Pod 不影响当前 revision 的 rollout 判定。
func TestWaitRolloutIgnoresStaleRevisionPodFailure(t *testing.T) {
	replicas := int32(1)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web", Namespace: "app-a", Generation: 1, UID: types.UID("dep-uid"),
			Annotations: map[string]string{"deployment.kubernetes.io/revision": "2"},
		},
		Spec: appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 1, UpdatedReplicas: 1, AvailableReplicas: 1,
		},
	}
	owner := []metav1.OwnerReference{{UID: types.UID("dep-uid"), Kind: "Deployment", Name: "web"}}
	oldRS := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-old", Namespace: "app-a", OwnerReferences: owner,
			Annotations: map[string]string{"deployment.kubernetes.io/revision": "1"},
			Labels:      map[string]string{"pod-template-hash": "old"},
		},
	}
	newRS := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-new", Namespace: "app-a", OwnerReferences: owner,
			Annotations: map[string]string{"deployment.kubernetes.io/revision": "2"},
			Labels:      map[string]string{"pod-template-hash": "new"},
		},
	}
	oldPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-old-0", Namespace: "app-a",
			Labels: map[string]string{"app.kubernetes.io/instance": "web", "pod-template-hash": "old"},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: "web", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CreateContainerConfigError"}},
		}}},
	}
	newPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "web-new-0", Namespace: "app-a",
			Labels: map[string]string{"app.kubernetes.io/instance": "web", "pod-template-hash": "new"},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(dep, oldRS, newRS, oldPod, newPod)}
	result, err := cluster.WaitRollout(context.Background(), "app-a", "web", 2*time.Second, 10*time.Millisecond)
	if err != nil || !result.Ready {
		t.Fatalf("stale pod must not fail rollout: result=%+v err=%v", result, err)
	}

	// 当前 revision 的 Pod 失败时仍应立即失败。
	failingNewPod := newPod.DeepCopy()
	failingNewPod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "web", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
	}}
	dep.Status.UpdatedReplicas, dep.Status.AvailableReplicas = 0, 0
	cluster = &KubeCluster{cs: fake.NewSimpleClientset(dep, oldRS, newRS, oldPod, failingNewPod)}
	_, err = cluster.WaitRollout(context.Background(), "app-a", "web", time.Second, 10*time.Millisecond)
	if err == nil || AsError(err).Code != ErrCrashLoopBackOff {
		t.Fatalf("current revision failure must surface: %v", err)
	}
}

func TestAutoRollbackable(t *testing.T) {
	for _, code := range []string{ErrCrashLoopBackOff, ErrReadinessTimeout, ErrRolloutTimeout} {
		if !AutoRollbackable(code) {
			t.Fatalf("%s should auto rollback", code)
		}
	}
	for _, code := range []string{ErrImagePullBackOff, ErrQuotaExceeded, ErrApplyFailed} {
		if AutoRollbackable(code) {
			t.Fatalf("%s should not auto rollback", code)
		}
	}
}

func TestFakeCluster(t *testing.T) {
	c := NewFakeCluster()
	ctx := context.Background()
	if _, err := c.Preflight(ctx, PreflightInput{Namespace: "app-a"}); err != nil {
		t.Fatal(err)
	}
	if err := c.EnsureImagePullSecret(ctx, "app-a", "pull", RegistryAuth{Registry: "harbor", Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Apply(ctx, "app-a", []byte("kind: Deployment\n")); err != nil {
		t.Fatal(err)
	}
	result, err := c.WaitRollout(ctx, "app-a", "web", time.Second, time.Millisecond)
	if err != nil || !result.Ready {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if !c.SecretEnsured || c.AppliedCount != 1 {
		t.Fatalf("fake state = %+v", c)
	}
}

func pvc(name, namespace, phase string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.PersistentVolumeClaimPhase(phase)},
	}
}

func TestGetPVC(t *testing.T) {
	ctx := context.Background()
	cluster := &KubeCluster{cs: fake.NewSimpleClientset(
		pvc("app-data", "app-a", string(corev1.ClaimBound)),
		pvc("app-pending", "app-a", string(corev1.ClaimPending)),
	)}
	status, err := cluster.GetPVC(ctx, "app-a", "app-data")
	if err != nil || !status.Bound || status.Phase != "Bound" {
		t.Fatalf("bound pvc = %+v err=%v", status, err)
	}
	if _, err := cluster.GetPVC(ctx, "app-a", "app-pending"); err == nil || AsError(err).Code != ErrPVCNotBound {
		t.Fatalf("pending pvc error = %v", err)
	}
	if _, err := cluster.GetPVC(ctx, "app-a", "missing"); err == nil || AsError(err).Code != ErrPVCNotFound {
		t.Fatalf("missing pvc error = %v", err)
	}
}

func TestGetPVCForbidden(t *testing.T) {
	cluster := &KubeCluster{cs: fake.NewSimpleClientset()}
	cluster.cs.(*fake.Clientset).PrependReactor("get", "persistentvolumeclaims",
		func(action k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(action.GetResource().GroupResource(), action.(k8stesting.GetAction).GetName(), nil)
		})
	_, err := cluster.GetPVC(context.Background(), "app-a", "app-data")
	if err == nil || AsError(err).Code != ErrRBACDenied {
		t.Fatalf("forbidden pvc error = %v", err)
	}
	if !strings.Contains(strings.Join(AsError(err).Details, " "), "persistentvolumeclaims") {
		t.Fatalf("details should hint Role: %v", AsError(err).Details)
	}
}

func TestFakeClusterPVC(t *testing.T) {
	ctx := context.Background()
	c := NewFakeCluster()
	if _, err := c.GetPVC(ctx, "app-a", "app-data"); err == nil || AsError(err).Code != ErrPVCNotFound {
		t.Fatalf("missing pvc error = %v", err)
	}
	c.PVCs = map[string]string{"app-data": "Pending"}
	if _, err := c.GetPVC(ctx, "app-a", "app-data"); err == nil || AsError(err).Code != ErrPVCNotBound {
		t.Fatalf("pending pvc error = %v", err)
	}
	c.PVCs["app-data"] = "Bound"
	if status, err := c.GetPVC(ctx, "app-a", "app-data"); err != nil || !status.Bound {
		t.Fatalf("bound pvc = %+v err=%v", status, err)
	}

	// 预检必须在 apply 之前因未绑定的 PVC 中止。
	c.PVCs["app-data"] = "Pending"
	if _, err := c.Preflight(ctx, PreflightInput{Namespace: "app-a", PVCs: []PVCClaim{{ClaimName: "app-data"}}}); err == nil || AsError(err).Code != ErrPVCNotBound {
		t.Fatalf("preflight pvc error = %v", err)
	}
	if c.AppliedCount != 0 {
		t.Fatal("preflight must fail before apply")
	}
}

func TestInspectManifestVolumes(t *testing.T) {
	manifest := []byte(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: app-a
spec:
  template:
    spec:
      containers:
        - name: web
      volumes:
        - name: data
          persistentVolumeClaim:
            claimName: app-data
`)
	in, err := InspectManifest(manifest)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if len(in.PVCs) != 1 || in.PVCs[0].ClaimName != "app-data" {
		t.Fatalf("PVCs = %+v", in.PVCs)
	}
}

// TestCheckRegistryReachableBearerChallenge 覆盖 CCR 这类只认 Bearer challenge 的仓库：
// /v2/ 返回 401 + WWW-Authenticate，必须换取 token 后重试，Basic 直连会被误判为认证失败。
// checkImageManifest 必须在 apply 前确认 digest 真实存在于仓库，避免仅靠节点本地缓存。
func TestCheckImageManifest(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/manifests/") {
			if !strings.HasSuffix(r.URL.Path, "/manifests/"+digest) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if got := r.Header.Get("Accept"); !strings.Contains(got, "manifest") {
				t.Errorf("missing manifest Accept header: %q", got)
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	original := registryProbeClient
	registryProbeClient = srv.Client()
	defer func() { registryProbeClient = original }()

	registry := strings.TrimPrefix(srv.URL, "https://")
	auth := RegistryAuth{Registry: registry, Username: "robot", Password: "pw"}
	if err := checkImageManifest(context.Background(), auth, registry+"/skhaon/web", digest); err != nil {
		t.Fatalf("existing digest should pass: %v", err)
	}
	missing := "sha256:" + strings.Repeat("b", 64)
	err := checkImageManifest(context.Background(), auth, registry+"/skhaon/web", missing)
	if err == nil || AsError(err).Code != ErrImageNotFound {
		t.Fatalf("missing digest should be IMAGE_NOT_FOUND, got %v", err)
	}
}
func TestCheckRegistryReachableBearerChallenge(t *testing.T) {
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/v2/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+srv.URL+`/token",service="token-service"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "robot" || pass != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"token":"test-token"}`))
	})
	srv = httptest.NewTLSServer(mux)
	defer srv.Close()

	original := registryProbeClient
	registryProbeClient = srv.Client()
	defer func() { registryProbeClient = original }()

	registry := strings.TrimPrefix(srv.URL, "https://")
	if err := checkRegistryReachable(context.Background(), RegistryAuth{Registry: registry, Username: "robot", Password: "pw"}); err != nil {
		t.Fatalf("bearer challenge should pass: %v", err)
	}
	err := checkRegistryReachable(context.Background(), RegistryAuth{Registry: registry, Username: "robot", Password: "bad"})
	if err == nil || AsError(err).Code != ErrRegistryAuth {
		t.Fatalf("wrong password should be REGISTRY_AUTH, got %v", err)
	}
}
