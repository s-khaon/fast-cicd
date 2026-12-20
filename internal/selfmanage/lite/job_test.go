// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
)

func testPlan(t *testing.T) Plan {
	t.Helper()
	plan, err := NewPlan(uuid.New(), "fast-cicd", "fast-cicd", testFrom, testTo, testRepo, "", time.Now(), 20*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestBuildJob(t *testing.T) {
	plan := testPlan(t)
	job, err := BuildJob(testFrom, plan, nil)
	if err != nil {
		t.Fatalf("BuildJob: %v", err)
	}
	if job.Name != JobName(plan.PlanHash) {
		t.Fatalf("job name = %s", job.Name)
	}
	if job.Namespace != plan.Namespace {
		t.Fatalf("namespace = %s", job.Namespace)
	}
	if *job.Spec.BackoffLimit != 2 || *job.Spec.ActiveDeadlineSeconds != 1800 || *job.Spec.TTLSecondsAfterFinished != 86400 {
		t.Fatalf("job policy = %+v", job.Spec)
	}
	pod := job.Spec.Template.Spec
	if pod.ServiceAccountName != plan.Deployment+UpgraderServiceAccountSuffix {
		t.Fatalf("serviceAccountName = %s", pod.ServiceAccountName)
	}
	if pod.AutomountServiceAccountToken == nil || !*pod.AutomountServiceAccountToken {
		t.Fatal("upgrader 需要 automount token")
	}
	if len(pod.Containers) != 1 {
		t.Fatalf("containers = %d", len(pod.Containers))
	}
	c := pod.Containers[0]
	if c.Name != "upgrader" || len(c.Command) != 3 || c.Command[1] != "self-upgrade" || c.Command[2] != "image" {
		t.Fatalf("container = %+v", c)
	}
	if c.Image != testFrom {
		t.Fatalf("upgrader image = %s", c.Image)
	}
	env := map[string]string{}
	for _, item := range c.Env {
		env[item.Name] = item.Value
	}
	if env[EnvPlan] == "" || env[EnvUpgradeID] != plan.UpgradeID.String() {
		t.Fatalf("env = %+v", env)
	}
	if strings.Contains(env[EnvPlan], "secret") || len(env) != 4 {
		t.Fatalf("Job 不应注入额外环境变量: %+v", env)
	}
	if c.SecurityContext == nil || c.SecurityContext.ReadOnlyRootFilesystem == nil || !*c.SecurityContext.ReadOnlyRootFilesystem {
		t.Fatal("upgrader 必须只读根文件系统")
	}
	if len(pod.Volumes) != 1 || pod.Volumes[0].EmptyDir == nil {
		t.Fatalf("volumes = %+v", pod.Volumes)
	}
}

func TestBuildJobCopiesPullSecretsAndCustomDeploymentSA(t *testing.T) {
	plan, err := NewPlan(uuid.New(), "fast-cicd", "fast-cicd-custom", testFrom, testTo, testRepo, "", time.Now(), 20*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	secrets := []corev1.LocalObjectReference{{Name: "private-ccr"}, {Name: "backup"}}
	job, err := BuildJob(testFrom, plan, secrets)
	if err != nil {
		t.Fatalf("BuildJob: %v", err)
	}
	if job.Spec.Template.Spec.ServiceAccountName != "fast-cicd-custom-self-upgrader" {
		t.Fatalf("serviceAccountName = %s", job.Spec.Template.Spec.ServiceAccountName)
	}
	if len(job.Spec.Template.Spec.ImagePullSecrets) != 2 ||
		job.Spec.Template.Spec.ImagePullSecrets[0].Name != "private-ccr" {
		t.Fatalf("imagePullSecrets = %+v", job.Spec.Template.Spec.ImagePullSecrets)
	}
}

func TestJobActiveDeadlineScalesWithTimeout(t *testing.T) {
	cases := []struct {
		timeout time.Duration
		want    int64
	}{
		{20 * time.Minute, 1800},
		{30 * time.Minute, 2100},
		{45 * time.Minute, 3000},
	}
	for _, tc := range cases {
		plan, err := NewPlan(uuid.New(), "fast-cicd", "fast-cicd", testFrom, testTo, testRepo, "", time.Now(), tc.timeout)
		if err != nil {
			t.Fatal(err)
		}
		job, err := BuildJob(testFrom, plan, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := *job.Spec.ActiveDeadlineSeconds; got != tc.want {
			t.Fatalf("timeout %s: activeDeadline = %d, want %d", tc.timeout, got, tc.want)
		}
	}
}

func TestPlanReadyzURL(t *testing.T) {
	plan, err := NewPlan(uuid.New(), "fast-cicd", "fast-cicd", testFrom, testTo, testRepo,
		"http://fast-cicd.fast-cicd.svc:8080/readyz", time.Now(), 20*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got := PlanReadyzURL(plan); got != plan.ReadyZURL {
		t.Fatalf("readyz = %s", got)
	}
	plan.ReadyZURL = ""
	if got := PlanReadyzURL(plan); got != "http://fast-cicd.fast-cicd.svc/readyz" {
		t.Fatalf("default readyz = %s", got)
	}
}

func TestBuildJobRejectsBrokenPlan(t *testing.T) {
	plan := testPlan(t)
	plan.PlanHash = "bad"
	if _, err := BuildJob(testFrom, plan, nil); err == nil {
		t.Fatal("plan hash 不一致时应拒绝")
	}
}
