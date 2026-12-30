// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type deployPlanRequest struct {
	RollbackOf string `json:"rollback_of"`
}

type rollbackRequest struct {
	Apply bool `json:"apply"`
	// TargetRevision 指定回滚到的历史成功 revision；0 表示默认回退到上一成功 revision。
	TargetRevision int `json:"target_revision"`
}

type deployHealth struct {
	Pods      []deploy.PodStatus     `json:"pods,omitempty"`
	Message   string                 `json:"message,omitempty"`
	AccessURL string                 `json:"access_url,omitempty"`
	DryRun    bool                   `json:"dry_run,omitempty"`
	Preflight deploy.PreflightResult `json:"preflight,omitempty"`
}

func (s *Server) handleDeployPlan(w http.ResponseWriter, r *http.Request) {
	plan, spec, project, ok := s.authorizePlan(w, r, authz.DeploymentCreate, "deployment.create")
	if !ok {
		return
	}
	var req deployPlanRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := appspec.VerifyPlan(s.now(), plan.ExpiresAt, plan.InvalidatedAt, plan.UsedAt); err != nil {
		var pe *appspec.PlanError
		if errors.As(err, &pe) {
			status := http.StatusConflict
			if pe.Code == appspec.CodePlanExpired {
				status = http.StatusGone
			}
			writeError(w, r, status, pe.Code, pe.Message)
			return
		}
		writeError(w, r, http.StatusConflict, "PLAN_UNUSABLE", "plan 不可用")
		return
	}
	if plan.AppSpecHash != spec.AppSpecHash {
		writeError(w, r, http.StatusConflict, "PLAN_MISMATCH", "plan 与当前 spec 不一致，请重新确认")
		return
	}
	target, err := s.store.GetTarget(r.Context(), plan.SpaceID, plan.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if plan.Environment != "" {
		envTarget, hasEnv, _, envErr := s.resolveProjectTarget(r.Context(), project, plan.Environment)
		if envErr != nil && !errors.Is(envErr, errEnvironmentNotFound) {
			s.writeStoreError(w, r, envErr)
			return
		}
		if !hasEnv || envTarget.ID != target.ID {
			writeError(w, r, http.StatusConflict, "TARGET_MISMATCH", "plan 的环境与项目当前环境绑定不一致")
			return
		}
	} else if project.TargetID == nil || *project.TargetID != target.ID {
		writeError(w, r, http.StatusConflict, "TARGET_MISMATCH", "plan 的 target 与项目当前绑定不一致")
		return
	}
	if plan.ImageDigest == "" || plan.ManifestYAML == "" {
		writeError(w, r, http.StatusConflict, "PLAN_INCOMPLETE", "plan 缺少镜像 digest 或渲染清单")
		return
	}
	// 受审批保护的环境：不直接部署，创建（或复用）待审批请求后返回；审批通过后重新生成 plan 并部署。
	if env, hasEnv, envErr := s.approvalEnvironmentFor(r.Context(), project, plan.Environment, target.ID); envErr != nil {
		s.writeStoreError(w, r, envErr)
		return
	} else if hasEnv && env.ApprovalRequired {
		uid := s.accountID(r.Context())
		approval, err := s.requestEnvironmentApproval(r.Context(), project, env, spec, plan.ImageDigest, nil, "", &uid, uid)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":             "pending_approval",
			"approval":           approval,
			"plan":               plan,
			"required_approvals": approval.RequiredApprovals,
		})
		return
	}
	var rollbackOf *uuid.UUID
	if v := strings.TrimSpace(req.RollbackOf); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "rollback_of 不是合法 UUID")
			return
		}
		origin, err := s.store.GetDeployment(r.Context(), id)
		if err != nil || origin.ProjectID != project.ID {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "rollback_of 不属于当前项目")
			return
		}
		rollbackOf = &id
	}
	// plan 的占用与 revision 计算在 store 的 (target, namespace) 锁内原子完成。
	actor := s.accountID(r.Context())
	deployment, err := s.createDeploymentRecord(r.Context(), project, spec, plan, target, rollbackOf, nil, nil, actor)
	if err != nil {
		s.writeDeployError(w, r, err)
		return
	}
	s.audit(r, &deployment.SpaceID, "deployment.create", "deployment", deployment.ID.String(), "SUCCESS")
	if s.deployAsync {
		go s.executeDeployment(context.Background(), deployment, plan, spec, project, target, &actor, true)
		writeJSON(w, http.StatusAccepted, map[string]any{"deployment": deployment, "plan": plan})
		return
	}
	s.executeDeployment(r.Context(), deployment, plan, spec, project, target, &actor, true)
	if latest, err := s.store.GetDeployment(r.Context(), deployment.ID); err == nil {
		deployment = latest
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployment": deployment, "plan": plan})
}

// errAppNameMismatch 表示 spec 中的应用名与项目应用名不一致（历史数据或绕过 PATCH 的写入）。
var errAppNameMismatch = errors.New("spec 应用名与项目应用名不一致")

func (s *Server) createDeploymentRecord(ctx context.Context, project model.Project, spec model.DeploymentSpec, plan model.DeployPlan, target model.Target, rollbackOf, triggerBuild, promotedFrom *uuid.UUID, actor uuid.UUID) (model.Deployment, error) {
	appName := projectAppName(project)
	if specApp := appNameFromSpec(spec.AppSpecJSON); specApp != "" && specApp != appName {
		return model.Deployment{}, fmt.Errorf("%w: spec=%s project=%s", errAppNameMismatch, specApp, appName)
	}
	deployment, err := s.store.CreateDeploymentFromPlan(ctx, model.Deployment{
		SpaceID:      plan.SpaceID,
		ProjectID:    project.ID,
		SpecID:       spec.ID,
		PlanID:       plan.ID,
		PlanHash:     plan.PlanHash,
		TargetID:     target.ID,
		Environment:  plan.Environment,
		Namespace:    plan.Namespace,
		AppName:      appName,
		ImageDigest:  plan.ImageDigest,
		Status:       model.DeployQueued,
		AppSpecJSON:  spec.AppSpecJSON,
		ManifestYAML: plan.ManifestYAML,
		HealthResult: json.RawMessage(`{}`),
		RollbackOf:   rollbackOf,
		// TriggerBuildID 记录自动发布的来源构建，便于在部署详情追溯。
		TriggerBuildID: triggerBuild,
		PromotedFrom:   promotedFrom,
	})
	if err != nil {
		return model.Deployment{}, err
	}
	var transitionActor *uuid.UUID
	if actor != uuid.Nil {
		transitionActor = &actor
	}
	_ = s.store.InsertStateTransition(ctx, model.StateTransition{
		SpaceID: &deployment.SpaceID, ResourceType: "deployment", ResourceID: deployment.ID,
		FromState: "", ToState: model.DeployQueued, ActorID: transitionActor,
	})
	return deployment, nil
}

func (s *Server) executeDeployment(ctx context.Context, deployment model.Deployment, plan model.DeployPlan, spec model.DeploymentSpec, project model.Project, target model.Target, actor *uuid.UUID, allowAutoRollback bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.log.Error("deployment panic", "deployment_id", deployment.ID, "error", fmt.Sprint(recovered))
			_, _ = s.store.UpdateDeploymentStatus(context.Background(), deployment.ID, model.DeployDeploying,
				model.DeployFailed, deploy.ErrApplyFailed, "部署执行异常终止", nil, false, true)
		}
	}()
	timeout := s.deployTimeoutFor(ctx)
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()

	current, err := s.store.UpdateDeploymentStatus(runCtx, deployment.ID, model.DeployQueued, model.DeployDeploying, "", "", nil, true, false)
	if err != nil {
		s.log.Error("start deployment failed", "deployment_id", deployment.ID, "error", err)
		return
	}
	s.deploymentTransition(runCtx, current, "", model.DeployDeploying, actor)
	if leaseStore, ok := s.store.(deploymentLeaseStore); ok {
		if err := leaseStore.StartDeploymentLease(runCtx, current.ID, s.instanceID, deploymentLeaseDuration); err != nil {
			s.log.Warn("start deployment lease failed", "deployment_id", current.ID, "error", err)
		} else {
			leaseDone := make(chan struct{})
			defer close(leaseDone)
			go s.renewDeploymentLease(runCtx, leaseStore, current.ID, cancel, leaseDone)
		}
	}
	s.addDeployEvent(runCtx, current.ID, "PREFLIGHT", "开始部署预检")

	if s.deployDryRun {
		health := deployHealth{Message: "dry-run：未访问集群", DryRun: true}
		s.finishDeployment(runCtx, current, model.DeploySucceeded, "", "", health, actor)
		return
	}
	cluster, err := s.clusterForDeployment(runCtx, target)
	if err != nil {
		s.failDeployment(runCtx, current, deploy.AsError(err), nil, actor, allowAutoRollback)
		return
	}
	appSpec, _ := appspec.ParseSpec(spec.AppSpecJSON)
	preflightIn := deploy.PreflightInput{
		Namespace:        current.Namespace,
		AppName:          current.AppName,
		Replicas:         appSpec.Replicas,
		Requests:         appSpec.Resources.Requests,
		Limits:           appSpec.Resources.Limits,
		ExpectedSelector: appspec.SelectorLabels(appSpec.App.Name),
	}
	if appSpec.Ingress.Enabled && appSpec.Ingress.Host != "" {
		preflightIn.Hosts = []string{appSpec.Ingress.Host}
	}
	for _, volume := range appSpec.Volumes {
		if volume.PersistentVolumeClaim == nil {
			continue
		}
		preflightIn.PVCs = append(preflightIn.PVCs, deploy.PVCClaim{
			ClaimName: volume.PersistentVolumeClaim.ClaimName,
			ReadOnly:  volume.PersistentVolumeClaim.ReadOnly,
		})
	}
	registryAuth, regErr := s.registryAuthForSpec(runCtx, project, spec.ImageArtifactID)
	if regErr != nil {
		s.failDeployment(runCtx, current, deploy.AsError(regErr), nil, actor, allowAutoRollback)
		return
	}
	preflightIn.Registry = registryAuth
	preflightIn.ImageRepository = appSpec.Image.Repository
	preflightIn.ImageDigest = appSpec.Image.Digest
	preflight, err := cluster.Preflight(runCtx, preflightIn)
	if err != nil {
		s.failDeployment(runCtx, current, deploy.AsError(err), &deployHealth{Preflight: preflight}, actor, allowAutoRollback)
		return
	}
	s.addDeployEvent(runCtx, current.ID, "PREFLIGHT", "预检通过：namespace、配额、host 与仓库可达")
	if registryAuth != nil {
		s.addDeployEvent(runCtx, current.ID, "IMAGE_PULL_SECRET", "确保 imagePullSecret "+imagePullSecretName)
		if err := cluster.EnsureImagePullSecret(runCtx, current.Namespace, imagePullSecretName, *registryAuth); err != nil {
			s.failDeployment(runCtx, current, deploy.AsError(err), &deployHealth{Preflight: preflight}, actor, allowAutoRollback)
			return
		}
	}
	s.addDeployEvent(runCtx, current.ID, "APPLY", "server-side apply 渲染清单")
	if err := cluster.Apply(runCtx, current.Namespace, []byte(plan.ManifestYAML)); err != nil {
		s.failDeployment(runCtx, current, deploy.AsError(err), &deployHealth{Preflight: preflight}, actor, allowAutoRollback)
		return
	}
	s.addDeployEvent(runCtx, current.ID, "ROLLOUT", "等待 Deployment rollout / readiness")
	rollout, err := cluster.WaitRollout(runCtx, current.Namespace, current.AppName, timeout, s.deployPoll)
	if err != nil {
		// 失败时先采集 Pod 日志，便于定位 ImagePullBackOff/CrashLoopBackOff。
		s.capturePodLogs(runCtx, cluster, current)
		health := deployHealth{Pods: rollout.Pods, Message: rollout.Message, Preflight: preflight}
		s.failDeployment(runCtx, current, deploy.AsError(err), &health, actor, allowAutoRollback)
		return
	}
	health := deployHealth{Pods: rollout.Pods, Message: rollout.Message, Preflight: preflight}
	if appSpec.Ingress.Enabled && appSpec.Ingress.Host != "" {
		health.AccessURL = "https://" + appSpec.Ingress.Host + firstNonEmptyString(appSpec.Ingress.Path, "/")
	}
	s.addDeployEvent(runCtx, current.ID, "READY", "readiness 通过，服务可访问")
	s.finishDeployment(runCtx, current, model.DeploySucceeded, "", "", health, actor)
	s.capturePodLogs(runCtx, cluster, current)
}

// failDeployment 记录失败，并按需触发自动回滚。
func (s *Server) failDeployment(ctx context.Context, deployment model.Deployment, failure *deploy.Error, health *deployHealth, actor *uuid.UUID, allowAutoRollback bool) {
	if failure == nil {
		failure = deploy.NewError(deploy.ErrPreflight, "部署失败")
	}
	detail := failure.Message
	if len(failure.Details) > 0 {
		detail += "：" + strings.Join(failure.Details, "; ")
	}
	if health == nil {
		health = &deployHealth{Message: failure.Message}
	}
	s.addDeployEvent(ctx, deployment.ID, "FAILED", failure.Code+" "+detail)
	finished := s.finishDeployment(ctx, deployment, model.DeployFailed, failure.Code, detail, *health, actor)
	if allowAutoRollback && deploy.AutoRollbackable(failure.Code) {
		s.autoRollback(ctx, finished, actor)
	}
}

// finishDeployment 把部署置为终态并落库健康结果。
func (s *Server) finishDeployment(ctx context.Context, deployment model.Deployment, status, errorCode, errorDetail string, health deployHealth, actor *uuid.UUID) model.Deployment {
	body, _ := json.Marshal(health)
	updated, err := s.store.UpdateDeploymentStatus(ctx, deployment.ID, deployment.Status, status, errorCode, errorDetail, body, false, true)
	if err != nil {
		s.log.Error("finish deployment failed", "deployment_id", deployment.ID, "status", status, "error", err)
		return deployment
	}
	s.deploymentTransition(ctx, updated, deployment.Status, status, actor)
	phase := "DONE"
	if status == model.DeployFailed {
		phase = "FAILED"
	}
	s.addDeployEvent(ctx, updated.ID, phase, "部署结束："+status)
	// 审计结果只接受 SUCCESS/FAILURE/DENIED，不能直接写部署状态。
	auditResult := "FAILURE"
	if status == model.DeploySucceeded {
		auditResult = "SUCCESS"
	}
	s.auditBackground(ctx, actor, &updated.SpaceID, "deployment.finish", "deployment", updated.ID.String(), auditResult)
	// 发布结果通知：成功与失败分别订阅，异步推送不阻塞部署收尾。
	if status == model.DeploySucceeded || status == model.DeployFailed {
		s.notifyDeploymentResult(updated, errorDetail)
	}
	if status == model.DeploySucceeded {
		s.maybeAutoPromote(ctx, updated)
	}
	return updated
}

// autoRollback 使用上一成功 revision 的 AppSpec 与历史 digest 重新渲染并部署。
func (s *Server) autoRollback(ctx context.Context, failed model.Deployment, actor *uuid.UUID) {
	// 自动回滚通常由 READINESS_TIMEOUT 触发，此时原部署的 runCtx 只剩约 30 秒余量。
	// 回滚部署必须使用独立的新超时上下文，否则会继承即将到期的 deadline，
	// 导致回滚刚开始就因 context deadline exceeded 中断，并最终被标记为 DEPLOY_INTERRUPTED。
	base := context.WithoutCancel(ctx)
	timeout := s.deployTimeoutFor(base)
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(base, timeout+2*time.Minute)
	defer cancel()
	s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "检测到可回滚失败，尝试自动回滚上一成功 revision")
	previous, err := s.store.LatestSuccessfulDeployment(ctx, failed.TargetID, failed.Namespace, failed.AppName, failed.Revision)
	if err != nil {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "没有可回滚的历史 revision，保持 FAILED，转人工处理")
		return
	}
	project, err := s.store.GetProject(ctx, failed.SpaceID, failed.ProjectID)
	if err != nil {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "读取项目失败，转人工处理")
		return
	}
	target, err := s.store.GetTarget(ctx, failed.SpaceID, failed.TargetID)
	if err != nil {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "读取 target 失败，转人工处理")
		return
	}
	previousSpec, err := s.store.GetDeploymentSpec(ctx, previous.SpecID)
	if err != nil {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "读取上一 revision 的 spec 失败，转人工处理")
		return
	}
	plan, err := s.createRollbackPlan(ctx, project, target, previous, previousSpec, actor)
	if err != nil {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "生成回滚 DeployPlan 失败，转人工处理")
		return
	}
	rollbackDeployment, err := s.createDeploymentRecord(ctx, project, previousSpec, plan, target, &failed.ID, nil, nil, derefUUID(actor))
	if err != nil {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "创建回滚部署记录失败，转人工处理")
		return
	}
	s.addDeployEvent(ctx, failed.ID, "ROLLBACK",
		fmt.Sprintf("回滚到 revision %d（digest %s），新部署 %s", previous.Revision, previous.ImageDigest, rollbackDeployment.ID))
	s.executeDeployment(ctx, rollbackDeployment, plan, previousSpec, project, target, actor, false)
	latest, err := s.store.GetDeployment(ctx, rollbackDeployment.ID)
	if err != nil {
		return
	}
	if latest.Status == model.DeploySucceeded {
		if updated, err := s.store.UpdateDeploymentStatus(ctx, failed.ID, model.DeployFailed,
			model.DeployRolledBack, failed.ErrorCode, failed.ErrorDetail, nil, false, true); err == nil {
			s.deploymentTransition(ctx, updated, model.DeployFailed, model.DeployRolledBack, actor)
			s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "自动回滚成功，原部署标记为 ROLLED_BACK")
			s.auditBackground(ctx, actor, &failed.SpaceID, "deployment.auto_rollback", "deployment", failed.ID.String(), "SUCCESS")
		}
	} else {
		s.addDeployEvent(ctx, failed.ID, "ROLLBACK", "自动回滚失败，保持 FAILED，转人工处理")
	}
}

func (s *Server) handleRollbackDeployment(w http.ResponseWriter, r *http.Request) {
	deployment, project, actor, ok := s.authorizeDeployment(w, r, authz.DeploymentRollback, "deployment.rollback")
	if !ok {
		return
	}
	var req rollbackRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	target, err := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if req.TargetRevision < 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "target_revision 必须是大于 0 的历史 revision")
		return
	}
	if req.TargetRevision > 0 && req.TargetRevision >= deployment.Revision {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "target_revision 必须小于当前 revision")
		return
	}
	previous, err := s.resolveRollbackDeployment(r.Context(), deployment, req.TargetRevision)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			msg := "没有可回滚的上一成功 revision"
			if req.TargetRevision > 0 {
				msg = fmt.Sprintf("revision %d 不存在或未成功，无法回滚", req.TargetRevision)
			}
			writeError(w, r, http.StatusUnprocessableEntity, deploy.ErrNoPreviousRevision, msg)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	previousSpec, err := s.store.GetDeploymentSpec(r.Context(), previous.SpecID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	plan, err := s.createRollbackPlan(r.Context(), project, target, previous, previousSpec, &actor)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !req.Apply {
		s.audit(r, &deployment.SpaceID, "deployment.rollback_plan", "deploy_plan", plan.PlanHash, "SUCCESS")
		writeJSON(w, http.StatusCreated, map[string]any{
			"plan":                 plan,
			"manifest":             plan.ManifestYAML,
			"previous_revision":    previous.Revision,
			"target_revision":      previous.Revision,
			"previous_digest":      previous.ImageDigest,
			"target_digest":        previous.ImageDigest,
			"target_deployment_id": previous.ID,
			"diff":                 buildRollbackDiff(deployment, previous),
			"deployment":           deployment,
			"require_confirm":      true,
		})
		return
	}
	rollbackDeployment, err := s.createDeploymentRecord(r.Context(), project, previousSpec, plan, target, &deployment.ID, nil, nil, actor)
	if err != nil {
		s.writeDeployError(w, r, err)
		return
	}
	s.audit(r, &deployment.SpaceID, "deployment.rollback", "deployment", rollbackDeployment.ID.String(), "SUCCESS")
	response := map[string]any{
		"deployment":        rollbackDeployment,
		"plan":              plan,
		"previous_revision": previous.Revision,
		"target_revision":   previous.Revision,
	}
	if s.deployAsync {
		go s.executeDeployment(context.Background(), rollbackDeployment, plan, previousSpec, project, target, &actor, false)
		writeJSON(w, http.StatusAccepted, response)
		return
	}
	s.executeDeployment(r.Context(), rollbackDeployment, plan, previousSpec, project, target, &actor, false)
	if latest, err := s.store.GetDeployment(r.Context(), rollbackDeployment.ID); err == nil {
		rollbackDeployment = latest
	}
	response["deployment"] = rollbackDeployment
	writeJSON(w, http.StatusOK, response)
}

// rollbackCandidates 返回当前 deployment 之前所有成功 revision（脱敏），用于选择任意历史版本回滚。
func (s *Server) rollbackCandidates(ctx context.Context, deployment model.Deployment) []model.Deployment {
	items, err := s.store.ListSuccessfulDeploymentsBefore(ctx, deployment.TargetID, deployment.Namespace, deployment.AppName, deployment.Revision, 20)
	if err != nil {
		return []model.Deployment{}
	}
	out := make([]model.Deployment, 0, len(items))
	for _, item := range items {
		out = append(out, maskDeployment(s.enrichDeploymentBuild(ctx, item)))
	}
	return out
}

// enrichDeploymentBuild 补充部署对应的来源构建信息：DeploymentSpec.image_artifact_id → ImageArtifact.build_id → Build。
// 查询失败时保持原样返回，不阻塞部署列表/详情；前端会退化为只显示镜像 digest 与手工部署。
func (s *Server) enrichDeploymentBuild(ctx context.Context, dep model.Deployment) model.Deployment {
	if dep.BuildID != nil || dep.BuildCommit != "" {
		return dep
	}
	var found model.Build
	if dep.SpecID != uuid.Nil {
		if spec, err := s.store.GetDeploymentSpec(ctx, dep.SpecID); err == nil && spec.ImageArtifactID != uuid.Nil {
			if artifact, err := s.store.GetImageArtifact(ctx, spec.ImageArtifactID); err == nil && artifact.BuildID != uuid.Nil {
				if b, err := s.store.GetBuild(ctx, artifact.BuildID); err == nil {
					found = b
				}
			}
		}
	}
	if found.ID == uuid.Nil && dep.TriggerBuildID != nil {
		if b, err := s.store.GetBuild(ctx, *dep.TriggerBuildID); err == nil {
			found = b
		}
	}
	if found.ID != uuid.Nil {
		id := found.ID
		dep.BuildID = &id
		dep.BuildCommit = found.CommitSHA
		dep.BuildRef = found.Ref
	}
	return dep
}

// resolveRollbackDeployment 按 targetRevision 取历史成功 revision；未指定时保持“上一成功 revision”语义。
func (s *Server) resolveRollbackDeployment(ctx context.Context, deployment model.Deployment, targetRevision int) (model.Deployment, error) {
	if targetRevision == 0 {
		return s.store.LatestSuccessfulDeployment(ctx, deployment.TargetID, deployment.Namespace, deployment.AppName, deployment.Revision)
	}
	candidates, err := s.store.ListSuccessfulDeploymentsBefore(ctx, deployment.TargetID, deployment.Namespace, deployment.AppName, deployment.Revision, 100)
	if err != nil {
		return model.Deployment{}, err
	}
	for _, candidate := range candidates {
		if candidate.Revision == targetRevision {
			return candidate, nil
		}
	}
	return model.Deployment{}, store.ErrNotFound
}

type retryDeploymentRequest struct {
	Apply bool `json:"apply"`
}

// handleRetryDeployment 沿用失败部署的同一 spec 重新生成 plan 并执行。
// PATCH spec 会生成新 revision，因此重试必须走这里而不是让用户改 spec。
func (s *Server) handleRetryDeployment(w http.ResponseWriter, r *http.Request) {
	deployment, project, actor, ok := s.authorizeDeployment(w, r, authz.DeploymentCreate, "deployment.retry")
	if !ok {
		return
	}
	var req retryDeploymentRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if deployment.Status != model.DeployFailed {
		writeError(w, r, http.StatusConflict, "DEPLOYMENT_NOT_RETRYABLE", "只有失败（FAILED）的部署可以重试")
		return
	}
	spec, err := s.store.GetDeploymentSpec(r.Context(), deployment.SpecID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	target, err := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if spec.Environment != "" {
		envTarget, hasEnv, _, envErr := s.resolveProjectTarget(r.Context(), project, spec.Environment)
		if envErr != nil && !errors.Is(envErr, errEnvironmentNotFound) {
			s.writeStoreError(w, r, envErr)
			return
		}
		if !hasEnv || envTarget.ID != target.ID {
			writeError(w, r, http.StatusConflict, "TARGET_MISMATCH", "部署环境绑定已变更，请重新生成 spec")
			return
		}
	} else if project.TargetID == nil || *project.TargetID != target.ID {
		writeError(w, r, http.StatusConflict, "TARGET_MISMATCH", "项目的 target 已变更，请重新生成 spec")
		return
	}
	var current appspec.AppSpec
	if err := json.Unmarshal(spec.AppSpecJSON, &current); err != nil {
		writeError(w, r, http.StatusConflict, CodeValidation, "spec 无法解析，请重新生成")
		return
	}
	if current.App.Name != projectAppName(project) {
		writeError(w, r, http.StatusUnprocessableEntity, "APP_NAME_IMMUTABLE",
			"spec 的应用名与项目应用名不一致，请重新生成 spec")
		return
	}
	allowedDigests, quota, existingHosts, err := s.validationContext(r.Context(), project, spec)
	if err != nil {
		s.writeEnvironmentAwareStoreError(w, r, err)
		return
	}
	var evidence appspec.Evidence
	if len(spec.EvidenceJSON) > 0 {
		_ = json.Unmarshal(spec.EvidenceJSON, &evidence)
	}
	if evidence.Fields == nil {
		evidence.Fields = map[string]appspec.FieldMeta{}
	}
	rawSpec, _ := json.Marshal(current)
	validation := appspec.Validate(appspec.ValidationInput{
		Spec:           current,
		Evidence:       evidence,
		AllowedDigests: allowedDigests,
		ExistingHosts:  existingHosts,
		Quota:          quota,
		RawJSON:        rawSpec,
	})
	if validation.Status != appspec.StatusPendingConfirm {
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrSpecNotConfirmable,
			"spec 已不满足当前校验，请修正后重试", issueDetails(validation.Issues)...)
		return
	}
	plan, err := s.planForSpec(r.Context(), actor, spec, project, target, deployment.Namespace, current)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	env, hasEnv, envErr := s.approvalEnvironmentFor(r.Context(), project, spec.Environment, target.ID)
	if envErr != nil {
		s.writeStoreError(w, r, envErr)
		return
	}
	approvalRequired := hasEnv && env.ApprovalRequired
	requiredApprovals := 0
	if approvalRequired {
		requiredApprovals = env.ApprovalCount
		if requiredApprovals < 1 {
			requiredApprovals = 1
		}
	}
	if !req.Apply {
		s.audit(r, &deployment.SpaceID, "deployment.retry_plan", "deploy_plan", plan.PlanHash, "SUCCESS")
		writeJSON(w, http.StatusCreated, map[string]any{
			"plan":               plan,
			"manifest":           plan.ManifestYAML,
			"deployment":         deployment,
			"require_confirm":    true,
			"approval_required":  approvalRequired,
			"required_approvals": requiredApprovals,
		})
		return
	}
	// 受审批保护的环境：失败部署重试同样需要审批，审批通过后按同一 spec 重新生成 plan 并部署。
	if approvalRequired {
		uid := actor
		approval, err := s.requestEnvironmentApproval(r.Context(), project, env, spec, plan.ImageDigest, nil, "", &uid, actor)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{
			"status":             "pending_approval",
			"approval":           approval,
			"plan":               plan,
			"deployment":         deployment,
			"required_approvals": approval.RequiredApprovals,
		})
		return
	}
	retried, err := s.createDeploymentRecord(r.Context(), project, spec, plan, target, nil, nil, nil, actor)
	if err != nil {
		s.writeDeployError(w, r, err)
		return
	}
	s.audit(r, &retried.SpaceID, "deployment.retry", "deployment", retried.ID.String(), "SUCCESS")
	if s.deployAsync {
		go s.executeDeployment(context.Background(), retried, plan, spec, project, target, &actor, true)
		writeJSON(w, http.StatusAccepted, map[string]any{"deployment": retried, "plan": plan})
		return
	}
	s.executeDeployment(r.Context(), retried, plan, spec, project, target, &actor, true)
	if latest, err := s.store.GetDeployment(r.Context(), retried.ID); err == nil {
		retried = latest
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployment": retried, "plan": plan})
}

func (s *Server) handleGetDeployment(w http.ResponseWriter, r *http.Request) {
	deployment, project, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	deployment = s.enrichDeploymentBuild(r.Context(), deployment)
	plan, _ := s.store.GetDeployPlanByHash(r.Context(), deployment.PlanHash)
	spec, _ := s.store.GetDeploymentSpec(r.Context(), deployment.SpecID)
	target, _ := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	events, _ := s.store.ListDeploymentEvents(r.Context(), deployment.ID, 0, 500)
	envs, _ := s.projectEnvironments(r.Context(), project)
	nextEnvironment := ""
	if deployment.Status == model.DeploySucceeded {
		for i, env := range envs {
			if env.Name != deployment.Environment && !(deployment.Environment == "" && env.TargetID == deployment.TargetID) {
				continue
			}
			if i+1 < len(envs) {
				nextEnvironment = envs[i+1].Name
			}
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deployment":          maskDeployment(deployment),
		"project":             project,
		"plan":                plan,
		"spec":                maskDeploymentSpec(spec),
		"target":              target,
		"manifest":            deployment.ManifestYAML,
		"events":              events,
		"environments":        envs,
		"next_environment":    nextEnvironment,
		"rollback_candidates": s.rollbackCandidates(r.Context(), deployment),
	})
}

func (s *Server) handleDeploymentManifest(w http.ResponseWriter, r *http.Request) {
	deployment, _, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(deployment.ManifestYAML))
}

// handleDeploymentLiveManifest 返回该项目在集群中的当前 YAML（只读）。
// 与 /manifest 的区别：/manifest 是部署时保存的渲染清单，这里是集群现在的实际对象。
func (s *Server) handleDeploymentLiveManifest(w http.ResponseWriter, r *http.Request) {
	deployment, _, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	if s.deployDryRun {
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("# dry-run：未访问集群，以下为部署时保存的渲染清单\n" + deployment.ManifestYAML))
		return
	}
	target, err := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	cluster, err := s.clusterForDeployment(r.Context(), target)
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	text, err := cluster.LiveManifest(ctx, deployment.Namespace, []byte(deployment.ManifestYAML))
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))
}

func (s *Server) handleDeploymentLogs(w http.ResponseWriter, r *http.Request) {
	deployment, _, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "当前连接不支持流式输出")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	lastID := int64(0)
	if v := r.URL.Query().Get("after"); v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
			lastID = parsed
		}
	}
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
			lastID = parsed
		}
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		events, err := s.store.ListDeploymentEvents(r.Context(), deployment.ID, lastID, 200)
		if err != nil {
			return
		}
		for _, event := range events {
			lastID = event.ID
			body, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.ID, event.Phase, body)
		}
		if len(events) > 0 {
			flusher.Flush()
		}
		latest, err := s.store.GetDeployment(r.Context(), deployment.ID)
		if err == nil && deploymentTerminal(latest.Status) {
			_, _ = fmt.Fprintf(w, "event: done\ndata: {\"status\":%q}\n\n", latest.Status)
			flusher.Flush()
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// podNamePattern 限制 Pod 名格式，避免把任意字符串拼进集群 API 路径。
var podNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// handleDeploymentStatus 读取集群实时状态：Deployment 副本与就绪、Pod 列表与相关事件。
// 与部署记录里的健康快照互补：这里看的是「现在」，快照是「当时」。
func (s *Server) handleDeploymentStatus(w http.ResponseWriter, r *http.Request) {
	deployment, _, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	status := deploy.WorkloadStatus{Namespace: deployment.Namespace, AppName: deployment.AppName, FetchedAt: s.now().UTC()}
	if s.deployDryRun {
		writeJSON(w, http.StatusOK, map[string]any{"status": status, "dry_run": true})
		return
	}
	target, err := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	cluster, err := s.clusterForDeployment(r.Context(), target)
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	fetched, err := cluster.Inspect(ctx, deployment.Namespace, deployment.AppName)
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": fetched})
}

// handleDeploymentPodLogs 返回单个 Pod（可选容器、可看上一次性日志）的日志文本。
func (s *Server) handleDeploymentPodLogs(w http.ResponseWriter, r *http.Request) {
	deployment, _, _, ok := s.authorizeDeployment(w, r, authz.DeploymentRead, "deployment.read")
	if !ok {
		return
	}
	pod := strings.TrimSpace(chi.URLParam(r, "pod"))
	if !podNamePattern.MatchString(pod) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "pod 名称非法")
		return
	}
	if s.deployDryRun {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("dry-run：未访问集群\n"))
		return
	}
	tail := int64(500)
	if v := strings.TrimSpace(r.URL.Query().Get("tail")); v != "" {
		if parsed, err := strconv.ParseInt(v, 10, 64); err == nil {
			tail = parsed
		}
	}
	previous := r.URL.Query().Get("previous") == "true" || r.URL.Query().Get("previous") == "1"
	container := strings.TrimSpace(r.URL.Query().Get("container"))
	target, err := s.store.GetTarget(r.Context(), deployment.SpaceID, deployment.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	cluster, err := s.clusterForDeployment(r.Context(), target)
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	text, err := cluster.PodLogs(ctx, deployment.Namespace, pod, container, previous, tail)
	if err != nil {
		s.writeClusterError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))
}

// writeClusterError 把只读集群调用的错误映射为稳定 HTTP 响应。
func (s *Server) writeClusterError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
		s.writeStoreError(w, r, err)
		return
	}
	var de *deploy.Error
	if errors.As(err, &de) {
		status := http.StatusUnprocessableEntity
		if de.Code == deploy.ErrRBACDenied {
			status = http.StatusForbidden
		}
		writeError(w, r, status, de.Code, de.Message, de.Details...)
		return
	}
	ke := kube.AsError(err)
	status := http.StatusBadGateway
	switch ke.Code {
	case "NOT_FOUND", "CREDENTIAL_UNAVAILABLE", "CREDENTIAL_FORBIDDEN":
		status = http.StatusNotFound
	case "CREDENTIAL_USE_NOT_ALLOWED":
		status = http.StatusForbidden
	case "INVALID_AUTH_PAYLOAD", "INVALID_NAMESPACE", "KUBECONFIG_PARSE_ERROR", "INVALID_CREDENTIAL":
		status = http.StatusBadRequest
	}
	writeError(w, r, status, ke.Code, ke.Message, ke.Details...)
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	if err := s.checkSpaceAccess(r.Context(), sid, pid, "", false, authz.DeploymentRead); err != nil {
		s.writeAccessError(w, r, err, "deployment.list", []string{authz.DeploymentRead})
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	token := agentTokenFrom(r.Context())
	envQuery := strings.TrimSpace(r.URL.Query().Get("environment"))
	if token != nil && envQuery != "" && !tokenAllowsEnv(token, envQuery) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	statusQuery := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListDeploymentsByProject(r.Context(), pid, 200)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	filtered := make([]model.Deployment, 0, len(items))
	for _, item := range items {
		if envQuery != "" && item.Environment != envQuery {
			continue
		}
		if statusQuery != "" && item.Status != statusQuery {
			continue
		}
		if token != nil && len(token.EnvironmentNames) > 0 && !tokenAllowsEnv(token, item.Environment) {
			continue
		}
		filtered = append(filtered, item)
	}
	if offset > len(filtered) {
		offset = len(filtered)
	}
	end := offset + limit
	nextCursor := ""
	if end < len(filtered) {
		nextCursor = encodeOffsetCursor(end)
	} else {
		end = len(filtered)
	}
	page := filtered[offset:end]
	for i := range page {
		page[i] = s.enrichDeploymentBuild(r.Context(), page[i])
	}
	resp := map[string]any{"items": page}
	if nextCursor != "" {
		resp["next_cursor"] = nextCursor
	}
	writeJSON(w, http.StatusOK, resp)
}

// authorizeDeployment 校验部署所属空间角色/Token 权限与约束，并返回写入审计所需的账户 ID。
func (s *Server) authorizeDeployment(w http.ResponseWriter, r *http.Request, perm, action string) (model.Deployment, model.Project, uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "did"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return model.Deployment{}, model.Project{}, uuid.Nil, false
	}
	deployment, err := s.store.GetDeployment(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.Deployment{}, model.Project{}, uuid.Nil, false
	}
	project, err := s.store.GetProject(r.Context(), deployment.SpaceID, deployment.ProjectID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.Deployment{}, model.Project{}, uuid.Nil, false
	}
	if err := s.checkSpaceAccess(r.Context(), deployment.SpaceID, deployment.ProjectID, deployment.Environment, true, perm); err != nil {
		s.writeAccessError(w, r, err, action, []string{perm})
		return model.Deployment{}, model.Project{}, uuid.Nil, false
	}
	return deployment, project, s.accountID(r.Context()), true
}

func (s *Server) createRollbackPlan(ctx context.Context, project model.Project, target model.Target, previous model.Deployment, previousSpec model.DeploymentSpec, actor *uuid.UUID) (model.DeployPlan, error) {
	var spec appspec.AppSpec
	if err := json.Unmarshal(previousSpec.AppSpecJSON, &spec); err != nil {
		return model.DeployPlan{}, err
	}
	spec.Image.Digest = previous.ImageDigest
	// 回滚仍然归属当前项目：应用名以项目为准，避免历史 spec 改名后写到别人的工作负载。
	spec.App.Name = projectAppName(project)
	imagePullSecret := ""
	credID, credErr := s.registryCredentialForSpec(ctx, project, previousSpec.ImageArtifactID)
	if credErr != nil {
		return model.DeployPlan{}, credErr
	}
	if credID != nil {
		imagePullSecret = imagePullSecretName
	}
	manifest, err := appspec.Render(spec, appspec.RenderOptions{
		Namespace:              previous.Namespace,
		IngressClass:           target.IngressClass,
		SpecHash:               previousSpec.AppSpecHash,
		ImagePullSecret:        imagePullSecret,
		ProgressDeadlineSecond: int(s.deployTimeoutFor(ctx).Seconds()),
	})
	if err != nil {
		return model.DeployPlan{}, err
	}
	now := s.now()
	planHash := appspec.ComputePlanHash(appspec.PlanInput{
		SpecHash:    previousSpec.AppSpecHash,
		TargetID:    target.ID.String(),
		Namespace:   previous.Namespace,
		ImageDigest: previous.ImageDigest,
		IssuedAt:    now.UTC().Format(time.RFC3339Nano),
		Nonce:       uuid.NewString(),
	})
	confirmedBy := uuid.Nil
	if actor != nil {
		confirmedBy = *actor
	}
	confirmedBy = s.systemActorID(ctx, confirmedBy, previous.SpaceID)
	return s.store.CreateDeployPlan(ctx, model.DeployPlan{
		SpaceID:      previous.SpaceID,
		SpecID:       previousSpec.ID,
		PlanHash:     planHash,
		AppSpecHash:  previousSpec.AppSpecHash,
		ImageDigest:  previous.ImageDigest,
		TargetID:     target.ID,
		Environment:  firstNonEmptyString(previousSpec.Environment, previous.Environment),
		Namespace:    previous.Namespace,
		IngressHost:  spec.Ingress.Host,
		ManifestYAML: string(manifest),
		ManifestHash: appspec.ManifestHash(manifest),
		DiffYAML:     appspec.Diff([]byte(previous.ManifestYAML), manifest),
		ExpiresAt:    now.Add(s.planTTLFor(ctx)),
		ConfirmedBy:  confirmedBy,
	})
}

func (s *Server) clusterForDeployment(ctx context.Context, target model.Target) (deploy.Cluster, error) {
	_, plaintext, err := s.credentialPayload(ctx, target.SpaceID, target.CredentialID, "kube_deploy", nil)
	if err != nil {
		return nil, err
	}
	payload, err := kube.ParseAuthPayload(plaintext)
	if err != nil {
		return nil, err
	}
	return s.deployFactory(payload)
}

// registryCredentialForSpec 解析部署要使用的 registry 凭证：
// 优先项目绑定的凭证；未绑定或构建时临时选了凭证时，回退到产出该镜像的构建配置。
// 这样多节点部署时才能为目标 namespace 创建正确的 imagePullSecret。
func (s *Server) registryCredentialForSpec(ctx context.Context, project model.Project, artifactID uuid.UUID) (*uuid.UUID, error) {
	if project.RegistryCredentialID != nil {
		return project.RegistryCredentialID, nil
	}
	if artifactID == uuid.Nil {
		return nil, nil
	}
	artifact, err := s.store.GetImageArtifact(ctx, artifactID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	build, err := s.store.GetBuild(ctx, artifact.BuildID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	var cfg model.BuildConfig
	if len(build.ConfigJSON) == 0 || json.Unmarshal(build.ConfigJSON, &cfg) != nil || cfg.RegistryCredentialID == uuid.Nil {
		return nil, nil
	}
	id := cfg.RegistryCredentialID
	return &id, nil
}

func (s *Server) registryAuthForSpec(ctx context.Context, project model.Project, artifactID uuid.UUID) (*deploy.RegistryAuth, error) {
	credID, err := s.registryCredentialForSpec(ctx, project, artifactID)
	if err != nil || credID == nil {
		return nil, err
	}
	_, raw, err := s.credentialPayload(ctx, project.SpaceID, *credID, "registry_push", nil)
	if err != nil {
		return nil, err
	}
	reg, err := parseRegistryCredential(raw)
	if err != nil {
		return nil, deploy.NewError(deploy.ErrImagePullSecret, "镜像仓库凭证无效: "+err.Error())
	}
	return &deploy.RegistryAuth{Registry: reg.Registry, Username: reg.Username, Password: reg.Password}, nil
}

func (s *Server) capturePodLogs(ctx context.Context, cluster deploy.Cluster, deployment model.Deployment) {
	logCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	text, err := cluster.Logs(logCtx, deployment.Namespace, deployment.AppName, 64<<10)
	if err != nil || strings.TrimSpace(text) == "" {
		return
	}
	s.addDeployEvent(ctx, deployment.ID, "POD_LOG", truncate(text, 60<<10))
}

func (s *Server) addDeployEvent(ctx context.Context, deploymentID uuid.UUID, phase, message string) {
	if _, err := s.store.AppendDeploymentEvent(ctx, model.DeploymentEvent{
		DeploymentID: deploymentID,
		Phase:        truncate(phase, 64),
		Message:      truncate(message, 4000),
	}); err != nil {
		s.log.Error("append deployment event failed", "deployment_id", deploymentID, "error", err)
	}
}

func (s *Server) deploymentTransition(ctx context.Context, deployment model.Deployment, from, to string, actor *uuid.UUID) {
	if err := s.store.InsertStateTransition(ctx, model.StateTransition{
		SpaceID: &deployment.SpaceID, ResourceType: "deployment", ResourceID: deployment.ID,
		FromState: from, ToState: to, ActorID: actor,
	}); err != nil {
		s.log.Error("deployment transition failed", "deployment_id", deployment.ID, "error", err)
	}
}

func (s *Server) auditBackground(ctx context.Context, actor *uuid.UUID, spaceID *uuid.UUID, action, resourceType, resourceID, result string) {
	if err := s.store.InsertAuditEvent(ctx, model.AuditEvent{
		SpaceID: spaceID, ActorID: actor, Action: action, ResourceType: resourceType,
		ResourceID: resourceID, Result: result,
	}); err != nil {
		s.log.Error("deployment audit failed", "action", action, "error", err)
	}
}

func deploymentTerminal(status string) bool {
	switch status {
	case model.DeploySucceeded, model.DeployFailed, model.DeployRolledBack:
		return true
	}
	return false
}

// writeDeployError 把部署并发与归属冲突映射为稳定的 409/422 错误码，绝不退化成 500。
func (s *Server) writeDeployError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrPlanAlreadyUsed):
		writeError(w, r, http.StatusConflict, appspec.CodePlanUsed, "plan 已被使用，请重新确认生成新 plan")
	case errors.Is(err, store.ErrDeployInProgress):
		writeError(w, r, http.StatusConflict, "DEPLOY_IN_PROGRESS", "该应用已有进行中的部署，请等待其结束后重试")
	case errors.Is(err, store.ErrDeployLocked):
		writeError(w, r, http.StatusConflict, "DEPLOY_BUSY", "另一个部署正在提交同一 target/namespace，请稍后重试")
	case errors.Is(err, errAppNameMismatch):
		writeError(w, r, http.StatusConflict, "APP_NAME_MISMATCH", "spec 应用名与项目应用名不一致，请重新生成 spec")
	default:
		s.writeStoreError(w, r, err)
	}
}

func appNameFromSpec(raw json.RawMessage) string {
	var spec appspec.AppSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return ""
	}
	return spec.App.Name
}

func derefUUID(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func truncate(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[:max] + "…"
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
