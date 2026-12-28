// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || req.Password == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "邮箱和密码不能为空")
		return
	}

	ctx := r.Context()
	policy := s.loginPolicy(ctx)
	// IP 与邮箱双维度独立计数：任一维度锁定即拒绝。
	keys := []string{"email:" + email, "ip:" + s.clientIP(ctx, r)}
	if wait := s.loginLockRemaining(ctx, keys, s.now()); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(wait)))
		writeError(w, r, http.StatusTooManyRequests, CodeRateLimited, "登录尝试过于频繁，请稍后再试")
		return
	}

	user, err := s.store.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			auth.VerifyDummy(req.Password)
			s.loginFailure(w, r, keys, policy, nil)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, req.Password)
	if err != nil {
		s.log.Error("password hash invalid", "user_id", user.ID, "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return
	}
	if !ok {
		s.loginFailure(w, r, keys, policy, &user.ID)
		return
	}
	if user.Status != "ACTIVE" {
		// 先校验密码再判断状态，避免用 403 ACCOUNT_DISABLED 枚举邮箱是否存在。
		s.resetLoginAttempts(ctx, keys)
		s.auditAs(r, &user.ID, nil, "auth.login", "user", user.ID.String(), "DENIED")
		writeError(w, r, http.StatusForbidden, CodeAccountDisabled, "账号已禁用")
		return
	}

	s.resetLoginAttempts(ctx, keys)
	s.setSessionCookie(w, user.ID.String())
	s.auditAs(r, &user.ID, nil, "auth.login", "user", user.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       user,
		"expires_at": s.now().Add(s.cfg.SessionTTL).UTC(),
	})
}

// loginFailure 统一处理未知邮箱与密码错误：同样的 401 文案、同样的审计与计数。
func (s *Server) loginFailure(w http.ResponseWriter, r *http.Request, keys []string, policy loginPolicy, userID *uuid.UUID) {
	locked, lockFor := s.recordLoginFailure(r.Context(), keys, policy, s.now())
	if userID != nil {
		s.auditAs(r, userID, nil, "auth.login", "user", userID.String(), "FAILURE")
	} else {
		s.audit(r, nil, "auth.login", "user", "", "FAILURE")
	}
	if locked {
		// 锁定事件单独留痕；锁定期内的 429 拒绝只记 warn，避免被放大成审计写入压力。
		s.audit(r, nil, "auth.login.locked", "user", "", "LOCKED")
		if s.log != nil {
			s.log.Warn("login locked after repeated failures", "lock_seconds", retryAfterSeconds(lockFor))
		}
	}
	writeError(w, r, http.StatusUnauthorized, CodeInvalidCredentials, "邮箱或密码错误")
}

func retryAfterSeconds(wait time.Duration) int {
	seconds := int((wait + time.Second - 1) / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	return seconds
}

func (s *Server) setSessionCookie(w http.ResponseWriter, userID string) {
	token := s.sessions.Issue(userID, s.now().Unix())
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	s.audit(r, nil, "auth.logout", "user", "", "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// handleChangePassword 校验当前密码并更新密码；修改成功后旧会话全部失效，当前会话重新签发。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	var req changePasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "当前密码与新密码不能为空")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "新密码至少需要 8 个字符")
		return
	}
	if len(req.NewPassword) > 256 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "新密码不能超过 256 个字符")
		return
	}
	if req.NewPassword == req.CurrentPassword {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "新密码不能与当前密码相同")
		return
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, req.CurrentPassword)
	if err != nil {
		s.log.Error("password hash invalid", "user_id", user.ID, "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return
	}
	if !ok {
		s.audit(r, nil, "auth.password_change", "user", user.ID.String(), "FAILURE")
		writeError(w, r, http.StatusBadRequest, CodeInvalidCurrentPassword, "当前密码不正确")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	changedAt := s.now()
	updated, err := s.store.UpdateUserPassword(r.Context(), user.ID, hash, changedAt)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.setSessionCookie(w, user.ID.String())
	s.audit(r, nil, "auth.password_change", "user", user.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "changed",
		"user":       updated,
		"expires_at": s.now().Add(s.cfg.SessionTTL).UTC(),
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	spaces, err := s.store.ListSpacesForUser(r.Context(), user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	payload := map[string]any{"user": user, "spaces": spaces}
	if raw := strings.TrimSpace(r.URL.Query().Get("space_id")); raw != "" {
		sid, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "space_id 不是合法 UUID")
			return
		}
		m, memberErr := s.store.GetMembership(r.Context(), sid, user.ID)
		if memberErr != nil {
			s.writeStoreError(w, r, memberErr)
			return
		}
		role, roleErr := s.store.GetRole(r.Context(), sid, m.RoleID)
		if roleErr != nil {
			s.writeStoreError(w, r, roleErr)
			return
		}
		payload["current_space_id"] = sid
		payload["role"] = role
		payload["role_id"] = role.ID
		payload["permissions"] = role.Permissions
	}
	writeJSON(w, http.StatusOK, payload)
}

type createSpaceRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
	Type string `json:"type"`
}

func (s *Server) handleListSpaces(w http.ResponseWriter, r *http.Request) {
	if token := agentTokenFrom(r.Context()); token != nil {
		if err := s.checkSpaceAccess(r.Context(), token.SpaceID, uuid.Nil, "", false, authz.ProjectRead); err != nil {
			s.writeAccessError(w, r, err, "space.list", []string{authz.ProjectRead})
			return
		}
		space, err := s.store.GetSpace(r.Context(), token.SpaceID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		role, err := s.store.GetRole(r.Context(), token.SpaceID, token.RoleID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		effective := make([]string, 0, len(role.Permissions))
		for _, perm := range role.Permissions {
			if hasAny([]string{perm}, token.Scopes) {
				effective = append(effective, perm)
			}
		}
		item := model.SpaceWithRole{
			Space:       space,
			Role:        role.Name,
			RoleID:      role.ID,
			Permissions: effective,
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []model.SpaceWithRole{item}})
		return
	}
	user := userFrom(r.Context())
	spaces, err := s.store.ListSpacesForUser(r.Context(), user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": spaces})
}

func (s *Server) handleCreateSpace(w http.ResponseWriter, r *http.Request) {
	var req createSpaceRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "空间名称长度需在 1-64 之间")
		return
	}
	if req.Type == "" {
		req.Type = model.SpaceTeam
	}
	if req.Type != model.SpaceTeam && req.Type != model.SpacePersonal {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "空间类型必须是 personal 或 team")
		return
	}
	slug := strings.TrimSpace(strings.ToLower(req.Slug))
	if slug == "" {
		slug = makeSlug(req.Name)
	}
	if !validSlug(slug) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "slug 只能包含小写字母、数字和连字符，长度 2-63")
		return
	}

	user := userFrom(r.Context())
	space, err := s.store.CreateSpaceWithOwner(r.Context(), req.Name, slug, req.Type, user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &space.ID, "space.create", "space", space.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, space)
}

type addMemberRequest struct {
	Email  string     `json:"email"`
	Role   string     `json:"role"`
	RoleID *uuid.UUID `json:"role_id"`
}

func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	members, err := s.store.ListMembers(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": members})
}

func (s *Server) handleAddMember(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req addMemberRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || len(email) > 254 || !strings.Contains(email, "@") {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "邮箱不能为空且必须合法")
		return
	}
	var role model.Role
	var err error
	if req.RoleID != nil {
		role, err = s.store.GetRole(r.Context(), sid, *req.RoleID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "角色不存在或不属于当前空间")
				return
			}
			s.writeStoreError(w, r, err)
			return
		}
	} else {
		role, err = s.store.GetSystemRole(r.Context(), req.Role)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "role_id 或系统角色名称不能为空")
			return
		}
	}
	if role.Name == model.RoleOwner {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "owner 唯一；只能通过空间转让变更所有者")
		return
	}
	actor := roleFrom(r.Context())
	if denied, ok := authz.CanGrant(*actor, role.Permissions); !ok {
		writePermissionForbidden(w, r, "member.invite", []string{denied}, "不能邀请包含自己不具备权限的角色")
		return
	}
	targetUser, err := s.store.GetUserByEmail(r.Context(), email)
	if err == nil {
		member, addErr := s.store.AddMemberWithRole(r.Context(), sid, targetUser.ID, role.ID)
		if addErr != nil {
			if errors.Is(addErr, store.ErrConflict) {
				writeError(w, r, http.StatusConflict, CodeAlreadyMember, "该用户已经是空间成员")
				return
			}
			s.writeStoreError(w, r, addErr)
			return
		}
		s.audit(r, &sid, "member.added", "membership", targetUser.ID.String(), "SUCCESS")
		writeJSON(w, http.StatusCreated, map[string]any{"status": "added", "member": member})
		return
	}
	if !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}

	token, tokenHash, err := newInviteToken()
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	legacyRole := model.RoleMember
	if role.Name == model.RoleAdmin || role.Name == model.RoleViewer {
		legacyRole = role.Name
	}
	user := userFrom(r.Context())
	inv, err := s.store.CreateInvitation(r.Context(), model.Invitation{
		SpaceID:   sid,
		Email:     email,
		Role:      legacyRole,
		RoleID:    role.ID,
		TokenHash: tokenHash,
		InvitedBy: user.ID,
		ExpiresAt: s.now().Add(inviteTTL),
	})
	if err != nil {
		if errors.Is(err, store.ErrInvitationAlreadyExists) || errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, CodeInvitationAlreadyExists, "该邮箱已有未结束的邀请（可能已过期），请在邀请列表撤销或直接重发")
			return
		}
		s.writeInvitationError(w, r, err)
		return
	}
	s.audit(r, &sid, "invitation.created", "invitation", inv.ID.String(), "SUCCESS")
	inviteURL := s.inviteURL(r, token)
	emailSent := s.sendInviteEmail(r, inv, inviteURL)
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":     "invited",
		"invitation": inv,
		"invite_url": inviteURL,
		"email_sent": emailSent,
	})
}

func makeSlug(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range lower {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) < 2 {
		slug = "space"
	}
	if len(slug) > 50 {
		slug = strings.Trim(slug[:50], "-")
	}
	return slug + "-" + uuid.NewString()[:6]
}

func validSlug(s string) bool {
	if len(s) < 2 || len(s) > 63 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return !strings.HasPrefix(s, "-") && !strings.HasSuffix(s, "-")
}
