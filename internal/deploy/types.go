// SPDX-License-Identifier: Apache-2.0

// Package deploy 负责 M3 的 K3s 部署执行：预检、server-side apply、rollout 等待、
// Pod 状态/日志采集与回滚所需的集群适配层。
//
// 集群访问只使用用户为 target 配置的 kubeconfig / SA token；本包不读取、不打印任何凭证。
package deploy

import (
	"context"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// 部署失败分类（对外稳定错误码）。
const (
	ErrPreflight           = "PREFLIGHT_FAILED"
	ErrQuotaExceeded       = "QUOTA_EXCEEDED"
	ErrHostConflict        = "HOST_CONFLICT"
	ErrSelectorImmutable   = "SELECTOR_IMMUTABLE"
	ErrNamespaceNotFound   = "NAMESPACE_NOT_FOUND"
	ErrRBACDenied          = "RBAC_DENIED"
	ErrRegistryUnreachable = "REGISTRY_UNREACHABLE"
	ErrRegistryAuth        = "REGISTRY_AUTH"
	ErrImageNotFound       = "IMAGE_NOT_FOUND"
	ErrImagePullSecret     = "IMAGE_PULL_SECRET_FAILED"
	ErrApplyFailed         = "APPLY_FAILED"
	ErrImagePullBackOff    = "IMAGE_PULL_BACKOFF"
	ErrCrashLoopBackOff    = "CRASH_LOOP_BACKOFF"
	ErrCreateContainer     = "CREATE_CONTAINER_ERROR"
	ErrReadinessTimeout    = "READINESS_TIMEOUT"
	ErrRolloutTimeout      = "ROLLOUT_TIMEOUT"
	ErrNoPreviousRevision  = "NO_PREVIOUS_REVISION"
	ErrPVCNotFound         = "PVC_NOT_FOUND"
	ErrPVCNotBound         = "PVC_NOT_BOUND"
	ErrJobFailed           = "JOB_FAILED"
	ErrJobCreateFailed     = "JOB_CREATE_FAILED"
	ErrJobTimeout          = "JOB_TIMEOUT"
)

// 数据任务 Job 的终态。
const (
	JobStatusSucceeded = "SUCCEEDED"
	JobStatusFailed    = "FAILED"
	JobStatusTimedOut  = "TIMED_OUT"
)

// JobInput 是一次性数据任务 Job 的运行参数。
type JobInput struct {
	Name             string
	Image            string
	Command          string
	SecretName       string
	ImagePullSecrets string
	Timeout          time.Duration
}

// JobResult 是 Job 执行完成后的结果与日志。
type JobResult struct {
	JobName string `json:"job_name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Logs    string `json:"logs,omitempty"`
}

// Error 是可分类的部署执行错误。
type Error struct {
	Code    string
	Message string
	Details []string
}

func (e *Error) Error() string { return e.Message }

// NewError 构造部署错误。
func NewError(code, message string, details ...string) *Error {
	return &Error{Code: code, Message: message, Details: details}
}

// AsError 归一化错误。
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	if e, ok := err.(*Error); ok {
		return e
	}
	return NewError(ErrPreflight, err.Error())
}

// AutoRollbackable 表示该失败类型允许自动回滚上一 revision。
func AutoRollbackable(code string) bool {
	switch code {
	case ErrCrashLoopBackOff, ErrReadinessTimeout, ErrRolloutTimeout:
		return true
	}
	return false
}

// RegistryAuth 是部署预检/拉取镜像所需的仓库凭据（只在内存中使用）。
type RegistryAuth struct {
	Registry string
	Username string
	Password string
}

// PreflightInput 是一次部署预检的输入。
type PreflightInput struct {
	Namespace string
	AppName   string
	Hosts     []string
	Replicas  int
	Requests  appspec.ResourceList
	Limits    appspec.ResourceList
	Registry  *RegistryAuth
	// ImageRepository + ImageDigest 用于预检镜像是否真的存在于仓库，避免只靠节点本地缓存。
	ImageRepository string
	ImageDigest     string
	// PVCs 是 AppSpec 引用的已有 PVC；预检只读取，不创建也不修改。
	PVCs []PVCClaim
	// ExpectedSelector 是渲染后的 Deployment selector；与集群已有 Deployment 不一致时无法原地更新。
	ExpectedSelector map[string]string
}

// PlanWarning 是 DeployPlan 阶段提前暴露的集群冲突提示。
type PlanWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// PVCClaim 是预检需要确认已 Bound 的 PVC 引用。
type PVCClaim struct {
	ClaimName string
	ReadOnly  bool
}

// PVCStatus 是目标集群中 PVC 的只读状态。
type PVCStatus struct {
	ClaimName string `json:"claim_name"`
	Namespace string `json:"namespace"`
	Phase     string `json:"phase"`
	Bound     bool   `json:"bound"`
	ReadOnly  bool   `json:"read_only,omitempty"`
}

// PreflightResult 是预检结果。
type PreflightResult struct {
	NamespaceExists bool              `json:"namespace_exists"`
	Quota           map[string]string `json:"quota,omitempty"`
	Warnings        []string          `json:"warnings,omitempty"`
}

// ContainerStatus 是容器级状态。
type ContainerStatus struct {
	Name         string `json:"name"`
	Ready        bool   `json:"ready"`
	RestartCount int32  `json:"restart_count"`
	Image        string `json:"image,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
}

// PodStatus 是 Pod 级状态。
type PodStatus struct {
	Name       string            `json:"name"`
	Phase      string            `json:"phase"`
	Ready      bool              `json:"ready"`
	Restarts   int32             `json:"restarts"`
	PodIP      string            `json:"pod_ip,omitempty"`
	Node       string            `json:"node,omitempty"`
	Containers []ContainerStatus `json:"containers,omitempty"`
}

// RolloutResult 是 rollout 等待结果。
type RolloutResult struct {
	Ready      bool        `json:"ready"`
	Message    string      `json:"message"`
	Pods       []PodStatus `json:"pods,omitempty"`
	Conditions []string    `json:"conditions,omitempty"`
}

// ManagedObjectStatus 是集群中由平台托管的 ConfigMap / Secret 元数据。
// 只携带名称、类型与键名，不读取也不回传 Secret 值，供部署详情展示。
type ManagedObjectStatus struct {
	Name      string    `json:"name"`
	Type      string    `json:"type,omitempty"`
	Keys      []string  `json:"keys,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// WorkloadStatus 是部署详情页要展示的集群实时快照：
// Deployment 副本与就绪情况、Pod 列表、平台托管配置对象以及与该应用相关的事件。
type WorkloadStatus struct {
	Namespace           string                `json:"namespace"`
	AppName             string                `json:"app_name"`
	Found               bool                  `json:"found"`
	DesiredReplicas     int32                 `json:"desired_replicas"`
	UpdatedReplicas     int32                 `json:"updated_replicas"`
	ReadyReplicas       int32                 `json:"ready_replicas"`
	AvailableReplicas   int32                 `json:"available_replicas"`
	UnavailableReplicas int32                 `json:"unavailable_replicas"`
	Generation          int64                 `json:"generation"`
	ObservedGeneration  int64                 `json:"observed_generation"`
	Conditions          []string              `json:"conditions,omitempty"`
	Pods                []PodStatus           `json:"pods,omitempty"`
	Events              []Event               `json:"events,omitempty"`
	ConfigMaps          []ManagedObjectStatus `json:"config_maps,omitempty"`
	Secrets             []ManagedObjectStatus `json:"secrets,omitempty"`
	ConfigMapError      string                `json:"config_map_error,omitempty"`
	SecretError         string                `json:"secret_error,omitempty"`
	FetchedAt           time.Time             `json:"fetched_at"`
}

// Event 是 namespace 事件中与该应用相关的一条记录。
type Event struct {
	Type      string    `json:"type"`
	Reason    string    `json:"reason"`
	Message   string    `json:"message"`
	Object    string    `json:"object"`
	Count     int32     `json:"count"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// Cluster 是部署执行所需的集群能力，KubeCluster 为真实实现，FakeCluster 用于测试。
type Cluster interface {
	Preflight(ctx context.Context, in PreflightInput) (PreflightResult, error)
	// PlanWarnings 只读检查目标 namespace 的 host/selector 冲突，供 DeployPlan 阶段提示。
	PlanWarnings(ctx context.Context, in PreflightInput) ([]PlanWarning, error)
	GetPVC(ctx context.Context, namespace, claimName string) (PVCStatus, error)
	EnsureImagePullSecret(ctx context.Context, namespace, name string, auth RegistryAuth) error
	Apply(ctx context.Context, namespace string, manifest []byte) error
	// DeleteManifest 删除清单中声明的资源（忽略不存在），用于 PR/MR 预览环境清理。
	DeleteManifest(ctx context.Context, namespace string, manifest []byte) error
	WaitRollout(ctx context.Context, namespace, appName string, timeout, poll time.Duration) (RolloutResult, error)
	Pods(ctx context.Context, namespace, appName string) ([]PodStatus, error)
	Logs(ctx context.Context, namespace, appName string, maxBytes int64) (string, error)
	// Inspect 只读获取 Deployment/Pod/Event 快照，用于部署详情页。
	Inspect(ctx context.Context, namespace, appName string) (WorkloadStatus, error)
	// ReadLive 读取当前已部署的 Deployment/Service/Ingress 与平台托管配置对象，用于 AppSpec 生成时继承线上配置。
	ReadLive(ctx context.Context, namespace, appName string) (appspec.LiveState, error)
	// LiveManifest 按清单声明的对象读取集群当前 YAML（隐藏 status 与 managedFields，Secret 值脱敏）。
	LiveManifest(ctx context.Context, namespace string, manifest []byte) (string, error)
	// PodLogs 读取单个 Pod（可选容器）的日志，供部署详情逐个 Pod 查看。
	PodLogs(ctx context.Context, namespace, pod, container string, previous bool, tail int64) (string, error)
	// RunJob 在目标 namespace 创建并等待一次性 Job 完成，收集 Pod 日志后清理 Job。
	RunJob(ctx context.Context, namespace string, in JobInput) (JobResult, error)
}
