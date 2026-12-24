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
	"github.com/go-chi/chi/v5/middleware"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/mail"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// newInviteToken 生成 32 字节随机 token，返回原文与 SHA-256 哈希；数据库只保存哈希。
func newInviteToken() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	return token, hashInviteToken(token), nil
}

func hashInviteToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func validInviteToken(token string) bool {
	if len(token) < 40 || len(token) > 64 {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(raw) == 32
}

func maskEmail(email string) string {
	local, domain, ok := strings.Cut(strings.TrimSpace(email), "@")
	if !ok || local == "" {
		return "***"
	}
	switch len(local) {
	case 1:
		return "*@" + domain
	case 2:
		return local[:1] + "*@" + domain
	default:
		return local[:1] + "***@" + domain
	}
}

// publicBaseURL 返回对外可访问的控制面根地址（无结尾 /）。
// 优先系统设置 public_url，其次启动配置，最后按请求 Host/协议推导。
func (s *Server) publicBaseURL(r *http.Request) string {
	base := strings.TrimRight(s.publicURL, "/")
	if s.settings != nil {
		value, err := s.settings.PublicURL(r.Context())
		if err != nil {
			s.log.Warn("read public url setting failed, using startup fallback", "error", err)
		} else {
			base = strings.TrimRight(value, "/")
		}
	}
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		} else if proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); proto == "https" || proto == "http" {
			scheme = proto
		}
		base = scheme + "://" + r.Host
	}
	return base
}

func (s *Server) inviteURL(r *http.Request, token string) string {
	return s.publicBaseURL(r) + "/#/invite/" + token
}

// inviteMailer 从系统设置构造当前 SMTP 发送器；未启用时返回 nil，创建邀请仍返回链接。
func (s *Server) inviteMailer(ctx context.Context) (mail.Sender, bool) {
	if s.settings == nil || s.mailSender == nil {
		return nil, false
	}
	cfg, enabled, err := s.settings.MailConfig(ctx)
	if err != nil {
		s.log.Warn("read smtp settings failed, invitation email skipped", "error", err)
		return nil, false
	}
	if !enabled {
		return nil, false
	}
	cfg.Proxy = s.proxy
	sender := s.mailSender(cfg)
	if sender == nil {
		return nil, false
	}
	return sender, true
}

func (s *Server) sendInviteEmail(r *http.Request, inv model.Invitation, inviteURL string) bool {
	sender, ok := s.inviteMailer(r.Context())
	if !ok {
		return false
	}
	spaceName := "fast-cicd 空间"
	if space, err := s.store.GetSpace(r.Context(), inv.SpaceID); err == nil && space.Name != "" {
		spaceName = space.Name
	}
	inviter := inv.InvitedByName
	if inviter == "" {
		inviter = "空间管理员"
	}
	body := "你被邀请加入 " + spaceName + "（角色：" + inv.Role + "）。\n\n" +
		"邀请人：" + inviter + "\n" +
		"有效期至：" + inv.ExpiresAt.UTC().Format(time.RFC3339) + "\n\n" +
		"打开以下链接登录或注册后接受邀请：\n" + inviteURL + "\n\n" +
		"该链接单次使用，请勿转发。若你并不认识邀请人，请忽略本邮件。\n"
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := sender.Send(ctx, inv.Email, "加入 "+spaceName+" 的邀请", body); err != nil {
		s.log.Warn("invitation email send failed", "invitation_id", inv.ID, "code", string(mail.KindOf(err)))
		return false
	}
	return true
}

type registerRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	InviteToken string `json:"invite_token"`
}

// handleRegister 仅允许携带有效邀请 token 的注册，不提供开放注册。
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	token := strings.TrimSpace(req.InviteToken)
	if !validInviteToken(token) {
		writeError(w, r, http.StatusNotFound, CodeInvitationInvalid, "邀请链接无效，请向空间管理员索取新的邀请")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || len(email) > 254 || !strings.Contains(email, "@") {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "邮箱不能为空且必须合法")
		return
	}
	if len(req.Password) < 8 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "密码至少需要 8 个字符")
		return
	}
	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" {
		displayName = strings.SplitN(email, "@", 2)[0]
	}
	if len(displayName) > 64 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "显示名称不能超过 64 个字符")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	user, inv, member, err := s.store.RegisterWithInvitation(r.Context(), store.RegisterWithInvitationParams{
		TokenHash:    hashInviteToken(token),
		Email:        email,
		PasswordHash: hash,
		DisplayName:  displayName,
		RequestID:    middleware.GetReqID(r.Context()),
	})
	if err != nil {
		s.writeInvitationError(w, r, err)
		return
	}
	s.setSessionCookie(w, user.ID.String())
	writeJSON(w, http.StatusCreated, map[string]any{
		"user":       user,
		"invitation": inv,
		"member":     member,
		"expires_at": s.now().Add(s.cfg.SessionTTL).UTC(),
	})
}

// handleGetInvitation 是公开接口：只返回接受邀请所需的最小信息，邮箱做掩码。
func (s *Server) handleGetInvitation(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if !validInviteToken(token) {
		writeError(w, r, http.StatusNotFound, CodeInvitationInvalid, "邀请链接无效，请向空间管理员索取新的邀请")
		return
	}
	inv, err := s.store.GetInvitationByTokenHash(r.Context(), hashInviteToken(token))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeInvitationInvalid, "邀请链接无效，请向空间管理员索取新的邀请")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	space, err := s.store.GetSpace(r.Context(), inv.SpaceID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeInvitationInvalid, "邀请链接无效，请向空间管理员索取新的邀请")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       inv.Status,
		"space":        map[string]string{"name": space.Name},
		"role":         inv.Role,
		"role_id":      inv.RoleID,
		"invited_by":   inv.InvitedByName,
		"email_masked": maskEmail(inv.Email),
		"expires_at":   inv.ExpiresAt,
	})
}

func (s *Server) handleAcceptInvitation(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if !validInviteToken(token) {
		writeError(w, r, http.StatusNotFound, CodeInvitationInvalid, "邀请链接无效，请向空间管理员索取新的邀请")
		return
	}
	user := userFrom(r.Context())
	inv, member, err := s.store.AcceptInvitation(r.Context(), store.AcceptInvitationParams{
		TokenHash: hashInviteToken(token),
		UserID:    user.ID,
		Email:     user.Email,
		RequestID: middleware.GetReqID(r.Context()),
	})
	if err != nil {
		s.writeInvitationError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "accepted",
		"invitation": inv,
		"member":     member,
	})
}

func (s *Server) handleListInvitations(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	items, err := s.store.ListInvitations(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRevokeInvitation(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	iid, ok := pathUUID(w, r, "iid", "资源不存在")
	if !ok {
		return
	}
	inv, err := s.store.RevokeInvitation(r.Context(), sid, iid)
	if err != nil {
		s.writeInvitationError(w, r, err)
		return
	}
	s.audit(r, &sid, "invitation.revoked", "invitation", inv.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"status": "revoked", "invitation": inv})
}

func (s *Server) handleResendInvitation(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	iid, ok := pathUUID(w, r, "iid", "资源不存在")
	if !ok {
		return
	}
	token, tokenHash, err := newInviteToken()
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	inv, err := s.store.ResendInvitation(r.Context(), sid, iid, tokenHash, s.now().Add(inviteTTL))
	if err != nil {
		s.writeInvitationError(w, r, err)
		return
	}
	s.audit(r, &sid, "invitation.resent", "invitation", inv.ID.String(), "SUCCESS")
	inviteURL := s.inviteURL(r, token)
	emailSent := s.sendInviteEmail(r, inv, inviteURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "resent",
		"invitation": inv,
		"invite_url": inviteURL,
		"email_sent": emailSent,
	})
}
