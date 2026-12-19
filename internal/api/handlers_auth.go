// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/auth"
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

	user, err := s.store.GetUserByEmail(r.Context(), email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			auth.VerifyDummy(req.Password)
			s.audit(r, nil, "auth.login", "user", "", "FAILURE")
			writeError(w, r, http.StatusUnauthorized, CodeInvalidCredentials, "邮箱或密码错误")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if user.Status != "ACTIVE" {
		s.audit(r, nil, "auth.login", "user", user.ID.String(), "DENIED")
		writeError(w, r, http.StatusForbidden, CodeAccountDisabled, "账号已禁用")
		return
	}
	ok, err := auth.VerifyPassword(user.PasswordHash, req.Password)
	if err != nil {
		s.log.Error("password hash invalid", "user_id", user.ID, "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
		return
	}
	if !ok {
		s.auditAs(r, &user.ID, nil, "auth.login", "user", user.ID.String(), "FAILURE")
		writeError(w, r, http.StatusUnauthorized, CodeInvalidCredentials, "邮箱或密码错误")
		return
	}

	token := s.sessions.Issue(user.ID.String(), s.now().Unix())
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.cfg.SessionTTL.Seconds()),
	})
	s.auditAs(r, &user.ID, nil, "auth.login", "user", user.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       user,
		"expires_at": s.now().Add(s.cfg.SessionTTL).UTC(),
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

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := userFrom(r.Context())
	spaces, err := s.store.ListSpacesForUser(r.Context(), user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user, "spaces": spaces})
}

type createSpaceRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
	Type string `json:"type"`
}

func (s *Server) handleListSpaces(w http.ResponseWriter, r *http.Request) {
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
	Email string `json:"email"`
	Role  string `json:"role"`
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
	if email == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "邮箱不能为空")
		return
	}
	if req.Role != model.RoleOwner && req.Role != model.RoleMember && req.Role != model.RoleViewer {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "角色必须是 owner、member 或 viewer")
		return
	}
	targetUser, err := s.store.GetUserByEmail(r.Context(), email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "该邮箱尚未注册，M0 不支持邀请")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	member, err := s.store.AddMember(r.Context(), sid, targetUser.ID, req.Role)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "member.add", "membership", targetUser.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, member)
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
