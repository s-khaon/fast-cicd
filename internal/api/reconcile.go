// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"os"
	"time"

	"github.com/google/uuid"
)

// deploymentLeaseStore 由 PostgreSQL 实现；内存 fake 跳过部署租约。
type deploymentLeaseStore interface {
	StartDeploymentLease(ctx context.Context, deploymentID uuid.UUID, owner string, lease time.Duration) error
	RenewDeploymentLease(ctx context.Context, deploymentID uuid.UUID, owner string, lease time.Duration) (bool, error)
	RecoverExpiredDeployments(ctx context.Context) (int64, error)
}

const (
	deploymentLeaseDuration = 2 * time.Minute
	deploymentLeaseRenew    = 30 * time.Second
)

func instanceIdentity() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "control-plane"
	}
	return host + "-" + uuid.NewString()[:8]
}

// StartDeploymentReconciler 在控制面启动时立即回收残留 DEPLOYING，并周期性兜底。
// 多副本同时执行是安全的：SQL 条件更新保证只有租约过期的记录被标记失败。
func (s *Server) StartDeploymentReconciler(ctx context.Context) {
	store, ok := s.store.(deploymentLeaseStore)
	if !ok {
		return
	}
	go func() {
		s.recoverStaleDeployments(ctx, store)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.recoverStaleDeployments(ctx, store)
			}
		}
	}()
}

func (s *Server) recoverStaleDeployments(ctx context.Context, store deploymentLeaseStore) {
	cycleCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	n, err := store.RecoverExpiredDeployments(cycleCtx)
	if err != nil {
		if s.log != nil {
			s.log.Warn("recover stale deployments failed", "error", err)
		}
		return
	}
	if n > 0 && s.log != nil {
		s.log.Warn("stale deployments marked failed", "count", n, "error_code", "DEPLOY_INTERRUPTED")
	}
}

// buildRecoveryStore 由 PostgreSQL 实现；内存 fake 跳过构建租约回收。
type buildRecoveryStore interface {
	RecoverExpiredBuilds(ctx context.Context) (failed, requeued int64, err error)
}

// StartBuildReconciler 在控制面启动时立即回收过期构建，并周期性兜底：
// 重试耗尽/已取消的构建收敛为 FAILED，其余回到 QUEUED 等待重新领取。
func (s *Server) StartBuildReconciler(ctx context.Context) {
	store, ok := s.store.(buildRecoveryStore)
	if !ok {
		return
	}
	go func() {
		s.recoverStaleBuilds(ctx, store)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.recoverStaleBuilds(ctx, store)
			}
		}
	}()
}

func (s *Server) recoverStaleBuilds(ctx context.Context, store buildRecoveryStore) {
	cycleCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	failed, requeued, err := store.RecoverExpiredBuilds(cycleCtx)
	if err != nil {
		if s.log != nil {
			s.log.Warn("recover stale builds failed", "error", err)
		}
		return
	}
	if (failed > 0 || requeued > 0) && s.log != nil {
		s.log.Warn("stale builds recovered", "failed", failed, "requeued", requeued)
	}
}

// renewDeploymentLease 在部署执行期间续约；租约丢失时取消本次执行，避免与回收后的重试并发写集群。
func (s *Server) renewDeploymentLease(ctx context.Context, store deploymentLeaseStore, deploymentID uuid.UUID, cancel context.CancelFunc, done <-chan struct{}) {
	ticker := time.NewTicker(deploymentLeaseRenew)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			renewCtx, renewCancel := context.WithTimeout(context.Background(), 5*time.Second)
			ok, err := store.RenewDeploymentLease(renewCtx, deploymentID, s.instanceID, deploymentLeaseDuration)
			renewCancel()
			if err != nil {
				if s.log != nil {
					s.log.Warn("renew deployment lease failed", "deployment_id", deploymentID, "error", err)
				}
				continue
			}
			if !ok {
				if s.log != nil {
					s.log.Warn("deployment lease lost, canceling execution", "deployment_id", deploymentID)
				}
				cancel()
				return
			}
		}
	}
}
