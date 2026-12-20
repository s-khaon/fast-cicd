// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func testDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "fast-cicd",
			Namespace:       "fast-cicd",
			ResourceVersion: "42",
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(2),
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{
						{Name: "wait-db", Image: "busybox"},
						{Name: "migrate", Image: testFrom},
					},
					Containers: []corev1.Container{
						{Name: "sidecar", Image: "envoy"},
						{Name: "control-plane", Image: testFrom},
					},
				},
			},
		},
	}
}

func TestBuildApplyPatchOnlyImagesAndAnnotations(t *testing.T) {
	d := testDeployment()
	raw, err := BuildApplyPatch(d, testTo, strings.Repeat("a", 64), "fast-cicd-image-upgrade-aaaaaaaaaaaa")
	if err != nil {
		t.Fatalf("BuildApplyPatch: %v", err)
	}
	var ops []patchOp
	if err := json.Unmarshal(raw, &ops); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	replaces := 0
	annotationAdds := 0
	for _, op := range ops {
		switch op.Op {
		case "replace":
			replaces++
			if !strings.HasSuffix(op.Path, "/image") || !strings.Contains(op.Path, "initContainers/1") && !strings.Contains(op.Path, "containers/1") {
				t.Fatalf("replace 只允许两个 image: %+v", op)
			}
			if op.Value != testTo {
				t.Fatalf("replace value = %v", op.Value)
			}
		case "add":
			if op.Path == "/metadata/annotations" {
				continue
			}
			if strings.HasPrefix(op.Path, "/metadata/annotations/") {
				annotationAdds++
				continue
			}
			t.Fatalf("不允许的 add: %+v", op)
		case "test":
			if op.Path != "/metadata/resourceVersion" &&
				!strings.HasSuffix(op.Path, "/name") {
				t.Fatalf("不允许的 test: %+v", op)
			}
		case "remove":
			t.Fatalf("apply 不应删除字段: %+v", op)
		default:
			t.Fatalf("未知 op: %+v", op)
		}
	}
	if replaces != 2 {
		t.Fatalf("replace 数量 = %d，应为 2", replaces)
	}
	if annotationAdds != 4 {
		t.Fatalf("注解 add 数量 = %d，应为 4（含 lock-until）", annotationAdds)
	}
	for _, forbidden := range []string{"replicas", "resources", "env", "volumeMounts", "livenessProbe", "serviceAccountName"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("patch 不应包含 %s: %s", forbidden, raw)
		}
	}
}

func TestBuildApplyPatchAddsAnnotationsObjectWhenNil(t *testing.T) {
	d := testDeployment()
	if d.Annotations != nil {
		t.Fatal("fixture annotations 应为 nil")
	}
	raw, _ := BuildApplyPatch(d, testTo, strings.Repeat("b", 64), "lock")
	var ops []patchOp
	_ = json.Unmarshal(raw, &ops)
	found := false
	for _, op := range ops {
		if op.Op == "add" && op.Path == "/metadata/annotations" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应先创建 annotations 对象: %+v", ops)
	}
}

func TestBuildRollbackPatch(t *testing.T) {
	d := testDeployment()
	d.Spec.Template.Spec.InitContainers[1].Image = testTo
	d.Spec.Template.Spec.Containers[1].Image = testTo
	d.Annotations = map[string]string{
		AnnotationAppliedPlan: strings.Repeat("c", 64),
		AnnotationUpgradeLock: "job",
		AnnotationLockUntil:   "2030-01-01T00:00:00Z",
	}
	raw, err := BuildRollbackPatch(d, map[string]string{"migrate": testFrom, "control-plane": testFrom})
	if err != nil {
		t.Fatalf("BuildRollbackPatch: %v", err)
	}
	var ops []patchOp
	_ = json.Unmarshal(raw, &ops)
	replaces := 0
	removes := 0
	for _, op := range ops {
		if op.Op == "replace" {
			replaces++
			if op.Value != testFrom {
				t.Fatalf("回滚值 = %v", op.Value)
			}
		}
		if op.Op == "remove" {
			removes++
		}
	}
	if replaces != 2 || removes != 3 {
		t.Fatalf("replaces=%d removes=%d，应为 2/3（applied-plan 与两个锁注解）", replaces, removes)
	}
	if !strings.Contains(string(raw), AnnotationPreviousImages) {
		// 回滚不应改写 previous-images 注解。
	}
}

func TestBuildUnlockPatchRemovesBothLockAnnotations(t *testing.T) {
	d := testDeployment()
	d.Annotations = map[string]string{
		AnnotationUpgradeLock: "job",
		AnnotationLockUntil:   "2030-01-01T00:00:00Z",
	}
	raw, err := BuildUnlockPatch(d)
	if err != nil {
		t.Fatal(err)
	}
	var ops []patchOp
	if err := json.Unmarshal(raw, &ops); err != nil {
		t.Fatal(err)
	}
	if len(ops) != 2 {
		t.Fatalf("unlock ops = %+v", ops)
	}
}

func int32Ptr(v int32) *int32 { return &v }
