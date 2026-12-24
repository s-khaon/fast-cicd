// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": users})
}

type adminResetPasswordRequest struct {
	NewPassword string `json:"new_password"`
}

// handleAdminResetPassword 平台管理员重置指定用户密码；不返回密码，旧会话通过 password_changed_at 失效。
func (s *Server) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	uid, ok := pathUUID(w, r, "uid", "用户不存在")
	if !ok {
		return
	}
	var req adminResetPasswordRequest
	if !decodeJSON(w, r, &req) {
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
	target, err := s.store.GetUser(r.Context(), uid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "用户不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	actor := userFrom(r.Context())
	if actor != nil && target.ID == actor.ID {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "请使用「修改密码」修改自己的密码（需要当前密码）")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	updated, err := s.store.UpdateUserPassword(r.Context(), uid, hash, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, nil, "admin.user.reset_password", "user", uid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"status":               "password_reset",
		"user":                 updated,
		"sessions_invalidated": true,
	})
}

type adminUpdateUserStatusRequest struct {
	Status string `json:"status"`
}

// handleAdminUpdateUserStatus 禁用或启用账号；禁用会保留 password_changed_at 使历史会话继续失效。
func (s *Server) handleAdminUpdateUserStatus(w http.ResponseWriter, r *http.Request) {
	uid, ok := pathUUID(w, r, "uid", "用户不存在")
	if !ok {
		return
	}
	var req adminUpdateUserStatusRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	status := strings.ToUpper(strings.TrimSpace(req.Status))
	if status != "ACTIVE" && status != "DISABLED" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "status 必须是 ACTIVE 或 DISABLED")
		return
	}
	target, err := s.store.GetUser(r.Context(), uid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "用户不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	actor := userFrom(r.Context())
	if actor != nil && target.ID == actor.ID && status == "DISABLED" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "不能禁用当前登录的管理员账号")
		return
	}
	if target.IsPlatformAdmin && status == "DISABLED" {
		users, listErr := s.store.ListUsers(r.Context())
		if listErr != nil {
			s.writeStoreError(w, r, listErr)
			return
		}
		otherActiveAdmins := 0
		for _, item := range users {
			if item.ID != target.ID && item.IsPlatformAdmin && item.Status == "ACTIVE" {
				otherActiveAdmins++
			}
		}
		if otherActiveAdmins == 0 {
			writeError(w, r, http.StatusConflict, "LAST_PLATFORM_ADMIN", "至少需要保留一个启用中的平台管理员")
			return
		}
	}
	updated, err := s.store.UpdateUserStatus(r.Context(), uid, status, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	action := "admin.user.disable"
	if status == "ACTIVE" {
		action = "admin.user.enable"
	}
	s.audit(r, nil, action, "user", uid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"user": updated})
}
