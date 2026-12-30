// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"bytes"
	"encoding/base64"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// RenderOptions 是渲染所需的固定上下文。
type RenderOptions struct {
	Namespace              string
	IngressClass           string
	SpecHash               string
	ImagePullSecret        string
	ProgressDeadlineSecond int
}

const managedByLabel = "fast-cicd"

// SelectorLabels 返回 Deployment/Service 的稳定 selector 标签集合。
func SelectorLabels(appName string) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":     appName,
		"app.kubernetes.io/instance": appName,
	}
}

// Render 用固定模板渲染 Deployment / Service / Ingress。
// 输出不包含时间戳、随机数或 map 遍历顺序，同一输入必定字节一致。
func Render(spec AppSpec, opts RenderOptions) ([]byte, error) {
	labels := map[string]string{
		"app.kubernetes.io/name":       spec.App.Name,
		"app.kubernetes.io/instance":   spec.App.Name,
		"app.kubernetes.io/managed-by": managedByLabel,
	}
	annotations := map[string]string{
		"fast-cicd.io/app-spec-hash": opts.SpecHash,
		"fast-cicd.io/managed-by":    managedByLabel,
	}
	meta := k8sMetadata{
		Name:        spec.App.Name,
		Namespace:   opts.Namespace,
		Labels:      labels,
		Annotations: annotations,
	}

	var buf bytes.Buffer
	if err := writeDoc(&buf, buildDeployment(spec, meta, labels, annotations, opts)); err != nil {
		return nil, err
	}
	if err := writeDoc(&buf, buildService(spec, meta, labels)); err != nil {
		return nil, err
	}
	if spec.Ingress.Enabled {
		if err := writeDoc(&buf, buildIngress(spec, meta, labels, opts)); err != nil {
			return nil, err
		}
	}
	// 平台管理的 ConfigMap / Secret 固定排在最后，保证同一输入渲染字节一致。
	for _, cm := range sortedConfigMaps(spec.ConfigMaps) {
		if err := writeDoc(&buf, buildConfigMap(cm, meta, labels, annotations)); err != nil {
			return nil, err
		}
	}
	for _, secret := range sortedSecrets(spec.Secrets) {
		if err := writeDoc(&buf, buildSecret(secret, meta, labels, annotations)); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

// managedVolumePrefix 给平台管理的卷加前缀，避免与 PVC 卷同名。
const (
	configMapVolumePrefix = "cm-"
	secretVolumePrefix    = "sec-"
)

// managedVolumeName 保证卷名是合法 DNS label（≤63）。
func managedVolumeName(prefix, name string) string {
	out := prefix + name
	if len(out) > 63 {
		out = strings.Trim(out[:63], "-")
	}
	return out
}

func sortedConfigMaps(items []ConfigMap) []ConfigMap {
	out := append([]ConfigMap{}, items...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func sortedSecrets(items []ManagedSecret) []ManagedSecret {
	out := append([]ManagedSecret{}, items...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type configMapObject struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   k8sMetadata       `yaml:"metadata"`
	Data       map[string]string `yaml:"data,omitempty"`
}

func buildConfigMap(cm ConfigMap, meta k8sMetadata, labels, annotations map[string]string) configMapObject {
	item := meta
	item.Name = cm.Name
	item.Labels = labels
	item.Annotations = annotations
	out := configMapObject{APIVersion: "v1", Kind: "ConfigMap", Metadata: item}
	if len(cm.Data) > 0 {
		out.Data = cm.Data
	}
	return out
}

// secretObject 单独定义，因为 Secret 的 data 在 metadata 同级而不是 spec 下。
type secretObject struct {
	APIVersion string            `yaml:"apiVersion"`
	Kind       string            `yaml:"kind"`
	Metadata   k8sMetadata       `yaml:"metadata"`
	Type       string            `yaml:"type"`
	Data       map[string]string `yaml:"data,omitempty"`
}

// buildSecret 把明文值编码为 base64 写入 data，避免依赖 stringData 的服务端转换。
func buildSecret(secret ManagedSecret, meta k8sMetadata, labels, annotations map[string]string) secretObject {
	item := meta
	item.Name = secret.Name
	item.Labels = labels
	item.Annotations = annotations
	data := map[string]string{}
	for key, value := range secret.StringData {
		data[key] = base64.StdEncoding.EncodeToString([]byte(value))
	}
	out := secretObject{APIVersion: "v1", Kind: "Secret", Metadata: item, Type: "Opaque"}
	if len(data) > 0 {
		out.Data = data
	}
	return out
}

// buildManagedVolumes 生成 ConfigMap/Secret 的只读卷，供 mount_path 挂载使用。
func buildManagedVolumes(spec AppSpec) []k8sVolume {
	out := []k8sVolume{}
	for _, cm := range sortedConfigMaps(spec.ConfigMaps) {
		if cm.MountPath == "" {
			continue
		}
		out = append(out, k8sVolume{
			Name:      managedVolumeName(configMapVolumePrefix, cm.Name),
			ConfigMap: &k8sConfigMapVolume{Name: cm.Name},
		})
	}
	for _, secret := range sortedSecrets(spec.Secrets) {
		if secret.MountPath == "" {
			continue
		}
		out = append(out, k8sVolume{
			Name:   managedVolumeName(secretVolumePrefix, secret.Name),
			Secret: &k8sSecretVolume{SecretName: secret.Name},
		})
	}
	return out
}

// buildManagedVolumeMounts 按挂载路径与卷名排序，生成只读挂载。
func buildManagedVolumeMounts(spec AppSpec) []k8sVolumeMount {
	out := []k8sVolumeMount{}
	for _, cm := range sortedConfigMaps(spec.ConfigMaps) {
		if cm.MountPath == "" {
			continue
		}
		out = append(out, k8sVolumeMount{Name: managedVolumeName(configMapVolumePrefix, cm.Name), MountPath: cm.MountPath, ReadOnly: true})
	}
	for _, secret := range sortedSecrets(spec.Secrets) {
		if secret.MountPath == "" {
			continue
		}
		out = append(out, k8sVolumeMount{Name: managedVolumeName(secretVolumePrefix, secret.Name), MountPath: secret.MountPath, ReadOnly: true})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MountPath != out[j].MountPath {
			return out[i].MountPath < out[j].MountPath
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func writeDoc(buf *bytes.Buffer, value any) error {
	if buf.Len() > 0 {
		buf.WriteString("---\n")
	}
	enc := yaml.NewEncoder(buf)
	enc.SetIndent(2)
	if err := enc.Encode(value); err != nil {
		_ = enc.Close()
		return err
	}
	return enc.Close()
}

type k8sMetadata struct {
	Name        string            `yaml:"name"`
	Namespace   string            `yaml:"namespace,omitempty"`
	Labels      map[string]string `yaml:"labels,omitempty"`
	Annotations map[string]string `yaml:"annotations,omitempty"`
}

type k8sObject struct {
	APIVersion string      `yaml:"apiVersion"`
	Kind       string      `yaml:"kind"`
	Metadata   k8sMetadata `yaml:"metadata"`
	Spec       any         `yaml:"spec"`
}

type deploymentSpec struct {
	Replicas                int            `yaml:"replicas"`
	Selector                k8sSelector    `yaml:"selector"`
	Strategy                k8sStrategy    `yaml:"strategy"`
	Template                k8sPodTemplate `yaml:"template"`
	RevisionHistoryLimit    int            `yaml:"revisionHistoryLimit,omitempty"`
	ProgressDeadlineSeconds int            `yaml:"progressDeadlineSeconds,omitempty"`
}

type k8sSelector struct {
	MatchLabels map[string]string `yaml:"matchLabels"`
}

type k8sStrategy struct {
	Type          string            `yaml:"type"`
	RollingUpdate *k8sRollingUpdate `yaml:"rollingUpdate,omitempty"`
}

type k8sRollingUpdate struct {
	MaxSurge       string `yaml:"maxSurge,omitempty"`
	MaxUnavailable string `yaml:"maxUnavailable,omitempty"`
}

type k8sPodTemplate struct {
	Metadata k8sMetadata `yaml:"metadata"`
	Spec     k8sPodSpec  `yaml:"spec"`
}

type k8sPodSpec struct {
	Volumes          []k8sVolume               `yaml:"volumes,omitempty"`
	Containers       []k8sContainer            `yaml:"containers"`
	SecurityContext  k8sPodSecurity            `yaml:"securityContext"`
	ImagePullSecrets []k8sLocalObjectReference `yaml:"imagePullSecrets,omitempty"`
}

// k8sVolume 渲染 persistentVolumeClaim / hostPath / configMap / secret。
type k8sVolume struct {
	Name                  string                    `yaml:"name"`
	PersistentVolumeClaim *k8sPersistentVolumeClaim `yaml:"persistentVolumeClaim,omitempty"`
	HostPath              *k8sHostPath              `yaml:"hostPath,omitempty"`
	ConfigMap             *k8sConfigMapVolume       `yaml:"configMap,omitempty"`
	Secret                *k8sSecretVolume          `yaml:"secret,omitempty"`
}

type k8sHostPath struct {
	Path string `yaml:"path"`
	Type string `yaml:"type,omitempty"`
}

type k8sConfigMapVolume struct {
	Name string `yaml:"name"`
}

type k8sSecretVolume struct {
	SecretName string `yaml:"secretName"`
}

type k8sPersistentVolumeClaim struct {
	ClaimName string `yaml:"claimName"`
	ReadOnly  bool   `yaml:"readOnly,omitempty"`
}

type k8sVolumeMount struct {
	Name      string `yaml:"name"`
	MountPath string `yaml:"mountPath"`
	SubPath   string `yaml:"subPath,omitempty"`
	ReadOnly  bool   `yaml:"readOnly,omitempty"`
}

type k8sLocalObjectReference struct {
	Name string `yaml:"name"`
}

type k8sPodSecurity struct {
	RunAsNonRoot   bool              `yaml:"runAsNonRoot"`
	SeccompProfile k8sSeccompProfile `yaml:"seccompProfile"`
}

type k8sSeccompProfile struct {
	Type string `yaml:"type"`
}

type k8sContainer struct {
	Name            string             `yaml:"name"`
	Image           string             `yaml:"image"`
	ImagePullPolicy string             `yaml:"imagePullPolicy,omitempty"`
	Ports           []k8sContainerPort `yaml:"ports,omitempty"`
	Env             []k8sEnvVar        `yaml:"env,omitempty"`
	EnvFrom         []k8sEnvFrom       `yaml:"envFrom,omitempty"`
	VolumeMounts    []k8sVolumeMount   `yaml:"volumeMounts,omitempty"`
	Resources       k8sResources       `yaml:"resources"`
	ReadinessProbe  *k8sHTTPProbe      `yaml:"readinessProbe,omitempty"`
	LivenessProbe   *k8sHTTPProbe      `yaml:"livenessProbe,omitempty"`
	SecurityContext k8sContainerSec    `yaml:"securityContext"`
}

type k8sContainerPort struct {
	Name          string `yaml:"name"`
	ContainerPort int    `yaml:"containerPort"`
	Protocol      string `yaml:"protocol,omitempty"`
}

type k8sEnvVar struct {
	Name      string        `yaml:"name"`
	Value     string        `yaml:"value,omitempty"`
	ValueFrom *k8sValueFrom `yaml:"valueFrom,omitempty"`
}

type k8sValueFrom struct {
	SecretKeyRef    *k8sSecretKeyRef `yaml:"secretKeyRef,omitempty"`
	ConfigMapKeyRef *k8sSecretKeyRef `yaml:"configMapKeyRef,omitempty"`
}

type k8sSecretKeyRef struct {
	Name string `yaml:"name"`
	Key  string `yaml:"key"`
}

type k8sEnvFrom struct {
	Prefix       string                 `yaml:"prefix,omitempty"`
	ConfigMapRef *k8sConfigMapEnvSource `yaml:"configMapRef,omitempty"`
	SecretRef    *k8sSecretEnvSource    `yaml:"secretRef,omitempty"`
}

type k8sConfigMapEnvSource struct {
	Name string `yaml:"name"`
}

type k8sSecretEnvSource struct {
	Name string `yaml:"name"`
}

// buildEnvFrom 按名称排序生成确定性 envFrom 列表。
func buildEnvFrom(items []EnvFromSource) []k8sEnvFrom {
	if len(items) == 0 {
		return nil
	}
	sorted := append([]EnvFromSource{}, items...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].ConfigMapRef != sorted[j].ConfigMapRef {
			return sorted[i].ConfigMapRef < sorted[j].ConfigMapRef
		}
		if sorted[i].SecretRef != sorted[j].SecretRef {
			return sorted[i].SecretRef < sorted[j].SecretRef
		}
		return sorted[i].Prefix < sorted[j].Prefix
	})
	out := make([]k8sEnvFrom, 0, len(sorted))
	for _, item := range sorted {
		entry := k8sEnvFrom{Prefix: item.Prefix}
		if item.ConfigMapRef != "" {
			entry.ConfigMapRef = &k8sConfigMapEnvSource{Name: item.ConfigMapRef}
		}
		if item.SecretRef != "" {
			entry.SecretRef = &k8sSecretEnvSource{Name: item.SecretRef}
		}
		out = append(out, entry)
	}
	return out
}

type k8sResources struct {
	Requests k8sResourceList `yaml:"requests"`
	Limits   k8sResourceList `yaml:"limits"`
}

type k8sResourceList struct {
	CPU    string `yaml:"cpu,omitempty"`
	Memory string `yaml:"memory,omitempty"`
}

type k8sHTTPProbe struct {
	HTTPGet             k8sHTTPGet `yaml:"httpGet"`
	InitialDelaySeconds int        `yaml:"initialDelaySeconds,omitempty"`
	PeriodSeconds       int        `yaml:"periodSeconds,omitempty"`
	TimeoutSeconds      int        `yaml:"timeoutSeconds,omitempty"`
	FailureThreshold    int        `yaml:"failureThreshold,omitempty"`
}

type k8sHTTPGet struct {
	Path string `yaml:"path"`
	Port int    `yaml:"port"`
}

type k8sContainerSec struct {
	AllowPrivilegeEscalation bool `yaml:"allowPrivilegeEscalation"`
	RunAsNonRoot             bool `yaml:"runAsNonRoot"`
	ReadOnlyRootFilesystem   bool `yaml:"readOnlyRootFilesystem"`
}

func buildDeployment(spec AppSpec, meta k8sMetadata, labels, annotations map[string]string, opts RenderOptions) k8sObject {
	ports := append([]Port{}, spec.Ports...)
	sort.SliceStable(ports, func(i, j int) bool { return ports[i].ContainerPort < ports[j].ContainerPort })
	containerPorts := make([]k8sContainerPort, 0, len(ports))
	for _, p := range ports {
		protocol := p.Protocol
		if protocol == "" {
			protocol = "TCP"
		}
		containerPorts = append(containerPorts, k8sContainerPort{Name: p.Name, ContainerPort: p.ContainerPort, Protocol: protocol})
	}

	env := append([]EnvVar{}, spec.Env...)
	sort.SliceStable(env, func(i, j int) bool { return env[i].Name < env[j].Name })
	envVars := make([]k8sEnvVar, 0, len(env))
	for _, e := range env {
		item := k8sEnvVar{Name: e.Name}
		if e.SecretRef != nil {
			item.ValueFrom = &k8sValueFrom{SecretKeyRef: &k8sSecretKeyRef{Name: e.SecretRef.Name, Key: e.SecretRef.Key}}
		} else if e.ConfigMapRef != nil {
			item.ValueFrom = &k8sValueFrom{ConfigMapKeyRef: &k8sSecretKeyRef{Name: e.ConfigMapRef.Name, Key: e.ConfigMapRef.Key}}
		} else {
			item.Value = e.Value
		}
		envVars = append(envVars, item)
	}

	strategy := k8sStrategy{Type: spec.Strategy.Type}
	if strategy.Type == "" {
		strategy.Type = "RollingUpdate"
	}
	if strategy.Type == "RollingUpdate" {
		strategy.RollingUpdate = &k8sRollingUpdate{MaxSurge: spec.Strategy.MaxSurge, MaxUnavailable: spec.Strategy.MaxUnavailable}
	}

	container := k8sContainer{
		Name:            spec.App.Name,
		Image:           spec.Image.Repository + "@" + spec.Image.Digest,
		ImagePullPolicy: spec.Image.ImagePullPolicy,
		Ports:           containerPorts,
		Env:             envVars,
		EnvFrom:         buildEnvFrom(spec.EnvFrom),
		VolumeMounts:    append(buildVolumeMounts(spec.VolumeMounts), buildManagedVolumeMounts(spec)...),
		Resources: k8sResources{
			Requests: k8sResourceList{CPU: spec.Resources.Requests.CPU, Memory: spec.Resources.Requests.Memory},
			Limits:   k8sResourceList{CPU: spec.Resources.Limits.CPU, Memory: spec.Resources.Limits.Memory},
		},
		ReadinessProbe: toK8sProbe(spec.Probes.Readiness),
		LivenessProbe:  toK8sProbe(spec.Probes.Liveness),
		SecurityContext: k8sContainerSec{
			AllowPrivilegeEscalation: false,
			RunAsNonRoot:             true,
			ReadOnlyRootFilesystem:   false,
		},
	}

	progressDeadline := opts.ProgressDeadlineSecond
	if progressDeadline <= 0 {
		progressDeadline = 300
	}
	podSpec := k8sPodSpec{
		Volumes:         append(buildVolumes(spec.Volumes), buildManagedVolumes(spec)...),
		Containers:      []k8sContainer{container},
		SecurityContext: k8sPodSecurity{RunAsNonRoot: true, SeccompProfile: k8sSeccompProfile{Type: "RuntimeDefault"}},
	}
	if strings.TrimSpace(opts.ImagePullSecret) != "" {
		podSpec.ImagePullSecrets = []k8sLocalObjectReference{{Name: opts.ImagePullSecret}}
	}

	return k8sObject{
		APIVersion: "apps/v1",
		Kind:       "Deployment",
		Metadata:   meta,
		Spec: deploymentSpec{
			Replicas:                spec.Replicas,
			Selector:                k8sSelector{MatchLabels: SelectorLabels(spec.App.Name)},
			Strategy:                strategy,
			ProgressDeadlineSeconds: progressDeadline,
			Template: k8sPodTemplate{
				Metadata: k8sMetadata{Labels: labels, Annotations: annotations},
				Spec:     podSpec,
			},
		},
	}
}

// buildVolumes 按 name 排序生成 Pod 级卷引用，保证同一输入两次渲染字节一致。
func buildVolumes(volumes []Volume) []k8sVolume {
	if len(volumes) == 0 {
		return nil
	}
	sorted := append([]Volume{}, volumes...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	out := make([]k8sVolume, 0, len(sorted))
	for _, v := range sorted {
		volume := k8sVolume{Name: v.Name}
		switch {
		case v.PersistentVolumeClaim != nil:
			volume.PersistentVolumeClaim = &k8sPersistentVolumeClaim{
				ClaimName: v.PersistentVolumeClaim.ClaimName,
				ReadOnly:  v.PersistentVolumeClaim.ReadOnly,
			}
		case v.HostPath != nil:
			volume.HostPath = &k8sHostPath{Path: v.HostPath.Path, Type: v.HostPath.Type}
		}
		out = append(out, volume)
	}
	return out
}

// buildVolumeMounts 按 mountPath、再按 name 排序生成容器挂载。
func buildVolumeMounts(mounts []VolumeMount) []k8sVolumeMount {
	if len(mounts) == 0 {
		return nil
	}
	sorted := append([]VolumeMount{}, mounts...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].MountPath != sorted[j].MountPath {
			return sorted[i].MountPath < sorted[j].MountPath
		}
		return sorted[i].Name < sorted[j].Name
	})
	out := make([]k8sVolumeMount, 0, len(sorted))
	for _, m := range sorted {
		out = append(out, k8sVolumeMount{
			Name:      m.Name,
			MountPath: m.MountPath,
			SubPath:   m.SubPath,
			ReadOnly:  m.ReadOnly,
		})
	}
	return out
}

// toK8sProbe 把 AppSpec 探针转换为固定 HTTP GET 探针。
func toK8sProbe(probe *Probe) *k8sHTTPProbe {
	if probe == nil {
		return nil
	}
	return &k8sHTTPProbe{
		HTTPGet:             k8sHTTPGet{Path: probe.Path, Port: probe.Port},
		InitialDelaySeconds: probe.InitialDelaySeconds,
		PeriodSeconds:       probe.PeriodSeconds,
		TimeoutSeconds:      probe.TimeoutSeconds,
		FailureThreshold:    probe.FailureThreshold,
	}
}

type serviceSpec struct {
	Type     string            `yaml:"type"`
	Selector map[string]string `yaml:"selector"`
	Ports    []k8sServicePort  `yaml:"ports"`
}

type k8sServicePort struct {
	Name       string `yaml:"name"`
	Port       int    `yaml:"port"`
	TargetPort int    `yaml:"targetPort"`
	Protocol   string `yaml:"protocol,omitempty"`
}

func buildService(spec AppSpec, meta k8sMetadata, labels map[string]string) k8sObject {
	ports := append([]Port{}, spec.Ports...)
	sort.SliceStable(ports, func(i, j int) bool { return ports[i].ServicePort < ports[j].ServicePort })
	svcPorts := make([]k8sServicePort, 0, len(ports))
	for _, p := range ports {
		protocol := p.Protocol
		if protocol == "" {
			protocol = "TCP"
		}
		svcPorts = append(svcPorts, k8sServicePort{Name: p.Name, Port: p.ServicePort, TargetPort: p.ContainerPort, Protocol: protocol})
	}
	return k8sObject{
		APIVersion: "v1",
		Kind:       "Service",
		Metadata:   meta,
		Spec: serviceSpec{
			Type:     "ClusterIP",
			Selector: SelectorLabels(spec.App.Name),
			Ports:    svcPorts,
		},
	}
}

type ingressSpec struct {
	IngressClassName string        `yaml:"ingressClassName,omitempty"`
	Rules            []ingressRule `yaml:"rules"`
	TLS              []ingressTLS  `yaml:"tls,omitempty"`
}

type ingressRule struct {
	Host string          `yaml:"host"`
	HTTP ingressRuleHTTP `yaml:"http"`
}

type ingressRuleHTTP struct {
	Paths []ingressPath `yaml:"paths"`
}

type ingressPath struct {
	Path     string         `yaml:"path"`
	PathType string         `yaml:"pathType"`
	Backend  ingressBackend `yaml:"backend"`
}

type ingressBackend struct {
	Service ingressBackendService `yaml:"service"`
}

type ingressBackendService struct {
	Name string             `yaml:"name"`
	Port ingressBackendPort `yaml:"port"`
}

type ingressBackendPort struct {
	Number int `yaml:"number"`
}

type ingressTLS struct {
	Hosts      []string `yaml:"hosts"`
	SecretName string   `yaml:"secretName,omitempty"`
}

func buildIngress(spec AppSpec, meta k8sMetadata, labels map[string]string, opts RenderOptions) k8sObject {
	pathType := spec.Ingress.PathType
	if pathType == "" {
		pathType = "Prefix"
	}
	servicePort := 80
	if len(spec.Ports) > 0 {
		servicePort = spec.Ports[0].ServicePort
	}
	ing := ingressSpec{
		IngressClassName: strings.TrimSpace(opts.IngressClass),
		Rules: []ingressRule{{
			Host: spec.Ingress.Host,
			HTTP: ingressRuleHTTP{Paths: []ingressPath{{
				Path:     firstNonEmpty(spec.Ingress.Path, "/"),
				PathType: pathType,
				Backend: ingressBackend{Service: ingressBackendService{
					Name: spec.App.Name,
					Port: ingressBackendPort{Number: servicePort},
				}},
			}}},
		}},
	}
	if spec.Ingress.TLS && spec.Ingress.Host != "" {
		secret := spec.Ingress.TLSSecret
		if secret == "" {
			secret = spec.App.Name + "-tls"
		}
		ing.TLS = []ingressTLS{{Hosts: []string{spec.Ingress.Host}, SecretName: secret}}
	}
	return k8sObject{APIVersion: "networking.k8s.io/v1", Kind: "Ingress", Metadata: meta, Spec: ing}
}

// ManifestHash 返回渲染结果的 sha256，用于审计与 diff 判断。
func ManifestHash(manifest []byte) string {
	return HashBytes(manifest)
}

// portKey 供测试与调试使用。
func portKey(port int) string { return strconv.Itoa(port) }
