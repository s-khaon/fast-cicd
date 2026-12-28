// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	openapicontract "github.com/fast-cicd/fast-cicd/api"
	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type createAgentTokenRequest struct {
	Name             string      `json:"name"`
	RoleID           uuid.UUID   `json:"role_id"`
	Scopes           []string    `json:"scopes"`
	ProjectIDs       []uuid.UUID `json:"project_ids"`
	EnvironmentNames []string    `json:"environment_names"`
	ExpiresAt        *time.Time  `json:"expires_at"`
}

func normalizeScopes(scopes []string) ([]string, string) {
	seen := map[string]bool{}
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !authz.IsAgentScope(s) {
			return nil, s
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out, ""
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func dedupeUUIDs(in []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	out := make([]uuid.UUID, 0, len(in))
	for _, id := range in {
		if id == uuid.Nil || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (s *Server) handleListAgentTokens(w http.ResponseWriter, r *http.Request) {
	sid, err := uuid.Parse(chi.URLParam(r, "sid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	tokens, err := s.store.ListAgentTokens(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tokens})
}

func (s *Server) handleCreateAgentToken(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅人类会话可管理 Agent Token")
		return
	}
	sid, err := uuid.Parse(chi.URLParam(r, "sid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req createAgentTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 100 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "name 不能为空且长度不超过 100")
		return
	}
	if req.RoleID == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "role_id 不能为空")
		return
	}
	scopes, badScope := normalizeScopes(req.Scopes)
	if badScope != "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "包含不可授予 Agent 的 scope: "+badScope)
		return
	}
	if len(scopes) == 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "scopes 至少包含一个有效 scope")
		return
	}
	role, err := s.store.GetRole(r.Context(), sid, req.RoleID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "role_id 不存在或不属于当前空间")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if authz.IsOwnerRole(role) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "Agent Token 禁止绑定 owner 角色")
		return
	}
	creatorRole := roleFrom(r.Context())
	if creatorRole == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "无法确认创建者权限")
		return
	}
	for _, scope := range scopes {
		if !authz.Has(*creatorRole, scope) {
			writePermissionForbidden(w, r, "agent_token.create", []string{scope}, "不能授予创建者自身不具备的权限")
			return
		}
	}
	for _, perm := range role.Permissions {
		if !authz.Has(*creatorRole, perm) {
			writePermissionForbidden(w, r, "agent_token.create", []string{perm}, "绑定角色的权限超出创建者当前权限")
			return
		}
	}
	projectIDs := dedupeUUIDs(req.ProjectIDs)
	for _, pid := range projectIDs {
		if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "project_ids 包含不存在或不属于当前空间的项目")
				return
			}
			s.writeStoreError(w, r, err)
			return
		}
	}
	envNames := dedupeStrings(req.EnvironmentNames)
	now := s.now()
	if req.ExpiresAt != nil && !req.ExpiresAt.After(now) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "expires_at 必须晚于当前时间")
		return
	}
	tokenID := uuid.New()
	full, prefix, hash, err := newAgentTokenSecret(tokenID)
	if err != nil {
		s.log.Error("generate agent token secret failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return
	}
	token := model.AgentToken{
		ID:               tokenID,
		SpaceID:          sid,
		Name:             req.Name,
		TokenPrefix:      prefix,
		SecretHash:       hash,
		RoleID:           req.RoleID,
		Scopes:           scopes,
		ProjectIDs:       projectIDs,
		EnvironmentNames: envNames,
		ExpiresAt:        req.ExpiresAt,
		CreatedBy:        user.ID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	created, err := s.store.CreateAgentToken(r.Context(), token)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "agent_token.create", "agent_token", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":  created,
		"secret": full,
	})
}

func (s *Server) handleRevokeAgentToken(w http.ResponseWriter, r *http.Request) {
	sid, err := uuid.Parse(chi.URLParam(r, "sid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	tid, err := uuid.Parse(chi.URLParam(r, "tid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	token, err := s.store.RevokeAgentToken(r.Context(), sid, tid, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "agent_token.revoke", "agent_token", token.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"token": token})
}

func (s *Server) handleAgentMe(w http.ResponseWriter, r *http.Request) {
	token := agentTokenFrom(r.Context())
	if token == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅 Agent Token 可访问")
		return
	}
	if err := s.checkSpaceAccess(r.Context(), token.SpaceID, uuid.Nil, "", false, authz.ProjectRead); err != nil {
		s.writeAccessError(w, r, err, "agent.me", []string{authz.ProjectRead})
		return
	}
	principalResp := map[string]any{
		"type":              "agent_token",
		"token_id":          token.ID,
		"token_name":        token.Name,
		"space_id":          token.SpaceID,
		"role_id":           token.RoleID,
		"scopes":            token.Scopes,
		"project_ids":       token.ProjectIDs,
		"environment_names": token.EnvironmentNames,
	}
	if token.ExpiresAt != nil {
		principalResp["expires_at"] = token.ExpiresAt
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"principal": principalResp,
		"server": map[string]any{
			"version":     s.build.Version,
			"api_version": "v1",
			"openapi":     "/api/v1/openapi.yaml",
		},
	})
}

func (s *Server) handleOpenAPIYAML(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapicontract.Spec)
}
