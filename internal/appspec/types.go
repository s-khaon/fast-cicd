// SPDX-License-Identifier: Apache-2.0

// Package appspec 定义 M2 的 AppSpec 数据模型、证据抽取、语义校验、
// 确定性 K8s 清单渲染与 DeployPlan 计算。
//
// 设计约束：
//   - AI 只产出结构化 AppSpec，平台用固定模板渲染 YAML，模型不接触 YAML 生成与 apply；
//   - 每个字段都带 source / confidence / required，低置信度字段必须由用户确认；
//   - 同一 AppSpec 两次渲染必须字节一致（不包含时间戳、随机数、map 遍历顺序）。
package appspec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

// SchemaVersion 是 AppSpec 的稳定版本号。
const SchemaVersion = "v1"

// MinConfidence 是自动填充字段可进入「待确认」的最低置信度。
// 低于该值的必填字段会被标记为 NEEDS_INPUT。
const MinConfidence = 0.6

// 字段来源（用于控制台灰标与审计）。
const (
	OriginDockerfile  = "dockerfile"
	OriginManifest    = "manifest"
	OriginEnvExample  = "env_example"
	OriginRule        = "rule"
	OriginDefault     = "default"
	OriginAI          = "ai"
	OriginUser        = "user"
	OriginImageRecord = "image_artifact"
	// OriginCluster 表示该字段继承自目标集群里当前已部署的资源（重新部署时沿用线上配置）。
	OriginCluster = "cluster"
)

// 语义校验问题级别。
const (
	SeverityError      = "error"       // 必须修复，确认按钮不可用
	SeverityNeedsInput = "needs_input" // 用户必须确认/补全
	SeverityWarning    = "warning"     // 不阻塞确认
)

// AppSpec 是平台唯一接受的部署规格结构。
type AppSpec struct {
	SchemaVersion string    `json:"schema_version" yaml:"schema_version"`
	App           AppInfo   `json:"app" yaml:"app"`
	Image         ImageSpec `json:"image" yaml:"image"`
	Replicas      int       `json:"replicas" yaml:"replicas"`
	Ports         []Port    `json:"ports" yaml:"ports"`
	Env           []EnvVar  `json:"env,omitempty" yaml:"env,omitempty"`
	// Volumes 只引用目标 namespace 中已存在的 PVC；平台不创建、不删除 PVC。
	Volumes      []Volume      `json:"volumes,omitempty" yaml:"volumes,omitempty"`
	VolumeMounts []VolumeMount `json:"volume_mounts,omitempty" yaml:"volume_mounts,omitempty"`
	Resources    Resources     `json:"resources" yaml:"resources"`
	Probes       Probes        `json:"probes" yaml:"probes"`
	Ingress      Ingress       `json:"ingress" yaml:"ingress"`
	Strategy     Strategy      `json:"strategy" yaml:"strategy"`
	// ConfigMaps / Secrets 声明由平台渲染与管理的配置对象。
	// 它们和 Deployment/Service/Ingress 一起 apply，并随 revision 一起回滚。
	ConfigMaps []ConfigMap     `json:"config_maps,omitempty" yaml:"config_maps,omitempty"`
	Secrets    []ManagedSecret `json:"secrets,omitempty" yaml:"secrets,omitempty"`
	// EnvFrom 把 ConfigMap / Secret 的全部键批量注入为环境变量（Kubernetes envFrom）。
	// 适合 influencer-hub 这类整组环境变量配置的应用；单项覆盖仍使用 env。
	EnvFrom []EnvFromSource `json:"env_from,omitempty" yaml:"env_from,omitempty"`
}

// EnvFromSource 指定一个 ConfigMap 或 Secret 的整组环境变量注入，二选一。
type EnvFromSource struct {
	ConfigMapRef string `json:"config_map_ref,omitempty" yaml:"config_map_ref,omitempty"`
	SecretRef    string `json:"secret_ref,omitempty" yaml:"secret_ref,omitempty"`
	// Prefix 是注入到环境变量名前的前缀（可选）。
	Prefix string `json:"prefix,omitempty" yaml:"prefix,omitempty"`
}

// MaskedSecretValue 是 Secret 值在 API 返回中的占位符。
// PATCH spec 时原样回传该占位符表示「保留服务端已保存的值」。
const MaskedSecretValue = "******"

// ConfigMap 是平台管理的 ConfigMap；MountPath 非空时以只读目录挂载进容器。
// 名称必须等于应用名或以「应用名-」开头，避免与其他应用的对象冲突。
type ConfigMap struct {
	Name string `json:"name" yaml:"name"`
	// Data 是键值对；以文件形式挂载或供 env 引用。
	Data      map[string]string `json:"data,omitempty" yaml:"data,omitempty"`
	MountPath string            `json:"mount_path,omitempty" yaml:"mount_path,omitempty"`
}

// ManagedSecret 是平台管理的 Secret（type=Opaque）。
// StringData 的明文只在服务端保存：API 返回时统一打码，清单中写成 base64 的 data。
type ManagedSecret struct {
	Name       string            `json:"name" yaml:"name"`
	StringData map[string]string `json:"string_data,omitempty" yaml:"string_data,omitempty"`
	MountPath  string            `json:"mount_path,omitempty" yaml:"mount_path,omitempty"`
}

// MaskSecrets 返回把 Secret 值替换为占位符的副本，供 API 返回使用。
func (s AppSpec) MaskSecrets() AppSpec {
	if len(s.Secrets) == 0 {
		return s
	}
	masked := s
	masked.Secrets = make([]ManagedSecret, 0, len(s.Secrets))
	for _, secret := range s.Secrets {
		item := ManagedSecret{Name: secret.Name, MountPath: secret.MountPath}
		if len(secret.StringData) > 0 {
			item.StringData = make(map[string]string, len(secret.StringData))
			for key := range secret.StringData {
				item.StringData[key] = MaskedSecretValue
			}
		}
		masked.Secrets = append(masked.Secrets, item)
	}
	return masked
}

// MergeMaskedSecrets 用 oldSpec 中已保存的值填充 newSpec 里的占位符。
// 只按「同名 Secret 同名 key」匹配；匹配不到时保留占位符，由校验拦截。
func MergeMaskedSecrets(oldSpec, newSpec AppSpec) AppSpec {
	if len(newSpec.Secrets) == 0 {
		return newSpec
	}
	existing := map[string]map[string]string{}
	for _, secret := range oldSpec.Secrets {
		existing[secret.Name] = secret.StringData
	}
	for i, secret := range newSpec.Secrets {
		oldData := existing[secret.Name]
		if oldData == nil {
			continue
		}
		for key, value := range secret.StringData {
			if value != MaskedSecretValue {
				continue
			}
			old, ok := oldData[key]
			if !ok {
				continue
			}
			if newSpec.Secrets[i].StringData == nil {
				newSpec.Secrets[i].StringData = map[string]string{}
			}
			newSpec.Secrets[i].StringData[key] = old
		}
	}
	return newSpec
}

// AppInfo 是与命名相关的元信息。
type AppInfo struct {
	Name string `json:"name" yaml:"name"`
}

// ImageSpec 描述已推送镜像；digest 是唯一权威引用。
type ImageSpec struct {
	Repository      string `json:"repository" yaml:"repository"`
	Digest          string `json:"digest" yaml:"digest"`
	ImagePullPolicy string `json:"image_pull_policy,omitempty" yaml:"image_pull_policy,omitempty"`
}

// Port 同时描述容器端口与 Service 端口。
type Port struct {
	Name          string `json:"name" yaml:"name"`
	ContainerPort int    `json:"container_port" yaml:"container_port"`
	ServicePort   int    `json:"service_port" yaml:"service_port"`
	Protocol      string `json:"protocol,omitempty" yaml:"protocol,omitempty"`
}

// EnvVar 的取值三选一：明文 value、secretRef 或 configMapKeyRef。
// 平台不会把 secretRef 的明文写入清单或数据库。
type EnvVar struct {
	Name         string           `json:"name" yaml:"name"`
	Value        string           `json:"value,omitempty" yaml:"value,omitempty"`
	SecretRef    *SecretRef       `json:"secret_ref,omitempty" yaml:"secret_ref,omitempty"`
	ConfigMapRef *ConfigMapKeyRef `json:"config_map_ref,omitempty" yaml:"config_map_ref,omitempty"`
}

// SecretRef 引用目标 namespace 中已存在的 Secret。
type SecretRef struct {
	Name string `json:"name" yaml:"name"`
	Key  string `json:"key" yaml:"key"`
}

// ConfigMapKeyRef 引用目标 namespace 中已存在的 ConfigMap 的单个键。
type ConfigMapKeyRef struct {
	Name string `json:"name" yaml:"name"`
	Key  string `json:"key" yaml:"key"`
}

// Volume 的卷来源二选一：已有 PVC 或宿主目录 hostPath。
type Volume struct {
	Name                  string                 `json:"name" yaml:"name"`
	PersistentVolumeClaim *PersistentVolumeClaim `json:"persistent_volume_claim,omitempty" yaml:"persistent_volume_claim,omitempty"`
	HostPath              *HostPathVolume        `json:"host_path,omitempty" yaml:"host_path,omitempty"`
}

// PersistentVolumeClaim 是已有的 PVC 引用，claim_name 必须存在于目标 namespace。
type PersistentVolumeClaim struct {
	ClaimName string `json:"claim_name" yaml:"claim_name"`
	ReadOnly  bool   `json:"read_only,omitempty" yaml:"read_only,omitempty"`
}

// HostPathVolume 挂载宿主机目录；仅适用于单节点或可接受节点亲和差异的场景。
type HostPathVolume struct {
	Path string `json:"path" yaml:"path"`
	Type string `json:"type,omitempty" yaml:"type,omitempty"`
}

// VolumeMount 把本 AppSpec 的某个 volume 挂载到容器路径。
type VolumeMount struct {
	Name      string `json:"name" yaml:"name"`
	MountPath string `json:"mount_path" yaml:"mount_path"`
	SubPath   string `json:"sub_path,omitempty" yaml:"sub_path,omitempty"`
	ReadOnly  bool   `json:"read_only,omitempty" yaml:"read_only,omitempty"`
}

// Resources 对应 Pod 的 requests/limits。
type Resources struct {
	Requests ResourceList `json:"requests" yaml:"requests"`
	Limits   ResourceList `json:"limits" yaml:"limits"`
}

// ResourceList 仅支持 CPU 与内存，避免打开任意资源字段。
type ResourceList struct {
	CPU    string `json:"cpu,omitempty" yaml:"cpu,omitempty"`
	Memory string `json:"memory,omitempty" yaml:"memory,omitempty"`
}

// Probes 包含 readiness / liveness 两个 HTTP 探针。
type Probes struct {
	Readiness *Probe `json:"readiness,omitempty" yaml:"readiness,omitempty"`
	Liveness  *Probe `json:"liveness,omitempty" yaml:"liveness,omitempty"`
}

// Probe 是固定 HTTP GET 探针；端口必须属于容器端口。
type Probe struct {
	Path                string `json:"path" yaml:"path"`
	Port                int    `json:"port" yaml:"port"`
	InitialDelaySeconds int    `json:"initial_delay_seconds,omitempty" yaml:"initial_delay_seconds,omitempty"`
	PeriodSeconds       int    `json:"period_seconds,omitempty" yaml:"period_seconds,omitempty"`
	TimeoutSeconds      int    `json:"timeout_seconds,omitempty" yaml:"timeout_seconds,omitempty"`
	FailureThreshold    int    `json:"failure_threshold,omitempty" yaml:"failure_threshold,omitempty"`
}

// Ingress 描述对外暴露方式。
type Ingress struct {
	Enabled   bool   `json:"enabled" yaml:"enabled"`
	Host      string `json:"host,omitempty" yaml:"host,omitempty"`
	Path      string `json:"path,omitempty" yaml:"path,omitempty"`
	PathType  string `json:"path_type,omitempty" yaml:"path_type,omitempty"`
	TLS       bool   `json:"tls" yaml:"tls"`
	TLSSecret string `json:"tls_secret,omitempty" yaml:"tls_secret,omitempty"`
}

// Strategy 限定为 RollingUpdate / Recreate。
type Strategy struct {
	Type           string `json:"type" yaml:"type"`
	MaxSurge       string `json:"max_surge,omitempty" yaml:"max_surge,omitempty"`
	MaxUnavailable string `json:"max_unavailable,omitempty" yaml:"max_unavailable,omitempty"`
}

// FieldMeta 是逐字段证据。
type FieldMeta struct {
	Source     string  `json:"source"`     // 文件:行号 或 rule:<name>/ai:<provider>/user
	Confidence float64 `json:"confidence"` // 0..1
	Required   bool    `json:"required"`
	Origin     string  `json:"origin"`
	Note       string  `json:"note,omitempty"`
}

// ClusterSync 记录本次生成是否读取并同步了集群中已有的部署（只含摘要，不含任何密钥值）。
type ClusterSync struct {
	Found        bool     `json:"found"`
	Namespace    string   `json:"namespace,omitempty"`
	AppName      string   `json:"app_name,omitempty"`
	Resources    []string `json:"resources,omitempty"`
	SyncedFields int      `json:"synced_fields,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	FetchedAt    string   `json:"fetched_at,omitempty"`
}

// Evidence 是 AppSpec 的伴生证据文档，与 spec 一起持久化。
type Evidence struct {
	Facts         Facts                `json:"facts"`
	Fields        map[string]FieldMeta `json:"fields"`
	Provider      string               `json:"provider"`
	Model         string               `json:"model,omitempty"`
	PromptVersion string               `json:"prompt_version,omitempty"`
	FillRate      float64              `json:"fill_rate"`
	AIFallback    bool                 `json:"ai_fallback"`
	// AIUsed 表示本次生成实际调用 AI 网关补全成功（规则已填满时不会调用）。
	AIUsed      bool         `json:"ai_used,omitempty"`
	ClusterSync *ClusterSync `json:"cluster_sync,omitempty"`
	Warnings    []string     `json:"warnings,omitempty"`
}

// NewEvidence 构造带空字段表的证据。
func NewEvidence() Evidence {
	return Evidence{Fields: map[string]FieldMeta{}}
}

// Set 写入某字段的证据。
func (e *Evidence) Set(path string, meta FieldMeta) {
	if e.Fields == nil {
		e.Fields = map[string]FieldMeta{}
	}
	e.Fields[path] = meta
}

// Get 读取某字段证据。
func (e Evidence) Get(path string) (FieldMeta, bool) {
	m, ok := e.Fields[path]
	return m, ok
}

// SortedFields 返回按字段路径排序的证据键，保证序列化稳定。
func (e Evidence) SortedFields() []string {
	out := make([]string, 0, len(e.Fields))
	for k := range e.Fields {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CanonicalJSON 以结构体字段顺序序列化，用于稳定 hash。
func (s AppSpec) CanonicalJSON() ([]byte, error) {
	return json.Marshal(s)
}

// ParseSpec 把持久化的 app_spec_json 解析回结构体。
func ParseSpec(raw []byte) (AppSpec, error) {
	var spec AppSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return AppSpec{}, err
	}
	return spec, nil
}

// Hash 返回 AppSpec 的 sha256（hex）。
func (s AppSpec) Hash() string {
	body, err := s.CanonicalJSON()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// HashBytes 返回任意字节的 sha256（hex）。
func HashBytes(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// RequiredFields 是进入 PENDING_CONFIRM 前必须可靠填写的字段路径。
func RequiredFields() []string {
	return []string{
		"app.name",
		"image.repository",
		"image.digest",
		"replicas",
		"ports[0].container_port",
		"resources.requests.cpu",
		"resources.requests.memory",
		"probes.readiness.path",
		"probes.readiness.port",
	}
}

// FillRate 统计必填字段中「有值且置信度达标」的比例。
func FillRate(spec AppSpec, ev Evidence) float64 {
	fields := RequiredFields()
	if spec.Ingress.Enabled {
		fields = append(fields, "ingress.host", "ingress.path")
	}
	if len(fields) == 0 {
		return 0
	}
	filled := 0
	for _, path := range fields {
		v, ok := fieldValue(spec, path)
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		meta, ok := ev.Get(path)
		if !ok || meta.Confidence < MinConfidence {
			continue
		}
		filled++
	}
	return float64(filled) / float64(len(fields))
}
