// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

func TestBuildDataTaskJob(t *testing.T) {
	job, err := buildDataTaskJob("ops", JobInput{
		Name:             "fc-data-abc123",
		Image:            "harbor.example.com/team/web@sha256:aaa",
		Command:          "npm run migrate",
		SecretName:       "db-secret",
		ImagePullSecrets: "fast-cicd-registry",
	}, 5*time.Minute)
	if err != nil {
		t.Fatalf("buildDataTaskJob: %v", err)
	}
	if job.Namespace != "ops" || job.Name != "fc-data-abc123" {
		t.Fatalf("unexpected metadata: %s/%s", job.Namespace, job.Name)
	}
	if job.Labels["app.kubernetes.io/managed-by"] != "fast-cicd" {
		t.Fatalf("missing managed-by label: %v", job.Labels)
	}
	if job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != 0 {
		t.Fatalf("backoffLimit should be 0")
	}
	if job.Spec.ActiveDeadlineSeconds == nil || *job.Spec.ActiveDeadlineSeconds != 300 {
		t.Fatalf("activeDeadlineSeconds = %v, want 300", job.Spec.ActiveDeadlineSeconds)
	}
	pod := job.Spec.Template.Spec
	if pod.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatalf("restartPolicy = %s, want Never", pod.RestartPolicy)
	}
	if len(pod.Containers) != 1 {
		t.Fatalf("containers = %d, want 1", len(pod.Containers))
	}
	ct := pod.Containers[0]
	if ct.Image != "harbor.example.com/team/web@sha256:aaa" {
		t.Fatalf("image = %s", ct.Image)
	}
	if strings.Join(ct.Command, " ") != "/bin/sh -c npm run migrate" {
		t.Fatalf("command = %v", ct.Command)
	}
	if len(ct.EnvFrom) != 1 || ct.EnvFrom[0].SecretRef == nil || ct.EnvFrom[0].SecretRef.Name != "db-secret" {
		t.Fatalf("envFrom = %+v", ct.EnvFrom)
	}
	if len(pod.ImagePullSecrets) != 1 || pod.ImagePullSecrets[0].Name != "fast-cicd-registry" {
		t.Fatalf("imagePullSecrets = %+v", pod.ImagePullSecrets)
	}

	if _, err := buildDataTaskJob("ops", JobInput{Name: "x", Image: "", Command: "echo"}, time.Minute); err == nil {
		t.Fatal("expected validation error for empty image")
	}
}
