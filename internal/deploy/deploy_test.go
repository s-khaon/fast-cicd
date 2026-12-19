// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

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
