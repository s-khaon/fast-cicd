// SPDX-License-Identifier: Apache-2.0

// Package api 提供平台 HTTP API。
package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// API 错误码（稳定契约，前端按 code 分支）。
const (
	CodeAuthRequired       = "AUTH_REQUIRED"
	CodeInvalidCredentials = "INVALID_CREDENTIALS"
	CodeAccountDisabled    = "ACCOUNT_DISABLED"
	CodeNotFound           = "NOT_FOUND"
	CodeForbidden          = "FORBIDDEN"
	CodeValidation         = "VALIDATION_ERROR"
	CodeConflict           = "CONFLICT"
	CodeUnsupportedMedia   = "UNSUPPORTED_MEDIA_TYPE"
	CodeInternal           = "INTERNAL_ERROR"
)

type errorBody struct {
	Code      string   `json:"code"`
	Message   string   `json:"message"`
	Details   []string `json:"details,omitempty"`
	RequestID string   `json:"request_id,omitempty"`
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
