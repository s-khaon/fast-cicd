// SPDX-License-Identifier: Apache-2.0

package deploy

import (
	"context"
	"sync"
	"time"
)

// FakeCluster 是确定性的内存集群实现，用于 API 集成测试与 dry-run 演示。
// 它从不访问网络，也不会保存任何凭证。
type FakeCluster struct {
	mu sync.Mutex

	PreflightErr    error
	EnsureSecretErr error
	ApplyErr        error
	Rollout         RolloutResult
	RolloutErr      error
	PodsList        []PodStatus
	LogsText        string

	// RolloutQueue 按顺序返回 rollout 结果/错误，队列为空时使用 Rollout/RolloutErr。
	RolloutQueue []FakeRollout

	AppliedManifest string
	AppliedCount    int
	SecretEnsured   bool
	PreflightCalls  int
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

func (f *FakeCluster) Preflight(context.Context, PreflightInput) (PreflightResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.PreflightCalls++
	if f.PreflightErr != nil {
		return PreflightResult{}, f.PreflightErr
	}
	return PreflightResult{NamespaceExists: true}, nil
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
