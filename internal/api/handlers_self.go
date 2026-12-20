// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/selfmanage/lite"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const selfAuditResource = "system_upgrade"

type selfPlanRequest struct {
	Image  string `json:"image"`
	Reason string `json:"reason"`
}

type selfConfirmRequest struct {
	PlanHash     string `json:"plan_hash"`
	ConfirmText  string `json:"confirm_text"`
	MigrationAck bool   `json:"migration_ack"`
	BackupRef    string `json:"backup_ref"`
}

// handleSelfStatus 返回当前 Deployment 的两个 image、健康状态与最近升级。
func (s *Server) handleSelfStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"enabled":    s.selfEnabled,
		"namespace":  s.selfNamespace,
		"deployment": s.selfDeployment,
		"repository": s.selfRepository,
		"timeout":    s.selfTimeout.String(),
		"available":  s.selfEnabled && s.selfKube != nil,
	}
	if active, err := s.store.GetActiveSystemUpgrade(r.Context(), s.selfNamespace, s.selfDeployment); err == nil {
		out["active_upgrade"] = active
	}
	if recent, err := s.store.ListSystemUpgrades(r.Context(), 1); err == nil && len(recent) > 0 {
		out["recent_upgrade"] = recent[0]
	}
	if !s.selfEnabled {
		out["message"] = "平台自升级未启用（selfManagement.lite.enabled=false）"
		writeJSON(w, http.StatusOK, out)
		return
	}
	if s.selfKube == nil {
		out["message"] = "未检测到 in-cluster 凭据；请在集群 Pod 内运行并启用 dispatcher ServiceAccount"
		writeJSON(w, http.StatusOK, out)
		return
	}

	d, err := s.selfKube.AppsV1().Deployments(s.selfNamespace).Get(r.Context(), s.selfDeployment, metav1.GetOptions{})
	if err != nil {
		out["message"] = "读取 Deployment 失败: " + err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	migrate, control, imageErr := lite.Images(d)
	if imageErr != nil {
		out["message"] = imageErr.Error()
	}
	// 未显式配置仓库时，从当前 control-plane 镜像推导，页面与 plan 使用同一来源。
	if s.selfRepository == "" && control != "" {
		if repo, _, _, err := lite.SplitImage(control); err == nil {
			out["repository"] = repo
		}
	}
	replicas := int32(1)
	if d.Spec.Replicas != nil {
		replicas = *d.Spec.Replicas
	}
	images := map[string]any{
		"migrate":       migrate,
		"control_plane": control,
		"same":          migrate == control && migrate != "",
	}
	out["images"] = images
	out["replicas"] = replicas
	out["ready_replicas"] = d.Status.ReadyReplicas
	out["updated_replicas"] = d.Status.UpdatedReplicas
	out["available_replicas"] = d.Status.AvailableReplicas
	out["generation"] = d.Generation
	out["observed_generation"] = d.Status.ObservedGeneration
	out["healthy"] = d.Status.ObservedGeneration >= d.Generation &&
		d.Status.UpdatedReplicas >= replicas && d.Status.AvailableReplicas >= replicas
	out["log_hint"] = fmt.Sprintf("kubectl -n %s logs deploy/%s -c control-plane", s.selfNamespace, s.selfDeployment)
	writeJSON(w, http.StatusOK, out)
}

// handleSelfPlan 校验 digest/同源/并发，生成 30m 有效的 PENDING_CONFIRM 计划。
func (s *Server) handleSelfPlan(w http.ResponseWriter, r *http.Request) {
	if !s.selfEnabled {
		writeError(w, r, http.StatusConflict, lite.ErrUpgradeDisabled, "平台自升级未启用")
		return
	}
	if s.selfKube == nil {
		writeError(w, r, http.StatusServiceUnavailable, lite.ErrUpgradeUnavailable, "当前进程没有 in-cluster 凭据")
		return
	}
	var req selfPlanRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	user := userFrom(r.Context())
	d, err := s.selfKube.AppsV1().Deployments(s.selfNamespace).Get(r.Context(), s.selfDeployment, metav1.GetOptions{})
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, lite.ErrDeploymentUnavailable, "读取 Deployment 失败: "+err.Error())
		return
	}
	migrate, control, err := lite.Images(d)
	if err != nil {
		writeError(w, r, http.StatusConflict, lite.ErrDeploymentUnavailable, err.Error())
		return
	}
	if migrate != control {
		writeError(w, r, http.StatusConflict, lite.ErrDeploymentUnavailable,
			"migrate 与 control-plane 镜像不一致，P1-lite 只支持同镜像升级")
		return
	}
	repository := s.selfRepository
	if repository == "" {
		repository, _, _, _ = lite.SplitImage(migrate)
	}
	if _, err := s.store.GetActiveSystemUpgrade(r.Context(), s.selfNamespace, s.selfDeployment); err == nil {
		writeError(w, r, http.StatusConflict, lite.ErrUpgradeInProgress, "已有进行中的升级，请先等待结束或中止")
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}

	plan, err := lite.NewPlan(uuid.New(), s.selfNamespace, s.selfDeployment, migrate,
		strings.TrimSpace(req.Image), repository, s.selfReadyzURL, s.now(), s.selfTimeout)
	if err != nil {
		status, code := selfValidationStatus(err)
		writeError(w, r, status, code, err.Error())
		return
	}
	ttl := s.selfPlanTTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	expires := plan.CreatedAt.Add(ttl)
	_, _ = s.store.SupersedePendingSystemUpgrades(r.Context(), s.selfNamespace, s.selfDeployment)

	upgrade, err := s.store.CreateSystemUpgrade(r.Context(), model.SystemUpgrade{
		ID:             plan.UpgradeID,
		Scope:          model.UpgradeScopeImageOnly,
		Namespace:      plan.Namespace,
		DeploymentName: plan.Deployment,
		FromImage:      plan.FromImage,
		ToImage:        plan.ToImage,
		FromDigest:     plan.FromDigest,
		ToDigest:       plan.ToDigest,
		PlanHash:       plan.PlanHash,
		Status:         model.UpgradePendingConfirm,
		RequestedBy:    &user.ID,
		ExpiresAt:      expires,
		CreatedAt:      plan.CreatedAt,
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.log.Info("system upgrade planned", "upgrade_id", upgrade.ID, "reason", req.Reason)
	s.audit(r, nil, "system_upgrade.plan", selfAuditResource, upgrade.ID.String(), "SUCCESS")
	s.selfTransition(r.Context(), upgrade.ID, "", model.UpgradePendingConfirm, nil)
	writeJSON(w, http.StatusCreated, map[string]any{"upgrade": upgrade, "plan_ttl": ttl.String()})
}

// handleSelfConfirm 在 plan_hash、UPGRADE 文本与 migration_ack 全部匹配后创建 Job。
func (s *Server) handleSelfConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.selfEnabled {
		writeError(w, r, http.StatusConflict, lite.ErrUpgradeDisabled, "平台自升级未启用")
		return
	}
	if s.selfKube == nil {
		writeError(w, r, http.StatusServiceUnavailable, lite.ErrUpgradeUnavailable, "当前进程没有 in-cluster 凭据")
		return
	}
	id, ok := pathUUID(w, r, "id", "升级记录不存在")
	if !ok {
		return
	}
	var req selfConfirmRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	upgrade, err := s.store.GetSystemUpgrade(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if upgrade.Status != model.UpgradePendingConfirm {
		writeError(w, r, http.StatusConflict, lite.ErrPlanUsed, "计划已确认、已过期或已中止")
		return
	}
	if req.PlanHash == "" || req.PlanHash != upgrade.PlanHash {
		writeError(w, r, http.StatusConflict, lite.ErrPlanHashMismatch, "plan_hash 不匹配，请重新生成计划")
		return
	}
	if req.ConfirmText != "UPGRADE" {
		writeError(w, r, http.StatusBadRequest, lite.ErrConfirmTextInvalid, "请输入 UPGRADE 以确认")
		return
	}
	if !req.MigrationAck {
		writeError(w, r, http.StatusBadRequest, lite.ErrMigrationAckRequired, "必须确认已阅读迁移风险")
		return
	}
	if s.now().After(upgrade.ExpiresAt) {
		_, _ = s.store.TransitionSystemUpgrade(r.Context(), id, model.UpgradePendingConfirm, model.UpgradeStale, "EXPIRED", lite.ErrPlanExpired, "计划已过期", false, true)
		writeError(w, r, http.StatusConflict, lite.ErrPlanExpired, "计划已过期，请重新生成")
		return
	}

	d, err := s.selfKube.AppsV1().Deployments(upgrade.Namespace).Get(r.Context(), upgrade.DeploymentName, metav1.GetOptions{})
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, lite.ErrDeploymentUnavailable, "读取 Deployment 失败: "+err.Error())
		return
	}
	if !lite.BothImagesEqual(d, upgrade.FromImage) {
		_, _ = s.store.TransitionSystemUpgrade(r.Context(), id, model.UpgradePendingConfirm, model.UpgradeStale, "IMAGE_CHANGED", lite.ErrPreconditionChanged, "当前镜像已变化", false, true)
		writeError(w, r, http.StatusConflict, lite.ErrPreconditionChanged, "当前镜像已被修改，请重新生成计划")
		return
	}

	plan := lite.Plan{
		UpgradeID:  upgrade.ID,
		Namespace:  upgrade.Namespace,
		Deployment: upgrade.DeploymentName,
		FromImage:  upgrade.FromImage,
		ToImage:    upgrade.ToImage,
		FromDigest: upgrade.FromDigest,
		ToDigest:   upgrade.ToDigest,
		PlanHash:   upgrade.PlanHash,
		Timeout:    s.selfTimeout.String(),
		ReadyZURL:  s.selfReadyzURL,
		CreatedAt:  upgrade.CreatedAt,
	}
	if err := plan.Validate(); err != nil {
		writeError(w, r, http.StatusConflict, lite.ErrPlanHashMismatch, err.Error())
		return
	}
	job, err := lite.BuildJob(upgrade.FromImage, plan, d.Spec.Template.Spec.ImagePullSecrets)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, lite.ErrInvalidImage, err.Error())
		return
	}
	user := userFrom(r.Context())
	confirmed, err := s.store.ConfirmSystemUpgrade(r.Context(), id, upgrade.PlanHash, job.Name,
		strings.TrimSpace(req.BackupRef), true, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, lite.ErrUpgradeInProgress, "同一 Deployment 已有进行中的升级")
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusConflict, lite.ErrPlanUsed, "计划状态已变化，请刷新")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}

	if _, err := s.selfKube.BatchV1().Jobs(upgrade.Namespace).Create(r.Context(), job, metav1.CreateOptions{}); err != nil {
		_, _ = s.store.TransitionSystemUpgrade(r.Context(), id, model.UpgradeApproved, model.UpgradeFailedPreflight,
			"JOB_CREATE", lite.ErrJobCreateFailed, "创建升级 Job 失败: "+err.Error(), false, true)
		s.audit(r, nil, "system_upgrade.fail", selfAuditResource, id.String(), "FAILURE")
		writeError(w, r, http.StatusBadGateway, lite.ErrJobCreateFailed, "创建升级 Job 失败: "+err.Error())
		return
	}
	running, err := s.store.TransitionSystemUpgrade(r.Context(), id, model.UpgradeApproved, model.UpgradeRunning,
		"JOB_RUNNING", "", "", true, false)
	if err != nil {
		s.log.Warn("mark system upgrade running failed", "upgrade_id", id, "error", err)
		running = confirmed
		running.Status = model.UpgradeRunning
	}
	s.audit(r, nil, "system_upgrade.confirm", selfAuditResource, id.String(), "SUCCESS")
	s.selfTransition(r.Context(), id, model.UpgradePendingConfirm, model.UpgradeRunning, &user.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"upgrade":  running,
		"job_name": job.Name,
		"log_hint": fmt.Sprintf("kubectl -n %s logs job/%s", upgrade.Namespace, job.Name),
	})
}

func (s *Server) handleSelfGet(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id", "升级记录不存在")
	if !ok {
		return
	}
	upgrade, err := s.store.GetSystemUpgrade(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if s.selfKube != nil && (upgrade.Status == model.UpgradeApproved || upgrade.Status == model.UpgradeRunning) {
		if err := s.refreshSelfUpgrade(r.Context(), &upgrade); err == nil {
			if latest, getErr := s.store.GetSystemUpgrade(r.Context(), id); getErr == nil {
				upgrade = latest
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"upgrade":  upgrade,
		"log_hint": selfLogHint(upgrade),
	})
}

func (s *Server) handleSelfList(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListSystemUpgrades(r.Context(), 50)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleSelfAbort(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "id", "升级记录不存在")
	if !ok {
		return
	}
	upgrade, err := s.store.GetSystemUpgrade(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if upgrade.Status != model.UpgradePendingConfirm && upgrade.Status != model.UpgradeApproved {
		writeError(w, r, http.StatusConflict, lite.ErrPlanUsed, "只有待确认或已批准的计划可以中止")
		return
	}
	if upgrade.JobName != "" {
		writeError(w, r, http.StatusConflict, lite.ErrPlanUsed, "升级 Job 已创建，不能中止；请等待结束或按日志人工处理")
		return
	}
	updated, err := s.store.AbortSystemUpgrade(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusConflict, lite.ErrPlanUsed, "计划状态已变化，请刷新")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, nil, "system_upgrade.abort", selfAuditResource, id.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"upgrade": updated})
}

// StartSelfReconciler 在服务启动时恢复 APPROVED/RUNNING 的升级，并持续轮询 Job 终态。
func (s *Server) StartSelfReconciler(ctx context.Context) {
	if !s.selfEnabled || s.selfKube == nil {
		return
	}
	go func() {
		elector := newLeaseElector(s.selfKube, s.selfNamespace,
			s.selfDeployment+"-self-upgrade", s.instanceID, s.log)
		// 只有 leader 执行 reconciler；非 leader 每 5 秒尝试续约/抢占。
		ticker := time.NewTicker(leaseRenewInterval)
		defer ticker.Stop()
		for {
			if elector.tryAcquire(ctx) {
				s.reconcileSelfUpgrades(ctx)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Server) reconcileSelfUpgrades(ctx context.Context) {
	cycleCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	items, err := s.store.ListOpenSystemUpgrades(cycleCtx)
	if err != nil {
		s.log.Warn("list open system upgrades failed", "error", err)
		return
	}
	for i := range items {
		if err := s.refreshSelfUpgrade(cycleCtx, &items[i]); err != nil {
			s.log.Warn("refresh system upgrade failed", "upgrade_id", items[i].ID, "error", err)
		}
	}
}

// refreshSelfUpgrade 轮询 Job，把终态写回 system_upgrade；Job 被驱逐时按状态落失败终态。
func (s *Server) refreshSelfUpgrade(ctx context.Context, upgrade *model.SystemUpgrade) error {
	if s.selfKube == nil {
		return nil
	}
	if upgrade.JobName == "" {
		if upgrade.Status == model.UpgradeApproved {
			_, err := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, model.UpgradeApproved,
				model.UpgradeFailedPreflight, "JOB_MISSING", lite.ErrJobNotFound, "未记录 Job 名", false, true)
			return err
		}
		return nil
	}
	job, err := s.selfKube.BatchV1().Jobs(upgrade.Namespace).Get(ctx, upgrade.JobName, metav1.GetOptions{})
	if err != nil {
		if upgrade.Status == model.UpgradeApproved {
			_, terr := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, model.UpgradeApproved,
				model.UpgradeFailedPreflight, "JOB_MISSING", lite.ErrJobNotFound, "升级 Job 不存在", false, true)
			s.auditSystem(ctx, "system_upgrade.fail", upgrade.ID, "FAILURE")
			return terr
		}
		_, terr := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, model.UpgradeRunning,
			model.UpgradeFailedRollbackReq, "JOB_LOST", lite.ErrJobNotFound, "升级 Job 已被删除，需人工确认镜像状态", false, true)
		s.auditSystem(ctx, "system_upgrade.fail", upgrade.ID, "FAILURE")
		return terr
	}

	from := upgrade.Status
	if from != model.UpgradeApproved && from != model.UpgradeRunning {
		return nil
	}
	if job.Status.Succeeded > 0 {
		_, err := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, from,
			model.UpgradeSucceeded, "DONE", "", "", false, true)
		s.auditSystem(ctx, "system_upgrade.succeed", upgrade.ID, "SUCCESS")
		return err
	}
	if terminal, reason := jobFailed(job); terminal {
		if reason == "DeadlineExceeded" {
			_, err := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, from,
				model.UpgradeFailedRollbackReq, "JOB_DEADLINE", lite.ErrRollbackRequired,
				"Job 超过 activeDeadlineSeconds，需人工确认镜像状态", false, true)
			s.auditSystem(ctx, "system_upgrade.fail", upgrade.ID, "FAILURE")
			return err
		}
		code := s.selfJobExitCode(ctx, upgrade)
		status, errorCode := selfFailureStatus(code)
		_, err := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, from,
			status, "DONE", errorCode, selfFailureDetail(upgrade, code, errorCode), false, true)
		if status == model.UpgradeFailedRolledBack {
			s.auditSystem(ctx, "system_upgrade.rollback", upgrade.ID, "SUCCESS")
		}
		s.auditSystem(ctx, "system_upgrade.fail", upgrade.ID, "FAILURE")
		return err
	}
	if from == model.UpgradeApproved {
		_, err := s.store.TransitionSystemUpgrade(ctx, upgrade.ID, model.UpgradeApproved,
			model.UpgradeRunning, "JOB_RUNNING", "", "", true, false)
		if err == nil {
			s.auditSystem(ctx, "system_upgrade.start", upgrade.ID, "SUCCESS")
		}
		return err
	}
	return nil
}

func (s *Server) selfJobExitCode(ctx context.Context, upgrade *model.SystemUpgrade) int32 {
	for _, key := range []string{"job-name", "batch.kubernetes.io/job-name"} {
		pods, err := s.selfKube.CoreV1().Pods(upgrade.Namespace).List(ctx, metav1.ListOptions{
			LabelSelector: key + "=" + upgrade.JobName,
		})
		if err != nil || len(pods.Items) == 0 {
			continue
		}
		var code int32
		for _, pod := range pods.Items {
			for _, cs := range pod.Status.ContainerStatuses {
				if cs.Name != "upgrader" {
					continue
				}
				if t := cs.State.Terminated; t != nil && t.ExitCode > code {
					code = t.ExitCode
				}
			}
		}
		if code > 0 {
			return code
		}
	}
	return 0
}

func jobFailed(job *batchv1.Job) (bool, string) {
	for _, cond := range job.Status.Conditions {
		if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue {
			return true, cond.Reason
		}
	}
	return false, ""
}

func selfFailureStatus(exitCode int32) (status, errorCode string) {
	switch exitCode {
	case lite.ExitImagePullFailed:
		return model.UpgradeFailedRolledBack, lite.ErrImagePullFailed
	case lite.ExitMigrationFailed:
		return model.UpgradeFailedRolledBack, lite.ErrMigrationFailed
	case lite.ExitRolloutTimeout:
		return model.UpgradeFailedRolledBack, lite.ErrRolloutTimeout
	case lite.ExitRollbackFailed:
		return model.UpgradeFailedRollbackReq, lite.ErrRollbackFailed
	case lite.ExitPrecondition:
		return model.UpgradeFailedPreflight, lite.ErrPreconditionChanged
	case lite.ExitRollbackRequired:
		return model.UpgradeFailedRollbackReq, lite.ErrRollbackRequired
	default:
		return model.UpgradeFailedRolledBack, "JOB_FAILED"
	}
}

func selfFailureDetail(upgrade *model.SystemUpgrade, exitCode int32, errorCode string) string {
	hint := selfLogHint(*upgrade)
	if exitCode == 0 {
		return "Job 失败但未读到退出码；请查看 " + hint
	}
	return fmt.Sprintf("Job 退出码 %d（%s）；请查看 %s", exitCode, errorCode, hint)
}

func selfLogHint(upgrade model.SystemUpgrade) string {
	if upgrade.JobName == "" {
		return ""
	}
	return fmt.Sprintf("kubectl -n %s logs job/%s", upgrade.Namespace, upgrade.JobName)
}

func selfValidationStatus(err error) (int, string) {
	message := err.Error()
	switch {
	case strings.Contains(message, lite.ErrInvalidImage):
		return http.StatusBadRequest, lite.ErrInvalidImage
	case strings.Contains(message, lite.ErrCrossRepository):
		return http.StatusBadRequest, lite.ErrCrossRepository
	case strings.Contains(message, lite.ErrImageUnchanged):
		return http.StatusConflict, lite.ErrImageUnchanged
	default:
		return http.StatusBadRequest, CodeValidation
	}
}

func (s *Server) selfTransition(ctx context.Context, id uuid.UUID, from, to string, actor *uuid.UUID) {
	err := s.store.InsertStateTransition(ctx, model.StateTransition{
		ResourceType: selfAuditResource,
		ResourceID:   id,
		FromState:    from,
		ToState:      to,
		ActorID:      actor,
	})
	if err != nil {
		s.log.Error("write system upgrade transition failed", "upgrade_id", id, "error", err)
	}
}

func (s *Server) auditSystem(ctx context.Context, action string, id uuid.UUID, result string) {
	err := s.store.InsertAuditEvent(ctx, model.AuditEvent{
		Action:       action,
		ResourceType: selfAuditResource,
		ResourceID:   id.String(),
		Result:       result,
		RequestID:    "system",
	})
	if err != nil {
		s.log.Error("write system upgrade audit failed", "action", action, "error", err)
	}
}
