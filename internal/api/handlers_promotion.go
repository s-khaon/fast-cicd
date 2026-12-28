// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type promoteRequest struct {
	FromDeploymentID string `json:"from_deployment_id"`
	Apply            bool   `json:"apply"`
	IngressHost      string `json:"ingress_host"`
}

type promotionResult struct {
	Plan              model.DeployPlan         `json:"plan"`
	Spec              model.DeploymentSpec     `json:"spec"`
	Manifest          string                   `json:"manifest"`
	Diff              string                   `json:"diff"`
	SourceDeployment  model.Deployment         `json:"source_deployment"`
	FromEnvironment   string                   `json:"from_environment"`
	Environment       string                   `json:"environment"`
	Deployment        model.Deployment         `json:"deployment"`
	Approval          *model.PromotionApproval `json:"approval,omitempty"`
	ApprovalRequired  bool                     `json:"approval_required,omitempty"`
	RequiredApprovals int                      `json:"required_approvals,omitempty"`
}

type promotionError struct {
	status  int
	code    string
	message string
	details []string
}

func (e *promotionError) Error() string { return e.message }

func promotionFail(status int, code, message string, details ...string) error {
	return &promotionError{status: status, code: code, message: message, details: details}
}

func promotionErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var pe *promotionError
	if errors.As(err, &pe) {
		msg := pe.message
		if len(pe.details) > 0 {
			msg += "：" + strings.Join(pe.details, "；")
		}
		return msg
	}
	var se *specFailure
	if errors.As(err, &se) {
		return se.message
	}
	var ke *kube.Error
	if errors.As(err, &ke) {
		return ke.Message
	}
	var srcErr *source.Error
	if errors.As(err, &srcErr) {
		return srcErr.Message
	}
	return err.Error()
}

func (s *Server) writePromotionError(w http.ResponseWriter, r *http.Request, err error) {
	var pe *promotionError
	if errors.As(err, &pe) {
		writeError(w, r, pe.status, pe.code, pe.message, pe.details...)
		return
	}
	var se *specFailure
	if errors.As(err, &se) {
		s.writeSpecError(w, r, err)
		return
	}
	var ke *kube.Error
	if errors.As(err, &ke) {
		s.writeKubeError(w, r, err)
		return
	}
	var srcErr *source.Error
	if errors.As(err, &srcErr) {
		s.writeSourceError(w, r, err)
		return
	}
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
		s.writeStoreError(w, r, err)
		return
	}
	s.log.Error("promote environment failed", "request_id", middleware.GetReqID(r.Context()), "error", err)
	writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
}

// promoteEnvironment 执行手动或自动环境晋级的核心流程：
// 复用来源部署的构建产物与镜像 digest，为目标环境重新生成 AppSpec → DeployPlan → 可选部署。
func (s *Server) promoteEnvironment(ctx context.Context, project model.Project, targetEnvName string, fromDeploymentID uuid.UUID, apply bool, ingressHost string, actor uuid.UUID) (promotionResult, error) {
	targetEnvName = strings.TrimSpace(targetEnvName)
	envs, err := s.store.ListProjectEnvironments(ctx, project.SpaceID, project.ID)
	if err != nil {
		return promotionResult{}, err
	}
	index := -1
	for i, env := range envs {
		if env.Name == targetEnvName {
			index = i
			break
		}
	}
	if index < 0 {
		return promotionResult{}, promotionFail(http.StatusNotFound, CodeNotFound, "环境不存在")
	}
	if index == 0 {
		return promotionResult{}, promotionFail(http.StatusBadRequest, CodeValidation, "第一个环境没有上一环境，无法晋级")
	}
	previousEnv, targetEnv := envs[index-1], envs[index]
	target, err := s.store.GetTarget(ctx, project.SpaceID, targetEnv.TargetID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return promotionResult{}, promotionFail(http.StatusUnprocessableEntity, "TARGET_NOT_FOUND", "环境 "+targetEnv.Name+" 绑定的 target 已不存在")
		}
		return promotionResult{}, err
	}

	var source model.Deployment
	if fromDeploymentID != uuid.Nil {
		deployment, err := s.store.GetDeployment(ctx, fromDeploymentID)
		if err != nil {
			return promotionResult{}, err
		}
		if deployment.ProjectID != project.ID {
			return promotionResult{}, promotionFail(http.StatusBadRequest, CodeValidation, "from_deployment_id 不属于当前项目")
		}
		if deployment.Status != model.DeploySucceeded {
			return promotionResult{}, promotionFail(http.StatusConflict, "SOURCE_DEPLOYMENT_NOT_READY", "只有上一环境成功的部署可以晋级")
		}
		matchesPrevious := deployment.Environment == previousEnv.Name ||
			(deployment.Environment == "" && deployment.TargetID == previousEnv.TargetID)
		if !matchesPrevious {
			return promotionResult{}, promotionFail(http.StatusConflict, "SOURCE_DEPLOYMENT_ENV_MISMATCH",
				"来源部署不属于上一环境 "+previousEnv.Name)
		}
		source = deployment
	} else {
		deployment, err := s.store.LatestSuccessfulDeploymentByEnvironment(ctx, project.ID, previousEnv.Name, previousEnv.TargetID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return promotionResult{}, promotionFail(http.StatusUnprocessableEntity, "PREVIOUS_ENV_NOT_READY",
					"上一环境（"+previousEnv.Name+"）还没有成功部署，无法晋级")
			}
			return promotionResult{}, err
		}
		source = deployment
	}

	sourceSpec, err := s.store.GetDeploymentSpec(ctx, source.SpecID)
	if err != nil {
		return promotionResult{}, err
	}
	artifact, err := s.store.GetImageArtifact(ctx, sourceSpec.ImageArtifactID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return promotionResult{}, promotionFail(http.StatusConflict, "SOURCE_ARTIFACT_MISSING", "来源构建的镜像产物已不存在，无法晋级")
		}
		return promotionResult{}, err
	}
	build, err := s.store.GetBuild(ctx, artifact.BuildID)
	if err != nil {
		return promotionResult{}, err
	}
	sc, err := s.store.GetSourceConnection(ctx, project.ID)
	if err != nil {
		return promotionResult{}, err
	}
	// 晋级按项目绑定的源码凭证读取上游构建快照，不要求操作者能直接使用该源码凭证。
	files, err := s.readSpecEvidence(ctx, project, sc, build, nil)
	if err != nil {
		return promotionResult{}, err
	}
	live := s.readLiveStateForSpec(ctx, project, target, true, nil)
	host := strings.TrimSpace(ingressHost)
	// 晋级是对目标环境的显式发布动作：未手填 host 时按目标 base_domain 生成并视为已确认。
	if host == "" && strings.TrimSpace(target.BaseDomain) != "" {
		host = projectAppName(project) + "." + strings.TrimSpace(target.BaseDomain)
	}
	gen, err := s.generateSpec(ctx, project, build, artifact, files, target, true,
		host, "", targetEnv.Name, actor, live)
	if err != nil {
		return promotionResult{}, err
	}
	if gen.Spec.Status != model.SpecPendingConfirm {
		details := issueDetails(gen.Validation.Issues)
		details = append([]string{"spec_id=" + gen.Spec.ID.String()}, details...)
		return promotionResult{}, promotionFail(http.StatusUnprocessableEntity, "SPEC_NEEDS_INPUT",
			"晋级生成的 AppSpec 需要人工补全后才能部署（已保存为待确认 spec）", details...)
	}
	var current appspec.AppSpec
	if err := json.Unmarshal(gen.Spec.AppSpecJSON, &current); err != nil {
		return promotionResult{}, promotionFail(http.StatusConflict, CodeValidation, "spec 无法解析，请重新生成")
	}
	plan, err := s.planForSpec(ctx, actor, gen.Spec, project, target, target.Namespace, current)
	if err != nil {
		return promotionResult{}, err
	}
	// 晋级等同于确认该环境的新 spec，使 plan 可被后续 /plans/{hash}/deploy 使用或直接执行。
	confirmed := gen.Spec
	confirmed.Status = model.SpecConfirmed
	validationJSON, _ := json.Marshal(gen.Validation)
	confirmed.ValidationJSON = validationJSON
	if _, err := s.store.UpdateDeploymentSpec(ctx, confirmed); err != nil {
		return promotionResult{}, err
	}
	s.transitionContext(ctx, project.SpaceID, "deployment_spec", confirmed.ID, actor, gen.Spec.Status, model.SpecConfirmed)

	result := promotionResult{
		Plan:              plan,
		Spec:              confirmed,
		Manifest:          plan.ManifestYAML,
		Diff:              plan.DiffYAML,
		SourceDeployment:  source,
		FromEnvironment:   previousEnv.Name,
		Environment:       targetEnv.Name,
		ApprovalRequired:  targetEnv.ApprovalRequired,
		RequiredApprovals: targetEnv.ApprovalCount,
	}
	if !apply {
		s.auditContext(ctx, actorPtr(actor), &project.SpaceID, "deployment.promote_plan", "deploy_plan", plan.PlanHash, "SUCCESS")
		return result, nil
	}
	if targetEnv.ApprovalRequired {
		var requestedBy *uuid.UUID
		if actor != uuid.Nil {
			id := actor
			requestedBy = &id
		}
		approval, err := s.requestEnvironmentApproval(ctx, project, targetEnv, confirmed, plan.ImageDigest,
			&source.ID, previousEnv.Name, requestedBy, actor)
		if err != nil {
			return promotionResult{}, err
		}
		// 审批通过后会生成新的 plan，当前预生成 plan 作废，避免未审批 bypass。
		if _, err := s.store.InvalidateOpenPlansForSpec(ctx, confirmed.ID, "awaiting_approval"); err != nil {
			s.log.Warn("approval: invalidate plans failed", "approval_id", approval.ID, "error", err)
		}
		result.Approval = &approval
		return result, nil
	}
	deployment, err := s.createDeploymentRecord(ctx, project, confirmed, plan, target, nil, nil, &source.ID, actor)
	if err != nil {
		return promotionResult{}, err
	}
	s.auditContext(ctx, actorPtr(actor), &project.SpaceID, "deployment.promote", "deployment", deployment.ID.String(), "SUCCESS")
	result.Deployment = deployment
	var execActor *uuid.UUID
	if actor != uuid.Nil {
		id := actor
		execActor = &id
	}
	if s.deployAsync {
		go s.executeDeployment(context.Background(), deployment, plan, confirmed, project, target, execActor, true)
		return result, nil
	}
	s.executeDeployment(ctx, deployment, plan, confirmed, project, target, execActor, true)
	if latest, err := s.store.GetDeployment(ctx, deployment.ID); err == nil {
		result.Deployment = latest
	}
	return result, nil
}

// handlePromoteEnvironment 把上一环境的最近一次成功部署（或指定来源部署）晋级到当前环境。
func (s *Server) handlePromoteEnvironment(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	envName := strings.TrimSpace(chi.URLParam(r, "name"))
	var req promoteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if err := s.checkSpaceAccess(r.Context(), sid, pid, envName, true, authz.DeploymentCreate); err != nil {
		s.writeAccessError(w, r, err, "deployment.promote", []string{authz.DeploymentCreate})
		return
	}
	actor := s.accountID(r.Context())
	if req.Apply {
		if accessErr := s.checkSpaceAccess(r.Context(), sid, pid, envName, true, authz.DeploymentConfirm); accessErr != nil {
			if errors.Is(accessErr, errAccessPermissionDenied) && agentTokenFrom(r.Context()) == nil {
				writePermissionForbidden(w, r, "deployment.promote", []string{authz.DeploymentConfirm}, "直接执行晋级需要 deployment.confirm 权限")
			} else {
				s.writeAccessError(w, r, accessErr, "deployment.promote", []string{authz.DeploymentConfirm})
			}
			return
		}
	}
	var fromDeploymentID uuid.UUID
	if raw := strings.TrimSpace(req.FromDeploymentID); raw != "" {
		did, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "from_deployment_id 不是合法 UUID")
			return
		}
		fromDeploymentID = did
	}
	result, err := s.promoteEnvironment(r.Context(), project, envName, fromDeploymentID, req.Apply, req.IngressHost, actor)
	if err != nil {
		s.writePromotionError(w, r, err)
		return
	}
	if !req.Apply {
		writeJSON(w, http.StatusCreated, map[string]any{
			"plan":               result.Plan,
			"spec":               maskDeploymentSpec(result.Spec),
			"manifest":           result.Manifest,
			"diff":               result.Diff,
			"state":              appspec.EvaluatePlan(s.now(), result.Plan.ExpiresAt, result.Plan.InvalidatedAt, result.Plan.UsedAt),
			"source_deployment":  result.SourceDeployment,
			"from_environment":   result.FromEnvironment,
			"environment":        result.Environment,
			"approval_required":  result.ApprovalRequired,
			"required_approvals": result.RequiredApprovals,
			"require_confirm":    true,
		})
		return
	}
	if result.Approval != nil {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":             "pending_approval",
			"approval":           result.Approval,
			"plan":               result.Plan,
			"spec":               maskDeploymentSpec(result.Spec),
			"manifest":           result.Manifest,
			"diff":               result.Diff,
			"source_deployment":  result.SourceDeployment,
			"from_environment":   result.FromEnvironment,
			"environment":        result.Environment,
			"approval_required":  true,
			"required_approvals": result.Approval.RequiredApprovals,
		})
		return
	}
	if s.deployAsync {
		writeJSON(w, http.StatusAccepted, map[string]any{
			"deployment":        result.Deployment,
			"plan":              result.Plan,
			"source_deployment": result.SourceDeployment,
			"from_environment":  result.FromEnvironment,
			"environment":       result.Environment,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deployment":        result.Deployment,
		"plan":              result.Plan,
		"source_deployment": result.SourceDeployment,
		"from_environment":  result.FromEnvironment,
		"environment":       result.Environment,
	})
}

// maybeAutoPromote 在当前环境部署成功后，若该环境开启 auto_promote 且存在下一环境，则自动晋级。
func (s *Server) maybeAutoPromote(ctx context.Context, deployment model.Deployment) {
	if deployment.Status != model.DeploySucceeded || deployment.RollbackOf != nil {
		return
	}
	project, err := s.store.GetProject(ctx, deployment.SpaceID, deployment.ProjectID)
	if err != nil {
		s.log.Warn("auto promote: load project failed", "deployment_id", deployment.ID, "error", err)
		return
	}
	envs, err := s.store.ListProjectEnvironments(ctx, deployment.SpaceID, deployment.ProjectID)
	if err != nil || len(envs) < 2 {
		if err != nil {
			s.log.Warn("auto promote: list environments failed", "deployment_id", deployment.ID, "error", err)
		}
		return
	}
	index := -1
	for i, env := range envs {
		if env.Name == deployment.Environment || (deployment.Environment == "" && env.TargetID == deployment.TargetID) {
			index = i
			break
		}
	}
	if index < 0 || index >= len(envs)-1 || !envs[index].AutoPromote {
		return
	}
	targetEnv := envs[index+1].Name
	if s.deployAsync {
		go s.runAutoPromotion(context.Background(), project, deployment, targetEnv)
		return
	}
	s.runAutoPromotion(ctx, project, deployment, targetEnv)
}

func (s *Server) runAutoPromotion(parent context.Context, project model.Project, source model.Deployment, targetEnv string) {
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(parent), autoDeployTimeout)
	defer cancel()
	claimed, err := s.store.ClaimAutoPromotion(runCtx, source.ID)
	if err != nil {
		s.log.Error("auto promote: claim failed", "deployment_id", source.ID, "error", err)
		return
	}
	if !claimed {
		return
	}
	fromEnv := firstNonEmptyString(source.Environment, "默认")
	s.addDeployEvent(runCtx, source.ID, "AUTO_PROMOTE", fmt.Sprintf("环境 %s 开启自动晋级，开始晋级到 %s", fromEnv, targetEnv))
	result, err := s.promoteEnvironment(runCtx, project, targetEnv, source.ID, true, "", uuid.Nil)
	if err != nil {
		s.addDeployEvent(runCtx, source.ID, "AUTO_PROMOTE", "自动晋级失败："+promotionErrorMessage(err))
		s.auditContext(runCtx, nil, &source.SpaceID, "deployment.auto_promote", "deployment", source.ID.String(), "FAILURE")
		return
	}
	if result.Approval != nil {
		s.addDeployEvent(runCtx, source.ID, "AUTO_PROMOTE",
			fmt.Sprintf("自动晋级已提交审批：%s → %s（审批 %s，需要 %d 人同意）", fromEnv, targetEnv, result.Approval.ID, result.Approval.RequiredApprovals))
		s.auditContext(runCtx, nil, &source.SpaceID, "deployment.auto_promote", "deployment", source.ID.String(), "SUCCESS")
		return
	}
	s.addDeployEvent(runCtx, source.ID, "AUTO_PROMOTE",
		fmt.Sprintf("自动晋级已触发：%s → %s，部署 %s（revision %d）", fromEnv, targetEnv, result.Deployment.ID, result.Deployment.Revision))
	s.auditContext(runCtx, nil, &source.SpaceID, "deployment.auto_promote", "deployment", source.ID.String(), "SUCCESS")
}
