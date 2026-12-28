// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// approvalEnvironmentFor 解析部署目标对应的环境配置。
// environment 非空时按环境名匹配；为空时按 target_id 匹配已配置环境（用于旧流程）。
func (s *Server) approvalEnvironmentFor(ctx context.Context, project model.Project, environment string, targetID uuid.UUID) (model.ProjectEnvironment, bool, error) {
	envs, err := s.projectEnvironments(ctx, project)
	if err != nil {
		return model.ProjectEnvironment{}, false, err
	}
	environment = strings.TrimSpace(environment)
	for _, env := range envs {
		if environment != "" {
			if env.Name == environment {
				return env, true, nil
			}
			continue
		}
		if env.TargetID == targetID {
			return env, true, nil
		}
	}
	return model.ProjectEnvironment{}, false, nil
}

// requestEnvironmentApproval 为受审批保护的环境创建（或复用）待审批请求。
func (s *Server) requestEnvironmentApproval(ctx context.Context, project model.Project, env model.ProjectEnvironment, spec model.DeploymentSpec, imageDigest string, sourceDeploymentID *uuid.UUID, fromEnvironment string, requestedBy *uuid.UUID, actor uuid.UUID) (model.PromotionApproval, error) {
	required := env.ApprovalCount
	if required < 1 {
		required = 1
	}
	ttlMinutes := env.ApprovalTTLMinutes
	if ttlMinutes < 5 {
		ttlMinutes = defaultApprovalTTLMinutes
	}
	requestedByToken := (*uuid.UUID)(nil)
	if token := agentTokenFrom(ctx); token != nil {
		// Agent 发起的审批不记录为某个人类用户，避免误触发“发起人不能审批自己”；
		// 人类创建人可以审批 Agent 发起的请求。
		requestedBy = nil
		id := token.ID
		requestedByToken = &id
	}
	created, err := s.store.CreatePromotionApproval(ctx, model.PromotionApproval{
		ID:                 uuid.New(),
		SpaceID:            project.SpaceID,
		ProjectID:          project.ID,
		SourceDeploymentID: sourceDeploymentID,
		FromEnvironment:    fromEnvironment,
		TargetEnvironment:  env.Name,
		TargetID:           env.TargetID,
		SpecID:             spec.ID,
		ImageDigest:        imageDigest,
		RequiredApprovals:  required,
		Status:             model.ApprovalPending,
		RequestedBy:        requestedBy,
		RequestedByTokenID: requestedByToken,
		ExpiresAt:          s.now().Add(time.Duration(ttlMinutes) * time.Minute),
	})
	if err != nil {
		return model.PromotionApproval{}, err
	}
	s.auditContext(ctx, actorPtr(actor), &project.SpaceID, "deployment.approval.request", "environment_approval", created.ID.String(), "SUCCESS")
	s.notifyApproval(created, model.NotifyEventApprovalRequest, "环境审批待处理", "")
	return created, nil
}

type approvalExecution struct {
	Approval   model.PromotionApproval
	Deployment model.Deployment
	Plan       model.DeployPlan
}

// executeApprovedApproval 在审批通过后按当前环境配置重新生成 plan 并创建部署。
func (s *Server) executeApprovedApproval(ctx context.Context, project model.Project, approval model.PromotionApproval, actor model.User) (approvalExecution, error) {
	envs, err := s.store.ListProjectEnvironments(ctx, project.SpaceID, project.ID)
	if err != nil {
		return approvalExecution{}, err
	}
	index := -1
	for i, env := range envs {
		if env.Name == approval.TargetEnvironment {
			index = i
			break
		}
	}
	if index < 0 {
		return approvalExecution{}, promotionFail(http.StatusConflict, "TARGET_ENVIRONMENT_GONE", "目标环境 "+approval.TargetEnvironment+" 已不存在，请重新发起部署/晋级")
	}
	env := envs[index]
	if env.TargetID != approval.TargetID {
		return approvalExecution{}, promotionFail(http.StatusConflict, "TARGET_ENVIRONMENT_CHANGED", "目标环境 "+env.Name+" 的绑定 target 已变更，请重新发起部署/晋级")
	}
	target, err := s.store.GetTarget(ctx, project.SpaceID, env.TargetID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return approvalExecution{}, promotionFail(http.StatusConflict, "TARGET_ENVIRONMENT_GONE", "目标环境的 target 已不存在")
		}
		return approvalExecution{}, err
	}
	spec, err := s.store.GetDeploymentSpec(ctx, approval.SpecID)
	if err != nil {
		return approvalExecution{}, err
	}
	if spec.Status == model.SpecPendingConfirm {
		// 自动发布/通知审批通过后，把待确认的 spec 正式标记为已确认。
		spec.Status = model.SpecConfirmed
		updatedSpec, err := s.store.UpdateDeploymentSpec(ctx, spec)
		if err != nil {
			return approvalExecution{}, err
		}
		spec = updatedSpec
		s.transitionContext(ctx, project.SpaceID, "deployment_spec", spec.ID, actor.ID, model.SpecPendingConfirm, model.SpecConfirmed)
	}
	var current appspec.AppSpec
	if err := json.Unmarshal(spec.AppSpecJSON, &current); err != nil {
		return approvalExecution{}, promotionFail(http.StatusConflict, CodeValidation, "spec 无法解析，请重新生成")
	}
	plan, err := s.planForSpec(ctx, actor.ID, spec, project, target, target.Namespace, current)
	if err != nil {
		return approvalExecution{}, err
	}
	deployment, err := s.createDeploymentRecord(ctx, project, spec, plan, target, nil, nil, approval.SourceDeploymentID, actor.ID)
	if err != nil {
		return approvalExecution{}, err
	}
	s.auditContext(ctx, &actor.ID, &project.SpaceID, "deployment.approval.execute", "deployment", deployment.ID.String(), "SUCCESS")
	updatedApproval, err := s.store.SetPromotionApprovalExecution(ctx, approval.ID, &deployment.ID, "", s.now())
	if err != nil {
		s.log.Warn("approval: record deployment failed", "approval_id", approval.ID, "deployment_id", deployment.ID, "error", err)
		updatedApproval = approval
		updatedApproval.DeploymentID = &deployment.ID
	}
	result := approvalExecution{Approval: updatedApproval, Deployment: deployment, Plan: plan}
	if s.deployAsync {
		go s.executeDeployment(context.Background(), deployment, plan, spec, project, target, &actor.ID, true)
		return result, nil
	}
	s.executeDeployment(ctx, deployment, plan, spec, project, target, &actor.ID, true)
	if latest, err := s.store.GetDeployment(ctx, deployment.ID); err == nil {
		result.Deployment = latest
	}
	return result, nil
}

func (s *Server) writeApprovalError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrApprovalNotPending):
		writeError(w, r, http.StatusConflict, "APPROVAL_NOT_PENDING", "审批请求已处理，不能重复操作")
	case errors.Is(err, store.ErrApprovalSelfVote):
		writeError(w, r, http.StatusForbidden, "APPROVAL_SELF_VOTE_FORBIDDEN", "发起人不能审批自己的请求")
	case errors.Is(err, store.ErrApprovalAlreadyVoted):
		writeError(w, r, http.StatusConflict, "APPROVAL_ALREADY_VOTED", "你已经提交过审批意见")
	case errors.Is(err, store.ErrApprovalRemindCool):
		writeError(w, r, http.StatusTooManyRequests, "APPROVAL_REMIND_COOLDOWN", "审批催办过于频繁，请 5 分钟后再试")
	default:
		s.writePromotionError(w, r, err)
	}
}

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	status := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	if status != "" && status != model.ApprovalPending && status != model.ApprovalApproved &&
		status != model.ApprovalRejected && status != model.ApprovalCanceled && status != model.ApprovalExpired {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "status 必须是 PENDING/APPROVED/REJECTED/CANCELED/EXPIRED")
		return
	}
	items, err := s.store.ListPromotionApprovals(r.Context(), sid, pid, status, 30)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if token := agentTokenFrom(r.Context()); token != nil {
		filtered := make([]model.PromotionApproval, 0, len(items))
		for _, item := range items {
			// Agent 只能查看自身发起的审批，且受环境约束。
			if item.RequestedByTokenID == nil || *item.RequestedByTokenID != token.ID {
				continue
			}
			if len(token.EnvironmentNames) > 0 && !tokenAllowsEnv(token, item.TargetEnvironment) {
				continue
			}
			filtered = append(filtered, item)
		}
		items = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type approvalDecisionRequest struct {
	Comment string `json:"comment"`
}

func (s *Server) handleApproveApproval(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	aid, ok := pathUUID(w, r, "aid", "资源不存在")
	if !ok {
		return
	}
	var req approvalDecisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Comment) > 500 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "审批意见不能超过 500 个字符")
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	user := userFrom(r.Context())
	updated, err := s.store.VotePromotionApproval(r.Context(), aid, user.ID, user.Email, user.DisplayName,
		model.ApprovalVoteApprove, strings.TrimSpace(req.Comment), s.now())
	if err != nil {
		s.writeApprovalError(w, r, err)
		return
	}
	s.audit(r, &sid, "deployment.approval.approve", "environment_approval", aid.String(), "SUCCESS")
	if updated.Status != model.ApprovalApproved {
		writeJSON(w, http.StatusOK, map[string]any{"status": updated.Status, "approval": updated})
		return
	}
	executed, err := s.executeApprovedApproval(r.Context(), project, updated, *user)
	if err != nil {
		msg := promotionErrorMessage(err)
		_, _ = s.store.SetPromotionApprovalExecution(r.Context(), updated.ID, nil, msg, s.now())
		s.audit(r, &sid, "deployment.approval.execute", "environment_approval", aid.String(), "FAILURE")
		s.notifyApproval(updated, model.NotifyEventApprovalApprove, "环境审批已通过",
			"审批已通过，但执行部署失败："+msg)
		s.writeApprovalError(w, r, err)
		return
	}
	s.notifyApproval(executed.Approval, model.NotifyEventApprovalApprove, "环境审批已通过",
		fmt.Sprintf("部署已创建：revision %d（%s）", executed.Deployment.Revision, shortID(executed.Deployment.ID.String())))
	code := http.StatusOK
	if s.deployAsync {
		code = http.StatusAccepted
	}
	writeJSON(w, code, map[string]any{
		"status":     "approved",
		"approval":   executed.Approval,
		"deployment": executed.Deployment,
		"plan":       executed.Plan,
	})
}

const approvalRemindCooldown = 5 * time.Minute

// handleRemindApproval 催办待审批请求：推送 approval.reminded 通知并记录审计；
// 同一审批请求 5 分钟内只能催办一次，过期/已处理请求不可催办。
func (s *Server) handleRemindApproval(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	aid, ok := pathUUID(w, r, "aid", "资源不存在")
	if !ok {
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	user := userFrom(r.Context())
	updated, err := s.store.RemindPromotionApproval(r.Context(), sid, pid, aid, s.now(), approvalRemindCooldown)
	if err != nil {
		s.writeApprovalError(w, r, err)
		return
	}
	s.audit(r, &sid, "deployment.approval.remind", "environment_approval", aid.String(), "SUCCESS")
	s.notifyApproval(updated, model.NotifyEventApprovalReminded, "环境审批催办",
		fmt.Sprintf("催办人：%s · 第 %d 次催办", fallbackText(user.DisplayName, user.Email), updated.ReminderCount))
	writeJSON(w, http.StatusOK, map[string]any{"status": "reminded", "approval": updated})
}

func (s *Server) handleRejectApproval(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	aid, ok := pathUUID(w, r, "aid", "资源不存在")
	if !ok {
		return
	}
	var req approvalDecisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Comment) > 500 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "审批意见不能超过 500 个字符")
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	user := userFrom(r.Context())
	updated, err := s.store.VotePromotionApproval(r.Context(), aid, user.ID, user.Email, user.DisplayName,
		model.ApprovalVoteReject, strings.TrimSpace(req.Comment), s.now())
	if err != nil {
		s.writeApprovalError(w, r, err)
		return
	}
	s.audit(r, &sid, "deployment.approval.reject", "environment_approval", aid.String(), "SUCCESS")
	s.notifyApproval(updated, model.NotifyEventApprovalReject, "环境审批被拒绝", "")
	writeJSON(w, http.StatusOK, map[string]any{"status": updated.Status, "approval": updated})
}

func (s *Server) handleCancelApproval(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	aid, ok := pathUUID(w, r, "aid", "资源不存在")
	if !ok {
		return
	}
	var req approvalDecisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if token := agentTokenFrom(r.Context()); token != nil {
		approval, err := s.store.GetPromotionApproval(r.Context(), sid, pid, aid)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if len(token.EnvironmentNames) > 0 && !tokenAllowsEnv(token, approval.TargetEnvironment) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		if approval.RequestedByTokenID == nil || *approval.RequestedByTokenID != token.ID {
			writeError(w, r, http.StatusForbidden, CodeForbidden, "只能取消当前 Token 发起的审批请求")
			return
		}
	}
	updated, err := s.store.CancelPromotionApproval(r.Context(), sid, pid, aid, strings.TrimSpace(req.Comment), s.now())
	if err != nil {
		s.writeApprovalError(w, r, err)
		return
	}
	s.audit(r, &sid, "deployment.approval.cancel", "environment_approval", aid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"status": updated.Status, "approval": updated})
}

func (s *Server) handleExecuteApproval(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	aid, ok := pathUUID(w, r, "aid", "资源不存在")
	if !ok {
		return
	}
	var req approvalDecisionRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	approval, err := s.store.GetPromotionApproval(r.Context(), sid, pid, aid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if approval.Status != model.ApprovalApproved {
		writeError(w, r, http.StatusConflict, "APPROVAL_NOT_APPROVED", "只有已通过的审批请求可以执行部署")
		return
	}
	if approval.DeploymentID != nil {
		writeError(w, r, http.StatusConflict, "APPROVAL_ALREADY_EXECUTED", "该审批请求已经执行过部署")
		return
	}
	user := userFrom(r.Context())
	executed, err := s.executeApprovedApproval(r.Context(), project, approval, *user)
	if err != nil {
		msg := promotionErrorMessage(err)
		_, _ = s.store.SetPromotionApprovalExecution(r.Context(), approval.ID, nil, msg, s.now())
		s.audit(r, &sid, "deployment.approval.execute", "environment_approval", aid.String(), "FAILURE")
		s.writeApprovalError(w, r, err)
		return
	}
	code := http.StatusOK
	if s.deployAsync {
		code = http.StatusAccepted
	}
	writeJSON(w, code, map[string]any{
		"status":     "approved",
		"approval":   executed.Approval,
		"deployment": executed.Deployment,
		"plan":       executed.Plan,
	})
}
