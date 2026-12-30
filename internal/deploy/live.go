// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// ReadLive 只读读取目标 namespace 中当前已部署的 Deployment/Service/Ingress，
// 以及由平台管理且被该工作负载引用的 ConfigMap/Secret，转换为 AppSpec 可继承的快照。
// 找不到 Deployment 时返回 Found=false 且不报错；需要时由调用方降级为仓库规则生成。
func (c *KubeCluster) ReadLive(ctx context.Context, namespace, appName string) (appspec.LiveState, error) {
	state := appspec.LiveState{
		Namespace: namespace,
		AppName:   appName,
		FetchedAt: time.Now().UTC(),
	}
	dep, err := c.cs.AppsV1().Deployments(namespace).Get(ctx, appName, metav1.GetOptions{})
	if err != nil {
		switch {
		case apierrors.IsNotFound(err):
			return state, nil
		case apierrors.IsForbidden(err):
			return state, NewError(ErrRBACDenied, "无权读取线上 Deployment "+appName,
				"请在 target SA 的 Role 增加 deployments 的 get（只读）")
		default:
			return state, NewError(ErrPreflight, "读取线上 Deployment "+appName+" 失败")
		}
	}
	state.Found = true
	state.ResourceKinds = append(state.ResourceKinds, "deployment")
	if dep.Spec.Replicas != nil {
		state.Replicas = int(*dep.Spec.Replicas)
	}
	podSpec := dep.Spec.Template.Spec
	if len(podSpec.Containers) == 0 {
		state.Warnings = append(state.Warnings, "线上 Deployment 没有容器定义，已忽略其余字段")
		return state, nil
	}
	container := podSpec.Containers[0]
	for _, item := range podSpec.Containers {
		if item.Name == appName {
			container = item
			break
		}
	}
	if len(podSpec.Containers) > 1 {
		state.Warnings = append(state.Warnings, "线上 Deployment 包含多个容器，AppSpec 仅同步主容器 "+container.Name)
	}
	state.Image = container.Image
	state.ImageRepository, state.ImageDigest = splitImageRef(container.Image)
	state.ImagePullPolicy = string(container.ImagePullPolicy)

	// Service：只用于补齐 Service 端口。
	var svcPorts []corev1.ServicePort
	if svc, err := c.cs.CoreV1().Services(namespace).Get(ctx, appName, metav1.GetOptions{}); err == nil {
		state.ResourceKinds = append(state.ResourceKinds, "service")
		svcPorts = svc.Spec.Ports
	} else if !apierrors.IsNotFound(err) {
		state.Warnings = append(state.Warnings, "读取线上 Service 失败，Service 端口沿用容器端口")
	}
	state.Ports = livePorts(container.Ports, svcPorts)

	// 环境变量：SecretKeyRef / ConfigMapKeyRef 保留引用；FieldRef/ResourceFieldRef 由运行时提供，跳过。
	for _, env := range container.Env {
		if env.Name == "" {
			continue
		}
		if env.ValueFrom != nil {
			switch {
			case env.ValueFrom.SecretKeyRef != nil:
				ref := env.ValueFrom.SecretKeyRef
				state.Env = append(state.Env, appspec.EnvVar{
					Name:      env.Name,
					SecretRef: &appspec.SecretRef{Name: ref.Name, Key: ref.Key},
				})
			case env.ValueFrom.ConfigMapKeyRef != nil:
				ref := env.ValueFrom.ConfigMapKeyRef
				state.Env = append(state.Env, appspec.EnvVar{
					Name:         env.Name,
					ConfigMapRef: &appspec.ConfigMapKeyRef{Name: ref.Name, Key: ref.Key},
				})
			}
			continue
		}
		state.Env = append(state.Env, appspec.EnvVar{Name: env.Name, Value: env.Value})
	}
	cmRefs := map[string]bool{}
	secretRefs := map[string]bool{}
	for _, env := range container.Env {
		if env.ValueFrom == nil {
			continue
		}
		if env.ValueFrom.SecretKeyRef != nil && env.ValueFrom.SecretKeyRef.Name != "" {
			secretRefs[env.ValueFrom.SecretKeyRef.Name] = true
		}
		if env.ValueFrom.ConfigMapKeyRef != nil && env.ValueFrom.ConfigMapKeyRef.Name != "" {
			cmRefs[env.ValueFrom.ConfigMapKeyRef.Name] = true
		}
	}
	for _, from := range container.EnvFrom {
		switch {
		case from.ConfigMapRef != nil && from.ConfigMapRef.Name != "":
			state.EnvFrom = append(state.EnvFrom, appspec.EnvFromSource{ConfigMapRef: from.ConfigMapRef.Name, Prefix: from.Prefix})
			cmRefs[from.ConfigMapRef.Name] = true
		case from.SecretRef != nil && from.SecretRef.Name != "":
			state.EnvFrom = append(state.EnvFrom, appspec.EnvFromSource{SecretRef: from.SecretRef.Name, Prefix: from.Prefix})
			secretRefs[from.SecretRef.Name] = true
		}
	}

	if res, ok := liveResources(container.Resources); ok {
		state.Resources = &res
	}
	portByName := map[string]int{}
	for _, port := range container.Ports {
		if port.Name != "" {
			portByName[port.Name] = int(port.ContainerPort)
		}
	}
	probes := appspec.Probes{
		Readiness: liveProbe(container.ReadinessProbe, portByName, &state.Warnings, "readiness"),
		Liveness:  liveProbe(container.LivenessProbe, portByName, &state.Warnings, "liveness"),
	}
	if probes.Readiness != nil || probes.Liveness != nil {
		state.Probes = &probes
	}

	if dep.Spec.Strategy.Type != "" {
		strategy := &appspec.Strategy{Type: string(dep.Spec.Strategy.Type)}
		if ru := dep.Spec.Strategy.RollingUpdate; ru != nil {
			if ru.MaxSurge != nil {
				strategy.MaxSurge = ru.MaxSurge.String()
			}
			if ru.MaxUnavailable != nil {
				strategy.MaxUnavailable = ru.MaxUnavailable.String()
			}
		}
		state.Strategy = strategy
	}

	mounts := map[string]corev1.VolumeMount{}
	for _, mount := range container.VolumeMounts {
		if _, exists := mounts[mount.Name]; !exists {
			mounts[mount.Name] = mount
		}
	}
	objectMounts := map[string]string{}
	for _, volume := range podSpec.Volumes {
		mount, hasMount := mounts[volume.Name]
		switch {
		case volume.PersistentVolumeClaim != nil:
			state.Volumes = append(state.Volumes, appspec.Volume{
				Name: volume.Name,
				PersistentVolumeClaim: &appspec.PersistentVolumeClaim{
					ClaimName: volume.PersistentVolumeClaim.ClaimName,
					ReadOnly:  volume.PersistentVolumeClaim.ReadOnly,
				},
			})
			if hasMount {
				state.VolumeMounts = append(state.VolumeMounts, appspec.VolumeMount{
					Name:      volume.Name,
					MountPath: mount.MountPath,
					SubPath:   mount.SubPath,
					ReadOnly:  mount.ReadOnly || volume.PersistentVolumeClaim.ReadOnly,
				})
			}
		case volume.HostPath != nil:
			hpType := ""
			if volume.HostPath.Type != nil {
				hpType = string(*volume.HostPath.Type)
			}
			if !appspec.SupportedHostPathType(hpType) || !appspec.ValidHostPath(volume.HostPath.Path) {
				state.Warnings = append(state.Warnings, "线上 hostPath 卷 "+volume.Name+" 的路径或类型不安全/不受支持，未同步")
				continue
			}
			state.Volumes = append(state.Volumes, appspec.Volume{
				Name:     volume.Name,
				HostPath: &appspec.HostPathVolume{Path: volume.HostPath.Path, Type: hpType},
			})
			if hasMount {
				state.VolumeMounts = append(state.VolumeMounts, appspec.VolumeMount{
					Name:      volume.Name,
					MountPath: mount.MountPath,
					SubPath:   mount.SubPath,
					ReadOnly:  mount.ReadOnly,
				})
			}
		case volume.ConfigMap != nil:
			cmRefs[volume.ConfigMap.Name] = true
			if hasMount {
				objectMounts["configmap:"+volume.ConfigMap.Name] = mount.MountPath
			}
		case volume.Secret != nil:
			secretRefs[volume.Secret.SecretName] = true
			if hasMount {
				objectMounts["secret:"+volume.Secret.SecretName] = mount.MountPath
			}
		case volume.EmptyDir != nil || volume.NFS != nil:
			state.Warnings = append(state.Warnings, "线上卷 "+volume.Name+" 的类型不受 AppSpec 支持（仅 PVC、hostPath 与平台管理的 ConfigMap/Secret），未同步")
		}
	}

	state.ConfigMaps, state.ResourceKinds = c.readManagedConfigMaps(ctx, namespace, appName, sortedKeys(cmRefs), objectMounts, state.ResourceKinds, &state.Warnings)
	state.Secrets, state.ResourceKinds = c.readManagedSecrets(ctx, namespace, appName, sortedKeys(secretRefs), objectMounts, state.ResourceKinds, &state.Warnings)

	// Ingress：存在则同步访问地址；不存在则明确标记 disabled。
	if ing, err := c.cs.NetworkingV1().Ingresses(namespace).Get(ctx, appName, metav1.GetOptions{}); err == nil {
		state.ResourceKinds = append(state.ResourceKinds, "ingress")
		parsed := appspec.Ingress{Enabled: true, Path: "/", PathType: "Prefix"}
		if len(ing.Spec.Rules) > 0 {
			rule := ing.Spec.Rules[0]
			if rule.Host != "" {
				parsed.Host = rule.Host
			}
			if rule.HTTP != nil && len(rule.HTTP.Paths) > 0 {
				p := rule.HTTP.Paths[0]
				if p.Path != "" {
					parsed.Path = p.Path
				}
				if p.PathType != nil && string(*p.PathType) != "" {
					parsed.PathType = string(*p.PathType)
				}
			}
		}
		if len(ing.Spec.TLS) > 0 {
			parsed.TLS = true
			if ing.Spec.TLS[0].SecretName != "" {
				parsed.TLSSecret = ing.Spec.TLS[0].SecretName
			}
		}
		state.Ingress = &parsed
	} else if apierrors.IsNotFound(err) {
		state.Ingress = &appspec.Ingress{Enabled: false}
	} else if apierrors.IsForbidden(err) {
		state.Warnings = append(state.Warnings, "无权读取线上 Ingress，访问地址将按仓库规则与 base domain 推断")
	} else {
		state.Warnings = append(state.Warnings, "读取线上 Ingress 失败，访问地址将按仓库规则与 base domain 推断")
	}
	return state, nil
}

func (c *KubeCluster) readManagedConfigMaps(ctx context.Context, namespace, appName string, names []string, mounts map[string]string, kinds []string, warnings *[]string) ([]appspec.ConfigMap, []string) {
	out := []appspec.ConfigMap{}
	for _, name := range names {
		cm, err := c.cs.CoreV1().ConfigMaps(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if apierrors.IsForbidden(err) {
				*warnings = append(*warnings, "无权读取 ConfigMap "+name+"，未同步")
			}
			continue
		}
		if !managedObject(cm.Labels, appName) {
			continue
		}
		data := map[string]string{}
		for key, value := range cm.Data {
			data[key] = value
		}
		out = append(out, appspec.ConfigMap{Name: name, Data: data, MountPath: mounts["configmap:"+name]})
		kinds = append(kinds, "configmap:"+name)
	}
	return out, kinds
}

func (c *KubeCluster) readManagedSecrets(ctx context.Context, namespace, appName string, names []string, mounts map[string]string, kinds []string, warnings *[]string) ([]appspec.ManagedSecret, []string) {
	out := []appspec.ManagedSecret{}
	for _, name := range names {
		secret, err := c.cs.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if apierrors.IsForbidden(err) {
				*warnings = append(*warnings, "无权读取 Secret "+name+"，未同步")
			}
			continue
		}
		if !managedObject(secret.Labels, appName) {
			continue
		}
		data := map[string]string{}
		for key, value := range secret.Data {
			data[key] = string(value)
		}
		for key, value := range secret.StringData {
			data[key] = value
		}
		out = append(out, appspec.ManagedSecret{Name: name, StringData: data, MountPath: mounts["secret:"+name]})
		kinds = append(kinds, "secret:"+name)
	}
	return out, kinds
}

func managedObject(labels map[string]string, appName string) bool {
	return labels["app.kubernetes.io/managed-by"] == "fast-cicd" && labels["app.kubernetes.io/instance"] == appName
}

func managedSelector(appName string) string {
	return "app.kubernetes.io/managed-by=fast-cicd,app.kubernetes.io/instance=" + appName
}

// listManagedConfigMaps 只读取平台托管 ConfigMap 的名称、键名与创建时间，不读取键值。
func (c *KubeCluster) listManagedConfigMaps(ctx context.Context, namespace, appName string) ([]ManagedObjectStatus, error) {
	list, err := c.cs.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{LabelSelector: managedSelector(appName)})
	if err != nil {
		return nil, err
	}
	out := make([]ManagedObjectStatus, 0, len(list.Items))
	for _, cm := range list.Items {
		keys := make([]string, 0, len(cm.Data))
		for key := range cm.Data {
			keys = append(keys, key)
		}
		if len(cm.BinaryData) > 0 {
			for key := range cm.BinaryData {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		out = append(out, ManagedObjectStatus{Name: cm.Name, Keys: keys, CreatedAt: cm.CreationTimestamp.UTC()})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// listManagedSecrets 只读取平台托管 Secret 的名称、类型、键名与创建时间，不读取值。
func (c *KubeCluster) listManagedSecrets(ctx context.Context, namespace, appName string) ([]ManagedObjectStatus, error) {
	list, err := c.cs.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{LabelSelector: managedSelector(appName)})
	if err != nil {
		return nil, err
	}
	out := make([]ManagedObjectStatus, 0, len(list.Items))
	for _, secret := range list.Items {
		keys := make([]string, 0, len(secret.Data))
		for key := range secret.Data {
			keys = append(keys, key)
		}
		for key := range secret.StringData {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out = append(out, ManagedObjectStatus{
			Name:      secret.Name,
			Type:      string(secret.Type),
			Keys:      keys,
			CreatedAt: secret.CreationTimestamp.UTC(),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func managedReadError(kind, resource string, err error) string {
	if apierrors.IsForbidden(err) {
		return "无权读取 " + kind + "，请在 target SA 的 Role 增加 " + resource + " 的 list 权限"
	}
	return "读取 " + kind + " 失败"
}

func sortedKeys(in map[string]bool) []string {
	out := make([]string, 0, len(in))
	for key := range in {
		if key != "" {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

func livePorts(containerPorts []corev1.ContainerPort, svcPorts []corev1.ServicePort) []appspec.Port {
	out := []appspec.Port{}
	if len(containerPorts) > 0 {
		for i, cp := range containerPorts {
			port := appspec.Port{
				Name:          cp.Name,
				ContainerPort: int(cp.ContainerPort),
				ServicePort:   int(cp.ContainerPort),
				Protocol:      string(cp.Protocol),
			}
			for _, sp := range svcPorts {
				targetMatch := sp.TargetPort.IntVal == cp.ContainerPort || (port.Name != "" && sp.TargetPort.StrVal == port.Name)
				if !targetMatch {
					continue
				}
				port.ServicePort = int(sp.Port)
				if port.Name == "" {
					port.Name = sp.Name
				}
				if port.Protocol == "" {
					port.Protocol = string(sp.Protocol)
				}
				break
			}
			if port.Name == "" {
				if i == 0 {
					port.Name = "http"
				} else {
					port.Name = fmt.Sprintf("http-%d", port.ContainerPort)
				}
			}
			if port.Protocol == "" {
				port.Protocol = "TCP"
			}
			out = append(out, port)
		}
		return out
	}
	for i, sp := range svcPorts {
		containerPort := int(sp.Port)
		if sp.TargetPort.IntVal > 0 {
			containerPort = int(sp.TargetPort.IntVal)
		}
		name := sp.Name
		if name == "" {
			if i == 0 {
				name = "http"
			} else {
				name = fmt.Sprintf("http-%d", containerPort)
			}
		}
		protocol := string(sp.Protocol)
		if protocol == "" {
			protocol = "TCP"
		}
		out = append(out, appspec.Port{
			Name:          name,
			ContainerPort: containerPort,
			ServicePort:   int(sp.Port),
			Protocol:      protocol,
		})
	}
	return out
}

func liveResources(in corev1.ResourceRequirements) (appspec.Resources, bool) {
	res := appspec.Resources{}
	if q, ok := in.Requests[corev1.ResourceCPU]; ok {
		res.Requests.CPU = q.String()
	}
	if q, ok := in.Requests[corev1.ResourceMemory]; ok {
		res.Requests.Memory = q.String()
	}
	if q, ok := in.Limits[corev1.ResourceCPU]; ok {
		res.Limits.CPU = q.String()
	}
	if q, ok := in.Limits[corev1.ResourceMemory]; ok {
		res.Limits.Memory = q.String()
	}
	return res, res.Requests.CPU != "" || res.Requests.Memory != "" || res.Limits.CPU != "" || res.Limits.Memory != ""
}

func liveProbe(in *corev1.Probe, portByName map[string]int, warnings *[]string, name string) *appspec.Probe {
	if in == nil {
		return nil
	}
	if in.HTTPGet == nil {
		*warnings = append(*warnings, "线上 "+name+" 探针不是 HTTP GET，AppSpec 不支持，未同步")
		return nil
	}
	port := int(in.HTTPGet.Port.IntVal)
	if port == 0 && in.HTTPGet.Port.StrVal != "" {
		port = portByName[in.HTTPGet.Port.StrVal]
	}
	if port <= 0 {
		*warnings = append(*warnings, "线上 "+name+" 探针端口无法解析，未同步")
		return nil
	}
	path := in.HTTPGet.Path
	if path == "" {
		path = "/"
	}
	return &appspec.Probe{
		Path:                path,
		Port:                port,
		InitialDelaySeconds: int(in.InitialDelaySeconds),
		PeriodSeconds:       int(in.PeriodSeconds),
		TimeoutSeconds:      int(in.TimeoutSeconds),
		FailureThreshold:    int(in.FailureThreshold),
	}
}

func splitImageRef(image string) (repository, digest string) {
	image = strings.TrimSpace(image)
	if idx := strings.Index(image, "@"); idx > 0 {
		return image[:idx], image[idx+1:]
	}
	lastSlash := strings.LastIndex(image, "/")
	if idx := strings.LastIndex(image, ":"); idx > lastSlash && idx > 0 {
		return image[:idx], ""
	}
	return image, ""
}
