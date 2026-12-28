// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type createProjectRequest struct {
	Name                 string `json:"name"`
	SourceKind           string `json:"source_kind"`
	RepoRef              string `json:"repo_ref"`
	Endpoint             string `json:"endpoint"`
	Path                 string `json:"path"`
	DefaultBranch        string `json:"default_branch"`
	DockerfilePath       string `json:"dockerfile_path"`
	CredentialID         string `json:"credential_id"`
	TargetID             string `json:"target_id"`
	RegistryCredentialID string `json:"registry_credential_id"`
	ImageRepository      string `json:"image_repository"`
}

var imageRepoPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{1,180}$`)

func sourceUse(kind string) string {
	if kind == model.SourceSSH {
		return "ssh_read"
	}
	if kind == model.SourceDemo {
		return ""
	}
	return "git_read"
}

func sourceCredentialType(kind string) string {
	switch kind {
	case model.SourceGitHub:
		return model.CredentialGit
	case model.SourceGitLab:
		return model.CredentialGitLab
	case model.SourceSSH:
		return model.CredentialSSH
	}
	return ""
}

func (s *Server) writeSourceError(w http.ResponseWriter, r *http.Request, err error) {
	e := source.AsError(err)
	status := http.StatusUnprocessableEntity
	switch e.Code {
	case source.CodeInvalidConfig, source.CodeOutboundDenied:
		status = http.StatusBadRequest
	case source.CodePathNotFound:
		status = http.StatusNotFound
	case source.CodeUnreachable:
		status = http.StatusBadGateway
	}
	s.log.Warn("source validation failed", "code", e.Code)
	writeError(w, r, status, e.Code, e.Message)
}

// credentialPayload 校验可见性、allowed_uses，并解密出凭证 JSON。
func (s *Server) credentialPayload(ctx context.Context, spaceID, credentialID uuid.UUID, use string, user *model.User) (model.Credential, []byte, error) {
	cred, err := s.store.GetCredential(ctx, spaceID, credentialID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.Credential{}, nil, kubeError("NOT_FOUND", "凭证不存在或已撤销")
		}
		return model.Credential{}, nil, err
	}
	if p := principalFrom(ctx); p != nil && p.isAgent() {
		if p.token.SpaceID != spaceID {
			return model.Credential{}, nil, kubeError("NOT_FOUND", "凭证不存在或已撤销")
		}
		// Agent 使用项目绑定的凭证属于内部动作：只要求绑定角色具备 credential.use，不要求 credential.* scope。
		role := p.role
		if role == nil {
			loaded, loadErr := s.store.GetRole(ctx, spaceID, p.token.RoleID)
			if loadErr != nil {
				if errors.Is(loadErr, store.ErrNotFound) {
					return model.Credential{}, nil, kubeError("CREDENTIAL_FORBIDDEN", "当前角色缺少 credential.use 权限")
				}
				return model.Credential{}, nil, loadErr
			}
			role = &loaded
		}
		if !authz.Has(*role, authz.CredentialUse) {
			return model.Credential{}, nil, kubeError("CREDENTIAL_FORBIDDEN", "当前角色缺少 credential.use 权限")
		}
	} else if user != nil {
		if cred.Visibility == "private" && cred.OwnerUserID != user.ID {
			return model.Credential{}, nil, kubeError("CREDENTIAL_FORBIDDEN", "无权使用该私有凭证")
		}
		allowed, permErr := s.hasSpacePermission(ctx, spaceID, user.ID, authz.CredentialUse)
		if permErr != nil {
			return model.Credential{}, nil, permErr
		}
		if !allowed {
			return model.Credential{}, nil, kubeError("CREDENTIAL_FORBIDDEN", "当前角色缺少 credential.use 权限")
		}
	}
	allowed := false
	for _, u := range cred.AllowedUses {
		if u == use {
			allowed = true
			break
		}
	}
	if !allowed {
		return model.Credential{}, nil, kubeError("CREDENTIAL_USE_NOT_ALLOWED", "凭证未授权用途 "+use)
	}
	plaintext, err := s.enc.Decrypt(cred.PayloadEnc, credentialAAD(cred.SpaceID, cred.ID))
	if err != nil {
		s.log.Error("decrypt credential failed", "credential_id", cred.ID, "error", err)
		return model.Credential{}, nil, kubeError("CREDENTIAL_DECRYPT_FAILED", "凭证解密失败，请重新导入")
	}
	return cred, plaintext, nil
}

func kubeError(code, message string) error {
	return kube.NewError(code, message)
}

func (s *Server) projectSource(ctx context.Context, project model.Project, sc model.SourceConnection, user *model.User) (source.Provider, error) {
	if project.SourceKind == model.SourceDemo {
		return s.newSourceProvider(ctx, source.Config{
			Kind:     model.SourceDemo,
			Endpoint: "embedded://demo-node",
			RepoRef:  "demo-node",
			Path:     "",
		})
	}
	if project.SourceCredentialID == nil {
		return nil, kubeError("INVALID_CREDENTIAL", "项目未绑定源码凭证")
	}
	_, plaintext, err := s.credentialPayload(ctx, project.SpaceID, *project.SourceCredentialID, sourceUse(project.SourceKind), user)
	if err != nil {
		return nil, err
	}
	return s.newSourceProvider(ctx, source.Config{
		Kind:       project.SourceKind,
		Endpoint:   sc.Endpoint,
		RepoRef:    project.RepoRef,
		Path:       sc.Path,
		Credential: plaintext,
	})
}

func safeDockerfilePath(path string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "Dockerfile", true
	}
	if len(path) > 255 || strings.HasPrefix(path, "/") || strings.Contains(path, "\\") ||
		strings.Contains(path, "..") || strings.ContainsAny(path, "\n\r\x00") {
		return "", false
	}
	return path, true
}

func validImageRepository(repo string) bool {
	return repo == "" || (imageRepoPattern.MatchString(repo) && !strings.Contains(repo, ".."))
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	items, err := s.store.ListProjects(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if token := agentTokenFrom(r.Context()); token != nil {
		filtered := make([]model.Project, 0, len(items))
		for _, item := range items {
			if tokenAllowsProject(token, item.ID) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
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
	sc, err := s.store.GetSourceConnection(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	builds, err := s.store.ListBuildsByProject(r.Context(), pid, 20)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": project, "source_connection": sc, "builds": builds})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req createProjectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "项目名称长度需在 1-64 之间")
		return
	}
	if req.SourceKind != model.SourceGitHub && req.SourceKind != model.SourceGitLab && req.SourceKind != model.SourceSSH {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "source_kind 必须是 github、gitlab 或 ssh_path")
		return
	}
	dockerfilePath, ok := safeDockerfilePath(req.DockerfilePath)
	if !ok {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "dockerfile_path 必须是仓库内相对路径")
		return
	}
	if !validImageRepository(req.ImageRepository) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "image_repository 只能包含小写字母、数字、点、下划线和斜杠")
		return
	}
	credID, err := uuid.Parse(strings.TrimSpace(req.CredentialID))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "credential_id 不是合法 UUID")
		return
	}
	var targetID *uuid.UUID
	if req.TargetID != "" {
		tid, err := uuid.Parse(req.TargetID)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "target_id 不是合法 UUID")
			return
		}
		if _, err := s.store.GetTarget(r.Context(), sid, tid); err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		targetID = &tid
	}
	var registryCredID *uuid.UUID
	if req.RegistryCredentialID != "" {
		cid, err := uuid.Parse(req.RegistryCredentialID)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "registry_credential_id 不是合法 UUID")
			return
		}
		cred, _, err := s.credentialPayload(r.Context(), sid, cid, "registry_push", userFrom(r.Context()))
		if err != nil {
			s.writeKubeError(w, r, err)
			return
		}
		if cred.Type != model.CredentialRegistry {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "registry_credential_id 不是 registry 类型凭证")
			return
		}
		registryCredID = &cid
	}

	// 先校验类型，再校验可见性与用途，避免「类型不匹配」被用途错误掩盖。
	credMeta, err := s.store.GetCredential(r.Context(), sid, credID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if credMeta.Type != sourceCredentialType(req.SourceKind) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "源码凭证类型与来源不匹配")
		return
	}
	_, plaintext, err := s.credentialPayload(r.Context(), sid, credID, sourceUse(req.SourceKind), userFrom(r.Context()))
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}

	provider, err := s.newSourceProvider(r.Context(), source.Config{
		Kind:       req.SourceKind,
		Endpoint:   strings.TrimSpace(req.Endpoint),
		RepoRef:    strings.TrimSpace(req.RepoRef),
		Path:       strings.TrimSpace(req.Path),
		Credential: plaintext,
	})
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	defer provider.Close()

	refs, err := provider.ListRefs(r.Context())
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	branch := strings.TrimSpace(req.DefaultBranch)
	if branch == "" && len(refs) > 0 {
		branch = refs[0]
	}
	if branch == "" {
		branch = "main"
	}
	found, err := provider.DetectDockerfile(r.Context(), branch, dockerfilePath)
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	if !found {
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrNoDockerfile,
			"在 "+branch+" 分支未找到 "+dockerfilePath, "请确认 Dockerfile 路径或分支")
		return
	}

	space, err := s.store.GetSpace(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	imageRepo := strings.Trim(strings.TrimSpace(req.ImageRepository), "/")
	if imageRepo == "" {
		imageRepo = space.Slug + "/" + slugify(req.Name)
	}
	project := model.Project{
		ID:                   uuid.New(),
		SpaceID:              sid,
		Name:                 req.Name,
		AppName:              slugify(req.Name),
		SourceKind:           req.SourceKind,
		RepoRef:              strings.TrimSpace(req.RepoRef),
		DockerfilePath:       dockerfilePath,
		TargetID:             targetID,
		SourceCredentialID:   &credID,
		RegistryCredentialID: registryCredID,
		ImageRepository:      imageRepo,
		Status:               model.ProjectReady,
	}
	created, err := s.store.CreateProject(r.Context(), project, model.SourceConnection{
		Kind:          req.SourceKind,
		Endpoint:      strings.TrimSpace(req.Endpoint),
		Path:          strings.TrimSpace(req.Path),
		DefaultBranch: branch,
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "project.create", "project", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{
		"project": created,
		"refs":    refs,
		"capabilities": map[string]bool{
			"list_refs":   true,
			"webhook":     req.SourceKind != model.SourceSSH,
			"read_source": true,
		},
	})
}

type updateProjectRequest struct {
	Name                 *string `json:"name"`
	DockerfilePath       *string `json:"dockerfile_path"`
	ImageRepository      *string `json:"image_repository"`
	TargetID             *string `json:"target_id"`
	RegistryCredentialID *string `json:"registry_credential_id"`
	DefaultBranch        *string `json:"default_branch"`
	// BuildTimeoutSeconds 项目级构建超时；0 表示清除（回退全局 runtime.build_timeout）。
	BuildTimeoutSeconds *int `json:"build_timeout_seconds"`
	// MaxConcurrentBuilds 项目级活动构建上限；0 表示不限制。
	MaxConcurrentBuilds *int `json:"max_concurrent_builds"`
	// AutoDeployEnabled 构建成功后自动发布；默认关闭，不改变手动部署行为。
	AutoDeployEnabled *bool `json:"auto_deploy_enabled"`
	// AutoDeployRefs 限定触发自动发布的分支或 tag；空数组表示所有 ref 都触发。
	AutoDeployRefs *[]string `json:"auto_deploy_refs"`
	// DeployWindow* 定时发布窗口：窗口内自动发布最近一次成功构建的镜像。
	DeployWindowEnabled *bool   `json:"deploy_window_enabled"`
	DeployWindowStart   *string `json:"deploy_window_start"`
	DeployWindowEnd     *string `json:"deploy_window_end"`
	DeployWindowDays    *string `json:"deploy_window_days"`
	DeployWindowTZ      *string `json:"deploy_window_tz"`
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	var req updateProjectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sc, err := s.store.GetSourceConnection(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	name := project.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" || len(name) > 64 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "项目名称长度需在 1-64 之间")
			return
		}
	}
	dockerfilePath := project.DockerfilePath
	if req.DockerfilePath != nil {
		p, ok := safeDockerfilePath(*req.DockerfilePath)
		if !ok {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "dockerfile_path 必须是仓库内相对路径")
			return
		}
		dockerfilePath = p
	}
	imageRepo := project.ImageRepository
	if req.ImageRepository != nil {
		imageRepo = strings.Trim(strings.TrimSpace(*req.ImageRepository), "/")
		if imageRepo == "" {
			space, err := s.store.GetSpace(r.Context(), sid)
			if err != nil {
				s.writeStoreError(w, r, err)
				return
			}
			imageRepo = space.Slug + "/" + slugify(name)
		}
		if !validImageRepository(imageRepo) {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "image_repository 只能包含小写字母、数字、点、下划线和斜杠")
			return
		}
	}
	buildTimeout := project.BuildTimeoutSeconds
	if req.BuildTimeoutSeconds != nil {
		value := *req.BuildTimeoutSeconds
		if value == 0 {
			buildTimeout = nil
		} else {
			if value < 60 || value > 14400 {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "build_timeout_seconds 必须在 60 到 14400 之间（0 表示回退全局默认）")
				return
			}
			buildTimeout = &value
		}
	}
	maxConcurrentBuilds := project.MaxConcurrentBuilds
	if req.MaxConcurrentBuilds != nil {
		value := *req.MaxConcurrentBuilds
		if value < 0 || value > 20 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "max_concurrent_builds 必须在 0 到 20 之间（0 表示不限制）")
			return
		}
		maxConcurrentBuilds = value
	}
	targetID := project.TargetID
	if req.TargetID != nil {
		targetID = nil
		if trimmed := strings.TrimSpace(*req.TargetID); trimmed != "" {
			tid, err := uuid.Parse(trimmed)
			if err != nil {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "target_id 不是合法 UUID")
				return
			}
			if _, err := s.store.GetTarget(r.Context(), sid, tid); err != nil {
				s.writeStoreError(w, r, err)
				return
			}
			targetID = &tid
		}
	}
	registryCredID := project.RegistryCredentialID
	if req.RegistryCredentialID != nil {
		registryCredID = nil
		if trimmed := strings.TrimSpace(*req.RegistryCredentialID); trimmed != "" {
			cid, err := uuid.Parse(trimmed)
			if err != nil {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "registry_credential_id 不是合法 UUID")
				return
			}
			cred, _, err := s.credentialPayload(r.Context(), sid, cid, "registry_push", userFrom(r.Context()))
			if err != nil {
				s.writeKubeError(w, r, err)
				return
			}
			if cred.Type != model.CredentialRegistry {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "registry_credential_id 不是 registry 类型凭证")
				return
			}
			registryCredID = &cid
		}
	}
	defaultBranch := sc.DefaultBranch
	if req.DefaultBranch != nil {
		if trimmed := strings.TrimSpace(*req.DefaultBranch); trimmed != "" {
			defaultBranch = trimmed
		}
	}
	autoDeployEnabled := project.AutoDeployEnabled
	if req.AutoDeployEnabled != nil {
		autoDeployEnabled = *req.AutoDeployEnabled
	}
	autoDeployRefs := project.AutoDeployRefs
	if req.AutoDeployRefs != nil {
		refs, err := normalizeAutoDeployRefs(*req.AutoDeployRefs)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
			return
		}
		autoDeployRefs = refs
	}
	if autoDeployRefs == nil {
		autoDeployRefs = []string{}
	}
	window := model.ProjectDeployWindow{
		Enabled: project.DeployWindowEnabled,
		Start:   project.DeployWindowStart,
		End:     project.DeployWindowEnd,
		Days:    project.DeployWindowDays,
		TZ:      strings.TrimSpace(project.DeployWindowTZ),
	}
	if req.DeployWindowEnabled != nil {
		window.Enabled = *req.DeployWindowEnabled
	}
	if req.DeployWindowStart != nil {
		window.Start = strings.TrimSpace(*req.DeployWindowStart)
	}
	if req.DeployWindowEnd != nil {
		window.End = strings.TrimSpace(*req.DeployWindowEnd)
	}
	if req.DeployWindowDays != nil {
		days, err := normalizeDeployWindowDays(*req.DeployWindowDays)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
			return
		}
		window.Days = days
	}
	if req.DeployWindowTZ != nil {
		window.TZ = strings.TrimSpace(*req.DeployWindowTZ)
	}
	if err := validateDeployWindow(&window); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	needValidate := dockerfilePath != project.DockerfilePath || defaultBranch != sc.DefaultBranch
	status := project.Status
	validatedAt := sc.LastValidatedAt
	if needValidate {
		provider, err := s.projectSource(r.Context(), project, sc, userFrom(r.Context()))
		if err != nil {
			s.writeKubeError(w, r, err)
			return
		}
		defer provider.Close()
		if defaultBranch != sc.DefaultBranch {
			if _, err := provider.ResolveRef(r.Context(), defaultBranch); err != nil {
				s.writeSourceError(w, r, err)
				return
			}
		}
		found, err := provider.DetectDockerfile(r.Context(), defaultBranch, dockerfilePath)
		if err != nil {
			s.writeSourceError(w, r, err)
			return
		}
		if !found {
			writeError(w, r, http.StatusUnprocessableEntity, model.ErrNoDockerfile,
				"在 "+defaultBranch+" 分支未找到 "+dockerfilePath, "请确认 Dockerfile 路径或分支")
			return
		}
		status = model.ProjectReady
		now := s.now()
		validatedAt = &now
	}
	updated, err := s.store.UpdateProjectConfig(r.Context(), sid, pid, name, dockerfilePath, imageRepo,
		targetID, registryCredID, buildTimeout, maxConcurrentBuilds, autoDeployEnabled, autoDeployRefs, defaultBranch, status, validatedAt, window)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sc.DefaultBranch = defaultBranch
	sc.LastValidatedAt = validatedAt
	s.audit(r, &sid, "project.update", "project", pid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"project": updated, "source_connection": sc})
}

func (s *Server) handleValidateProject(w http.ResponseWriter, r *http.Request) {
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
	sc, err := s.store.GetSourceConnection(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	provider, err := s.projectSource(r.Context(), project, sc, userFrom(r.Context()))
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	defer provider.Close()

	refs, err := provider.ListRefs(r.Context())
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	branch := sc.DefaultBranch
	found, err := provider.DetectDockerfile(r.Context(), branch, project.DockerfilePath)
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	status := model.ProjectReady
	if !found {
		status = model.ProjectDraft
	}
	updated, err := s.store.UpdateProjectValidated(r.Context(), pid, status, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "project.validate", "project", pid.String(), "SUCCESS")
	if !found {
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrNoDockerfile,
			"在 "+branch+" 分支未找到 "+project.DockerfilePath, "请修正分支或 Dockerfile 路径后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": updated, "refs": refs})
}

func (s *Server) handleProjectRefs(w http.ResponseWriter, r *http.Request) {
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
	sc, err := s.store.GetSourceConnection(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	provider, err := s.projectSource(r.Context(), project, sc, userFrom(r.Context()))
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	defer provider.Close()
	refs, err := provider.ListRefs(r.Context())
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	tags := []string{}
	if lister, ok := provider.(source.TagLister); ok {
		if items, tagErr := lister.ListTags(r.Context()); tagErr == nil {
			tags = items
		}
	}
	if len(tags) > 100 {
		tags = tags[:100]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": refs, "default_branch": sc.DefaultBranch, "tags": tags})
}

func slugify(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "app"
	}
	return out
}

// projectAppName 返回项目的 Kubernetes 应用名。
// 应用名由项目决定（创建时写入 project.app_name），spec.App.Name 不允许改写。
func projectAppName(project model.Project) string {
	if strings.TrimSpace(project.AppName) != "" {
		return project.AppName
	}
	return slugify(project.Name)
}

// artifactImageRef 返回渲染清单用的完整镜像地址。
// artifact.Repository 只存仓库路径，缺少 registry 主机名会被 kubelet 当成 docker.io。
func artifactImageRef(artifact model.ImageArtifact) string {
	repository := strings.Trim(strings.TrimSpace(artifact.Repository), "/")
	registry := strings.Trim(strings.TrimSpace(artifact.Registry), "/")
	if registry == "" || strings.HasPrefix(repository, registry+"/") {
		return repository
	}
	return registry + "/" + repository
}
