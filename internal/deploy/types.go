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
	ErrNamespaceNotFound   = "NAMESPACE_NOT_FOUND"
	ErrRBACDenied          = "RBAC_DENIED"
	ErrRegistryUnreachable = "REGISTRY_UNREACHABLE"
	ErrRegistryAuth        = "REGISTRY_AUTH"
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
)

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
	// PVCs 是 AppSpec 引用的已有 PVC；预检只读取，不创建也不修改。
	PVCs []PVCClaim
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

// Cluster 是部署执行所需的集群能力，KubeCluster 为真实实现，FakeCluster 用于测试。
type Cluster interface {
	Preflight(ctx context.Context, in PreflightInput) (PreflightResult, error)
	GetPVC(ctx context.Context, namespace, claimName string) (PVCStatus, error)
	EnsureImagePullSecret(ctx context.Context, namespace, name string, auth RegistryAuth) error
	Apply(ctx context.Context, namespace string, manifest []byte) error
	WaitRollout(ctx context.Context, namespace, appName string, timeout, poll time.Duration) (RolloutResult, error)
	Pods(ctx context.Context, namespace, appName string) ([]PodStatus, error)
	Logs(ctx context.Context, namespace, appName string, maxBytes int64) (string, error)
}
