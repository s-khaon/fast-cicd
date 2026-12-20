// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"bytes"
	"io"

	appsv1 "k8s.io/api/apps/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// InspectManifest 从渲染清单中提取预检所需的应用名、副本、资源与 host。
// 仅用于本地 deploy-check，不参与 API 的部署路径。
func InspectManifest(manifest []byte) (PreflightInput, error) {
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
	in := PreflightInput{}
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(obj); err != nil {
			if err == io.EOF {
				break
			}
			return PreflightInput{}, NewError(ErrPreflight, "解析清单失败")
		}
		switch obj.GetKind() {
		case "Deployment":
			var dep appsv1.Deployment
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &dep); err != nil {
				return PreflightInput{}, NewError(ErrPreflight, "解析 Deployment 失败")
			}
			in.Namespace = dep.Namespace
			in.AppName = dep.Name
			if dep.Spec.Replicas != nil {
				in.Replicas = int(*dep.Spec.Replicas)
			}
			if len(dep.Spec.Template.Spec.Containers) > 0 {
				res := dep.Spec.Template.Spec.Containers[0].Resources
				in.Requests = appspec.ResourceList{CPU: res.Requests.Cpu().String(), Memory: res.Requests.Memory().String()}
				in.Limits = appspec.ResourceList{CPU: res.Limits.Cpu().String(), Memory: res.Limits.Memory().String()}
			}
			for _, volume := range dep.Spec.Template.Spec.Volumes {
				if volume.PersistentVolumeClaim == nil {
					continue
				}
				in.PVCs = append(in.PVCs, PVCClaim{
					ClaimName: volume.PersistentVolumeClaim.ClaimName,
					ReadOnly:  volume.PersistentVolumeClaim.ReadOnly,
				})
			}
		case "Ingress":
			var ing networkingv1.Ingress
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &ing); err != nil {
				return PreflightInput{}, NewError(ErrPreflight, "解析 Ingress 失败")
			}
			if in.Namespace == "" {
				in.Namespace = ing.Namespace
			}
			for _, rule := range ing.Spec.Rules {
				if rule.Host != "" {
					in.Hosts = append(in.Hosts, rule.Host)
				}
			}
		}
	}
	if in.AppName == "" {
		return PreflightInput{}, NewError(ErrPreflight, "清单中没有 Deployment")
	}
	return in, nil
}
