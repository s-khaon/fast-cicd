// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	yamlv3 "gopkg.in/yaml.v3"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/kube"
)

// KubeCluster 是基于用户 target 凭证的真实集群实现。
type KubeCluster struct {
	payload kube.AuthPayload
	cs      kubernetes.Interface
	dyn     dynamic.Interface
}

// NewKubeCluster 使用 target 凭证构造集群客户端。
func NewKubeCluster(p kube.AuthPayload) (*KubeCluster, error) {
	cs, err := p.NewClientset()
	if err != nil {
		return nil, err
	}
	cfg, err := p.RestConfig()
	if err != nil {
		return nil, err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, kube.NewError("API_UNREACHABLE", "无法初始化 Kubernetes 动态客户端")
	}
	return &KubeCluster{payload: p, cs: cs, dyn: dyn}, nil
}

// NewKubeClusterWithClients 用于测试注入 fake clients。
func NewKubeClusterWithClients(p kube.AuthPayload, cs kubernetes.Interface, dyn dynamic.Interface) *KubeCluster {
	return &KubeCluster{payload: p, cs: cs, dyn: dyn}
}

// Preflight 执行 namespace/RBAC、ResourceQuota、Ingress host 与仓库可达性检查。
func (c *KubeCluster) Preflight(ctx context.Context, in PreflightInput) (PreflightResult, error) {
	if _, err := kube.Probe(ctx, c.payload, in.Namespace); err != nil {
		if e := kube.AsError(err); e != nil {
			return PreflightResult{}, NewError(e.Code, e.Message, e.Details...)
		}
		return PreflightResult{}, NewError(ErrPreflight, "namespace 权限预检失败")
	}
	result := PreflightResult{NamespaceExists: true}
	if _, err := c.cs.AppsV1().Deployments(in.Namespace).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		if apierrors.IsNotFound(err) {
			return result, NewError(ErrNamespaceNotFound, "namespace "+in.Namespace+" 不存在")
		}
		if apierrors.IsForbidden(err) {
			return result, NewError(ErrRBACDenied, "凭证无权访问 namespace "+in.Namespace)
		}
		return result, NewError(ErrPreflight, "访问 Kubernetes API 失败")
	}
	// 存储预检：只读取 PVC，必须在 apply 之前确认存在且 Bound。
	for _, claim := range in.PVCs {
		if _, err := c.GetPVC(ctx, in.Namespace, claim.ClaimName); err != nil {
			return result, err
		}
	}
	quota, err := c.checkQuota(ctx, in)
	if err != nil {
		return result, err
	}
	result.Quota = quota
	if err := c.checkHostConflict(ctx, in); err != nil {
		return result, err
	}
	if err := c.checkDeploymentSelector(ctx, in); err != nil {
		return result, err
	}
	if in.Registry != nil && in.Registry.Registry != "" {
		if err := checkRegistryReachable(ctx, *in.Registry); err != nil {
			return result, err
		}
		if in.ImageRepository != "" && in.ImageDigest != "" {
			if err := checkImageManifest(ctx, *in.Registry, in.ImageRepository, in.ImageDigest); err != nil {
				return result, err
			}
		}
	}
	return result, nil
}

// GetPVC 只读取目标 namespace 的 PVC 状态，不创建、不修改。
// 平台只引用已有 PVC：不存在、未 Bound 或无权读取都会在 apply 之前失败。
func (c *KubeCluster) GetPVC(ctx context.Context, namespace, claimName string) (PVCStatus, error) {
	claim, err := c.cs.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, claimName, metav1.GetOptions{})
	if err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return PVCStatus{}, NewError(ErrPVCNotFound,
				"PVC "+claimName+" 在 namespace "+namespace+" 中不存在，请先 kubectl apply PVC 再引用")
		case apierrors.IsForbidden(err):
			return PVCStatus{}, NewError(ErrRBACDenied, "无权读取 PVC "+claimName,
				"请在 target SA 的 Role 增加 persistentvolumeclaims 的 get（只读）")
		default:
			return PVCStatus{}, NewError(ErrPreflight, "读取 PVC "+claimName+" 失败")
		}
	}
	status := PVCStatus{
		ClaimName: claim.Name,
		Namespace: claim.Namespace,
		Phase:     string(claim.Status.Phase),
		Bound:     claim.Status.Phase == corev1.ClaimBound,
	}
	if !status.Bound {
		phase := status.Phase
		if phase == "" {
			phase = "Unknown"
		}
		return status, NewError(ErrPVCNotBound, "PVC "+claimName+" 当前状态为 "+phase+"，必须为 Bound 才能部署")
	}
	return status, nil
}

// EnsureImagePullSecret 在目标 namespace 创建/更新 Harbor robot 账号的拉取密钥。
func (c *KubeCluster) EnsureImagePullSecret(ctx context.Context, namespace, name string, auth RegistryAuth) error {
	if auth.Registry == "" || auth.Username == "" || auth.Password == "" {
		return NewError(ErrImagePullSecret, "缺少可用的镜像仓库凭证")
	}
	if err := kube.EnsureImagePullSecret(ctx, c.payload, namespace, name, auth.Registry, auth.Username, auth.Password); err != nil {
		if e := kube.AsError(err); e != nil {
			return NewError(ErrImagePullSecret, "写入 imagePullSecret 失败: "+e.Message, e.Details...)
		}
		return NewError(ErrImagePullSecret, "写入 imagePullSecret 失败")
	}
	return nil
}

var manifestGVR = map[string]schema.GroupVersionResource{
	"Deployment": {Group: "apps", Version: "v1", Resource: "deployments"},
	"Service":    {Group: "", Version: "v1", Resource: "services"},
	"Ingress":    {Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	"ConfigMap":  {Group: "", Version: "v1", Resource: "configmaps"},
	"Secret":     {Group: "", Version: "v1", Resource: "secrets"},
}

// Apply 使用 server-side apply 应用多文档清单。
func (c *KubeCluster) Apply(ctx context.Context, namespace string, manifest []byte) error {
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
	applied := 0
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(obj); err != nil {
			if err == io.EOF {
				break
			}
			return NewError(ErrApplyFailed, "解析渲染清单失败: "+err.Error())
		}
		if len(obj.Object) == 0 {
			continue
		}
		kind := obj.GetKind()
		gvr, ok := manifestGVR[kind]
		if !ok {
			return NewError(ErrApplyFailed, "清单包含不支持的资源类型 "+kind)
		}
		name := obj.GetName()
		if name == "" {
			return NewError(ErrApplyFailed, "清单缺少 metadata.name")
		}
		if obj.GetNamespace() == "" {
			obj.SetNamespace(namespace)
		}
		body, err := json.Marshal(obj.Object)
		if err != nil {
			return NewError(ErrApplyFailed, "序列化清单失败")
		}
		force := true
		_, err = c.dyn.Resource(gvr).Namespace(obj.GetNamespace()).Patch(ctx, name, types.ApplyPatchType, body,
			metav1.PatchOptions{FieldManager: "fast-cicd", Force: &force})
		if err != nil {
			if apierrors.IsForbidden(err) {
				return NewError(ErrRBACDenied, "无权 apply "+kind+" "+name)
			}
			return NewError(ErrApplyFailed, fmt.Sprintf("server-side apply %s/%s 失败", kind, name))
		}
		applied++
	}
	if applied == 0 {
		return NewError(ErrApplyFailed, "渲染清单为空")
	}
	return nil
}

// DeleteManifest 逐个删除清单中的资源；已不存在的资源忽略，权限不足返回 RBAC_DENIED。
func (c *KubeCluster) DeleteManifest(ctx context.Context, namespace string, manifest []byte) error {
	if len(bytes.TrimSpace(manifest)) == 0 {
		return nil
	}
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
	deleted := 0
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(obj); err != nil {
			if err == io.EOF {
				break
			}
			return NewError(ErrApplyFailed, "解析渲染清单失败: "+err.Error())
		}
		if len(obj.Object) == 0 {
			continue
		}
		kind := obj.GetKind()
		gvr, ok := manifestGVR[kind]
		if !ok {
			return NewError(ErrApplyFailed, "清单包含不支持的资源类型 "+kind)
		}
		name := obj.GetName()
		if name == "" {
			return NewError(ErrApplyFailed, "清单缺少 metadata.name")
		}
		ns := obj.GetNamespace()
		if ns == "" {
			ns = namespace
		}
		if err := c.dyn.Resource(gvr).Namespace(ns).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			if apierrors.IsForbidden(err) {
				return NewError(ErrRBACDenied, "无权删除 "+kind+" "+name)
			}
			return NewError(ErrApplyFailed, fmt.Sprintf("删除 %s/%s 失败", kind, name))
		}
		deleted++
	}
	_ = deleted
	return nil
}

// WaitRollout 等待 Deployment 可用，并提前识别镜像拉取/启动失败。
func (c *KubeCluster) WaitRollout(ctx context.Context, namespace, appName string, timeout, poll time.Duration) (RolloutResult, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if poll <= 0 {
		poll = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		dep, err := c.cs.AppsV1().Deployments(namespace).Get(ctx, appName, metav1.GetOptions{})
		if err == nil {
			result, fatal := inspectDeployment(dep)
			pods, podErr := c.Pods(ctx, namespace, appName)
			result.Pods = pods
			if podErr != nil {
				return result, podErr
			}
			// 只检查当前 revision 对应 ReplicaSet 的 Pod：上一版残留的失败 Pod 会让新版本误判失败。
			// 无法定位 ReplicaSet（例如精简测试环境）时回退到全部应用 Pod。
			if fatal == nil {
				if currentPods, ok := c.currentRevisionPods(ctx, namespace, dep); ok {
					fatal = podFatalError(currentPods)
				} else {
					fatal = podFatalError(pods)
				}
			}
			if fatal != nil {
				return result, fatal
			}
			if result.Ready {
				return result, nil
			}
		} else if !apierrors.IsNotFound(err) {
			return RolloutResult{}, NewError(ErrApplyFailed, "读取 Deployment 状态失败")
		}
		if time.Now().After(deadline) {
			return RolloutResult{Message: "rollout 超时"}, NewError(ErrReadinessTimeout, "等待 readiness 超时，已超过部署时限")
		}
		select {
		case <-ctx.Done():
			return RolloutResult{Message: "rollout 取消"}, NewError(ErrReadinessTimeout, "部署被取消或超时")
		case <-ticker.C:
		}
	}
}

func inspectDeployment(dep *appsv1.Deployment) (RolloutResult, *Error) {
	desired := int32(1)
	if dep.Spec.Replicas != nil && *dep.Spec.Replicas > 0 {
		desired = *dep.Spec.Replicas
	}
	result := RolloutResult{
		Message:    fmt.Sprintf("updated=%d available=%d desired=%d", dep.Status.UpdatedReplicas, dep.Status.AvailableReplicas, desired),
		Conditions: []string{},
	}
	for _, cond := range dep.Status.Conditions {
		result.Conditions = append(result.Conditions, fmt.Sprintf("%s=%s(%s)", cond.Type, cond.Status, cond.Reason))
		// 新 spec 刚 apply 时 controller 可能尚未观测到新 generation，旧的失败条件不能立即判死新部署。
		if dep.Status.ObservedGeneration >= dep.Generation && cond.Type == appsv1.DeploymentProgressing && cond.Status == corev1.ConditionFalse && cond.Reason == "ProgressDeadlineExceeded" {
			return result, NewError(ErrRolloutTimeout, "Deployment 超过 progressDeadlineSeconds 仍未完成")
		}
	}
	if dep.Status.ObservedGeneration >= dep.Generation && dep.Status.UpdatedReplicas >= desired && dep.Status.AvailableReplicas >= desired {
		result.Ready = true
		result.Message = "deployment available"
	}
	return result, nil
}

// Pods 列出应用 Pod 的状态。
func (c *KubeCluster) Pods(ctx context.Context, namespace, appName string) ([]PodStatus, error) {
	list, err := c.cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/instance=" + appName,
	})
	if err != nil {
		return nil, NewError(ErrPreflight, "读取 Pod 状态失败")
	}
	out := make([]PodStatus, 0, len(list.Items))
	for _, pod := range list.Items {
		out = append(out, podStatus(pod))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// currentRevisionPods 返回当前 revision 对应 ReplicaSet 的 Pod。
// 返回 ok=false 表示无法确定当前 ReplicaSet（调用方回退到全部 Pod）。
func (c *KubeCluster) currentRevisionPods(ctx context.Context, namespace string, dep *appsv1.Deployment) ([]PodStatus, bool) {
	rsList, err := c.cs.AppsV1().ReplicaSets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, false
	}
	revision := dep.Annotations["deployment.kubernetes.io/revision"]
	hash := ""
	for i := range rsList.Items {
		rs := &rsList.Items[i]
		if !ownedByUID(rs.OwnerReferences, dep.UID) {
			continue
		}
		if revision == "" || rs.Annotations["deployment.kubernetes.io/revision"] == revision {
			hash = rs.Labels["pod-template-hash"]
			if hash != "" {
				break
			}
		}
	}
	if hash == "" {
		return nil, false
	}
	list, err := c.cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/instance=" + dep.Name + ",pod-template-hash=" + hash,
	})
	if err != nil {
		return nil, false
	}
	out := make([]PodStatus, 0, len(list.Items))
	for _, pod := range list.Items {
		out = append(out, podStatus(pod))
	}
	return out, true
}

func ownedByUID(refs []metav1.OwnerReference, uid types.UID) bool {
	for _, ref := range refs {
		if ref.UID == uid {
			return true
		}
	}
	return false
}

func podStatus(pod corev1.Pod) PodStatus {
	status := PodStatus{
		Name:     pod.Name,
		Phase:    string(pod.Status.Phase),
		PodIP:    pod.Status.PodIP,
		Node:     pod.Spec.NodeName,
		Ready:    true,
		Restarts: 0,
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodReady {
			status.Ready = cond.Status == corev1.ConditionTrue
		}
	}
	for _, cs := range pod.Status.ContainerStatuses {
		item := ContainerStatus{
			Name:         cs.Name,
			Ready:        cs.Ready,
			RestartCount: cs.RestartCount,
			Image:        cs.Image,
		}
		status.Restarts += cs.RestartCount
		if cs.State.Waiting != nil {
			item.Reason = cs.State.Waiting.Reason
			item.Message = cs.State.Waiting.Message
		}
		if cs.State.Terminated != nil {
			item.Reason = cs.State.Terminated.Reason
			item.Message = cs.State.Terminated.Message
		}
		status.Containers = append(status.Containers, item)
	}
	return status
}

func podFatalError(pods []PodStatus) *Error {
	for _, pod := range pods {
		for _, c := range pod.Containers {
			switch c.Reason {
			case "ImagePullBackOff", "ErrImagePull", "InvalidImageName":
				return NewError(ErrImagePullBackOff, "镜像拉取失败，请检查 imagePullSecret 与镜像地址", c.Message)
			case "CrashLoopBackOff":
				return NewError(ErrCrashLoopBackOff, "容器反复崩溃（CrashLoopBackOff）", c.Message)
			case "CreateContainerConfigError", "CreateContainerError":
				return NewError(ErrCreateContainer, "容器配置错误，无法创建容器", c.Message)
			}
		}
	}
	return nil
}

// Logs 汇总应用 Pod 当前与上一次崩溃的日志，限制 total 字节数。
func (c *KubeCluster) Logs(ctx context.Context, namespace, appName string, maxBytes int64) (string, error) {
	if maxBytes <= 0 {
		maxBytes = 128 << 10
	}
	pods, err := c.Pods(ctx, namespace, appName)
	if err != nil && len(pods) == 0 {
		return "", err
	}
	var buf strings.Builder
	tail := int64(200)
	for _, pod := range pods {
		for _, container := range pod.Containers {
			if buf.Len() >= int(maxBytes) {
				return buf.String(), nil
			}
			if text := c.podLog(ctx, namespace, pod.Name, container.Name, false, tail); text != "" {
				buf.WriteString("# " + pod.Name + "/" + container.Name + "\n")
				buf.WriteString(text)
				if !strings.HasSuffix(text, "\n") {
					buf.WriteString("\n")
				}
			}
			if container.RestartCount > 0 {
				if text := c.podLog(ctx, namespace, pod.Name, container.Name, true, tail); text != "" {
					buf.WriteString("# " + pod.Name + "/" + container.Name + " (previous)\n")
					buf.WriteString(text)
					if !strings.HasSuffix(text, "\n") {
						buf.WriteString("\n")
					}
				}
			}
		}
	}
	return buf.String(), nil
}

func (c *KubeCluster) podLog(ctx context.Context, namespace, pod, container string, previous bool, tail int64) string {
	req := c.cs.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{
		Container: container,
		Previous:  previous,
		TailLines: &tail,
	})
	stream, err := req.Stream(ctx)
	if err != nil {
		return ""
	}
	defer stream.Close()
	body, err := io.ReadAll(io.LimitReader(stream, 64<<10))
	if err != nil {
		return ""
	}
	return string(body)
}

// Inspect 读取 Deployment / Pod / Event 的只读快照，供部署详情页展示。
// Deployment 尚未创建时返回 Found=false，而不是让整个详情页报错。
func (c *KubeCluster) Inspect(ctx context.Context, namespace, appName string) (WorkloadStatus, error) {
	status := WorkloadStatus{Namespace: namespace, AppName: appName, FetchedAt: time.Now().UTC()}
	dep, err := c.cs.AppsV1().Deployments(namespace).Get(ctx, appName, metav1.GetOptions{})
	switch {
	case err == nil:
		status.Found = true
		status.DesiredReplicas = 1
		if dep.Spec.Replicas != nil {
			status.DesiredReplicas = *dep.Spec.Replicas
		}
		status.UpdatedReplicas = dep.Status.UpdatedReplicas
		status.ReadyReplicas = dep.Status.ReadyReplicas
		status.AvailableReplicas = dep.Status.AvailableReplicas
		status.UnavailableReplicas = dep.Status.UnavailableReplicas
		status.Generation = dep.Generation
		status.ObservedGeneration = dep.Status.ObservedGeneration
		for _, cond := range dep.Status.Conditions {
			status.Conditions = append(status.Conditions,
				fmt.Sprintf("%s=%s(%s)", cond.Type, cond.Status, cond.Reason))
		}
	case apierrors.IsNotFound(err):
		status.Found = false
	case apierrors.IsForbidden(err):
		return status, NewError(ErrRBACDenied, "无权读取 Deployment "+appName, "请在 target SA 的 Role 增加 deployments 的 get（只读）")
	default:
		if isTimeoutError(err) {
			return status, NewError(ErrPreflight, "读取 Deployment 状态超时，请检查目标集群网络连通性")
		}
		return status, NewError(ErrPreflight, "读取 Deployment 状态失败")
	}
	// Pod 的致命状态（ImagePullBackOff 等）在这里不作为错误，详情页需要如实展示。
	if pods, podErr := c.Pods(ctx, namespace, appName); podErr == nil || len(pods) > 0 {
		status.Pods = pods
	}
	status.Events = c.listAppEvents(ctx, namespace, appName, status.Pods)
	if configMaps, err := c.listManagedConfigMaps(ctx, namespace, appName); err != nil {
		status.ConfigMapError = managedReadError("ConfigMap", "configmaps", err)
	} else {
		status.ConfigMaps = configMaps
	}
	if secrets, err := c.listManagedSecrets(ctx, namespace, appName); err != nil {
		status.SecretError = managedReadError("Secret", "secrets", err)
	} else {
		status.Secrets = secrets
	}
	return status, nil
}

// LiveManifest 按清单中声明的对象逐个读取集群当前对象并输出多文档 YAML。
// 仅用于只读展示：隐藏 status / metadata.managedFields，Secret 的 data/stringData 值替换为 <redacted>。
// 集群中已不存在或尚未创建的对象以注释标出，不影响其他对象展示。
func (c *KubeCluster) LiveManifest(ctx context.Context, namespace string, manifest []byte) (string, error) {
	if len(bytes.TrimSpace(manifest)) == 0 {
		return "", NewError(ErrPreflight, "部署没有保存清单内容")
	}
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(manifest), 4096)
	docs := []string{}
	missing := 0
	for {
		obj := &unstructured.Unstructured{}
		if err := dec.Decode(obj); err != nil {
			if err == io.EOF {
				break
			}
			return "", NewError(ErrApplyFailed, "解析渲染清单失败: "+err.Error())
		}
		if len(obj.Object) == 0 {
			continue
		}
		kind := obj.GetKind()
		gvr, ok := manifestGVR[kind]
		if !ok {
			return "", NewError(ErrPreflight, "清单包含不支持的资源类型 "+kind)
		}
		name := obj.GetName()
		if name == "" {
			continue
		}
		ns := obj.GetNamespace()
		if ns == "" {
			ns = namespace
		}
		live, err := c.dyn.Resource(gvr).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if apierrors.IsNotFound(err) {
				missing++
				docs = append(docs, fmt.Sprintf("# %s/%s 当前不在集群中（尚未创建或已被删除）\n", kind, name))
				continue
			}
			if apierrors.IsForbidden(err) {
				return "", NewError(ErrRBACDenied, "无权读取 "+kind+" "+name,
					"请在 target SA 的 Role 增加 "+gvr.Resource+" 的 get（只读）")
			}
			return "", NewError(ErrPreflight, "读取集群中的 "+kind+"/"+name+" 失败")
		}
		doc, err := liveObjectYAML(live, kind)
		if err != nil {
			return "", NewError(ErrPreflight, "序列化集群中的 "+kind+"/"+name+" 失败")
		}
		docs = append(docs, doc)
	}
	if len(docs) == 0 {
		return "", NewError(ErrPreflight, "清单中没有可读取的对象")
	}
	info := "已隐藏 status / metadata.managedFields，Secret 值已脱敏"
	if missing > 0 {
		info += fmt.Sprintf("；%d 个对象当前不在集群中", missing)
	}
	return "# 来自集群实时对象（" + info + "）\n" + strings.Join(docs, "---\n"), nil
}

// liveObjectYAML 清理并序列化单个集群对象；Secret 仅保留键名。
func liveObjectYAML(obj *unstructured.Unstructured, kind string) (string, error) {
	copied := obj.DeepCopy()
	delete(copied.Object, "status")
	unstructured.RemoveNestedField(copied.Object, "metadata", "managedFields")
	if kind == "Secret" {
		for _, field := range []string{"data", "stringData"} {
			values, found, err := unstructured.NestedMap(copied.Object, field)
			if err != nil || !found {
				continue
			}
			for key := range values {
				values[key] = "<redacted>"
			}
			if err := unstructured.SetNestedMap(copied.Object, values, field); err != nil {
				return "", err
			}
		}
	}
	raw, err := yamlv3.Marshal(copied.Object)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// isTimeoutError 识别集群请求超时，便于把网络不可达与权限/解析类错误区分开。
func isTimeoutError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// listAppEvents 汇总 Deployment 与所属 Pod 的 namespace 事件，按最近时间倒序保留最近 50 条。
func (c *KubeCluster) listAppEvents(ctx context.Context, namespace, appName string, pods []PodStatus) []Event {
	names := map[string]bool{appName: true}
	for _, pod := range pods {
		names[pod.Name] = true
	}
	list, err := c.cs.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{Limit: 500})
	if err != nil {
		return nil
	}
	out := []Event{}
	for _, item := range list.Items {
		if !names[item.InvolvedObject.Name] {
			continue
		}
		last := item.LastTimestamp.Time
		if last.IsZero() {
			last = item.EventTime.Time
		}
		if last.IsZero() {
			last = item.CreationTimestamp.Time
		}
		first := item.FirstTimestamp.Time
		if first.IsZero() {
			first = last
		}
		object := item.InvolvedObject.Kind
		if item.InvolvedObject.Name != "" {
			object += "/" + item.InvolvedObject.Name
		}
		if item.InvolvedObject.FieldPath != "" {
			object += "." + item.InvolvedObject.FieldPath
		}
		out = append(out, Event{
			Type:      item.Type,
			Reason:    item.Reason,
			Message:   truncateText(item.Message, 512),
			Object:    object,
			Count:     item.Count,
			FirstSeen: first.UTC(),
			LastSeen:  last.UTC(),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}

// PodLogs 读取单个 Pod 的日志；container 为空时读取第一个容器。
func (c *KubeCluster) PodLogs(ctx context.Context, namespace, pod, container string, previous bool, tail int64) (string, error) {
	if tail <= 0 || tail > 2000 {
		tail = 500
	}
	opts := &corev1.PodLogOptions{Previous: previous, TailLines: &tail}
	if container != "" {
		opts.Container = container
	}
	stream, err := c.cs.CoreV1().Pods(namespace).GetLogs(pod, opts).Stream(ctx)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", NewError(ErrPreflight, "Pod "+pod+" 不存在或已被替换")
		}
		if apierrors.IsForbidden(err) {
			return "", NewError(ErrRBACDenied, "无权读取 Pod 日志", "请在 target SA 的 Role 增加 pods/log 的 get")
		}
		return "", NewError(ErrPreflight, "读取 Pod 日志失败")
	}
	defer stream.Close()
	body, err := io.ReadAll(io.LimitReader(stream, 256<<10))
	if err != nil {
		return "", NewError(ErrPreflight, "读取 Pod 日志失败")
	}
	return string(body), nil
}

func truncateText(text string, max int) string {
	if max <= 0 || len(text) <= max {
		return text
	}
	return text[:max] + "…"
}

func (c *KubeCluster) checkQuota(ctx context.Context, in PreflightInput) (map[string]string, error) {
	quotas, err := c.cs.CoreV1().ResourceQuotas(in.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsForbidden(err) {
			return nil, nil
		}
		return nil, NewError(ErrPreflight, "读取 ResourceQuota 失败")
	}
	if len(quotas.Items) == 0 {
		return nil, nil
	}
	existing := existingUsage(ctx, c.cs, in.Namespace, in.AppName)
	newUsage := aggregateUsage(in)
	snapshot := map[string]string{}
	for _, quota := range quotas.Items {
		for key, hard := range quota.Status.Hard {
			name := string(key)
			snapshot[name] = hard.String()
			required, ok := newUsage[name]
			if !ok {
				continue
			}
			cpu := strings.HasSuffix(name, "cpu")
			hardValue, ok := parseQuantity(hard.String(), cpu)
			if !ok {
				continue
			}
			used := quota.Status.Used[key]
			usedValue, _ := parseQuantity(used.String(), cpu)
			available := hardValue - usedValue
			if old, ok := existing[name]; ok {
				available += old.Value
			}
			if required.Value > available {
				return snapshot, NewError(ErrQuotaExceeded,
					fmt.Sprintf("namespace 配额不足：%s 需要 %s，可用 %s", name, formatQuantity(required.Value, cpu), formatQuantity(available, cpu)))
			}
		}
	}
	return snapshot, nil
}

func (c *KubeCluster) checkHostConflict(ctx context.Context, in PreflightInput) error {
	if len(in.Hosts) == 0 {
		return nil
	}
	ingresses, err := c.cs.NetworkingV1().Ingresses(in.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		if apierrors.IsForbidden(err) {
			return NewError(ErrRBACDenied, "无权读取 Ingress，无法检查 host 冲突")
		}
		return NewError(ErrPreflight, "读取 Ingress 失败")
	}
	owners := map[string]string{}
	for _, ing := range ingresses.Items {
		for _, rule := range ing.Spec.Rules {
			if rule.Host != "" {
				owners[strings.ToLower(rule.Host)] = ing.Name
			}
		}
	}
	for _, host := range in.Hosts {
		if owner, ok := owners[strings.ToLower(host)]; ok && owner != in.AppName {
			return NewError(ErrHostConflict, "Ingress host "+host+" 已被 "+owner+" 占用")
		}
	}
	return nil
}

// checkDeploymentSelector 检查已有 Deployment 的 selector 是否与平台渲染结果一致。
// selector 不可变，旧项目首次接入时若不一致，必须在 apply 前删除旧 Deployment。
func (c *KubeCluster) checkDeploymentSelector(ctx context.Context, in PreflightInput) error {
	if len(in.ExpectedSelector) == 0 {
		return nil
	}
	dep, err := c.cs.AppsV1().Deployments(in.Namespace).Get(ctx, in.AppName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		if apierrors.IsForbidden(err) {
			return NewError(ErrRBACDenied, "无权读取 Deployment "+in.AppName, "请在 target SA 的 Role 增加 deployments 的 get（只读）")
		}
		return NewError(ErrPreflight, "读取 Deployment "+in.AppName+" 失败")
	}
	if dep.Spec.Selector == nil || !maps.Equal(dep.Spec.Selector.MatchLabels, in.ExpectedSelector) {
		return NewError(ErrSelectorImmutable, "现有 Deployment "+in.AppName+" 的 selector 与 fast-cicd 不一致，apply 前需删除旧 Deployment 后重建")
	}
	return nil
}

// PlanWarnings 只读检查集群中会导致 apply 失败或残留旧 selector 的冲突，供 DeployPlan 阶段提前提示。
func (c *KubeCluster) PlanWarnings(ctx context.Context, in PreflightInput) ([]PlanWarning, error) {
	warnings := []PlanWarning{}
	if len(in.Hosts) > 0 {
		ingresses, err := c.cs.NetworkingV1().Ingresses(in.Namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			if apierrors.IsForbidden(err) {
				return warnings, NewError(ErrRBACDenied, "无权读取 Ingress，无法检查 host 冲突")
			}
			return warnings, NewError(ErrPreflight, "读取 Ingress 失败")
		}
		hostSet := map[string]bool{}
		for _, h := range in.Hosts {
			hostSet[strings.ToLower(h)] = true
		}
		reported := map[string]bool{}
		for _, ing := range ingresses.Items {
			if ing.Name == in.AppName {
				continue
			}
			for _, rule := range ing.Spec.Rules {
				host := strings.ToLower(rule.Host)
				if rule.Host == "" || !hostSet[host] || reported[host+"/"+ing.Name] {
					continue
				}
				reported[host+"/"+ing.Name] = true
				warnings = append(warnings, PlanWarning{
					Code:    ErrHostConflict,
					Message: "Ingress host " + rule.Host + " 已被 " + ing.Name + " 占用；apply 前需先删除旧 Ingress " + ing.Name,
				})
			}
		}
	}
	if len(in.ExpectedSelector) > 0 {
		dep, err := c.cs.AppsV1().Deployments(in.Namespace).Get(ctx, in.AppName, metav1.GetOptions{})
		switch {
		case err == nil:
			if dep.Spec.Selector == nil || !maps.Equal(dep.Spec.Selector.MatchLabels, in.ExpectedSelector) {
				warnings = append(warnings, PlanWarning{
					Code:    ErrSelectorImmutable,
					Message: "现有 Deployment " + in.AppName + " 的 selector 与 fast-cicd 不一致，apply 前需删除旧 Deployment 后重建",
				})
			}
		case apierrors.IsNotFound(err):
		case apierrors.IsForbidden(err):
			return warnings, NewError(ErrRBACDenied, "无权读取 Deployment "+in.AppName, "请在 target SA 的 Role 增加 deployments 的 get（只读）")
		default:
			return warnings, NewError(ErrPreflight, "读取 Deployment "+in.AppName+" 失败")
		}
		if svc, serr := c.cs.CoreV1().Services(in.Namespace).Get(ctx, in.AppName, metav1.GetOptions{}); serr == nil {
			if !maps.Equal(svc.Spec.Selector, in.ExpectedSelector) {
				warnings = append(warnings, PlanWarning{
					Code:    "SERVICE_SELECTOR_MISMATCH",
					Message: "现有 Service " + in.AppName + " 的 selector 与 fast-cicd 不一致，建议在首次迁移时一并删除旧 Service 后重建",
				})
			}
		} else if !apierrors.IsNotFound(serr) && !apierrors.IsForbidden(serr) {
			return warnings, NewError(ErrPreflight, "读取 Service "+in.AppName+" 失败")
		}
	}
	sort.SliceStable(warnings, func(i, j int) bool {
		if warnings[i].Code != warnings[j].Code {
			return warnings[i].Code < warnings[j].Code
		}
		return warnings[i].Message < warnings[j].Message
	})
	return warnings, nil
}

func aggregateUsage(in PreflightInput) map[string]resourceQuantity {
	replicas := in.Replicas
	if replicas <= 0 {
		replicas = 1
	}
	out := map[string]resourceQuantity{}
	add := func(key, value string, cpu bool) {
		if value == "" {
			return
		}
		qty, ok := parseQuantity(value, cpu)
		if !ok {
			return
		}
		out[key] = resourceQuantity{Value: qty * float64(replicas), Raw: value}
	}
	add("requests.cpu", in.Requests.CPU, true)
	add("requests.memory", in.Requests.Memory, false)
	add("limits.cpu", in.Limits.CPU, true)
	add("limits.memory", in.Limits.Memory, false)
	out["pods"] = resourceQuantity{Value: float64(replicas), Raw: fmt.Sprintf("%d", replicas)}
	return out
}

// existingUsage 返回当前同名 Deployment 已占用的配额，更新时先抵扣，避免重复计算。
func existingUsage(ctx context.Context, cs kubernetes.Interface, namespace, appName string) map[string]resourceQuantity {
	out := map[string]resourceQuantity{}
	dep, err := cs.AppsV1().Deployments(namespace).Get(ctx, appName, metav1.GetOptions{})
	if err != nil {
		return out
	}
	replicas := 1
	if dep.Spec.Replicas != nil && *dep.Spec.Replicas > 1 {
		replicas = int(*dep.Spec.Replicas)
	}
	for _, container := range dep.Spec.Template.Spec.Containers {
		sum := func(key, value string, cpu bool) {
			qty, ok := parseQuantity(value, cpu)
			if !ok {
				return
			}
			item := out[key]
			item.Value += qty * float64(replicas)
			out[key] = item
		}
		sum("requests.cpu", container.Resources.Requests.Cpu().String(), true)
		sum("requests.memory", container.Resources.Requests.Memory().String(), false)
		sum("limits.cpu", container.Resources.Limits.Cpu().String(), true)
		sum("limits.memory", container.Resources.Limits.Memory().String(), false)
	}
	out["pods"] = resourceQuantity{Value: float64(replicas)}
	return out
}

// resourceQuantity 是 avoid 依赖 apimachinery Quantity 的轻量比较值。
type resourceQuantity struct {
	Value float64
	Raw   string
}

func parseQuantity(value string, cpu bool) (float64, bool) {
	return appspec.ParseQuantity(value, cpu)
}

func formatQuantity(value float64, cpu bool) string {
	if cpu {
		return fmt.Sprintf("%.3f", value)
	}
	return fmt.Sprintf("%.0f", value)
}

// registryProbeClient 供 registry 预检使用；测试可替换以信任 httptest 证书。
var registryProbeClient = &http.Client{
	Timeout:   5 * time.Second,
	Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
}

func checkRegistryReachable(ctx context.Context, auth RegistryAuth) error {
	registry := strings.TrimSpace(auth.Registry)
	for _, prefix := range []string{"https://", "http://"} {
		registry = strings.TrimPrefix(registry, prefix)
	}
	if registry == "" {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe := func(authorization string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://"+registry+"/v2/", nil)
		if err != nil {
			return nil, err
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		} else if auth.Username != "" {
			req.SetBasicAuth(auth.Username, auth.Password)
		}
		return registryProbeClient.Do(req)
	}
	resp, err := probe("")
	if err != nil {
		return NewError(ErrRegistryUnreachable, "无法连接镜像仓库 "+registry+"，请检查网络与 registry 配置")
	}
	// CCR 等仓库的 /v2/ 不认 Basic，需要按 Bearer challenge 换取令牌后重试。
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		token, err := fetchBearerToken(reqCtx, challenge, auth)
		if err != nil {
			return err
		}
		resp, err = probe("Bearer " + token)
		if err != nil {
			return NewError(ErrRegistryUnreachable, "无法连接镜像仓库 "+registry+"，请检查网络与 registry 配置")
		}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return NewError(ErrRegistryAuth, "镜像仓库认证失败，请检查 registry 凭证")
	default:
		if resp.StatusCode >= 500 {
			return NewError(ErrRegistryUnreachable, fmt.Sprintf("镜像仓库返回 HTTP %d", resp.StatusCode))
		}
		return nil
	}
}

// checkImageManifest 预检目标镜像 digest 是否真实存在于镜像仓库。
// 仅靠节点本地缓存时，未推送或缺少 pull secret 的镜像在单节点也可能"看起来部署成功"，
// 到多节点就会 ImagePullBackOff；apply 前校验一次可以直接暴露问题。
func checkImageManifest(ctx context.Context, auth RegistryAuth, repository, digest string) error {
	registry := strings.TrimSpace(auth.Registry)
	for _, prefix := range []string{"https://", "http://"} {
		registry = strings.TrimPrefix(registry, prefix)
	}
	repository = strings.TrimSpace(repository)
	digest = strings.TrimSpace(digest)
	if registry == "" || repository == "" || digest == "" {
		return nil
	}
	repoPath := strings.TrimLeft(strings.TrimPrefix(repository, registry), "/")
	if repoPath == "" {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe := func(authorization string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet,
			"https://"+registry+"/v2/"+repoPath+"/manifests/"+digest, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", strings.Join([]string{
			"application/vnd.oci.image.manifest.v1+json",
			"application/vnd.docker.distribution.manifest.v2+json",
			"application/vnd.oci.image.index.v1+json",
			"application/vnd.docker.distribution.manifest.list.v2+json",
		}, ", "))
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		} else if auth.Username != "" {
			req.SetBasicAuth(auth.Username, auth.Password)
		}
		return registryProbeClient.Do(req)
	}
	resp, err := probe("")
	if err != nil {
		return NewError(ErrRegistryUnreachable, "无法连接镜像仓库 "+registry+"，请检查网络与 registry 配置")
	}
	if resp.StatusCode == http.StatusUnauthorized {
		challenge := resp.Header.Get("WWW-Authenticate")
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		token, err := fetchBearerToken(reqCtx, challenge, auth)
		if err != nil {
			return err
		}
		resp, err = probe("Bearer " + token)
		if err != nil {
			return NewError(ErrRegistryUnreachable, "无法连接镜像仓库 "+registry+"，请检查网络与 registry 配置")
		}
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return NewError(ErrImageNotFound, "镜像 "+repository+"@"+digest+" 不在镜像仓库中",
			"请确认构建日志已出现 pushing manifest，且项目 image_repository 与 registry 凭证对应同一仓库")
	case http.StatusUnauthorized, http.StatusForbidden:
		return NewError(ErrRegistryAuth, "镜像仓库认证失败，无法校验镜像 digest")
	default:
		if resp.StatusCode >= 500 {
			return NewError(ErrRegistryUnreachable, fmt.Sprintf("镜像仓库返回 HTTP %d", resp.StatusCode))
		}
		return nil
	}
}

// fetchBearerToken 按 WWW-Authenticate: Bearer realm=...,service=... 换取只读令牌。
func fetchBearerToken(ctx context.Context, challenge string, auth RegistryAuth) (string, error) {
	parsed, err := parseAuthChallenge(challenge)
	if err != nil {
		return "", NewError(ErrRegistryAuth, "镜像仓库认证失败：不支持 "+err.Error())
	}
	query := url.Values{}
	if parsed["service"] != "" {
		query.Set("service", parsed["service"])
	}
	if parsed["scope"] != "" {
		query.Set("scope", parsed["scope"])
	}
	realm := parsed["realm"]
	sep := "?"
	if strings.Contains(realm, "?") {
		sep = "&"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm+sep+query.Encode(), nil)
	if err != nil {
		return "", NewError(ErrRegistryAuth, "镜像仓库认证失败：token 请求构造失败")
	}
	if auth.Username != "" {
		req.SetBasicAuth(auth.Username, auth.Password)
	}
	resp, err := registryProbeClient.Do(req)
	if err != nil {
		return "", NewError(ErrRegistryUnreachable, "无法连接镜像仓库 token 接口，请检查网络")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", NewError(ErrRegistryAuth, fmt.Sprintf("镜像仓库认证失败：token 接口返回 HTTP %d", resp.StatusCode))
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", NewError(ErrRegistryAuth, "镜像仓库认证失败：token 响应非法")
	}
	if body.Token == "" {
		body.Token = body.AccessToken
	}
	if body.Token == "" {
		return "", NewError(ErrRegistryAuth, "镜像仓库认证失败：token 响应为空")
	}
	return body.Token, nil
}

// parseAuthChallenge 解析 `Bearer realm="...",service="..."` 形式的认证挑战。
func parseAuthChallenge(header string) (map[string]string, error) {
	params := map[string]string{}
	scheme, rest, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return params, fmt.Errorf("认证方式 %q", scheme)
	}
	for _, kv := range strings.Split(rest, ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		params[strings.ToLower(strings.TrimSpace(k))] = strings.Trim(strings.TrimSpace(v), `"`)
	}
	if params["realm"] == "" {
		return params, fmt.Errorf("缺少 token realm")
	}
	return params, nil
}
