// SPDX-License-Identifier: Apache-2.0

package lite

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
)

const (
	migrateContainerName  = "migrate"
	controlContainerName  = "control-plane"
	previousImagesMigrate = "migrate"
	previousImagesControl = "control-plane"
)

type patchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// LocateContainers 按 name 定位 initContainers[migrate] 与 containers[control-plane]。
func LocateContainers(d *appsv1.Deployment) (migrateIdx, controlIdx int, err error) {
	if d == nil {
		return 0, 0, errors.New("deployment 为空")
	}
	migrateIdx, controlIdx = -1, -1
	for i := range d.Spec.Template.Spec.InitContainers {
		if d.Spec.Template.Spec.InitContainers[i].Name == migrateContainerName {
			migrateIdx = i
			break
		}
	}
	for i := range d.Spec.Template.Spec.Containers {
		if d.Spec.Template.Spec.Containers[i].Name == controlContainerName {
			controlIdx = i
			break
		}
	}
	if migrateIdx < 0 {
		return 0, 0, fmt.Errorf("未找到 initContainers[%s]", migrateContainerName)
	}
	if controlIdx < 0 {
		return 0, 0, fmt.Errorf("未找到 containers[%s]", controlContainerName)
	}
	return migrateIdx, controlIdx, nil
}

// Images 返回两个容器的当前 image。
func Images(d *appsv1.Deployment) (migrate, control string, err error) {
	mi, ci, err := LocateContainers(d)
	if err != nil {
		return "", "", err
	}
	return d.Spec.Template.Spec.InitContainers[mi].Image, d.Spec.Template.Spec.Containers[ci].Image, nil
}

// BothImagesEqual 判断两个容器是否都等于给定 image。
func BothImagesEqual(d *appsv1.Deployment, image string) bool {
	migrate, control, err := Images(d)
	return err == nil && migrate == image && control == image
}

// AppliedPlan 读取已应用计划注解。
func AppliedPlan(d *appsv1.Deployment) string {
	if d == nil {
		return ""
	}
	return d.Annotations[AnnotationAppliedPlan]
}

// UpgradeLock 读取升级锁注解。
func UpgradeLock(d *appsv1.Deployment) string {
	if d == nil {
		return ""
	}
	return d.Annotations[AnnotationUpgradeLock]
}

// PreviousImages 读取旧 image 注解。
func PreviousImages(d *appsv1.Deployment) (map[string]string, error) {
	if d == nil {
		return nil, errors.New("deployment 为空")
	}
	raw := d.Annotations[AnnotationPreviousImages]
	if raw == "" {
		return nil, errors.New("缺少旧 image 注解")
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("旧 image 注解非法: %w", err)
	}
	if out[previousImagesMigrate] == "" || out[previousImagesControl] == "" {
		return nil, errors.New("旧 image 注解不完整")
	}
	return out, nil
}

func previousImagesJSON(migrate, control string) (string, error) {
	raw, err := json.Marshal(map[string]string{
		previousImagesMigrate: migrate,
		previousImagesControl: control,
	})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func annotationPath(key string) string {
	escaped := strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
	return "/metadata/annotations/" + escaped
}

// BuildApplyPatch 构造严格受限的 JSON Patch：两个 image + 三个平台注解。
// 不包含 replicas/resources/env/probe/volume/label/selector 的任何字段。
func BuildApplyPatch(d *appsv1.Deployment, toImage, planHash, lock string) ([]byte, error) {
	mi, ci, err := LocateContainers(d)
	if err != nil {
		return nil, err
	}
	migrate, control, err := Images(d)
	if err != nil {
		return nil, err
	}
	previous, err := previousImagesJSON(migrate, control)
	if err != nil {
		return nil, err
	}

	ops := make([]patchOp, 0, 8)
	if d.ResourceVersion != "" {
		ops = append(ops, patchOp{Op: "test", Path: "/metadata/resourceVersion", Value: d.ResourceVersion})
	}
	ops = append(ops,
		patchOp{Op: "test", Path: fmt.Sprintf("/spec/template/spec/initContainers/%d/name", mi), Value: migrateContainerName},
		patchOp{Op: "test", Path: fmt.Sprintf("/spec/template/spec/containers/%d/name", ci), Value: controlContainerName},
		patchOp{Op: "replace", Path: fmt.Sprintf("/spec/template/spec/initContainers/%d/image", mi), Value: toImage},
		patchOp{Op: "replace", Path: fmt.Sprintf("/spec/template/spec/containers/%d/image", ci), Value: toImage},
	)
	if d.Annotations == nil {
		ops = append(ops, patchOp{Op: "add", Path: "/metadata/annotations", Value: map[string]string{}})
	}
	ops = append(ops,
		patchOp{Op: "add", Path: annotationPath(AnnotationPreviousImages), Value: previous},
		patchOp{Op: "add", Path: annotationPath(AnnotationAppliedPlan), Value: planHash},
		patchOp{Op: "add", Path: annotationPath(AnnotationUpgradeLock), Value: lock},
	)
	return json.Marshal(ops)
}

// BuildRollbackPatch 把两个 image 换回旧值，并删除 applied-plan 与升级锁。
func BuildRollbackPatch(d *appsv1.Deployment, previous map[string]string) ([]byte, error) {
	mi, ci, err := LocateContainers(d)
	if err != nil {
		return nil, err
	}
	if previous[previousImagesMigrate] == "" || previous[previousImagesControl] == "" {
		return nil, errors.New("旧 image 不完整，拒绝回滚")
	}
	ops := make([]patchOp, 0, 8)
	if d.ResourceVersion != "" {
		ops = append(ops, patchOp{Op: "test", Path: "/metadata/resourceVersion", Value: d.ResourceVersion})
	}
	ops = append(ops,
		patchOp{Op: "test", Path: fmt.Sprintf("/spec/template/spec/initContainers/%d/name", mi), Value: migrateContainerName},
		patchOp{Op: "test", Path: fmt.Sprintf("/spec/template/spec/containers/%d/name", ci), Value: controlContainerName},
		patchOp{Op: "replace", Path: fmt.Sprintf("/spec/template/spec/initContainers/%d/image", mi), Value: previous[previousImagesMigrate]},
		patchOp{Op: "replace", Path: fmt.Sprintf("/spec/template/spec/containers/%d/image", ci), Value: previous[previousImagesControl]},
	)
	if _, ok := d.Annotations[AnnotationAppliedPlan]; ok {
		ops = append(ops, patchOp{Op: "remove", Path: annotationPath(AnnotationAppliedPlan)})
	}
	if _, ok := d.Annotations[AnnotationUpgradeLock]; ok {
		ops = append(ops, patchOp{Op: "remove", Path: annotationPath(AnnotationUpgradeLock)})
	}
	return json.Marshal(ops)
}

// BuildUnlockPatch 删除升级锁；成功路径保留 applied-plan 供幂等与审计。
func BuildUnlockPatch(d *appsv1.Deployment) ([]byte, error) {
	if _, ok := d.Annotations[AnnotationUpgradeLock]; !ok {
		return nil, nil
	}
	return json.Marshal([]patchOp{{Op: "remove", Path: annotationPath(AnnotationUpgradeLock)}})
}
