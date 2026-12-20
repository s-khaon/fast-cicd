// SPDX-License-Identifier: Apache-2.0

// Package api 提供平台 HTTP API。
package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// API 错误码（稳定契约，前端按 code 分支）。
const (
	CodeAuthRequired        = "AUTH_REQUIRED"
	CodeInvalidCredentials  = "INVALID_CREDENTIALS"
	CodeAccountDisabled     = "ACCOUNT_DISABLED"
	CodeNotFound            = "NOT_FOUND"
	CodeForbidden           = "FORBIDDEN"
	CodeForbiddenRole       = "FORBIDDEN_ROLE"
	CodeForbiddenCredential = "FORBIDDEN_CREDENTIAL"
	CodeValidation          = "VALIDATION_ERROR"
	CodeConflict            = "CONFLICT"
	CodeUnsupportedMedia    = "UNSUPPORTED_MEDIA_TYPE"
	CodeInternal            = "INTERNAL_ERROR"

	// 成员邀请错误码（前端按 code 给出明确下一步）。
	CodeInvitationInvalid       = "INVITATION_INVALID"
	CodeInvitationExpired       = "INVITATION_EXPIRED"
	CodeInvitationRevoked       = "INVITATION_REVOKED"
	CodeInvitationAccepted      = "INVITATION_ALREADY_ACCEPTED"
	CodeInvitationNotPending    = "INVITATION_NOT_PENDING"
	CodeInvitationEmailMismatch = "INVITATION_EMAIL_MISMATCH"
	CodeInvitationAlreadyExists = "INVITATION_ALREADY_PENDING"
	CodeMailboxAlreadyUsed      = "EMAIL_ALREADY_REGISTERED"
	CodeAlreadyMember           = "MEMBER_ALREADY_EXISTS"
	CodeRateLimited             = "RATE_LIMITED"

	// 系统设置测试邮件错误码。
	CodeSMTPNotConfigured = "SMTP_NOT_CONFIGURED"
	CodeSMTPConnectFailed = "SMTP_CONNECT_FAILED"
	CodeSMTPAuthFailed    = "SMTP_AUTH_FAILED"
	CodeSMTPTLSFailed     = "SMTP_TLS_FAILED"
	CodeSMTPSendFailed    = "SMTP_SEND_FAILED"
)

type errorBody struct {
	Code          string   `json:"code"`
	Message       string   `json:"message"`
	Details       []string `json:"details,omitempty"`
	Action        string   `json:"action,omitempty"`
	RequiredRoles []string `json:"required_roles,omitempty"`
	RequestID     string   `json:"request_id,omitempty"`
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string, details ...string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{
		Code:      code,
		Message:   message,
		Details:   details,
		RequestID: middleware.GetReqID(r.Context()),
	}})
}

// requiredRolesFor 返回满足最小角色的角色集合，供 403 响应声明所需角色。
func requiredRolesFor(min string) []string {
	switch min {
	case model.RoleOwner:
		return []string{model.RoleOwner}
	case model.RoleMember:
		return []string{model.RoleMember, model.RoleOwner}
	case model.RoleViewer:
		return []string{model.RoleViewer, model.RoleMember, model.RoleOwner}
	default:
		return nil
	}
}

// writeRoleForbidden 返回稳定的角色不足错误；只暴露动作与所需角色，不包含资源细节。
func writeRoleForbidden(w http.ResponseWriter, r *http.Request, action, min, message string) {
	if message == "" {
		message = "当前角色无权执行该操作"
	}
	writeJSON(w, http.StatusForbidden, errorEnvelope{Error: errorBody{
		Code:          CodeForbiddenRole,
		Message:       message,
		Action:        action,
		RequiredRoles: requiredRolesFor(min),
		RequestID:     middleware.GetReqID(r.Context()),
	}})
}

// writeCredentialForbidden 用于私有凭证越权；不泄露凭证是否存在。
func writeCredentialForbidden(w http.ResponseWriter, r *http.Request, action, message string) {
	if message == "" {
		message = "私有凭证仅创建者可用；共享凭证由空间 owner 管理"
	}
	writeJSON(w, http.StatusForbidden, errorEnvelope{Error: errorBody{
		Code:      CodeForbiddenCredential,
		Message:   message,
		Action:    action,
		RequestID: middleware.GetReqID(r.Context()),
	}})
}

func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, CodeConflict, "资源已存在或唯一约束冲突")
	default:
		s.log.Error("store error", "request_id", middleware.GetReqID(r.Context()), "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "内部错误")
	}
}

// writeInvitationError 将邀请领域错误映射为稳定 HTTP 错误码。
func (s *Server) writeInvitationError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrInvitationInvalid):
		writeError(w, r, http.StatusNotFound, CodeInvitationInvalid, "邀请链接无效，请向空间管理员索取新的邀请")
	case errors.Is(err, store.ErrInvitationExpired):
		writeError(w, r, http.StatusGone, CodeInvitationExpired, "邀请已过期，请联系空间管理员重发")
	case errors.Is(err, store.ErrInvitationRevoked):
		writeError(w, r, http.StatusGone, CodeInvitationRevoked, "邀请已被撤销，请联系空间管理员重新邀请")
	case errors.Is(err, store.ErrInvitationAccepted):
		writeError(w, r, http.StatusConflict, CodeInvitationAccepted, "邀请已被接受，不能重复使用")
	case errors.Is(err, store.ErrInvitationNotPending):
		writeError(w, r, http.StatusConflict, CodeInvitationNotPending, "邀请当前状态不允许该操作")
	case errors.Is(err, store.ErrInvitationEmailMismatch):
		writeError(w, r, http.StatusForbidden, CodeInvitationEmailMismatch, "当前登录邮箱与邀请邮箱不一致")
	case errors.Is(err, store.ErrInvitationAlreadyExists):
		writeError(w, r, http.StatusConflict, CodeInvitationAlreadyExists, "该邮箱已有未结束的邀请（可能已过期），请在邀请列表撤销或直接重发")
	case errors.Is(err, store.ErrInvitationUserAlready):
		writeError(w, r, http.StatusConflict, CodeMailboxAlreadyUsed, "该邮箱已注册，请登录后接受邀请")
	case errors.Is(err, store.ErrInvitationAlreadyMember):
		writeError(w, r, http.StatusConflict, CodeAlreadyMember, "该用户已经是空间成员")
	case errors.Is(err, store.ErrInvitationUserUnavailable):
		writeError(w, r, http.StatusForbidden, CodeForbidden, "当前账号不可用")
	default:
		s.writeStoreError(w, r, err)
	}
}

// writeKubeError 将权限自检错误映射为 HTTP 响应。
func (s *Server) writeKubeError(w http.ResponseWriter, r *http.Request, err error) {
	ke := kube.AsError(err)
	status := http.StatusUnprocessableEntity
	switch ke.Code {
	case "NOT_FOUND", "CREDENTIAL_UNAVAILABLE", "CREDENTIAL_FORBIDDEN":
		status = http.StatusNotFound
	case "CREDENTIAL_USE_NOT_ALLOWED":
		status = http.StatusForbidden
	case "INVALID_AUTH_PAYLOAD", "INVALID_NAMESPACE", "KUBECONFIG_PARSE_ERROR", "INVALID_CREDENTIAL":
		status = http.StatusBadRequest
	case "API_UNREACHABLE":
		status = http.StatusBadGateway
	case "CREDENTIAL_DECRYPT_FAILED":
		status = http.StatusInternalServerError
	}
	s.log.Warn("kubernetes probe rejected",
		"request_id", middleware.GetReqID(r.Context()), "code", ke.Code)
	writeError(w, r, status, ke.Code, ke.Message, ke.Details...)
}
