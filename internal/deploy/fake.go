// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"sync"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// FakeCluster 是确定性的内存集群实现，用于 API 集成测试与 dry-run 演示。
// 它从不访问网络，也不会保存任何凭证。
type FakeCluster struct {
	mu sync.Mutex

	PreflightErr    error
	PlanWarningsOut []PlanWarning
	PlanWarningsErr error
	EnsureSecretErr error
	ApplyErr        error
	Rollout         RolloutResult
	RolloutErr      error
	PodsList        []PodStatus
	LogsText        string

	// RolloutQueue 按顺序返回 rollout 结果/错误，队列为空时使用 Rollout/RolloutErr。
	RolloutQueue []FakeRollout

	// PVCs 是 claimName -> phase 的内存视图，只有 Bound 才可用；PVCErr 用于模拟读取失败。
	PVCs   map[string]string
	PVCErr error

	AppliedManifest  string
	AppliedCount     int
	DeletedManifests []string
	DeleteErr        error
	SecretEnsured    bool
	PreflightCalls   int

	// Status 是 Inspect 返回的快照；PodLogsText / PodLogsErr 用于单个 Pod 日志接口测试。
	Status      WorkloadStatus
	InspectErr  error
	PodLogsText string
	PodLogsErr  error
	PodLogCalls []string

	// Live 是 ReadLive 返回的线上部署快照；ReadLiveErr 用于模拟集群读取失败。
	Live        appspec.LiveState
	ReadLiveErr error

	// LiveManifestText / LiveManifestErr 用于集群实时 YAML 接口测试；为空时回退返回传入清单。
	LiveManifestText  string
	LiveManifestErr   error
	LiveManifestCalls int

	// 数据任务 Job：记录调用参数，JobResult/JobErr 可配置为失败或超时场景。
	JobCalls  []JobInput
	JobResult JobResult
	JobErr    error
}

// FakeRollout 是一次脚本化 rollout 结果。
type FakeRollout struct {
	Result RolloutResult
	Err    error
}

// NewFakeCluster 构造默认成功的 FakeCluster。
func NewFakeCluster() *FakeCluster {
	return &FakeCluster{
		Rollout:  RolloutResult{Ready: true, Message: "deployment available"},
		PodsList: []PodStatus{{Name: "web-0", Phase: "Running", Ready: true}},
		LogsText: "[web-0] server started\n",
	}
}

func (f *FakeCluster) Preflight(_ context.Context, in PreflightInput) (PreflightResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.PreflightCalls++
	if f.PreflightErr != nil {
		return PreflightResult{}, f.PreflightErr
	}
	for _, claim := range in.PVCs {
		if _, err := f.getPVC(in.Namespace, claim.ClaimName); err != nil {
			return PreflightResult{}, err
		}
	}
	return PreflightResult{NamespaceExists: true}, nil
}

// PlanWarnings 返回预设的 plan 阶段冲突提示。
func (f *FakeCluster) PlanWarnings(_ context.Context, _ PreflightInput) ([]PlanWarning, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.PlanWarningsErr != nil {
		return nil, f.PlanWarningsErr
	}
	return append([]PlanWarning(nil), f.PlanWarningsOut...), nil
}

// GetPVC 返回内存中的 PVC 状态；不存在或未 Bound 时返回稳定错误码。
func (f *FakeCluster) GetPVC(_ context.Context, namespace, claimName string) (PVCStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.getPVC(namespace, claimName)
}

// getPVC 供已持有锁的调用方复用。
func (f *FakeCluster) getPVC(namespace, claimName string) (PVCStatus, error) {
	if f.PVCErr != nil {
		return PVCStatus{}, f.PVCErr
	}
	phase, ok := f.PVCs[claimName]
	if !ok {
		return PVCStatus{}, NewError(ErrPVCNotFound, "PVC "+claimName+" 在 namespace "+namespace+" 中不存在，请先 kubectl apply PVC 再引用")
	}
	status := PVCStatus{ClaimName: claimName, Namespace: namespace, Phase: phase, Bound: phase == "Bound"}
	if !status.Bound {
		return status, NewError(ErrPVCNotBound, "PVC "+claimName+" 当前状态为 "+phase+"，必须为 Bound 才能部署")
	}
	return status, nil
}

func (f *FakeCluster) EnsureImagePullSecret(context.Context, string, string, RegistryAuth) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.EnsureSecretErr != nil {
		return f.EnsureSecretErr
	}
	f.SecretEnsured = true
	return nil
}

func (f *FakeCluster) Apply(_ context.Context, _ string, manifest []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ApplyErr != nil {
		return f.ApplyErr
	}
	f.AppliedCount++
	f.AppliedManifest = string(manifest)
	return nil
}

func (f *FakeCluster) DeleteManifest(_ context.Context, _ string, manifest []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.DeleteErr != nil {
		return f.DeleteErr
	}
	f.DeletedManifests = append(f.DeletedManifests, string(manifest))
	return nil
}

func (f *FakeCluster) WaitRollout(context.Context, string, string, time.Duration, time.Duration) (RolloutResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.RolloutQueue) > 0 {
		next := f.RolloutQueue[0]
		f.RolloutQueue = f.RolloutQueue[1:]
		return next.Result, next.Err
	}
	return f.Rollout, f.RolloutErr
}

func (f *FakeCluster) Pods(context.Context, string, string) ([]PodStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]PodStatus{}, f.PodsList...), nil
}

func (f *FakeCluster) Logs(context.Context, string, string, int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.LogsText, nil
}

func (f *FakeCluster) Inspect(_ context.Context, namespace, appName string) (WorkloadStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.InspectErr != nil {
		return WorkloadStatus{}, f.InspectErr
	}
	status := f.Status
	if status.Namespace == "" {
		status.Namespace = namespace
	}
	if status.AppName == "" {
		status.AppName = appName
	}
	if len(status.Pods) == 0 {
		status.Pods = append([]PodStatus{}, f.PodsList...)
	}
	return status, nil
}

func (f *FakeCluster) ReadLive(_ context.Context, namespace, appName string) (appspec.LiveState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ReadLiveErr != nil {
		return appspec.LiveState{}, f.ReadLiveErr
	}
	live := f.Live
	if live.Namespace == "" {
		live.Namespace = namespace
	}
	if live.AppName == "" {
		live.AppName = appName
	}
	return live, nil
}

func (f *FakeCluster) LiveManifest(_ context.Context, _ string, manifest []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LiveManifestCalls++
	if f.LiveManifestErr != nil {
		return "", f.LiveManifestErr
	}
	if f.LiveManifestText != "" {
		return f.LiveManifestText, nil
	}
	return string(manifest), nil
}

func (f *FakeCluster) PodLogs(_ context.Context, namespace, pod, container string, previous bool, _ int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.PodLogCalls = append(f.PodLogCalls, pod+"/"+container)
	if f.PodLogsErr != nil {
		return "", f.PodLogsErr
	}
	if f.PodLogsText != "" {
		return f.PodLogsText, nil
	}
	return f.LogsText, nil
}

func (f *FakeCluster) RunJob(_ context.Context, _ string, in JobInput) (JobResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.JobCalls = append(f.JobCalls, in)
	if f.JobErr != nil {
		res := f.JobResult
		if res.JobName == "" {
			res.JobName = in.Name
		}
		if res.Logs == "" {
			res.Logs = f.LogsText
		}
		return res, f.JobErr
	}
	res := f.JobResult
	if res.JobName == "" {
		res.JobName = in.Name
	}
	if res.Status == "" {
		res.Status = JobStatusSucceeded
	}
	if res.Logs == "" {
		res.Logs = f.LogsText
	}
	return res, nil
}
