// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func fakeDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "fast-cicd",
			Namespace:       "fast-cicd",
			ResourceVersion: "42",
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(1),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "fast-cicd"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "fast-cicd"}},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{Name: "migrate", Image: testFrom}},
					Containers:     []corev1.Container{{Name: "control-plane", Image: testFrom}},
				},
			},
		},
	}
}

func healthyStatus(d *appsv1.Deployment, generation int64) {
	d.Generation = generation
	d.Status = appsv1.DeploymentStatus{
		ObservedGeneration: generation,
		Replicas:           1,
		UpdatedReplicas:    1,
		AvailableReplicas:  1,
		ReadyReplicas:      1,
	}
}

func failurePod(name, image, waitingReason string, init bool) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "fast-cicd",
			Labels:    map[string]string{"app": "fast-cicd"},
		},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "migrate", Image: image}},
			Containers:     []corev1.Container{{Name: "control-plane", Image: image}},
		},
	}
	status := corev1.ContainerStatus{Name: "control-plane", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: waitingReason}}}
	if init {
		status = corev1.ContainerStatus{Name: "migrate", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: waitingReason}}}
		status.Name = "migrate"
		pod.Status.InitContainerStatuses = []corev1.ContainerStatus{status}
	} else {
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{status}
	}
	return pod
}

func markHealthyWhen(t *testing.T, cs *fake.Clientset, image string) {
	t.Helper()
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			cur, err := cs.AppsV1().Deployments("fast-cicd").Get(context.Background(), "fast-cicd", metav1.GetOptions{})
			if err == nil && BothImagesEqual(cur, image) {
				healthyStatus(cur, cur.Generation+1)
				_, _ = cs.AppsV1().Deployments("fast-cicd").UpdateStatus(context.Background(), cur, metav1.UpdateOptions{})
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func markHealthyAfterRestore(t *testing.T, cs *fake.Clientset) {
	t.Helper()
	go func() {
		deadline := time.Now().Add(2 * time.Second)
		sawNew := false
		for time.Now().Before(deadline) {
			cur, err := cs.AppsV1().Deployments("fast-cicd").Get(context.Background(), "fast-cicd", metav1.GetOptions{})
			if err == nil {
				if BothImagesEqual(cur, testTo) {
					sawNew = true
				}
				if sawNew && BothImagesEqual(cur, testFrom) {
					healthyStatus(cur, 2)
					_, _ = cs.AppsV1().Deployments("fast-cicd").UpdateStatus(context.Background(), cur, metav1.UpdateOptions{})
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func runPlan(t *testing.T, cs *fake.Clientset, timeout time.Duration) Result {
	t.Helper()
	plan := testPlan(t)
	return Run(context.Background(), RunOptions{
		Client:  cs,
		Plan:    plan,
		Poll:    5 * time.Millisecond,
		Timeout: timeout,
		ReadyZ:  func(context.Context) error { return nil },
	})
}

func TestRunSuccess(t *testing.T) {
	d := fakeDeployment()
	cs := fake.NewSimpleClientset(d)
	plan := testPlan(t)
	markHealthyWhen(t, cs, plan.ToImage)
	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: plan, Poll: 5 * time.Millisecond, Timeout: 2 * time.Second,
		ReadyZ: func(context.Context) error { return nil },
	})
	if res.ExitCode != ExitSuccess || res.ErrorCode != "" {
		t.Fatalf("result = %+v", res)
	}
	got, err := cs.AppsV1().Deployments("fast-cicd").Get(context.Background(), "fast-cicd", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !BothImagesEqual(got, plan.ToImage) {
		t.Fatalf("images = %+v", got.Spec.Template.Spec)
	}
	if AppliedPlan(got) != plan.PlanHash {
		t.Fatalf("applied-plan = %s", AppliedPlan(got))
	}
	if UpgradeLock(got) != "" {
		t.Fatalf("成功后应删除锁: %s", UpgradeLock(got))
	}
}

func TestRunMigrationFailureRollsBack(t *testing.T) {
	d := fakeDeployment()
	healthyStatus(d, 1)
	pod := failurePod("bad-migrate", testTo, "CrashLoopBackOff", true)
	cs := fake.NewSimpleClientset(d, pod)
	res := runPlan(t, cs, 2*time.Second)
	if res.ExitCode != ExitMigrationFailed || res.ErrorCode != ErrMigrationFailed || !res.RolledBack {
		t.Fatalf("result = %+v", res)
	}
	got, _ := cs.AppsV1().Deployments("fast-cicd").Get(context.Background(), "fast-cicd", metav1.GetOptions{})
	if !BothImagesEqual(got, testFrom) {
		t.Fatalf("回滚后 images = %+v", got.Spec.Template.Spec)
	}
	if AppliedPlan(got) != "" {
		t.Fatalf("回滚后应清除 applied-plan: %s", AppliedPlan(got))
	}
}

func TestRunImagePullBackOff(t *testing.T) {
	d := fakeDeployment()
	healthyStatus(d, 1)
	pod := failurePod("bad-pull", testTo, "ImagePullBackOff", false)
	cs := fake.NewSimpleClientset(d, pod)
	res := runPlan(t, cs, 2*time.Second)
	if res.ExitCode != ExitImagePullFailed || res.ErrorCode != ErrImagePullFailed || !res.RolledBack {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunRolloutTimeoutRollsBack(t *testing.T) {
	d := fakeDeployment()
	cs := fake.NewSimpleClientset(d)
	markHealthyAfterRestore(t, cs)
	res := runPlan(t, cs, 150*time.Millisecond)
	if res.ExitCode != ExitRolloutTimeout || res.ErrorCode != ErrRolloutTimeout || !res.RolledBack {
		t.Fatalf("result = %+v", res)
	}
	got, _ := cs.AppsV1().Deployments("fast-cicd").Get(context.Background(), "fast-cicd", metav1.GetOptions{})
	if !BothImagesEqual(got, testFrom) {
		t.Fatalf("超时后应回滚: %+v", got.Spec.Template.Spec)
	}
}

func TestRunRollbackFailure(t *testing.T) {
	d := fakeDeployment()
	cs := fake.NewSimpleClientset(d)
	cs.PrependReactor("patch", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patch := action.(k8stesting.PatchAction).GetPatch()
		if bytes.Contains(patch, []byte(testFrom)) && !bytes.Contains(patch, []byte(testTo)) {
			return true, nil, errors.New("rollback denied")
		}
		return false, nil, nil
	})
	res := runPlan(t, cs, 150*time.Millisecond)
	if res.ExitCode != ExitRollbackFailed || res.ErrorCode != ErrRollbackFailed {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunIgnoresExpiredLock(t *testing.T) {
	d := fakeDeployment()
	d.Annotations = map[string]string{
		AnnotationUpgradeLock: "other-job",
		AnnotationLockUntil:   time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
	}
	cs := fake.NewSimpleClientset(d)
	plan := testPlan(t)
	markHealthyWhen(t, cs, plan.ToImage)
	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: plan, Poll: 5 * time.Millisecond, Timeout: 2 * time.Second,
		ReadyZ: func(context.Context) error { return nil },
	})
	if res.ExitCode != ExitSuccess {
		t.Fatalf("过期锁应被忽略: %+v", res)
	}
}

func TestRunBlocksActiveLock(t *testing.T) {
	d := fakeDeployment()
	d.Annotations = map[string]string{
		AnnotationUpgradeLock: "other-job",
		AnnotationLockUntil:   time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	cs := fake.NewSimpleClientset(d)
	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: testPlan(t), Poll: 5 * time.Millisecond, Timeout: time.Second,
		ReadyZ: func(context.Context) error { return nil },
	})
	if res.ExitCode != ExitPrecondition {
		t.Fatalf("有效锁应阻止升级: %+v", res)
	}
}

func TestRunAppliedPlanButImageResetIsNotSuccess(t *testing.T) {
	plan := testPlan(t)
	d := fakeDeployment()
	d.Spec.Template.Spec.InitContainers[0].Image = testRepo + ":v9.9.9"
	d.Spec.Template.Spec.Containers[0].Image = testRepo + ":v9.9.9"
	healthyStatus(d, 1)
	d.Annotations = map[string]string{AnnotationAppliedPlan: plan.PlanHash}
	cs := fake.NewSimpleClientset(d)
	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: plan, Poll: 5 * time.Millisecond, Timeout: time.Second,
		ReadyZ: func(context.Context) error { return nil },
	})
	if res.ExitCode != ExitPrecondition {
		t.Fatalf("镜像已重置时不能误报成功: %+v", res)
	}
}

func TestRunReappliesAfterHelmReset(t *testing.T) {
	plan := testPlan(t)
	d := fakeDeployment()
	healthyStatus(d, 1)
	d.Annotations = map[string]string{
		AnnotationAppliedPlan:    plan.PlanHash,
		AnnotationPreviousImages: `{"migrate":"` + testFrom + `","control-plane":"` + testFrom + `"}`,
	}
	cs := fake.NewSimpleClientset(d)
	markHealthyWhen(t, cs, plan.ToImage)
	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: plan, Poll: 5 * time.Millisecond, Timeout: 2 * time.Second,
		ReadyZ: func(context.Context) error { return nil },
	})
	if res.ExitCode != ExitSuccess {
		t.Fatalf("Helm 重置后应重新应用: %+v", res)
	}
	got, _ := cs.AppsV1().Deployments("fast-cicd").Get(context.Background(), "fast-cicd", metav1.GetOptions{})
	if !BothImagesEqual(got, plan.ToImage) {
		t.Fatalf("images = %+v", got.Spec.Template.Spec)
	}
}

func TestRunUsesPlanReadyzURL(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	plan := testPlan(t)
	plan.ReadyZURL = srv.URL + "/readyz"
	// ReadyZ 为空时 Run 必须走 plan.readyz_url。
	plan.PlanHash = plan.ComputeHash()

	d := fakeDeployment()
	d.Spec.Template.Spec.InitContainers[0].Image = plan.ToImage
	d.Spec.Template.Spec.Containers[0].Image = plan.ToImage
	healthyStatus(d, 1)
	d.Annotations = map[string]string{AnnotationAppliedPlan: plan.PlanHash}
	cs := fake.NewSimpleClientset(d)

	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: plan, Poll: 5 * time.Millisecond, Timeout: time.Second,
	})
	if res.ExitCode != ExitSuccess {
		t.Fatalf("result = %+v", res)
	}
	if hits.Load() == 0 {
		t.Fatal("应请求 plan.readyz_url")
	}
}

func TestRunIdempotentAlreadyApplied(t *testing.T) {
	plan := testPlan(t)
	d := fakeDeployment()
	d.Spec.Template.Spec.InitContainers[0].Image = plan.ToImage
	d.Spec.Template.Spec.Containers[0].Image = plan.ToImage
	healthyStatus(d, 1)
	d.Annotations = map[string]string{
		AnnotationAppliedPlan:    plan.PlanHash,
		AnnotationPreviousImages: `{"migrate":"` + testFrom + `","control-plane":"` + testFrom + `"}`,
		AnnotationUpgradeLock:    JobName(plan.PlanHash),
	}
	cs := fake.NewSimpleClientset(d)
	res := Run(context.Background(), RunOptions{
		Client: cs, Plan: plan, Poll: 5 * time.Millisecond, Timeout: time.Second,
		ReadyZ: func(context.Context) error { return nil },
	})
	if res.ExitCode != ExitSuccess {
		t.Fatalf("result = %+v", res)
	}
	for _, action := range cs.Actions() {
		if action.GetVerb() != "patch" {
			continue
		}
		patch := action.(k8stesting.PatchAction).GetPatch()
		if bytes.Contains(patch, []byte("/image")) {
			t.Fatalf("已应用计划不应重复替换 image: %s", patch)
		}
	}
}
