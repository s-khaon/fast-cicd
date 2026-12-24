// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

// approvalExpiryStore 由 PostgreSQL 实现；多副本通过条件 UPDATE 抢占过期处理权。
type approvalExpiryStore interface {
	ExpirePromotionApprovals(ctx context.Context, now time.Time) ([]model.PromotionApproval, error)
	ClaimPromotionApprovalReminders(ctx context.Context, now time.Time) ([]model.PromotionApproval, error)
}

// StartApprovalExpiryScheduler 启动时执行一次并把到期的待审批请求标记为 EXPIRED，
// 同时给即将过期的待审批发一次提醒；之后每分钟扫描一次。
func (s *Server) StartApprovalExpiryScheduler(ctx context.Context) {
	if _, ok := s.store.(approvalExpiryStore); !ok {
		return
	}
	go func() {
		s.expireApprovals(ctx)
		s.remindApproachingApprovals(ctx)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.expireApprovals(ctx)
				s.remindApproachingApprovals(ctx)
			}
		}
	}()
}

func (s *Server) expireApprovals(ctx context.Context) []model.PromotionApproval {
	store, ok := s.store.(approvalExpiryStore)
	if !ok {
		return nil
	}
	expired, err := store.ExpirePromotionApprovals(ctx, s.now())
	if err != nil {
		if s.log != nil {
			s.log.Warn("approval expiry scan failed", "error", err)
		}
		return nil
	}
	for _, approval := range expired {
		s.auditContext(ctx, nil, &approval.SpaceID, "deployment.approval.expire", "environment_approval", approval.ID.String(), "SUCCESS")
		s.notifyApproval(approval, model.NotifyEventApprovalExpired, "环境审批已过期",
			"超过有效期自动过期，请重新发起部署/晋级")
	}
	return expired
}

// remindApproachingApprovals 领取即将过期的待审批请求并推送一次 approval.reminded 提醒。
func (s *Server) remindApproachingApprovals(ctx context.Context) []model.PromotionApproval {
	store, ok := s.store.(approvalExpiryStore)
	if !ok {
		return nil
	}
	due, err := store.ClaimPromotionApprovalReminders(ctx, s.now())
	if err != nil {
		if s.log != nil {
			s.log.Warn("approval expiry reminder scan failed", "error", err)
		}
		return nil
	}
	for _, approval := range due {
		s.auditContext(ctx, nil, &approval.SpaceID, "deployment.approval.remind_auto", "environment_approval", approval.ID.String(), "SUCCESS")
		s.notifyApproval(approval, model.NotifyEventApprovalReminded, "环境审批即将过期",
			"剩余有效期不足，请尽快审批；超过有效期将自动过期")
	}
	return due
}
