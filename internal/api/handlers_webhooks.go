// SPDX-License-Identifier: Apache-2.0

package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	webhookSecretBytes  = 32
	maxWebhookBodyBytes = 2 << 20
	maxWebhookRefs      = 20
	maxWebhookRefSize   = 255
)

// webhookAAD 绑定项目 Webhook 密钥密文，防止密文在项目间搬移。
func webhookAAD(spaceID, projectID uuid.UUID) string {
	return spaceID.String() + ":project-webhook:" + projectID.String()
}

func webhookProvider(project model.Project) string {
	switch project.SourceKind {
	case model.SourceGitHub:
		return "github"
	case model.SourceGitLab:
		return "gitlab"
	}
	return ""
}

func webhookPath(project model.Project) string {
	provider := webhookProvider(project)
	if provider == "" {
		return ""
	}
	return "/api/v1/webhooks/" + provider + "/" + project.ID.String()
}

func newWebhookSecret() (string, error) {
	raw := make([]byte, webhookSecretBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("生成 Webhook 密钥: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// normalizeWebhookRefs 规范化 webhook 分支/tag 白名单：支持可选 refs/heads/ 与 refs/tags/ 前缀，
// 仅做精确匹配，拒绝通配符与空白；空结果表示所有 ref。
func normalizeWebhookRefs(input []string) ([]string, error) {
	out := make([]string, 0, len(input))
	seen := map[string]bool{}
	for _, raw := range input {
		ref := strings.TrimSpace(raw)
		if ref == "" {
			continue
		}
		ref = strings.TrimPrefix(ref, "refs/heads/")
		ref = strings.TrimPrefix(ref, "refs/tags/")
		if ref == "" {
			return nil, errors.New("分支/tag 名称不能为空")
		}
		if len(ref) > maxWebhookRefSize {
			return nil, fmt.Errorf("分支/tag 名称不能超过 %d 个字符", maxWebhookRefSize)
		}
		if strings.ContainsAny(ref, "*? \t\r\n\x00") {
			return nil, fmt.Errorf("分支/tag 只做精确匹配，不能包含通配符或空白：%s", ref)
		}
		if strings.HasPrefix(ref, "refs/") {
			return nil, fmt.Errorf("分支/tag 只支持 refs/heads/ 或 refs/tags/ 前缀：%s", ref)
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	if len(out) > maxWebhookRefs {
		return nil, fmt.Errorf("最多配置 %d 个分支/tag", maxWebhookRefs)
	}
	return out, nil
}

func (s *Server) webhookStatus(r *http.Request, project model.Project) map[string]any {
	provider := webhookProvider(project)
	refs := project.WebhookRefs
	if refs == nil {
		refs = []string{}
	}
	path := webhookPath(project)
	url := ""
	if path != "" {
		url = s.publicBaseURL(r) + path
	}
	return map[string]any{
		"project_id":                 project.ID,
		"enabled":                    project.WebhookEnabled,
		"provider":                   provider,
		"supported":                  provider != "",
		"refs":                       refs,
		"secret_configured":          project.WebhookSecretEnc != "",
		"path":                       path,
		"url":                        url,
		"last_triggered_at":          project.WebhookLastTriggeredAt,
		"last_build_id":              project.WebhookLastBuildID,
		"preview_enabled":            project.PreviewEnabled,
		"preview_supported":          provider != "",
		"preview_ttl_minutes":        previewTTLFor(project),
		"preview_env":                project.PreviewEnv,
		"preview_replicas":           project.PreviewReplicas,
		"preview_cpu_request":        project.PreviewCPURequest,
		"preview_cpu_limit":          project.PreviewCPULimit,
		"preview_memory_request":     project.PreviewMemoryRequest,
		"preview_memory_limit":       project.PreviewMemoryLimit,
		"pr_gate_enabled":            project.PRGateEnabled,
		"pr_gate_required_approvals": project.PRGateRequiredApprovals,
	}
}

func previewSettingsOf(project model.Project) model.PreviewSettings {
	return model.PreviewSettings{
		Env:                   project.PreviewEnv,
		Replicas:              project.PreviewReplicas,
		CPURequest:            project.PreviewCPURequest,
		CPULimit:              project.PreviewCPULimit,
		MemoryRequest:         project.PreviewMemoryRequest,
		MemoryLimit:           project.PreviewMemoryLimit,
		GateEnabled:           project.PRGateEnabled,
		GateRequiredApprovals: project.PRGateRequiredApprovals,
	}
}

func (s *Server) handleGetProjectWebhook(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhook": s.webhookStatus(r, project)})
}

type updateProjectWebhookRequest struct {
	Enabled                 *bool     `json:"enabled"`
	Refs                    *[]string `json:"refs"`
	PreviewEnabled          *bool     `json:"preview_enabled"`
	PreviewTTLMinutes       *int      `json:"preview_ttl_minutes"`
	PreviewEnv              *string   `json:"preview_env"`
	PreviewReplicas         *int      `json:"preview_replicas"`
	PreviewCPURequest       *string   `json:"preview_cpu_request"`
	PreviewCPULimit         *string   `json:"preview_cpu_limit"`
	PreviewMemoryRequest    *string   `json:"preview_memory_request"`
	PreviewMemoryLimit      *string   `json:"preview_memory_limit"`
	PRGateEnabled           *bool     `json:"pr_gate_enabled"`
	PRGateRequiredApprovals *int      `json:"pr_gate_required_approvals"`
}

func (s *Server) handleUpdateProjectWebhook(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	var req updateProjectWebhookRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	enabled := project.WebhookEnabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	refs := project.WebhookRefs
	if req.Refs != nil {
		normalized, err := normalizeWebhookRefs(*req.Refs)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
			return
		}
		refs = normalized
	}
	if refs == nil {
		refs = []string{}
	}
	if enabled && webhookProvider(project) == "" {
		writeError(w, r, http.StatusBadRequest, "WEBHOOK_UNSUPPORTED", "只有 GitHub 与自建 GitLab 项目支持 Webhook 自动构建")
		return
	}
	previewEnabled := project.PreviewEnabled
	previewRequested := false
	if req.PreviewEnabled != nil {
		previewEnabled = *req.PreviewEnabled
		previewRequested = *req.PreviewEnabled
	}
	previewTTL := previewTTLFor(project)
	if req.PreviewTTLMinutes != nil {
		normalized, ok := normalizePreviewTTL(*req.PreviewTTLMinutes)
		if !ok {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "preview_ttl_minutes 必须在 15-10080 之间")
			return
		}
		previewTTL = normalized
	}
	if previewEnabled {
		if webhookProvider(project) == "" {
			writeError(w, r, http.StatusBadRequest, "WEBHOOK_UNSUPPORTED", "只有 GitHub 与自建 GitLab 项目支持 PR/MR 预览环境")
			return
		}
		if !enabled && previewRequested {
			writeError(w, r, http.StatusBadRequest, "PREVIEW_REQUIRES_WEBHOOK", "PR/MR 预览环境需要同时启用 Webhook 自动构建")
			return
		}
	}
	if !enabled {
		previewEnabled = false
	}
	settings := previewSettingsOf(project)
	if req.PreviewEnv != nil {
		normalized, err := normalizePreviewEnv(*req.PreviewEnv)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
			return
		}
		settings.Env = normalized
	}
	if req.PreviewReplicas != nil {
		settings.Replicas = *req.PreviewReplicas
	}
	if req.PreviewCPURequest != nil {
		settings.CPURequest = *req.PreviewCPURequest
	}
	if req.PreviewCPULimit != nil {
		settings.CPULimit = *req.PreviewCPULimit
	}
	if req.PreviewMemoryRequest != nil {
		settings.MemoryRequest = *req.PreviewMemoryRequest
	}
	if req.PreviewMemoryLimit != nil {
		settings.MemoryLimit = *req.PreviewMemoryLimit
	}
	if req.PRGateEnabled != nil {
		settings.GateEnabled = *req.PRGateEnabled
	}
	if req.PRGateRequiredApprovals != nil {
		settings.GateRequiredApprovals = *req.PRGateRequiredApprovals
	}
	if err := validatePreviewResource(&settings); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	if settings.GateEnabled && previewEnabled && webhookProvider(project) == "" {
		writeError(w, r, http.StatusBadRequest, "WEBHOOK_UNSUPPORTED", "PR 审批门禁只支持 GitHub 与自建 GitLab 项目")
		return
	}
	var secretEnc *string
	secretPlain := ""
	if enabled && project.WebhookSecretEnc == "" {
		secret, err := newWebhookSecret()
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		encrypted, err := s.enc.Encrypt([]byte(secret), webhookAAD(sid, pid))
		if err != nil {
			s.log.Error("encrypt webhook secret failed", "project_id", pid, "error", err)
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
			return
		}
		secretEnc = &encrypted
		secretPlain = secret
	}
	updated, err := s.store.UpdateProjectWebhook(r.Context(), sid, pid, enabled, refs, secretEnc)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if previewEnabled != project.PreviewEnabled || previewTTL != project.PreviewTTLMinutes || settings != previewSettingsOf(project) {
		updated, err = s.store.UpdateProjectPreview(r.Context(), sid, pid, previewEnabled, previewTTL, settings)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
	}
	s.audit(r, &sid, "project.webhook.update", "project", pid.String(), "SUCCESS")
	payload := map[string]any{"webhook": s.webhookStatus(r, updated), "project": updated}
	if secretPlain != "" {
		payload["secret"] = secretPlain
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) handleRotateProjectWebhook(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if webhookProvider(project) == "" {
		writeError(w, r, http.StatusBadRequest, "WEBHOOK_UNSUPPORTED", "只有 GitHub 与自建 GitLab 项目支持 Webhook 自动构建")
		return
	}
	secret, err := newWebhookSecret()
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	encrypted, err := s.enc.Encrypt([]byte(secret), webhookAAD(sid, pid))
	if err != nil {
		s.log.Error("encrypt webhook secret failed", "project_id", pid, "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return
	}
	refs := project.WebhookRefs
	if refs == nil {
		refs = []string{}
	}
	updated, err := s.store.UpdateProjectWebhook(r.Context(), sid, pid, true, refs, &encrypted)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "project.webhook.rotate", "project", pid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"webhook": s.webhookStatus(r, updated),
		"project": updated,
		"secret":  secret,
	})
}

func (s *Server) handleDeleteProjectWebhook(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	refs := project.WebhookRefs
	if refs == nil {
		refs = []string{}
	}
	cleared := ""
	updated, err := s.store.UpdateProjectWebhook(r.Context(), sid, pid, false, refs, &cleared)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if updated.PreviewEnabled {
		if previewUpdated, previewErr := s.store.UpdateProjectPreview(r.Context(), sid, pid, false, previewTTLFor(updated), previewSettingsOf(updated)); previewErr == nil {
			updated = previewUpdated
		}
	}
	s.audit(r, &sid, "project.webhook.delete", "project", pid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"webhook": s.webhookStatus(r, updated), "project": updated})
}

// ---------- 公开回调入口 ----------

type webhookDelivery struct {
	Repo    string
	Ref     string
	After   string
	Deleted bool
}

func readWebhookJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodeValidation, "Webhook 请求体过大")
			return false
		}
		writeError(w, r, http.StatusBadRequest, CodeValidation, "读取 Webhook 请求体失败")
		return false
	}
	if err := json.Unmarshal(body, dst); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "Webhook 事件不是合法 JSON")
		return false
	}
	return true
}

func (s *Server) loadWebhookProject(w http.ResponseWriter, r *http.Request, expectedProvider string) (model.Project, string, bool) {
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return model.Project{}, "", false
	}
	project, err := s.store.GetProjectByID(r.Context(), pid)
	if err != nil {
		// 不存在、已禁用或来源不匹配统一 404，避免公开入口泄露项目状态。
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return model.Project{}, "", false
		}
		s.log.Error("load webhook project failed", "project_id", pid, "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return model.Project{}, "", false
	}
	if !project.WebhookEnabled || project.WebhookSecretEnc == "" || webhookProvider(project) != expectedProvider {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return model.Project{}, "", false
	}
	secret, err := s.enc.Decrypt(project.WebhookSecretEnc, webhookAAD(project.SpaceID, project.ID))
	if err != nil {
		s.log.Error("decrypt webhook secret failed", "project_id", project.ID, "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return model.Project{}, "", false
	}
	return project, string(secret), true
}

func webhookRepoMatches(projectRepo, eventRepo string) bool {
	projectRepo = strings.Trim(strings.TrimSpace(projectRepo), "/")
	eventRepo = strings.Trim(strings.TrimSpace(eventRepo), "/")
	if projectRepo == "" || eventRepo == "" {
		return true
	}
	return strings.EqualFold(projectRepo, eventRepo)
}

func parseWebhookRef(raw string) (name, kind string, ok bool) {
	raw = strings.TrimSpace(raw)
	switch {
	case strings.HasPrefix(raw, "refs/heads/"):
		name = strings.TrimPrefix(raw, "refs/heads/")
		kind = "branch"
	case strings.HasPrefix(raw, "refs/tags/"):
		name = strings.TrimPrefix(raw, "refs/tags/")
		kind = "tag"
	default:
		return "", "", false
	}
	if name == "" || len(name) > maxWebhookRefSize || strings.ContainsAny(name, "\r\n\x00") {
		return "", "", false
	}
	return name, kind, true
}

func isZeroGitSHA(sha string) bool {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return true
	}
	for _, r := range sha {
		if r != '0' {
			return false
		}
	}
	return true
}

func sameWebhookToken(got, want string) bool {
	if got == "" || want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (s *Server) finishWebhookIgnored(w http.ResponseWriter, reason string) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ignored", "reason": reason})
}

func (s *Server) triggerWebhookBuild(w http.ResponseWriter, r *http.Request, project model.Project, ref, refKind string) {
	if project.Status != model.ProjectReady {
		s.finishWebhookIgnored(w, "project_not_ready")
		return
	}
	created, reused, err := s.triggerBuild(r.Context(), project, createBuildRequest{Ref: ref, RefKind: refKind}, nil)
	if err != nil {
		if s.log != nil {
			s.log.Warn("webhook build trigger failed", "project_id", project.ID, "ref", ref, "error", err)
		}
		s.auditContext(r.Context(), nil, &project.SpaceID, "webhook.build", "project", project.ID.String(), "FAILURE")
		s.writeBuildTriggerError(w, r, err)
		return
	}
	if err := s.store.MarkProjectWebhookTriggered(r.Context(), project.ID, created.ID, s.now()); err != nil {
		s.log.Warn("mark webhook triggered failed", "project_id", project.ID, "error", err)
	}
	s.auditContext(r.Context(), nil, &project.SpaceID, "webhook.build", "build", created.ID.String(), "SUCCESS")
	status := "queued"
	code := http.StatusAccepted
	if reused {
		status = "deduplicated"
		code = http.StatusOK
	}
	writeJSON(w, code, map[string]any{
		"status":       status,
		"build_id":     created.ID,
		"ref":          created.Ref,
		"commit_sha":   created.CommitSHA,
		"deduplicated": reused,
	})
}

// handleGitHubWebhook 校验 X-Hub-Signature-256 后处理 push 事件。
func (s *Server) handleGitHubWebhook(w http.ResponseWriter, r *http.Request) {
	project, secret, ok := s.loadWebhookProject(w, r, "github")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, r, http.StatusRequestEntityTooLarge, CodeValidation, "Webhook 请求体过大")
			return
		}
		writeError(w, r, http.StatusBadRequest, CodeValidation, "读取 Webhook 请求体失败")
		return
	}
	signature := strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	const sigPrefix = "sha256="
	if !strings.HasPrefix(signature, sigPrefix) {
		writeError(w, r, http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED", "Webhook 签名缺失或格式不正确")
		return
	}
	got, err := hex.DecodeString(strings.TrimPrefix(signature, sigPrefix))
	if err != nil || len(got) != sha256.Size {
		writeError(w, r, http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED", "Webhook 签名缺失或格式不正确")
		return
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	expected := mac.Sum(nil)
	if subtle.ConstantTimeCompare(got, expected) != 1 {
		writeError(w, r, http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED", "Webhook 签名校验失败")
		return
	}
	eventName := strings.TrimSpace(r.Header.Get("X-GitHub-Event"))
	if eventName == "ping" {
		writeJSON(w, http.StatusOK, map[string]any{"status": "pong"})
		return
	}
	if eventName == "pull_request" {
		var payload struct {
			Action     string `json:"action"`
			Number     int    `json:"number"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			PullRequest struct {
				Title string `json:"title"`
				Draft bool   `json:"draft"`
				Head  struct {
					Ref string `json:"ref"`
					SHA string `json:"sha"`
				} `json:"head"`
				Base struct {
					Ref string `json:"ref"`
				} `json:"base"`
			} `json:"pull_request"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "Webhook 事件不是合法 JSON")
			return
		}
		if payload.PullRequest.Draft && strings.ToLower(payload.Action) != "closed" {
			s.finishWebhookIgnored(w, "preview_draft")
			return
		}
		s.processPreviewWebhook(w, r, project, previewWebhookEvent{
			Provider:     "github",
			Action:       payload.Action,
			Number:       payload.Number,
			Title:        payload.PullRequest.Title,
			SourceBranch: payload.PullRequest.Head.Ref,
			TargetBranch: payload.PullRequest.Base.Ref,
			CommitSHA:    payload.PullRequest.Head.SHA,
			Repo:         payload.Repository.FullName,
		})
		return
	}
	if eventName == "pull_request_review" {
		var payload struct {
			Action string `json:"action"`
			Review struct {
				State string `json:"state"`
			} `json:"review"`
			Number     int `json:"number"`
			Repository struct {
				FullName string `json:"full_name"`
			} `json:"repository"`
			PullRequest struct {
				Number int `json:"number"`
				Head   struct {
					SHA string `json:"sha"`
				} `json:"head"`
			} `json:"pull_request"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "Webhook 事件不是合法 JSON")
			return
		}
		number := payload.Number
		if number <= 0 {
			number = payload.PullRequest.Number
		}
		action := strings.ToLower(strings.TrimSpace(payload.Action))
		if action != "submitted" && action != "dismissed" && action != "edited" {
			s.finishWebhookIgnored(w, "review_action_ignored")
			return
		}
		preview, ok := s.refreshPreviewGateFromWebhook(r.Context(), project, number, payload.Repository.FullName, payload.PullRequest.Head.SHA)
		if !ok {
			s.finishWebhookIgnored(w, "gate_ignored")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "gate_refreshed", "preview": preview})
		return
	}
	if eventName != "push" {
		s.finishWebhookIgnored(w, "event_not_supported")
		return
	}
	var payload struct {
		Ref        string `json:"ref"`
		After      string `json:"after"`
		Deleted    bool   `json:"deleted"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "Webhook 事件不是合法 JSON")
		return
	}
	s.processWebhookDelivery(w, r, project, webhookDelivery{
		Repo:    payload.Repository.FullName,
		Ref:     payload.Ref,
		After:   payload.After,
		Deleted: payload.Deleted,
	})
}

// handleGitLabWebhook 校验 X-Gitlab-Token 后处理 Push Hook / Tag Push Hook 事件。
func (s *Server) handleGitLabWebhook(w http.ResponseWriter, r *http.Request) {
	project, secret, ok := s.loadWebhookProject(w, r, "gitlab")
	if !ok {
		return
	}
	if !sameWebhookToken(strings.TrimSpace(r.Header.Get("X-Gitlab-Token")), secret) {
		writeError(w, r, http.StatusUnauthorized, "WEBHOOK_UNAUTHORIZED", "Webhook 令牌无效")
		return
	}
	eventName := strings.TrimSpace(r.Header.Get("X-Gitlab-Event"))
	if eventName == "Merge Request Hook" {
		var payload struct {
			ObjectAttributes struct {
				Action       string `json:"action"`
				IID          int    `json:"iid"`
				Title        string `json:"title"`
				SourceBranch string `json:"source_branch"`
				TargetBranch string `json:"target_branch"`
				LastCommit   struct {
					ID string `json:"id"`
				} `json:"last_commit"`
			} `json:"object_attributes"`
			Project struct {
				PathWithNamespace string `json:"path_with_namespace"`
			} `json:"project"`
		}
		if !readWebhookJSON(w, r, &payload) {
			return
		}
		action := strings.ToLower(strings.TrimSpace(payload.ObjectAttributes.Action))
		if action == "approved" || action == "unapproved" || action == "approval" {
			preview, ok := s.refreshPreviewGateFromWebhook(r.Context(), project, payload.ObjectAttributes.IID, payload.Project.PathWithNamespace, payload.ObjectAttributes.LastCommit.ID)
			if !ok {
				s.finishWebhookIgnored(w, "gate_ignored")
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "gate_refreshed", "preview": preview})
			return
		}
		s.processPreviewWebhook(w, r, project, previewWebhookEvent{
			Provider:     "gitlab",
			Action:       payload.ObjectAttributes.Action,
			Number:       payload.ObjectAttributes.IID,
			Title:        payload.ObjectAttributes.Title,
			SourceBranch: payload.ObjectAttributes.SourceBranch,
			TargetBranch: payload.ObjectAttributes.TargetBranch,
			CommitSHA:    payload.ObjectAttributes.LastCommit.ID,
			Repo:         payload.Project.PathWithNamespace,
		})
		return
	}
	if eventName != "Push Hook" && eventName != "Tag Push Hook" {
		s.finishWebhookIgnored(w, "event_not_supported")
		return
	}
	var payload struct {
		Ref         string `json:"ref"`
		Before      string `json:"before"`
		After       string `json:"after"`
		CheckoutSHA string `json:"checkout_sha"`
		Project     struct {
			PathWithNamespace string `json:"path_with_namespace"`
		} `json:"project"`
	}
	if !readWebhookJSON(w, r, &payload) {
		return
	}
	s.processWebhookDelivery(w, r, project, webhookDelivery{
		Repo:    payload.Project.PathWithNamespace,
		Ref:     payload.Ref,
		After:   payload.After,
		Deleted: isZeroGitSHA(payload.After),
	})
}

func (s *Server) processWebhookDelivery(w http.ResponseWriter, r *http.Request, project model.Project, delivery webhookDelivery) {
	if !webhookRepoMatches(project.RepoRef, delivery.Repo) {
		writeError(w, r, http.StatusUnprocessableEntity, "WEBHOOK_REPO_MISMATCH", "Webhook 事件仓库与项目仓库不匹配")
		return
	}
	refName, refKind, ok := parseWebhookRef(delivery.Ref)
	if !ok {
		s.finishWebhookIgnored(w, "ref_not_supported")
		return
	}
	if delivery.Deleted || isZeroGitSHA(delivery.After) {
		s.finishWebhookIgnored(w, "ref_deleted")
		return
	}
	if !autoDeployRefMatch(project.WebhookRefs, refName) && !s.autoDeployRuleAllowsRef(r.Context(), project, refName, refKind) {
		s.finishWebhookIgnored(w, "ref_filtered")
		return
	}
	s.triggerWebhookBuild(w, r, project, refName, refKind)
}
