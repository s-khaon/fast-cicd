// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/mail"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const passwordResetTTL = 30 * time.Minute

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

func newPasswordResetToken() (string, string, error) {
	return newInviteToken()
}

func validPasswordResetToken(token string) bool {
	return validInviteToken(token)
}

// handleForgotPassword 公开找回密码入口：始终返回 202，避免枚举邮箱；
// SMTP 未启用时直接返回 503，不查询邮箱。
func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var req forgotPasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || len(email) > 254 || !strings.Contains(email, "@") {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "邮箱不能为空且必须合法")
		return
	}
	sender, ok := s.inviteMailer(r.Context())
	if !ok {
		writeError(w, r, http.StatusServiceUnavailable, CodeSMTPNotConfigured, "邮件服务未启用，请联系平台管理员重置密码")
		return
	}
	accepted := map[string]any{
		"status":  "accepted",
		"message": "如果该邮箱存在且账号可用，重置邮件将发送至该邮箱，链接 30 分钟内有效且只能使用一次",
	}
	user, err := s.store.GetUserByEmail(r.Context(), email)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusAccepted, accepted)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if user.Status != "ACTIVE" {
		writeJSON(w, http.StatusAccepted, accepted)
		return
	}
	// 同邮箱 15 分钟内最多 3 封，超限仍返回 202 避免被用来探测邮箱。
	if !s.allowRateLimit(r.Context(), "forgot-email|"+email, 3, 15*time.Minute, s.now()) {
		writeJSON(w, http.StatusAccepted, accepted)
		return
	}
	token, tokenHash, err := newPasswordResetToken()
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "生成重置令牌失败")
		return
	}
	expiresAt := s.now().Add(passwordResetTTL)
	if err := s.store.CreatePasswordResetToken(r.Context(), user.ID, tokenHash, expiresAt); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	link := s.publicBaseURL(r) + "/#/reset-password/" + token
	body := "你正在重置 fast-cicd 账号 " + user.Email + " 的密码。\n\n" +
		"打开以下链接设置新密码（30 分钟内有效，只能使用一次）：\n" + link + "\n\n" +
		"如果不是你本人操作，请忽略本邮件，原密码不会被改变。\n"
	sendCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := sender.Send(sendCtx, user.Email, "重置 fast-cicd 密码", body); err != nil {
		s.log.Warn("password reset email send failed", "user_id", user.ID, "code", string(mail.KindOf(err)))
		s.audit(r, nil, "auth.password_reset.request", "user", user.ID.String(), "FAILURE")
	} else {
		s.audit(r, nil, "auth.password_reset.request", "user", user.ID.String(), "SUCCESS")
	}
	writeJSON(w, http.StatusAccepted, accepted)
}

type resetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

// handleResetPassword 使用一次性邮件令牌重置密码；成功后旧会话全部失效，用户需要用新密码重新登录。
func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var req resetPasswordRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	token := strings.TrimSpace(req.Token)
	if !validPasswordResetToken(token) {
		writeError(w, r, http.StatusBadRequest, CodePasswordResetInvalid, "重置链接无效、已过期或已使用，请重新申请")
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
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	user, err := s.store.ConsumePasswordResetToken(r.Context(), hashInviteToken(token), hash, s.now())
	if err != nil {
		if errors.Is(err, store.ErrPasswordResetInvalid) {
			writeError(w, r, http.StatusBadRequest, CodePasswordResetInvalid, "重置链接无效、已过期或已使用，请重新申请")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, nil, "auth.password_reset", "user", user.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":               "password_reset",
		"user":                 user,
		"sessions_invalidated": true,
	})
}
