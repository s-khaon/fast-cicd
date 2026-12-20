// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/mail"
	"github.com/fast-cicd/fast-cicd/internal/settings"
)

type updateSystemSettingsRequest struct {
	Values map[string]*string `json:"values"`
	Clear  []string           `json:"clear"`
}

func (s *Server) handleGetSystemSettings(w http.ResponseWriter, r *http.Request) {
	view, err := s.settings.Snapshot(r.Context())
	if err != nil {
		s.log.Error("read system settings failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "读取系统设置失败")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleUpdateSystemSettings(w http.ResponseWriter, r *http.Request) {
	var req updateSystemSettingsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Values) == 0 && len(req.Clear) == 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "没有需要更新的设置")
		return
	}
	var actor *uuid.UUID
	if user := userFrom(r.Context()); user != nil {
		id := user.ID
		actor = &id
	}
	changed, err := s.settings.Update(r.Context(), req.Values, req.Clear, actor)
	if err != nil {
		var verr *settings.ValidationError
		if errors.As(err, &verr) {
			writeError(w, r, http.StatusBadRequest, CodeValidation, verr.Message)
			return
		}
		s.log.Error("update system settings failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "保存系统设置失败")
		return
	}
	// 审计只记录 key 与操作者；不记录任何 value（含密文）。
	for _, key := range changed {
		s.audit(r, nil, "system_setting.updated", "system_setting", key, "SUCCESS")
	}
	view, err := s.settings.Snapshot(r.Context())
	if err != nil {
		s.log.Error("read system settings after update failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "设置已保存，但读取最新视图失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"updated":    changed,
		"groups":     view.Groups,
		"mail_ready": view.MailReady,
		"ai_ready":   view.AIReady,
	})
}

func (s *Server) handleTestSystemEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		To string `json:"to"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	to := strings.TrimSpace(req.To)
	if !validMailbox(to) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "收件人邮箱不合法")
		return
	}
	cfg, enabled, err := s.settings.MailConfig(r.Context())
	if err != nil {
		s.log.Error("read smtp settings failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "读取 SMTP 设置失败")
		return
	}
	if !enabled {
		writeError(w, r, http.StatusBadRequest, CodeSMTPNotConfigured, "SMTP 未启用或未配置 host / 发件人，请先保存邮件设置")
		return
	}
	if s.mailSender == nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "邮件发送器未初始化")
		return
	}
	cfg.Proxy = s.proxy
	sender := s.mailSender(cfg)
	if sender == nil {
		writeError(w, r, http.StatusBadRequest, CodeSMTPNotConfigured, "SMTP 未启用或未配置 host / 发件人，请先保存邮件设置")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	body := "这是一封 fast-cicd 系统设置测试邮件。\n\n" +
		"如果你收到本邮件，说明当前 SMTP 配置可用。\n" +
		"该邮件由平台管理员在「系统配置」页面触发，不包含任何凭证。\n"
	if err := sender.Send(ctx, to, "fast-cicd SMTP 测试邮件", body); err != nil {
		code := CodeSMTPSendFailed
		message := "测试邮件发送失败"
		switch mail.KindOf(err) {
		case mail.KindAuth:
			code, message = CodeSMTPAuthFailed, "SMTP 认证失败，请检查用户名与密码"
		case mail.KindConnect:
			code, message = CodeSMTPConnectFailed, "无法连接 SMTP 服务器，请检查 host 与端口"
		case mail.KindTLS:
			code, message = CodeSMTPTLSFailed, "SMTP TLS 握手失败，请检查 TLS 开关与端口"
		}
		s.audit(r, nil, "system_setting.test_email", "system_setting", "mail", "FAILURE")
		s.log.Warn("smtp test email failed", "code", string(mail.KindOf(err)))
		writeError(w, r, http.StatusBadGateway, code, message)
		return
	}
	s.audit(r, nil, "system_setting.test_email", "system_setting", "mail", "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "sent",
		"to":     maskEmail(to),
	})
}

func validMailbox(value string) bool {
	if value == "" || len(value) > 254 || strings.ContainsAny(value, " \t\r\n") {
		return false
	}
	local, domain, ok := strings.Cut(value, "@")
	return ok && local != "" && domain != "" && strings.Contains(domain, ".")
}
