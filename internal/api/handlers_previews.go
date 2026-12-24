// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/notify"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	defaultPreviewTTLMinutes = 1440
	minPreviewTTLMinutes     = 15
	maxPreviewTTLMinutes     = 10080
	maxPreviewEnvVars        = 50
	maxPreviewEnvValue       = 2048
	maxPreviewEnvBytes       = 16384
	maxPreviewReplicas       = 10
	maxPRGateApprovals       = 10
	// previewExpiryReminderLead 是预览到期提醒提前量。
	previewExpiryReminderLead = 30 * time.Minute
	// previewGateContext 是写入代码托管平台的提交状态名称。
	previewGateContext = "fast-cicd/preview"
)

var (
	previewEnvKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	previewCPUPattern    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?m?$`)
	previewMemPattern    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(Ki|Mi|Gi|Ti|k|M|G|T)?$`)
)

// normalizePreviewEnv 规范化预览环境变量文本（每行 KEY=VALUE），拒绝非法键名与重复键。
func normalizePreviewEnv(raw string) (string, error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	seen := map[string]bool{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, "=")
		if idx <= 0 {
			return "", fmt.Errorf("预览环境变量格式应为 KEY=VALUE：%s", line)
		}
		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if !previewEnvKeyPattern.MatchString(key) {
			return "", fmt.Errorf("预览环境变量名非法：%s", key)
		}
		if len(value) > maxPreviewEnvValue {
			return "", fmt.Errorf("预览环境变量 %s 的值不能超过 %d 字节", key, maxPreviewEnvValue)
		}
		if seen[key] {
			return "", fmt.Errorf("预览环境变量重复：%s", key)
		}
		seen[key] = true
		out = append(out, key+"="+value)
		if len(out) > maxPreviewEnvVars {
			return "", fmt.Errorf("预览环境变量最多 %d 个", maxPreviewEnvVars)
		}
	}
	normalized := strings.Join(out, "\n")
	if len(normalized) > maxPreviewEnvBytes {
		return "", fmt.Errorf("预览环境变量总大小不能超过 %d 字节", maxPreviewEnvBytes)
	}
	return normalized, nil
}

// previewEnvVars 把规范化后的预览环境变量转换为 AppSpec 环境变量（按 key 排序保证稳定）。
func previewEnvVars(raw string) []appspec.EnvVar {
	keys := []string{}
	values := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		idx := strings.Index(line, "=")
		if idx <= 0 {
			continue
		}
		key := line[:idx]
		keys = append(keys, key)
		values[key] = line[idx+1:]
	}
	sort.Strings(keys)
	out := make([]appspec.EnvVar, 0, len(keys))
	for _, key := range keys {
		out = append(out, appspec.EnvVar{Name: key, Value: values[key]})
	}
	return out
}

// applyPreviewOverrides 把项目级预览配置覆盖到生成的预览 AppSpec 上。
func applyPreviewOverrides(project model.Project, spec *appspec.AppSpec) {
	if project.PreviewReplicas > 0 {
		spec.Replicas = project.PreviewReplicas
	}
	if project.PreviewCPURequest != "" {
		spec.Resources.Requests.CPU = project.PreviewCPURequest
	}
	if project.PreviewCPULimit != "" {
		spec.Resources.Limits.CPU = project.PreviewCPULimit
	}
	if project.PreviewMemoryRequest != "" {
		spec.Resources.Requests.Memory = project.PreviewMemoryRequest
	}
	if project.PreviewMemoryLimit != "" {
		spec.Resources.Limits.Memory = project.PreviewMemoryLimit
	}
	for _, env := range previewEnvVars(project.PreviewEnv) {
		replaced := false
		for i := range spec.Env {
			if spec.Env[i].Name == env.Name {
				spec.Env[i].Value = env.Value
				spec.Env[i].SecretRef = nil
				spec.Env[i].ConfigMapRef = nil
				replaced = true
				break
			}
		}
		if !replaced {
			spec.Env = append(spec.Env, env)
		}
	}
}

func validatePreviewResource(settings *model.PreviewSettings) error {
	if settings.Replicas < 0 || settings.Replicas > maxPreviewReplicas {
		return fmt.Errorf("preview_replicas 必须在 0-%d 之间", maxPreviewReplicas)
	}
	settings.CPURequest = strings.TrimSpace(settings.CPURequest)
	settings.CPULimit = strings.TrimSpace(settings.CPULimit)
	settings.MemoryRequest = strings.TrimSpace(settings.MemoryRequest)
	settings.MemoryLimit = strings.TrimSpace(settings.MemoryLimit)
	if settings.CPURequest != "" && !previewCPUPattern.MatchString(settings.CPURequest) {
		return errors.New("preview_cpu_request 格式非法（如 100m / 1）")
	}
	if settings.CPULimit != "" && !previewCPUPattern.MatchString(settings.CPULimit) {
		return errors.New("preview_cpu_limit 格式非法（如 500m / 2）")
	}
	if settings.MemoryRequest != "" && !previewMemPattern.MatchString(settings.MemoryRequest) {
		return errors.New("preview_memory_request 格式非法（如 128Mi）")
	}
	if settings.MemoryLimit != "" && !previewMemPattern.MatchString(settings.MemoryLimit) {
		return errors.New("preview_memory_limit 格式非法（如 512Mi）")
	}
	if settings.GateRequiredApprovals < 0 || settings.GateRequiredApprovals > maxPRGateApprovals {
		return fmt.Errorf("pr_gate_required_approvals 必须在 0-%d 之间", maxPRGateApprovals)
	}
	return nil
}

func normalizePreviewTTL(minutes int) (int, bool) {
	if minutes == 0 {
		return defaultPreviewTTLMinutes, true
	}
	if minutes < minPreviewTTLMinutes || minutes > maxPreviewTTLMinutes {
		return 0, false
	}
	return minutes, true
}

func previewTTLFor(project model.Project) int {
	if minutes, ok := normalizePreviewTTL(project.PreviewTTLMinutes); ok {
		return minutes
	}
	return defaultPreviewTTLMinutes
}

// previewAppName 生成预览工作负载名：<project-app>-pr-<number>，限制在 63 字符内。
func previewAppName(project model.Project, prNumber int) string {
	base := slugify(projectAppName(project))
	suffix := fmt.Sprintf("-pr-%d", prNumber)
	maxBase := 63 - len(suffix)
	if len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-")
	}
	if base == "" {
		base = "app"
	}
	return base + suffix
}

func previewHost(appName, baseDomain string) string {
	baseDomain = strings.Trim(strings.TrimSpace(baseDomain), ".")
	if baseDomain == "" {
		return ""
	}
	return appName + "." + baseDomain
}

func previewEnvironmentName(prNumber int) string {
	return fmt.Sprintf("preview-pr-%d", prNumber)
}

type previewWebhookEvent struct {
	Provider     string
	Action       string
	Number       int
	Title        string
	SourceBranch string
	TargetBranch string
	CommitSHA    string
	Repo         string
}

func validCommitRef(sha string) bool {
	sha = strings.TrimSpace(sha)
	if len(sha) < 7 || len(sha) > 64 {
		return false
	}
	for _, r := range sha {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return !isZeroGitSHA(sha)
}

// processPreviewWebhook 处理 GitHub pull_request / GitLab Merge Request 事件。
func (s *Server) processPreviewWebhook(w http.ResponseWriter, r *http.Request, project model.Project, ev previewWebhookEvent) {
	if !webhookRepoMatches(project.RepoRef, ev.Repo) {
		writeError(w, r, http.StatusUnprocessableEntity, "WEBHOOK_REPO_MISMATCH", "Webhook 事件仓库与项目仓库不匹配")
		return
	}
	if ev.Number <= 0 {
		s.finishWebhookIgnored(w, "preview_number_invalid")
		return
	}
	action := strings.ToLower(strings.TrimSpace(ev.Action))
	switch action {
	case "closed", "close", "merge", "merged":
		s.closePreviewFromWebhook(w, r, project, ev)
		return
	case "opened", "reopened", "synchronize", "open", "reopen", "update":
	default:
		s.finishWebhookIgnored(w, "preview_action_ignored")
		return
	}
	if !project.PreviewEnabled {
		s.finishWebhookIgnored(w, "preview_disabled")
		return
	}
	if project.Status != model.ProjectReady {
		s.finishWebhookIgnored(w, "project_not_ready")
		return
	}
	commit := strings.TrimSpace(ev.CommitSHA)
	ref := commit
	if !validCommitRef(commit) {
		ref = strings.TrimSpace(ev.SourceBranch)
		commit = ""
	}
	if ref == "" {
		s.finishWebhookIgnored(w, "preview_ref_missing")
		return
	}
	ctx := r.Context()
	existing, err := s.store.GetProjectPreviewByNumber(ctx, project.ID, ev.Number)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}
	if err == nil && existing.CommitSHA == commit && commit != "" && existing.BuildID != nil &&
		(existing.Status == model.PreviewPending || existing.Status == model.PreviewDeploying || existing.Status == model.PreviewActive) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "deduplicated",
			"reason":  "preview_unchanged",
			"preview": existing,
		})
		return
	}
	_, target, hasTarget, err := s.primaryEnvironmentTarget(ctx, project)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !hasTarget {
		s.finishWebhookIgnored(w, "preview_no_target")
		return
	}
	if strings.TrimSpace(target.BaseDomain) == "" {
		s.finishWebhookIgnored(w, "preview_no_base_domain")
		return
	}
	appName := previewAppName(project, ev.Number)
	host := previewHost(appName, target.BaseDomain)
	environment := previewEnvironmentName(ev.Number)
	expiresAt := s.now().Add(time.Duration(previewTTLFor(project)) * time.Minute)

	created, reused, err := s.triggerBuild(ctx, project, createBuildRequest{Ref: ref}, nil)
	if err != nil {
		s.auditContext(ctx, nil, &project.SpaceID, "webhook.preview", "project", project.ID.String(), "FAILURE")
		s.writeBuildTriggerError(w, r, err)
		return
	}
	preview, err := s.store.UpsertProjectPreview(ctx, model.ProjectPreview{
		ID:           uuidNew(),
		SpaceID:      project.SpaceID,
		ProjectID:    project.ID,
		Provider:     ev.Provider,
		PRNumber:     ev.Number,
		Title:        cleanRunnerMeta(ev.Title, 200),
		SourceBranch: cleanRunnerMeta(ev.SourceBranch, 200),
		TargetBranch: cleanRunnerMeta(ev.TargetBranch, 200),
		Ref:          ref,
		CommitSHA:    commit,
		Status:       model.PreviewPending,
		BuildID:      &created.ID,
		TargetID:     &target.ID,
		Environment:  environment,
		Namespace:    target.Namespace,
		AppName:      appName,
		Host:         host,
		LastEventAt:  s.now(),
		ExpiresAt:    expiresAt,
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	preview = s.refreshPreviewGate(ctx, project, preview, ev.CommitSHA)
	if reused {
		switch created.Status {
		case model.BuildSucceeded:
			// 重放/重开 PR 时可能复用已完成构建：直接按现有产物触发预览部署。
			if artifacts, listErr := s.store.ListArtifactsByBuild(ctx, created.ID); listErr == nil && len(artifacts) > 0 {
				s.maybeDeployPreview(ctx, created, artifacts)
				if latest, getErr := s.store.GetProjectPreviewByNumber(ctx, project.ID, ev.Number); getErr == nil {
					preview = latest
				}
			}
		case model.BuildFailed, model.BuildTimeout:
			_, _ = s.store.UpdateProjectPreviewDeploy(ctx, preview.ID, model.PreviewFailed, nil, "",
				firstNonEmptyString(created.ErrorCode, "BUILD_FAILED"), firstNonEmptyString(created.ErrorDetail, "预览构建失败"), s.now())
			if latest, getErr := s.store.GetProjectPreviewByNumber(ctx, project.ID, ev.Number); getErr == nil {
				preview = latest
			}
		}
	}
	if err := s.store.MarkProjectWebhookTriggered(ctx, project.ID, created.ID, s.now()); err != nil && s.log != nil {
		s.log.Warn("mark webhook triggered failed", "project_id", project.ID, "error", err)
	}
	s.auditContext(ctx, nil, &project.SpaceID, "webhook.preview", "project_preview", preview.ID.String(), "SUCCESS")
	code := http.StatusAccepted
	status := "preview_triggered"
	if reused {
		code = http.StatusOK
		status = "deduplicated"
	}
	writeJSON(w, code, map[string]any{
		"status":       status,
		"deduplicated": reused,
		"build_id":     created.ID,
		"preview":      preview,
	})
}

func (s *Server) closePreviewFromWebhook(w http.ResponseWriter, r *http.Request, project model.Project, ev previewWebhookEvent) {
	preview, err := s.store.GetProjectPreviewByNumber(r.Context(), project.ID, ev.Number)
	if errors.Is(err, store.ErrNotFound) {
		s.finishWebhookIgnored(w, "preview_not_found")
		return
	}
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if preview.Status == model.PreviewClosed || preview.Status == model.PreviewExpired {
		s.finishWebhookIgnored(w, "preview_already_closed")
		return
	}
	updated, cleanupErr := s.closePreview(r.Context(), preview, model.PreviewClosed)
	payload := map[string]any{"status": "preview_closed", "preview": updated}
	if cleanupErr != nil {
		payload["warning"] = "预览资源清理失败：" + cleanupErr.Error()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) closePreview(ctx context.Context, preview model.ProjectPreview, status string) (model.ProjectPreview, error) {
	cleanupErr := s.cleanupPreviewResources(ctx, preview)
	detail := ""
	if cleanupErr != nil {
		detail = "资源清理失败：" + cleanupErr.Error()
	}
	updated, err := s.store.CloseProjectPreview(ctx, preview.ID, status, detail, s.now())
	if err != nil {
		return model.ProjectPreview{}, err
	}
	if project, loadErr := s.store.GetProject(ctx, preview.SpaceID, preview.ProjectID); loadErr == nil && project.PRGateEnabled {
		updated = s.refreshPreviewGate(ctx, project, updated)
	}
	action := "preview.close"
	if status == model.PreviewExpired {
		action = "preview.expire"
	}
	result := "SUCCESS"
	if cleanupErr != nil {
		result = "FAILURE"
	}
	s.auditContext(ctx, nil, &preview.SpaceID, action, "project_preview", preview.ID.String(), result)
	return updated, cleanupErr
}

func (s *Server) cleanupPreviewResources(ctx context.Context, preview model.ProjectPreview) error {
	if preview.DeploymentID == nil {
		return nil
	}
	dep, err := s.store.GetDeployment(ctx, *preview.DeploymentID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	target, err := s.store.GetTarget(ctx, preview.SpaceID, dep.TargetID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	cluster, err := s.clusterForDeployment(ctx, target)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return cluster.DeleteManifest(runCtx, dep.Namespace, []byte(dep.ManifestYAML))
}

// StartPreviewExpiryScheduler 每分钟扫描到期未关闭的 PR/MR 预览环境：
// 先清理已到期资源，再向即将到期的预览发送一次提醒。
func (s *Server) StartPreviewExpiryScheduler(ctx context.Context) {
	go func() {
		s.expirePreviews(ctx)
		s.remindExpiringPreviews(ctx)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.expirePreviews(ctx)
				s.remindExpiringPreviews(ctx)
			}
		}
	}()
}

// remindExpiringPreviews 对 30 分钟内到期且尚未提醒过的预览发送到期通知。
func (s *Server) remindExpiringPreviews(ctx context.Context) []model.ProjectPreview {
	now := s.now()
	items, err := s.store.ClaimExpiringProjectPreviews(ctx, now, now.Add(previewExpiryReminderLead), 20)
	if err != nil {
		if s.log != nil {
			s.log.Warn("preview expiry reminder scan failed", "error", err)
		}
		return nil
	}
	for _, preview := range items {
		project, err := s.store.GetProject(ctx, preview.SpaceID, preview.ProjectID)
		if err != nil {
			continue
		}
		s.notifyPreviewExpiring(project, preview)
		s.auditContext(ctx, nil, &preview.SpaceID, "preview.remind", "project_preview", preview.ID.String(), "SUCCESS")
	}
	return items
}

func (s *Server) notifyPreviewExpiring(project model.Project, preview model.ProjectPreview) {
	lines := []string{
		"PR/MR：#" + fmt.Sprint(preview.PRNumber),
		"标题：" + fallbackText(preview.Title, "—"),
		"环境：" + fallbackText(preview.Environment, "—"),
		"访问地址：" + fallbackText(preview.Host, "—"),
		"到期时间：" + preview.ExpiresAt.Format(time.RFC3339),
	}
	msg := notify.Message{Title: "预览环境即将到期", Lines: lines}
	if base := s.publicBase(context.Background()); base != "" {
		msg.URL = base + "/#/projects/" + project.ID.String()
	}
	s.dispatchNotification(preview.SpaceID, preview.ProjectID, model.NotifyEventPreviewExpiring, msg)
}

func (s *Server) expirePreviews(ctx context.Context) []model.ProjectPreview {
	expired, err := s.store.ClaimExpiredProjectPreviews(ctx, s.now(), 20)
	if err != nil {
		if s.log != nil {
			s.log.Warn("preview expiry scan failed", "error", err)
		}
		return nil
	}
	for _, preview := range expired {
		cleanupErr := s.cleanupPreviewResources(ctx, preview)
		result := "SUCCESS"
		detail := ""
		if cleanupErr != nil {
			result = "FAILURE"
			detail = "资源清理失败：" + cleanupErr.Error()
			if updated, err := s.store.CloseProjectPreview(ctx, preview.ID, model.PreviewExpired, detail, s.now()); err == nil {
				preview = updated
			}
		}
		s.auditContext(ctx, nil, &preview.SpaceID, "preview.expire", "project_preview", preview.ID.String(), result)
	}
	return expired
}

// maybeDeployPreview 在预览构建成功后生成 spec/plan 并在主 target namespace 中部署独立 appName。
func (s *Server) maybeDeployPreview(ctx context.Context, build model.Build, artifacts []model.ImageArtifact) {
	if len(artifacts) == 0 {
		return
	}
	preview, err := s.store.GetProjectPreviewByBuild(ctx, build.ID)
	if err != nil {
		return
	}
	if preview.Status == model.PreviewClosed || preview.Status == model.PreviewExpired || preview.Status == model.PreviewFailed {
		return
	}
	if !preview.ExpiresAt.IsZero() && !preview.ExpiresAt.After(s.now()) {
		_, _ = s.closePreview(ctx, preview, model.PreviewExpired)
		return
	}
	project, err := s.store.GetProject(ctx, preview.SpaceID, preview.ProjectID)
	if err != nil {
		return
	}
	if !project.PreviewEnabled {
		_, _ = s.store.UpdateProjectPreviewDeploy(ctx, preview.ID, model.PreviewFailed, nil, "", "PREVIEW_DISABLED", "项目已关闭 PR/MR 预览环境", s.now())
		return
	}
	if s.deployAsync {
		go s.runPreviewDeploy(context.Background(), preview, project, build, artifacts)
		return
	}
	s.runPreviewDeploy(ctx, preview, project, build, artifacts)
}

func (s *Server) runPreviewDeploy(parent context.Context, preview model.ProjectPreview, project model.Project, build model.Build, artifacts []model.ImageArtifact) {
	runCtx, cancel := context.WithTimeout(parent, autoDeployTimeout)
	defer cancel()
	finishFail := func(code, detail string) {
		_, _ = s.store.UpdateProjectPreviewDeploy(runCtx, preview.ID, model.PreviewFailed, nil, "", code, detail, s.now())
		s.auditContext(runCtx, nil, &preview.SpaceID, "preview.deploy", "project_preview", preview.ID.String(), "FAILURE")
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			if s.log != nil {
				s.log.Error("preview deploy panic", "preview_id", preview.ID, "error", fmt.Sprint(recovered))
			}
			finishFail("PREVIEW_DEPLOY_PANIC", "预览部署异常终止")
		}
	}()
	if preview.TargetID == nil {
		finishFail("PREVIEW_NO_TARGET", "预览记录缺少 target")
		return
	}
	target, err := s.store.GetTarget(runCtx, preview.SpaceID, *preview.TargetID)
	if err != nil {
		finishFail("TARGET_LOAD_FAILED", "读取部署目标失败："+err.Error())
		return
	}
	if strings.TrimSpace(preview.Host) == "" {
		finishFail("PREVIEW_NO_HOST", "预览环境缺少访问域名")
		return
	}
	sc, err := s.store.GetSourceConnection(runCtx, project.ID)
	if err != nil {
		finishFail("SOURCE_CONFIG_FAILED", "读取仓库配置失败："+err.Error())
		return
	}
	files, err := s.readSpecEvidence(runCtx, project, sc, build, nil)
	if err != nil {
		finishFail("SOURCE_READ_FAILED", "读取仓库文件失败："+err.Error())
		return
	}
	previewProject := project
	previewProject.AppName = preview.AppName
	environment := firstNonEmptyString(preview.Environment, previewEnvironmentName(preview.PRNumber))
	artifact := pickAutoDeployArtifact(project, artifacts)
	gen, err := s.generateSpec(runCtx, previewProject, build, artifact, files, target, true, preview.Host, "rules", environment, uuidNil(), nil)
	if err != nil {
		finishFail("SPEC_GENERATE_FAILED", "生成预览 spec 失败："+err.Error())
		return
	}
	if gen.Spec.Status != model.SpecPendingConfirm {
		finishFail("SPEC_NOT_READY", autoDeploySkipReason(gen))
		return
	}
	var current appspec.AppSpec
	if err := json.Unmarshal(gen.Spec.AppSpecJSON, &current); err != nil {
		finishFail("SPEC_INVALID", "生成的预览 spec 无法解析")
		return
	}
	plan, err := s.planForSpec(runCtx, uuidNil(), gen.Spec, previewProject, target, target.Namespace, current)
	if err != nil {
		finishFail("PLAN_FAILED", "生成部署计划失败："+err.Error())
		return
	}
	// 部署前确认预览仍处于打开状态，避免关闭事件后仍创建新部署。
	fresh, err := s.store.GetProjectPreviewByNumber(runCtx, preview.ProjectID, preview.PRNumber)
	if err != nil || fresh.Status == model.PreviewClosed || fresh.Status == model.PreviewExpired {
		return
	}
	buildID := build.ID
	deployment, err := s.createDeploymentRecord(runCtx, previewProject, gen.Spec, plan, target, nil, &buildID, nil, uuidNil())
	if err != nil {
		finishFail("DEPLOY_CREATE_FAILED", "创建预览部署失败："+err.Error())
		return
	}
	deploymentID := deployment.ID
	if _, err := s.store.UpdateProjectPreviewDeploy(runCtx, preview.ID, model.PreviewDeploying, &deploymentID, "", "", "", s.now()); err != nil {
		if s.log != nil {
			s.log.Warn("preview: mark deploying failed", "preview_id", preview.ID, "error", err)
		}
	}
	s.addDeployEvent(runCtx, deployment.ID, "PREVIEW", fmt.Sprintf("PR/MR #%d 预览环境部署（app=%s，host=%s）", preview.PRNumber, preview.AppName, preview.Host))
	s.auditContext(runCtx, nil, &preview.SpaceID, "preview.deploy", "deployment", deployment.ID.String(), "SUCCESS")
	s.executeDeployment(runCtx, deployment, plan, gen.Spec, previewProject, target, nil, false)
	latest, err := s.store.GetDeployment(runCtx, deployment.ID)
	if err != nil {
		finishFail("DEPLOY_STATUS_UNKNOWN", "无法读取预览部署结果："+err.Error())
		return
	}
	if latest.Status == model.DeploySucceeded {
		url := "https://" + preview.Host + "/"
		updated, err := s.store.UpdateProjectPreviewDeploy(runCtx, preview.ID, model.PreviewActive, &deployment.ID, url, "", "", s.now())
		if err != nil {
			if s.log != nil {
				s.log.Warn("preview: mark active failed", "preview_id", preview.ID, "error", err)
			}
			return
		}
		s.refreshPreviewGate(runCtx, project, updated)
		s.auditContext(runCtx, nil, &preview.SpaceID, "preview.active", "project_preview", updated.ID.String(), "SUCCESS")
		return
	}
	code := firstNonEmptyString(latest.ErrorCode, "DEPLOY_FAILED")
	detail := firstNonEmptyString(latest.ErrorDetail, "预览部署未成功")
	updated, updateErr := s.store.UpdateProjectPreviewDeploy(runCtx, preview.ID, model.PreviewFailed, &deployment.ID, "", code, detail, s.now())
	if updateErr == nil {
		s.refreshPreviewGate(runCtx, project, updated)
	}
	s.auditContext(runCtx, nil, &preview.SpaceID, "preview.deploy", "project_preview", preview.ID.String(), "FAILURE")
}

// uuidNil/uuidNew 避免在多个文件中重复导入 uuid 别名。
func uuidNil() uuid.UUID { return uuid.Nil }
func uuidNew() uuid.UUID { return uuid.New() }

func (s *Server) handleListProjectPreviews(w http.ResponseWriter, r *http.Request) {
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
	items, err := s.store.ListProjectPreviews(r.Context(), sid, pid, 50)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCloseProjectPreview(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	prid, ok := pathUUID(w, r, "prid", "资源不存在")
	if !ok {
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	preview, ok := s.findProjectPreview(w, r, sid, pid, prid)
	if !ok {
		return
	}
	if preview.Status == model.PreviewClosed || preview.Status == model.PreviewExpired {
		writeJSON(w, http.StatusOK, map[string]any{"preview": preview})
		return
	}
	updated, cleanupErr := s.closePreview(r.Context(), preview, model.PreviewClosed)
	payload := map[string]any{"preview": updated}
	if cleanupErr != nil {
		payload["warning"] = "预览资源清理失败：" + cleanupErr.Error()
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) findProjectPreview(w http.ResponseWriter, r *http.Request, sid, pid, prid uuid.UUID) (model.ProjectPreview, bool) {
	items, err := s.store.ListProjectPreviews(r.Context(), sid, pid, 100)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.ProjectPreview{}, false
	}
	for _, item := range items {
		if item.ID == prid {
			return item, true
		}
	}
	writeError(w, r, http.StatusNotFound, CodeNotFound, "预览环境不存在")
	return model.ProjectPreview{}, false
}

type renewProjectPreviewRequest struct {
	ExtendMinutes *int `json:"extend_minutes"`
}

// handleRenewProjectPreview 手动续期预览环境：在现有到期时间上延长，清空提醒标记。
func (s *Server) handleRenewProjectPreview(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	prid, ok := pathUUID(w, r, "prid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	var req renewProjectPreviewRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	extend := previewTTLFor(project)
	if req.ExtendMinutes != nil {
		normalized, valid := normalizePreviewTTL(*req.ExtendMinutes)
		if !valid || *req.ExtendMinutes == 0 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "extend_minutes 必须在 15-10080 之间")
			return
		}
		extend = normalized
	}
	preview, ok := s.findProjectPreview(w, r, sid, pid, prid)
	if !ok {
		return
	}
	if preview.Status == model.PreviewClosed || preview.Status == model.PreviewExpired {
		writeError(w, r, http.StatusBadRequest, "PREVIEW_CLOSED", "已关闭或过期的预览环境不能续期")
		return
	}
	now := s.now()
	base := preview.ExpiresAt
	if base.Before(now) {
		base = now
	}
	newExpiry := base.Add(time.Duration(extend) * time.Minute)
	maxExpiry := now.Add(maxPreviewTTLMinutes * time.Minute)
	if newExpiry.After(maxExpiry) {
		newExpiry = maxExpiry
	}
	if !newExpiry.After(preview.ExpiresAt) {
		writeError(w, r, http.StatusBadRequest, "PREVIEW_TTL_MAX", fmt.Sprintf("续期后有效期不能超过最大 TTL（%d 分钟）", maxPreviewTTLMinutes))
		return
	}
	updated, err := s.store.RenewProjectPreview(r.Context(), preview.ID, newExpiry, now)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "preview.renew", "project_preview", preview.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"preview": updated})
}

// handleRefreshProjectPreviewGate 手动重新计算 PR/MR 审批门禁并写入提交状态。
func (s *Server) handleRefreshProjectPreviewGate(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	prid, ok := pathUUID(w, r, "prid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !project.PRGateEnabled {
		writeError(w, r, http.StatusBadRequest, "PR_GATE_DISABLED", "项目未启用 PR 审批门禁")
		return
	}
	preview, ok := s.findProjectPreview(w, r, sid, pid, prid)
	if !ok {
		return
	}
	updated := s.refreshPreviewGate(r.Context(), project, preview)
	s.audit(r, &sid, "preview.gate.refresh", "project_preview", preview.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"preview": updated})
}
