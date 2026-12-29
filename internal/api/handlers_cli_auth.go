// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	cliAuthTTL              = 10 * time.Minute
	cliAuthPollIntervalSecs = 2
	cliTokenTTL             = 90 * 24 * time.Hour
	// 去除易混淆字符（I/O/0/1），方便用户在浏览器中手动输入。
	cliUserCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

type cliAuthStartRequest struct {
	ClientName string `json:"client_name"`
}

type cliAuthTokenRequest struct {
	DeviceCode string `json:"device_code"`
}

type cliAuthApproveRequest struct {
	SpaceID *uuid.UUID `json:"space_id"`
}

func hashCLIDeviceCode(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomDeviceCode() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func generateCLIUserCode() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var b strings.Builder
	for i, v := range buf {
		if i == 4 {
			b.WriteByte('-')
		}
		b.WriteByte(cliUserCodeAlphabet[int(v)%len(cliUserCodeAlphabet)])
	}
	return b.String(), nil
}

// normalizeCLIUserCode 接受带/不带分隔符、大小写混合的用户码，统一成 XXXX-XXXX。
func normalizeCLIUserCode(raw string) string {
	var clean strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			clean.WriteRune(r)
		}
	}
	code := clean.String()
	if len(code) != 8 {
		return ""
	}
	return code[:4] + "-" + code[4:]
}

func cliAuthVerificationURIs(base string, userCode string) (string, string) {
	uri := base + "/#/cli/authorize"
	return uri, uri + "?code=" + userCode
}

// cliAuthStatus 根据存储状态与当前时间推导对外状态。
func cliAuthStatus(req model.CLIAuthRequest, now time.Time) string {
	if (req.Status == "PENDING" || req.Status == "APPROVED") && !req.ExpiresAt.After(now) {
		return "EXPIRED"
	}
	return req.Status
}

// resolveCLIRole 把空间成员角色映射为可绑定 Agent Token 的角色与 scopes。
// owner 不能直接绑定到 Agent Token，映射为系统 admin 角色（不含 agent_token 管理权限）。
func (s *Server) resolveCLIRole(ctx context.Context, spaceID uuid.UUID, membership model.Membership) (model.Role, []string, error) {
	role, err := s.store.GetRole(ctx, spaceID, membership.RoleID)
	if err != nil {
		return model.Role{}, nil, err
	}
	if authz.IsOwnerRole(role) {
		role, err = s.store.GetSystemRole(ctx, model.RoleAdmin)
		if err != nil {
			return model.Role{}, nil, err
		}
	}
	scopes := []string{}
	for _, scope := range authz.AgentScopes {
		if authz.Has(role, scope) {
			scopes = append(scopes, scope)
		}
	}
	if len(scopes) == 0 {
		return model.Role{}, nil, errCLINoScopes
	}
	return role, scopes, nil
}

var errCLINoScopes = errors.New("当前空间角色没有可授予 CLI 的权限")

func (s *Server) handleCLIAuthStart(w http.ResponseWriter, r *http.Request) {
	var req cliAuthStartRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "fast-cicd CLI"
	}
	if len(name) > 100 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "client_name 长度不能超过 100")
		return
	}
	now := s.now()
	var created model.CLIAuthRequest
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		deviceCode, genErr := randomDeviceCode()
		if genErr != nil {
			s.log.Error("generate cli device code failed", "error", genErr)
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
			return
		}
		userCode, genErr := generateCLIUserCode()
		if genErr != nil {
			s.log.Error("generate cli user code failed", "error", genErr)
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
			return
		}
		created, err = s.store.CreateCLIAuthRequest(r.Context(), model.CLIAuthRequest{
			ID:             uuid.New(),
			DeviceCodeHash: hashCLIDeviceCode(deviceCode),
			UserCode:       userCode,
			ClientName:     name,
			Status:         "PENDING",
			Scopes:         []string{},
			ExpiresAt:      now.Add(cliAuthTTL),
			CreatedAt:      now,
			UpdatedAt:      now,
		})
		if err == nil {
			verification, complete := cliAuthVerificationURIs(s.publicBaseURL(r), userCode)
			writeJSON(w, http.StatusOK, map[string]any{
				"device_code":               deviceCode,
				"user_code":                 userCode,
				"verification_uri":          verification,
				"verification_uri_complete": complete,
				"expires_in":                int(cliAuthTTL.Seconds()),
				"expires_at":                created.ExpiresAt.UTC(),
				"interval":                  cliAuthPollIntervalSecs,
			})
			return
		}
		if !errors.Is(err, store.ErrConflict) {
			s.writeStoreError(w, r, err)
			return
		}
	}
	s.writeStoreError(w, r, err)
}

func (s *Server) handleCLIAuthToken(w http.ResponseWriter, r *http.Request) {
	var req cliAuthTokenRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	deviceCode := strings.TrimSpace(req.DeviceCode)
	if deviceCode == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "device_code 不能为空")
		return
	}
	hash := hashCLIDeviceCode(deviceCode)
	now := s.now()
	authReq, err := s.store.GetCLIAuthRequestByDeviceCodeHash(r.Context(), hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "无效的 device_code")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	status := cliAuthStatus(authReq, now)
	switch status {
	case "PENDING":
		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "pending",
			"interval":   cliAuthPollIntervalSecs,
			"expires_at": authReq.ExpiresAt.UTC(),
		})
		return
	case "DENIED":
		writeJSON(w, http.StatusOK, map[string]any{"status": "denied"})
		return
	case "EXPIRED":
		writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
		return
	case "CONSUMED":
		writeJSON(w, http.StatusOK, map[string]any{"status": "consumed"})
		return
	case "APPROVED":
		// 继续兑换 Token。
	default:
		writeJSON(w, http.StatusOK, map[string]any{"status": strings.ToLower(status)})
		return
	}
	if authReq.UserID == nil || authReq.SpaceID == nil || authReq.RoleID == nil {
		writeError(w, r, http.StatusConflict, CodeConflict, "授权请求数据不完整，请重新登录")
		return
	}
	user, err := s.store.GetUser(r.Context(), *authReq.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusForbidden, CodeForbidden, "授权用户不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if user.Status != "ACTIVE" {
		writeError(w, r, http.StatusForbidden, CodeAccountDisabled, "授权用户已禁用")
		return
	}
	// 兑换前复核成员关系与当前角色，防止批准后到兑换前成员被移出空间或降权。
	membership, err := s.store.GetMembership(r.Context(), *authReq.SpaceID, *authReq.UserID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusForbidden, CodeForbidden, "授权用户已不在该空间")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	boundRole, currentScopes, err := s.resolveCLIRole(r.Context(), *authReq.SpaceID, membership)
	if err != nil {
		if errors.Is(err, errCLINoScopes) {
			writeError(w, r, http.StatusForbidden, CodeForbidden, "当前空间角色没有可授予 CLI 的权限")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	tokenID := uuid.New()
	full, prefix, secretHash, err := newAgentTokenSecret(tokenID)
	if err != nil {
		s.log.Error("generate agent token secret failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return
	}
	expiresAt := now.Add(cliTokenTTL)
	token := model.AgentToken{
		ID:               tokenID,
		SpaceID:          *authReq.SpaceID,
		Name:             authReq.ClientName,
		TokenPrefix:      prefix,
		SecretHash:       secretHash,
		RoleID:           boundRole.ID,
		Scopes:           currentScopes,
		ProjectIDs:       []uuid.UUID{},
		EnvironmentNames: []string{},
		ExpiresAt:        &expiresAt,
		CreatedBy:        *authReq.UserID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	_, created, err := s.store.ConsumeCLIAuthRequest(r.Context(), hash, now, token)
	if err != nil {
		if errors.Is(err, store.ErrCLIAuthNotPending) {
			// 并发场景：重新读取当前状态返回给 CLI。
			if current, getErr := s.store.GetCLIAuthRequestByDeviceCodeHash(r.Context(), hash); getErr == nil {
				writeJSON(w, http.StatusOK, map[string]any{"status": strings.ToLower(cliAuthStatus(current, now))})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	spaceID := *authReq.SpaceID
	s.auditAs(r, authReq.UserID, &spaceID, "agent_token.create", "agent_token", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "approved",
		"token":  created,
		"secret": full,
	})
}

func (s *Server) handleGetCLIAuthRequest(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅登录用户可查看授权请求")
		return
	}
	code := normalizeCLIUserCode(chi.URLParam(r, "code"))
	if code == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "授权码无效")
		return
	}
	authReq, err := s.store.GetCLIAuthRequestByUserCode(r.Context(), code)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	status := cliAuthStatus(authReq, s.now())
	resp := map[string]any{
		"user_code":   authReq.UserCode,
		"client_name": authReq.ClientName,
		"status":      status,
		"expires_at":  authReq.ExpiresAt.UTC(),
	}
	if status == "PENDING" {
		spaces, err := s.store.ListSpacesForUser(r.Context(), user.ID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		items := make([]map[string]any, 0, len(spaces))
		for _, sw := range spaces {
			role, err := s.store.GetRole(r.Context(), sw.Space.ID, sw.RoleID)
			if err != nil {
				continue
			}
			bound, scopes, err := s.resolveCLIRole(r.Context(), sw.Space.ID, model.Membership{RoleID: sw.RoleID})
			if err != nil {
				continue
			}
			items = append(items, map[string]any{
				"id":          sw.Space.ID,
				"name":        sw.Space.Name,
				"role_id":     bound.ID,
				"role_name":   bound.Name,
				"member_role": role.Name,
				"scopes":      scopes,
				"is_owner":    authz.IsOwnerRole(role),
			})
		}
		resp["spaces"] = items
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleApproveCLIAuthRequest(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅登录用户可授权 CLI")
		return
	}
	code := normalizeCLIUserCode(chi.URLParam(r, "code"))
	if code == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "授权码无效")
		return
	}
	var req cliAuthApproveRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	now := s.now()
	authReq, err := s.store.GetCLIAuthRequestByUserCode(r.Context(), code)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if cliAuthStatus(authReq, now) != "PENDING" {
		writeError(w, r, http.StatusConflict, CodeConflict, "授权请求已处理或已过期")
		return
	}
	spaceID := uuid.Nil
	if req.SpaceID != nil {
		spaceID = *req.SpaceID
	}
	if spaceID == uuid.Nil {
		spaces, err := s.store.ListSpacesForUser(r.Context(), user.ID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if len(spaces) == 0 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "当前账号还没有加入任何空间，无法授权 CLI")
			return
		}
		spaceID = spaces[0].Space.ID
	}
	membership, err := s.store.GetMembership(r.Context(), spaceID, user.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusForbidden, CodeForbidden, "你不是该空间成员")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	bound, scopes, err := s.resolveCLIRole(r.Context(), spaceID, membership)
	if err != nil {
		if errors.Is(err, errCLINoScopes) {
			writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	updated, err := s.store.ApproveCLIAuthRequest(r.Context(), code, user.ID, spaceID, bound.ID, scopes, now)
	if err != nil {
		if errors.Is(err, store.ErrCLIAuthNotPending) {
			writeError(w, r, http.StatusConflict, CodeConflict, "授权请求已处理或已过期")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &spaceID, "cli_auth.approve", "cli_auth_request", updated.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "approved",
		"request": updated,
	})
}

func (s *Server) handleDenyCLIAuthRequest(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅登录用户可操作授权请求")
		return
	}
	code := normalizeCLIUserCode(chi.URLParam(r, "code"))
	if code == "" {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "授权码无效")
		return
	}
	now := s.now()
	updated, err := s.store.DenyCLIAuthRequest(r.Context(), code, now)
	if err != nil {
		if errors.Is(err, store.ErrCLIAuthNotPending) {
			writeError(w, r, http.StatusConflict, CodeConflict, "授权请求已处理或已过期")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, nil, "cli_auth.deny", "cli_auth_request", updated.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "denied",
		"request": updated,
	})
}

func (s *Server) handleListMyAgentTokens(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅登录用户可查看自己的 CLI 授权")
		return
	}
	tokens, err := s.store.ListAgentTokensByCreator(r.Context(), user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tokens})
}

func (s *Server) handleRevokeMyAgentToken(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	if user == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "仅登录用户可撤销自己的 CLI 授权")
		return
	}
	tid, err := uuid.Parse(chi.URLParam(r, "tid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	token, err := s.store.RevokeAgentTokenByCreator(r.Context(), tid, user.ID, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	spaceID := token.SpaceID
	s.audit(r, &spaceID, "agent_token.revoke", "agent_token", token.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"token": token})
}
