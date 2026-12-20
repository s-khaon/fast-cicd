// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

var roleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

// handleGetPermissions 返回权限目录与当前空间角色，供 UI 统一 can(permission)。
func (s *Server) handleGetPermissions(w http.ResponseWriter, r *http.Request) {
	role := roleFrom(r.Context())
	membership := membershipFrom(r.Context())
	if role == nil || membership == nil {
		writeError(w, r, http.StatusForbidden, CodeForbidden, "当前角色无权执行该操作")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"role":        role,
		"role_id":     role.ID,
		"permissions": role.Permissions,
		"catalog":     authz.Catalog,
		"system_roles": []map[string]any{
			{"name": model.RoleOwner, "permissions": authz.SystemPermissions(model.RoleOwner)},
			{"name": model.RoleAdmin, "permissions": authz.SystemPermissions(model.RoleAdmin)},
			{"name": model.RoleMember, "permissions": authz.SystemPermissions(model.RoleMember)},
			{"name": model.RoleViewer, "permissions": authz.SystemPermissions(model.RoleViewer)},
		},
	})
}

type transferSpaceRequest struct {
	UserID uuid.UUID `json:"user_id"`
}

func (s *Server) handleTransferSpace(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req transferSpaceRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.UserID == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "user_id 不能为空")
		return
	}
	if _, err := s.store.GetMembership(r.Context(), sid, req.UserID); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "新 owner 必须是当前空间成员")
		return
	}
	space, err := s.store.TransferSpaceOwner(r.Context(), sid, req.UserID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "space.transferred", "space", sid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, space)
}

func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	roles, err := s.store.ListRoles(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": roles, "catalog": authz.Catalog})
}

type roleRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

func validateRoleRequest(w http.ResponseWriter, r *http.Request, req *roleRequest) bool {
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	req.Permissions = authz.Normalize(req.Permissions)
	if !roleNamePattern.MatchString(req.Name) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "角色名称需为 2-32 位小写字母、数字、下划线或连字符")
		return false
	}
	for _, name := range model.SystemRoleNames {
		if req.Name == name {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "不能使用系统角色名称")
			return false
		}
	}
	if len(req.Description) > 200 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "角色描述不能超过 200 个字符")
		return false
	}
	return true
}

func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req roleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !validateRoleRequest(w, r, &req) {
		return
	}
	role := roleFrom(r.Context())
	if denied, ok := authz.CanGrant(*role, req.Permissions); !ok {
		writePermissionForbidden(w, r, "role.create", []string{denied}, "不能授予自己不具备的权限；role.manage 仅 owner 可授予")
		return
	}
	user := userFrom(r.Context())
	created, err := s.store.CreateRole(r.Context(), model.Role{
		SpaceID:     &sid,
		Name:        req.Name,
		Description: req.Description,
		Permissions: req.Permissions,
		CreatedBy:   &user.ID,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, CodeConflict, "同空间角色名称已存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "role.created", "role", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	rid, ok := pathUUID(w, r, "rid", "资源不存在")
	if !ok {
		return
	}
	var req roleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !validateRoleRequest(w, r, &req) {
		return
	}
	existing, err := s.store.GetRole(r.Context(), sid, rid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if existing.IsSystem {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "系统角色不可编辑")
		return
	}
	role := roleFrom(r.Context())
	if denied, ok := authz.CanGrant(*role, req.Permissions); !ok {
		writePermissionForbidden(w, r, "role.update", []string{denied}, "不能授予自己不具备的权限；role.manage 仅 owner 可授予")
		return
	}
	updated, err := s.store.UpdateRole(r.Context(), sid, rid, req.Name, req.Description, req.Permissions)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, CodeConflict, "同空间角色名称已存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "role.updated", "role", rid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	rid, ok := pathUUID(w, r, "rid", "资源不存在")
	if !ok {
		return
	}
	existing, err := s.store.GetRole(r.Context(), sid, rid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if existing.IsSystem {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "系统角色不可删除")
		return
	}
	if authz.IsOwnerRole(existing) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "owner 角色不可删除")
		return
	}
	if err := s.store.DeleteRole(r.Context(), sid, rid); err != nil {
		if errors.Is(err, store.ErrRoleAssigned) {
			writeError(w, r, http.StatusConflict, CodeConflict, "角色已分配给成员，不能删除")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "role.deleted", "role", rid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

type updateMemberRoleRequest struct {
	RoleID uuid.UUID `json:"role_id"`
}

func (s *Server) handleUpdateMemberRole(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	uid, err := uuid.Parse(chi.URLParam(r, "uid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	var req updateMemberRoleRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.RoleID == uuid.Nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "role_id 不能为空")
		return
	}
	target, err := s.store.GetMembership(r.Context(), sid, uid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if target.Role == model.RoleOwner {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "owner 角色不可变更；请使用空间转让")
		return
	}
	role, err := s.store.GetRole(r.Context(), sid, req.RoleID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if authz.IsOwnerRole(role) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "不能把成员设为 owner；请使用空间转让")
		return
	}
	actor := roleFrom(r.Context())
	if denied, ok := authz.CanGrant(*actor, role.Permissions); !ok {
		writePermissionForbidden(w, r, "member.update", []string{denied}, "不能分配包含自己不具备权限的角色")
		return
	}
	member, err := s.store.UpdateMemberRole(r.Context(), sid, uid, req.RoleID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "member.role_changed", "membership", uid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, member)
}

func (s *Server) handleRemoveMember(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	uid, err := uuid.Parse(chi.URLParam(r, "uid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	target, err := s.store.GetMembership(r.Context(), sid, uid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if target.Role == model.RoleOwner {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "owner 不能被移除；请先转让空间")
		return
	}
	if err := s.store.RemoveMember(r.Context(), sid, uid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "member.removed", "membership", uid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}
