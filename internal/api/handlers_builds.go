// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type createBuildRequest struct {
	Ref                  string                 `json:"ref"`
	RefKind              string                 `json:"-"`
	RegistryCredentialID string                 `json:"registry_credential_id"`
	ImageRepository      string                 `json:"image_repository"`
	DockerfilePaths      []string               `json:"dockerfile_paths"`
	BuildArgs            map[string]string      `json:"build_args"`
	Secrets              []model.BuildSecretRef `json:"secrets"`
	TimeoutSeconds       int                    `json:"timeout_seconds"`
	Tags                 []string               `json:"tags"`
}

const maxBuildTargets = 10
const maxBuildTags = 10

// dockerfileTargetSuffix 根据 Dockerfile 路径生成镜像仓库后缀，例如 services/api/Dockerfile → services-api。
func dockerfileTargetSuffix(dockerfilePath string) string {
	dir := path.Dir(dockerfilePath)
	base := path.Base(dockerfilePath)
	parts := []string{}
	if dir != "." && dir != "/" && dir != "" {
		parts = append(parts, strings.Split(dir, "/")...)
	}
	switch {
	case base == "Dockerfile":
	case strings.HasPrefix(base, "Dockerfile."):
		parts = append(parts, strings.TrimPrefix(base, "Dockerfile."))
	case strings.HasSuffix(base, ".Dockerfile"):
		parts = append(parts, strings.TrimSuffix(base, ".Dockerfile"))
	default:
		parts = append(parts, base)
	}
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.Join(parts, "-")) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_':
			b.WriteRune(r)
			prevDash = false
		case !prevDash && b.Len() > 0:
			b.WriteRune('-')
			prevDash = true
		}
	}
	suffix := strings.Trim(b.String(), "-.")
	if suffix == "" {
		return "image"
	}
	return suffix
}

var buildArgKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
var secretIDPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,63}$`)
var imageTagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// normalizeBuildTags 校验并去重自定义镜像 tag；未提供时返回 nil，沿用 buildTags 的默认规则。
func normalizeBuildTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > maxBuildTags {
		return nil, fmt.Errorf("tags 数量不能超过 %d", maxBuildTags)
	}
	seen := make(map[string]bool, len(raw))
	tags := make([]string, 0, len(raw))
	for _, item := range raw {
		tag := strings.TrimSpace(item)
		if !imageTagPattern.MatchString(tag) {
			return nil, fmt.Errorf("非法镜像 tag: %q", item)
		}
		if seen[tag] {
			continue
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	return tags, nil
}

func (s *Server) authorizeBuild(w http.ResponseWriter, r *http.Request, perm, action string) (model.Build, *model.User, bool) {
	bid, err := uuid.Parse(chi.URLParam(r, "bid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return model.Build{}, nil, false
	}
	build, err := s.store.GetBuild(r.Context(), bid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return model.Build{}, nil, false
		}
		s.writeStoreError(w, r, err)
		return model.Build{}, nil, false
	}
	if err := s.checkSpaceAccess(r.Context(), build.SpaceID, build.ProjectID, "", false, perm); err != nil {
		s.writeAccessError(w, r, err, action, []string{perm})
		return model.Build{}, nil, false
	}
	return build, userFrom(r.Context()), true
}

// handleListProjectBuilds 返回项目构建列表（分页 + 可选 ref/status 过滤）。
func (s *Server) handleListProjectBuilds(w http.ResponseWriter, r *http.Request) {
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
	limit, ok := pageLimit(w, r)
	if !ok {
		return
	}
	offset, ok := pageOffset(w, r)
	if !ok {
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	status := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	builds, err := s.store.ListBuildsByProject(r.Context(), pid, 100)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	filtered := make([]model.Build, 0, len(builds))
	for _, b := range builds {
		if ref != "" && b.Ref != ref {
			continue
		}
		if status != "" && b.Status != status {
			continue
		}
		filtered = append(filtered, b)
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
	items := filtered[offset:end]
	resp := map[string]any{"items": items}
	if nextCursor != "" {
		resp["next_cursor"] = nextCursor
	}
	writeJSON(w, http.StatusOK, resp)
}

// buildTriggerError 是触发构建时的可分类错误（校验类）。
type buildTriggerError struct {
	status  int
	code    string
	message string
	details []string
}

func (e *buildTriggerError) Error() string { return e.message }

func buildInputError(status int, message string, details ...string) error {
	return &buildTriggerError{status: status, code: CodeValidation, message: message, details: details}
}

// writeBuildTriggerError 统一把触发构建错误映射为稳定 HTTP 响应。
func (s *Server) writeBuildTriggerError(w http.ResponseWriter, r *http.Request, err error) {
	var te *buildTriggerError
	if errors.As(err, &te) {
		writeError(w, r, te.status, te.code, te.message, te.details...)
		return
	}
	var ke *kube.Error
	if errors.As(err, &ke) {
		s.writeKubeError(w, r, err)
		return
	}
	var se *source.Error
	if errors.As(err, &se) {
		s.writeSourceError(w, r, err)
		return
	}
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
		s.writeStoreError(w, r, err)
		return
	}
	s.log.Error("trigger build failed", "request_id", middleware.GetReqID(r.Context()), "error", err)
	writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
}

func (s *Server) handleCreateBuild(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	var req createBuildRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	created, reused, err := s.triggerBuild(r.Context(), project, req, userFrom(r.Context()))
	if err != nil {
		s.writeBuildTriggerError(w, r, err)
		return
	}
	if reused {
		writeJSON(w, http.StatusOK, map[string]any{"build": created, "deduplicated": true})
		return
	}
	s.audit(r, &sid, "build.create", "build", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{"build": created, "deduplicated": false})
}

// triggerBuild 是手动构建与 Webhook 自动构建共用的核心流程。
// actor 为 nil 表示系统触发（Webhook）：仍使用项目绑定的凭证明文，但跳过登录用户权限判断。
func (s *Server) triggerBuild(ctx context.Context, project model.Project, req createBuildRequest, actor *model.User) (model.Build, bool, error) {
	sid := project.SpaceID
	pid := project.ID
	if project.Status != model.ProjectReady {
		return model.Build{}, false, buildInputError(http.StatusUnprocessableEntity, "项目尚未通过校验，请先执行 validate")
	}
	sc, err := s.store.GetSourceConnection(ctx, pid)
	if err != nil {
		return model.Build{}, false, err
	}

	registryID := strings.TrimSpace(req.RegistryCredentialID)
	if registryID == "" && project.RegistryCredentialID != nil {
		registryID = project.RegistryCredentialID.String()
	}
	if registryID == "" && project.SourceKind == model.SourceDemo {
		// 示例项目允许 0 配置：自动复用当前用户可用的最新 registry 凭证。
		if items, err := s.store.ListCredentials(ctx, sid); err == nil {
			for _, item := range items {
				if item.Type != model.CredentialRegistry || item.RevokedAt != nil {
					continue
				}
				if item.Visibility == "private" && actor != nil && item.OwnerUserID != actor.ID {
					continue
				}
				registryID = item.ID.String()
				break
			}
		}
	}
	if registryID == "" {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "必须提供 registry_credential_id 或为项目配置镜像仓库凭证")
	}
	regCredID, err := uuid.Parse(registryID)
	if err != nil {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "registry_credential_id 不是合法 UUID")
	}
	regCred, regPlain, err := s.credentialPayload(ctx, sid, regCredID, "registry_push", actor)
	if err != nil {
		return model.Build{}, false, err
	}
	if regCred.Type != model.CredentialRegistry {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "镜像仓库凭证类型必须是 registry")
	}
	reg, err := parseRegistryCredential(regPlain)
	if err != nil {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, err.Error())
	}

	imageRepo := strings.Trim(strings.TrimSpace(req.ImageRepository), "/")
	if imageRepo == "" {
		imageRepo = project.ImageRepository
	}
	if imageRepo == "" {
		space, err := s.store.GetSpace(ctx, sid)
		if err != nil {
			return model.Build{}, false, err
		}
		imageRepo = space.Slug + "/" + slugify(project.Name)
	}
	if !validImageRepository(imageRepo) {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "image_repository 只能包含小写字母、数字、点、下划线和斜杠")
	}

	if len(req.BuildArgs) > 50 {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "build_args 数量不能超过 50")
	}
	for k, v := range req.BuildArgs {
		if !buildArgKeyPattern.MatchString(k) || len(v) > 4096 {
			return model.Build{}, false, buildInputError(http.StatusBadRequest, "build_args 键或值非法: "+k)
		}
	}
	tags, err := normalizeBuildTags(req.Tags)
	if err != nil {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, err.Error())
	}
	if len(req.Secrets) > 10 {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "secrets 数量不能超过 10")
	}
	seenSecret := map[string]bool{}
	for _, ref := range req.Secrets {
		if !secretIDPattern.MatchString(ref.ID) || seenSecret[ref.ID] {
			return model.Build{}, false, buildInputError(http.StatusBadRequest, "secret id 非法或重复")
		}
		seenSecret[ref.ID] = true
		cred, _, err := s.credentialPayload(ctx, sid, ref.CredentialID, "build_secret", actor)
		if err != nil {
			return model.Build{}, false, err
		}
		if cred.Type != model.CredentialBuildSecret {
			return model.Build{}, false, buildInputError(http.StatusBadRequest, "secret 引用的凭证类型必须是 build_secret")
		}
	}

	provider, err := s.projectSource(ctx, project, sc, actor)
	if err != nil {
		return model.Build{}, false, err
	}
	defer provider.Close()

	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		ref = sc.DefaultBranch
	}
	refKind := strings.TrimSpace(req.RefKind)
	if refKind != model.BuildRefKindBranch && refKind != model.BuildRefKindTag {
		if strings.HasPrefix(ref, "refs/tags/") || strings.HasPrefix(ref, "tags/") {
			refKind = model.BuildRefKindTag
		} else {
			refKind = model.BuildRefKindBranch
		}
	}
	commit, err := provider.ResolveRef(ctx, ref)
	if err != nil {
		return model.Build{}, false, err
	}

	requestedPaths := req.DockerfilePaths
	if len(requestedPaths) == 0 {
		requestedPaths = []string{project.DockerfilePath}
	}
	if len(requestedPaths) > maxBuildTargets {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, fmt.Sprintf("一次最多构建 %d 个 Dockerfile", maxBuildTargets))
	}
	seenPath := map[string]bool{}
	targets := make([]model.BuildTarget, 0, len(requestedPaths))
	for _, raw := range requestedPaths {
		p, ok := safeDockerfilePath(raw)
		if !ok {
			return model.Build{}, false, buildInputError(http.StatusBadRequest, "dockerfile_paths 必须是仓库内相对路径")
		}
		if seenPath[p] {
			continue
		}
		seenPath[p] = true
		targets = append(targets, model.BuildTarget{DockerfilePath: p})
	}
	if len(targets) == 0 {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "至少选择一个 Dockerfile")
	}
	usedRepos := map[string]bool{}
	for i := range targets {
		exists, err := provider.DetectDockerfile(ctx, ref, targets[i].DockerfilePath)
		if err != nil {
			return model.Build{}, false, err
		}
		if !exists {
			return model.Build{}, false, buildInputError(http.StatusUnprocessableEntity, "Dockerfile 不存在: "+targets[i].DockerfilePath)
		}
		repo := imageRepo
		if i > 0 {
			repo = imageRepo + "-" + dockerfileTargetSuffix(targets[i].DockerfilePath)
			base := repo
			for n := 2; usedRepos[repo] || !validImageRepository(repo); n++ {
				repo = base + "-" + strconv.Itoa(n)
			}
		}
		usedRepos[repo] = true
		targets[i].ImageRepository = repo
	}

	timeoutSeconds := req.TimeoutSeconds
	if timeoutSeconds == 0 {
		// 项目级超时优先，未设置时回退全局 runtime.build_timeout。
		if project.BuildTimeoutSeconds != nil {
			timeoutSeconds = *project.BuildTimeoutSeconds
		} else {
			timeoutSeconds = int(s.buildTimeoutFor(ctx).Seconds())
		}
	}
	if timeoutSeconds < 60 || timeoutSeconds > 14400 {
		return model.Build{}, false, buildInputError(http.StatusBadRequest, "timeout_seconds 必须在 60 到 14400 之间")
	}

	config := model.BuildConfig{
		SourceKind:           project.SourceKind,
		Endpoint:             sc.Endpoint,
		RepoRef:              project.RepoRef,
		Path:                 sc.Path,
		Ref:                  ref,
		CommitSHA:            commit,
		DockerfilePath:       targets[0].DockerfilePath,
		SourceCredentialID:   uuid.Nil,
		RegistryCredentialID: regCredID,
		ImageRepository:      targets[0].ImageRepository,
		BuildArgs:            req.BuildArgs,
		Secrets:              req.Secrets,
		TimeoutSeconds:       timeoutSeconds,
		Tags:                 tags,
		Targets:              targets,
	}
	if project.SourceCredentialID != nil {
		config.SourceCredentialID = *project.SourceCredentialID
	}
	configJSON, _ := json.Marshal(config)
	argsJSON, _ := json.Marshal(req.BuildArgs)
	// 幂等键必须覆盖所有影响镜像内容的输入：构建参数、目标仓库/registry 与仓库凭证。
	// 同 commit 但参数不同时必须新建构建，否则会复用旧 digest 并部署错误镜像。
	secretIDs := make([]string, 0, len(req.Secrets))
	for _, ref := range req.Secrets {
		secretIDs = append(secretIDs, ref.ID)
	}
	keyInput := model.BuildKeyInput{
		SpaceID:              sid.String(),
		ProjectID:            pid.String(),
		CommitSHA:            commit,
		Ref:                  ref,
		DockerfilePath:       targets[0].DockerfilePath,
		ImageRegistry:        reg.Registry,
		ImageRepository:      targets[0].ImageRepository,
		RegistryCredentialID: regCredID.String(),
		BuildArgsHash:        model.BuildArgsHash(req.BuildArgs),
		SecretIDs:            secretIDs,
		Tags:                 tags,
	}
	if len(targets) > 1 {
		keyInput.Targets = make([]string, 0, len(targets))
		for _, t := range targets {
			keyInput.Targets = append(keyInput.Targets, t.DockerfilePath+"="+t.ImageRepository)
		}
	}
	idempotencyKey := model.BuildIdempotencyKey(keyInput)

	build := model.Build{
		ID:             uuid.New(),
		SpaceID:        sid,
		ProjectID:      pid,
		CommitSHA:      commit,
		Ref:            ref,
		RefKind:        refKind,
		IdempotencyKey: idempotencyKey,
		Status:         model.BuildQueued,
		ConfigJSON:     configJSON,
		BuildArgs:      argsJSON,
	}
	created, reused, err := s.store.CreateBuild(ctx, build)
	if err != nil {
		return model.Build{}, false, err
	}
	if !reused {
		var actorID uuid.UUID
		if actor != nil {
			actorID = actor.ID
		}
		s.transitionContext(ctx, sid, "build", created.ID, actorID, "", model.BuildQueued)
	}
	return created, reused, nil
}

func (s *Server) handleListProjectImages(w http.ResponseWriter, r *http.Request) {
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
	images, err := s.store.ListProjectImages(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": images})
}

func (s *Server) handleGetBuild(w http.ResponseWriter, r *http.Request) {
	build, _, ok := s.authorizeBuild(w, r, authz.BuildRead, "build.read")
	if !ok {
		return
	}
	project, _ := s.store.GetProject(r.Context(), build.SpaceID, build.ProjectID)
	artifacts, err := s.store.ListArtifactsByBuild(r.Context(), build.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	timeline, err := s.store.ListStateTransitions(r.Context(), "build", build.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	// 自动发布记录：构建成功后由服务端产生，用于站内提醒与追溯；没有记录时返回 null。
	var autoDeploy *model.AutoDeployAttempt
	if attempt, err := s.store.GetAutoDeployAttemptByBuild(r.Context(), build.ID); err == nil {
		autoDeploy = &attempt
	} else if !errors.Is(err, store.ErrNotFound) {
		s.log.Warn("load auto deploy attempt failed", "build_id", build.ID, "error", err)
	}
	artifacts = s.enrichArtifactAttestationStatus(artifacts, build)
	resp := map[string]any{
		"build":       build,
		"project":     project,
		"artifacts":   artifacts,
		"timeline":    timeline,
		"auto_deploy": autoDeploy,
	}
	if sc, err := s.store.GetSourceConnection(r.Context(), build.ProjectID); err == nil {
		resp["source_connection"] = sc
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleCancelBuild(w http.ResponseWriter, r *http.Request) {
	build, _, ok := s.authorizeBuild(w, r, authz.BuildCancel, "build.cancel")
	if !ok {
		return
	}
	switch build.Status {
	case model.BuildSucceeded, model.BuildFailed, model.BuildTimeout:
		writeJSON(w, http.StatusOK, build)
		return
	}
	old := build.Status
	updated, err := s.store.SetBuildCanceled(r.Context(), build.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if old == model.BuildQueued && updated.Status == model.BuildFailed {
		s.transition(r, build.SpaceID, "build", build.ID, old, model.BuildFailed)
	}
	s.audit(r, &build.SpaceID, "build.cancel", "build", build.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, updated)
}

// handleBuildLogs 通过 SSE 回放并持续推送构建日志。
func (s *Server) handleBuildLogs(w http.ResponseWriter, r *http.Request) {
	build, _, ok := s.authorizeBuild(w, r, authz.BuildRead, "build.logs")
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "SSE 不受支持")
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if after == 0 {
		after, _ = strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "event: ready\ndata: {}\n\n")
	flusher.Flush()

	lastStatus := ""
	heartbeat := time.Now()
	for {
		logs, err := s.store.ListBuildLogs(r.Context(), build.ID, after, 200)
		if err != nil {
			s.log.Error("read build logs failed", "build_id", build.ID, "error", err)
			return
		}
		for _, line := range logs {
			after = line.ID
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", line.ID, strings.ReplaceAll(line.Line, "\n", `\n`))
		}
		if len(logs) > 0 {
			flusher.Flush()
		}
		current, err := s.store.GetBuild(r.Context(), build.ID)
		if err != nil {
			return
		}
		if current.Status != lastStatus {
			lastStatus = current.Status
			fmt.Fprintf(w, "event: status\ndata: {\"status\":%q,\"error_code\":%q}\n\n", current.Status, current.ErrorCode)
			flusher.Flush()
		}
		if len(logs) == 0 && isTerminalBuild(current.Status) {
			fmt.Fprint(w, "event: done\ndata: {}\n\n")
			flusher.Flush()
			return
		}
		if time.Since(heartbeat) > 15*time.Second {
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
			heartbeat = time.Now()
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func isTerminalBuild(status string) bool {
	return status == model.BuildSucceeded || status == model.BuildFailed || status == model.BuildTimeout
}
