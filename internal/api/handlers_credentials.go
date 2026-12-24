// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/crypto"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/netguard"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type createCredentialRequest struct {
	Type        string          `json:"type"`
	Visibility  string          `json:"visibility"`
	AllowedUses []string        `json:"allowed_uses"`
	Payload     json.RawMessage `json:"payload"`
}

var allowedCredentialTypes = map[string]bool{
	model.CredentialKubeconfig:  true,
	model.CredentialSAToken:     true,
	model.CredentialGit:         true,
	model.CredentialGitLab:      true,
	model.CredentialSSH:         true,
	model.CredentialRegistry:    true,
	model.CredentialBuildSecret: true,
}

// credentialTypeAlias 接受 v3 凭证向导的 provider 类型，落库仍使用稳定类型。
var credentialTypeAlias = map[string]string{
	"github_pat":            model.CredentialGit,
	"github_app":            model.CredentialGit,
	"gitlab_project_token":  model.CredentialGitLab,
	"gitlab_group_token":    model.CredentialGitLab,
	"gitlab_personal_token": model.CredentialGitLab,
	"ssh_key":               model.CredentialSSH,
	"ssh_private_key":       model.CredentialSSH,
}

var credentialDefaultUses = map[string][]string{
	model.CredentialGit:         {"git_read"},
	model.CredentialGitLab:      {"git_read"},
	model.CredentialSSH:         {"ssh_read"},
	model.CredentialRegistry:    {"registry_push"},
	model.CredentialKubeconfig:  {"kube_deploy"},
	model.CredentialSAToken:     {"kube_deploy"},
	model.CredentialBuildSecret: {"build_secret"},
}

func allowedUsesFor(credType string) map[string]bool {
	out := map[string]bool{}
	for _, use := range credentialDefaultUses[credType] {
		out[use] = true
	}
	return out
}

// defaultAllowedUses 返回凭证类型的默认用途副本，避免调用方修改全局表。
func defaultAllowedUses(credType string) []string {
	uses := credentialDefaultUses[credType]
	if len(uses) == 0 {
		return []string{}
	}
	return append([]string(nil), uses...)
}

func credentialAAD(spaceID, credentialID uuid.UUID) string {
	return spaceID.String() + ":" + credentialID.String()
}

// writeOutboundValidationError 把统一出站校验失败映射为 400，文案可操作且不泄露内部地址。
func writeOutboundValidationError(w http.ResponseWriter, r *http.Request, err error) {
	message := "出站目标不在允许范围；如为自建 GitLab/SSH，请让平台管理员在「系统配置 → 安全」把 host:port 加入 security.allowed_outbound_hosts"
	if ng, ok := netguard.AsError(err); ok && ng.Message != "" {
		message = ng.Message
	}
	writeError(w, r, http.StatusBadRequest, CodeValidation, message)
}

// validateCredentialPayload 按凭证类型校验 payload 并返回需要落库的 base_url。
// 创建与轮换共用，保证轮换后凭证语义与创建一致。
func (s *Server) validateCredentialPayload(w http.ResponseWriter, r *http.Request, credType string, payload json.RawMessage) (string, bool) {
	switch credType {
	case model.CredentialKubeconfig, model.CredentialSAToken:
		parsed, err := kube.ParseAuthPayload(payload)
		if err != nil {
			s.writeKubeError(w, r, err)
			return "", false
		}
		if parsed.AuthType != credType {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "type 与 payload.auth_type 不一致")
			return "", false
		}
	case model.CredentialBuildSecret:
		var p struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(payload, &p); err != nil || p.Value == "" {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "build_secret 凭证 payload 需要非空 value")
			return "", false
		}
	case model.CredentialGit, model.CredentialGitLab:
		var p struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(payload, &p); err != nil || strings.TrimSpace(p.Token) == "" {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "代码源凭证 payload 需要非空 token")
			return "", false
		}
	case model.CredentialSSH:
		var p struct {
			Username   string `json:"username"`
			PrivateKey string `json:"private_key"`
		}
		if err := json.Unmarshal(payload, &p); err != nil ||
			strings.TrimSpace(p.Username) == "" || strings.TrimSpace(p.PrivateKey) == "" {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "SSH 凭证 payload 需要 username 与 private_key")
			return "", false
		}
	}
	var payloadMeta struct {
		BaseURL string `json:"base_url"`
		Host    string `json:"host"`
	}
	_ = json.Unmarshal(payload, &payloadMeta)
	storedBase := strings.TrimRight(strings.TrimSpace(payloadMeta.BaseURL), "/")
	switch credType {
	case model.CredentialGitLab:
		// GitLab 地址在保存前就做统一出站校验，避免把凭证存成内网探测跳板。
		if storedBase != "" {
			target, err := s.outboundValidator(r.Context()).CheckURL(r.Context(), storedBase)
			if err != nil {
				writeOutboundValidationError(w, r, err)
				return "", false
			}
			storedBase = strings.TrimRight(target.URL.String(), "/")
		}
	case model.CredentialSSH:
		// SSH 的 host 用于兜底“测试已保存凭证”；未填写时仍可保存，但测试会要求补充。
		if host := strings.TrimSpace(payloadMeta.Host); host != "" {
			hostName, port, _, err := s.outboundValidator(r.Context()).CheckHostPort(r.Context(), host)
			if err != nil {
				writeOutboundValidationError(w, r, err)
				return "", false
			}
			storedBase = net.JoinHostPort(hostName, strconv.Itoa(port))
		}
	}
	return storedBase, true
}

func (s *Server) handleCreateCredential(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req createCredentialRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Payload) == 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "payload 不能为空")
		return
	}

	credType := strings.TrimSpace(req.Type)
	if mapped, ok := credentialTypeAlias[credType]; ok {
		credType = mapped
	}
	if credType == model.CredentialKubeconfig || credType == model.CredentialSAToken || credType == "" {
		payload, err := kube.ParseAuthPayload(req.Payload)
		if err != nil {
			s.writeKubeError(w, r, err)
			return
		}
		if credType == "" {
			credType = payload.AuthType
		}
		if credType != payload.AuthType {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "type 与 payload.auth_type 不一致")
			return
		}
	}
	if !allowedCredentialTypes[credType] {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "不支持的凭证类型")
		return
	}
	visibility := req.Visibility
	if visibility == "shared" {
		visibility = "space"
	}
	user := userFrom(r.Context())
	role := roleFrom(r.Context())
	if visibility == "" {
		// admin/owner 保持历史默认 shared；普通成员默认 private。
		if role != nil && authz.Has(*role, authz.CredentialCreateShared) {
			visibility = "space"
		} else {
			visibility = "private"
		}
	}
	if visibility != "space" && visibility != "private" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "visibility 必须是 shared 或 private")
		return
	}
	if visibility == "space" {
		if role == nil || !authz.Has(*role, authz.CredentialCreateShared) {
			writePermissionForbidden(w, r, "credential.create", []string{authz.CredentialCreateShared},
				"共享凭证需要 credential.create_shared；member 可以创建 private 凭证")
			return
		}
	} else if role == nil || !authz.Has(*role, authz.CredentialCreatePrivate) {
		writePermissionForbidden(w, r, "credential.create", []string{authz.CredentialCreatePrivate},
			"创建 private 凭证需要 credential.create_private")
		return
	}
	allowedUses := req.AllowedUses
	if len(allowedUses) == 0 {
		allowedUses = defaultAllowedUses(credType)
	}
	permitted := allowedUsesFor(credType)
	for _, use := range allowedUses {
		if !permitted[use] {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "凭证类型不允许用途: "+use)
			return
		}
	}
	storedBase, ok := s.validateCredentialPayload(w, r, credType, req.Payload)
	if !ok {
		return
	}

	credID := uuid.New()
	enc, err := s.enc.Encrypt(req.Payload, credentialAAD(sid, credID))
	if err != nil {
		s.log.Error("encrypt credential failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证加密失败")
		return
	}
	cred, err := s.store.CreateCredential(r.Context(), model.Credential{
		ID:          credID,
		SpaceID:     sid,
		OwnerUserID: user.ID,
		Visibility:  visibility,
		Type:        credType,
		BaseURL:     storedBase,
		AllowedUses: allowedUses,
		PayloadEnc:  enc,
		Fingerprint: crypto.Fingerprint(req.Payload),
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "credential.create", "credential", cred.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, cred)
}

func (s *Server) handleListCredentials(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	items, err := s.store.ListCredentials(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	counts, err := s.credentialUsageCounts(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	user := userFrom(r.Context())
	filtered := make([]model.Credential, 0, len(items))
	for _, item := range items {
		// private 凭证只对创建者可见。
		if item.Visibility == "private" && item.OwnerUserID != user.ID {
			continue
		}
		item.UsageCount = counts[item.ID]
		filtered = append(filtered, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": filtered})
}

// credentialUsageCounts 一次性统计空间内凭证被 target / 项目引用的次数。
func (s *Server) credentialUsageCounts(ctx context.Context, spaceID uuid.UUID) (map[uuid.UUID]int, error) {
	counts := map[uuid.UUID]int{}
	targets, err := s.store.ListTargets(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	for _, target := range targets {
		counts[target.CredentialID]++
	}
	projects, err := s.store.ListProjects(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	for _, project := range projects {
		if project.SourceCredentialID != nil {
			counts[*project.SourceCredentialID]++
		}
		if project.RegistryCredentialID != nil {
			counts[*project.RegistryCredentialID]++
		}
	}
	return counts, nil
}

// credentialReferences 汇总某个凭证在空间内的 target 与项目引用关系。
func (s *Server) credentialReferences(ctx context.Context, spaceID, credentialID uuid.UUID) (model.CredentialReferences, error) {
	refs := model.CredentialReferences{
		Targets:          []model.CredentialTargetRef{},
		SourceProjects:   []model.CredentialProjectRef{},
		RegistryProjects: []model.CredentialProjectRef{},
	}
	targets, err := s.store.ListTargets(ctx, spaceID)
	if err != nil {
		return refs, err
	}
	for _, target := range targets {
		if target.CredentialID == credentialID {
			refs.Targets = append(refs.Targets, model.CredentialTargetRef{
				ID: target.ID, Name: target.Name, Namespace: target.Namespace, Status: target.Status,
			})
		}
	}
	projects, err := s.store.ListProjects(ctx, spaceID)
	if err != nil {
		return refs, err
	}
	for _, project := range projects {
		if project.SourceCredentialID != nil && *project.SourceCredentialID == credentialID {
			refs.SourceProjects = append(refs.SourceProjects, model.CredentialProjectRef{ID: project.ID, Name: project.Name})
		}
		if project.RegistryCredentialID != nil && *project.RegistryCredentialID == credentialID {
			refs.RegistryProjects = append(refs.RegistryProjects, model.CredentialProjectRef{ID: project.ID, Name: project.Name})
		}
	}
	return refs, nil
}

// findCredentialForUser 在空间全部凭证（含已撤销）中查找按可见性过滤后的凭证。
func (s *Server) findCredentialForUser(ctx context.Context, spaceID, credentialID uuid.UUID, user *model.User) (model.Credential, error) {
	items, err := s.store.ListCredentials(ctx, spaceID)
	if err != nil {
		return model.Credential{}, err
	}
	for _, item := range items {
		if item.ID != credentialID {
			continue
		}
		if item.Visibility == "private" && (user == nil || item.OwnerUserID != user.ID) {
			return model.Credential{}, store.ErrNotFound
		}
		return item, nil
	}
	return model.Credential{}, store.ErrNotFound
}

// handleCredentialReferences 返回凭证被 target / 项目引用的关系，供轮换与撤销前评估影响面。
func (s *Server) handleCredentialReferences(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	cid, ok := pathUUID(w, r, "cid", "资源不存在")
	if !ok {
		return
	}
	cred, err := s.findCredentialForUser(r.Context(), sid, cid, userFrom(r.Context()))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	refs, err := s.credentialReferences(r.Context(), sid, cid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"credential_id": cred.ID,
		"revoked":       cred.RevokedAt != nil,
		"references":    refs,
		"total":         refs.Total(),
	})
}

// authorizeCredentialManage 统一校验凭证管理权限：
// private 仅创建者本人；shared(space) 仅空间 owner。
// 返回 false 时已写入 HTTP 响应。
func (s *Server) authorizeCredentialManage(w http.ResponseWriter, r *http.Request, cred model.Credential, ownPerm, sharedPerm, action, sharedMessage string) bool {
	user := userFrom(r.Context())
	role := roleFrom(r.Context())
	perm := sharedPerm
	if cred.Visibility == "private" {
		if user == nil || cred.OwnerUserID != user.ID {
			// 不泄露私有凭证是否存在。
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return false
		}
		perm = ownPerm
	}
	if role == nil || !authz.Has(*role, perm) {
		if sharedMessage == "" {
			sharedMessage = "当前角色无权管理该凭证"
		}
		writePermissionForbidden(w, r, action, []string{perm}, sharedMessage)
		return false
	}
	return true
}

func (s *Server) handleUpdateCredential(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	cid, ok := pathUUID(w, r, "cid", "资源不存在")
	if !ok {
		return
	}
	var req struct {
		KnownHosts string          `json:"known_hosts"`
		Username   string          `json:"username"`
		Payload    json.RawMessage `json:"payload"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	cred, err := s.store.GetCredential(r.Context(), sid, cid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	// 携带完整 payload 时执行凭证轮换（支持全部凭证类型）；
	// 否则保留历史行为：仅 SSH 凭证补写 known_hosts/username。
	if len(req.Payload) > 0 {
		if !s.authorizeCredentialManage(w, r, cred, authz.CredentialUpdateOwn, authz.CredentialUpdateShared, "credential.rotate", "共享凭证只能由空间 owner 轮换") {
			return
		}
		storedBase, ok := s.validateCredentialPayload(w, r, cred.Type, req.Payload)
		if !ok {
			return
		}
		enc, err := s.enc.Encrypt(req.Payload, credentialAAD(sid, cid))
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证加密失败")
			return
		}
		out, err := s.store.RotateCredential(r.Context(), sid, cid, enc, crypto.Fingerprint(req.Payload), storedBase)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		s.audit(r, &sid, "credential.rotate", "credential", cid.String(), "SUCCESS")
		writeJSON(w, http.StatusOK, map[string]any{"credential": out})
		return
	}
	if !s.authorizeCredentialManage(w, r, cred, authz.CredentialUpdateOwn, authz.CredentialUpdateShared, "credential.update", "共享凭证只能由空间 owner 补写 known_hosts") {
		return
	}
	if cred.Type != model.CredentialSSH {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "只有 SSH 凭证支持补写 known_hosts")
		return
	}
	plaintext, err := s.enc.Decrypt(cred.PayloadEnc, credentialAAD(cred.SpaceID, cred.ID))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证解密失败")
		return
	}
	var payload map[string]string
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证内容损坏")
		return
	}
	if strings.TrimSpace(req.KnownHosts) != "" {
		payload["known_hosts"] = strings.TrimSpace(req.KnownHosts)
	}
	if strings.TrimSpace(req.Username) != "" {
		payload["username"] = strings.TrimSpace(req.Username)
	}
	updated, _ := json.Marshal(payload)
	enc, err := s.enc.Encrypt(updated, credentialAAD(sid, cid))
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证加密失败")
		return
	}
	out, err := s.store.UpdateCredentialPayload(r.Context(), sid, cid, enc, crypto.Fingerprint(updated))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "credential.ssh.update_host_key", "credential", cid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"credential": out})
}

func (s *Server) handleRevokeCredential(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	cid, ok := pathUUID(w, r, "cid", "资源不存在")
	if !ok {
		return
	}
	cred, err := s.store.GetCredential(r.Context(), sid, cid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !s.authorizeCredentialManage(w, r, cred, authz.CredentialDeleteOwn, authz.CredentialDeleteShared, "credential.revoke", "共享凭证只能由空间 owner 撤销") {
		return
	}
	force := false
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("force"))) {
	case "1", "true", "yes":
		force = true
	}
	if !force {
		refs, err := s.credentialReferences(r.Context(), sid, cid)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if refs.Total() > 0 {
			details := make([]string, 0, 8)
			for _, target := range refs.Targets {
				details = append(details, "target: "+target.Name+" ("+target.Namespace+")")
			}
			for _, project := range refs.SourceProjects {
				details = append(details, "项目源码: "+project.Name)
			}
			for _, project := range refs.RegistryProjects {
				details = append(details, "项目镜像仓库: "+project.Name)
			}
			if len(details) > 10 {
				details = append(details[:10], "等共 "+strconv.Itoa(refs.Total())+" 处引用")
			}
			writeError(w, r, http.StatusConflict, "CREDENTIAL_IN_USE",
				"凭证仍被 target 或项目引用，请先解除引用，或使用 force=true 强制撤销", details...)
			return
		}
	}
	if err := s.store.RevokeCredential(r.Context(), sid, cid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "credential.revoke", "credential", cid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"status": "revoked", "forced": force})
}
