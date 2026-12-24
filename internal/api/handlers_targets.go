// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/fast-cicd/fast-cicd/internal/crypto"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type createTargetRequest struct {
	Name         string          `json:"name"`
	Namespace    string          `json:"namespace"`
	IngressClass string          `json:"ingress_class"`
	BaseDomain   string          `json:"base_domain"`
	CredentialID string          `json:"credential_id"`
	Auth         json.RawMessage `json:"auth"`
}

func (s *Server) handleListTargets(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	items, err := s.store.ListTargets(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	for i := range items {
		items[i] = decorateTarget(items[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// decorateTarget 补充当前进程实际使用的 API Server 地址，不改变数据库中的存储值。
func decorateTarget(target model.Target) model.Target {
	if target.APIServer == "" {
		return target
	}
	effective, err := kube.EffectiveServerURL(target.APIServer)
	if err == nil && effective != "" && effective != target.APIServer {
		target.EffectiveAPIServer = effective
	}
	return target
}

func (s *Server) handleCreateTarget(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req createTargetRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Namespace = strings.TrimSpace(req.Namespace)
	if req.Name == "" || len(req.Name) > 100 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "target 名称长度需在 1-100 之间")
		return
	}
	if errs := validation.IsDNS1123Label(req.Namespace); len(errs) > 0 {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "namespace 不合法", errs...)
		return
	}
	if req.IngressClass == "" {
		req.IngressClass = "traefik"
	}
	if req.BaseDomain != "" && (len(req.BaseDomain) > 253 || strings.ContainsAny(req.BaseDomain, "/ ")) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "base_domain 不合法")
		return
	}
	hasInline := len(req.Auth) > 0
	hasCredential := strings.TrimSpace(req.CredentialID) != ""
	if hasInline == hasCredential {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "必须且只能提供 auth 或 credential_id 之一")
		return
	}

	user := userFrom(r.Context())
	target := model.Target{
		SpaceID:      sid,
		Name:         req.Name,
		Namespace:    req.Namespace,
		IngressClass: req.IngressClass,
		BaseDomain:   req.BaseDomain,
	}

	if hasInline {
		payload, err := kube.ParseAuthPayload(req.Auth)
		if err != nil {
			s.writeKubeError(w, r, err)
			return
		}
		server, err := payload.ServerURL()
		if err != nil {
			s.writeKubeError(w, r, err)
			return
		}
		credID := uuid.New()
		enc, err := s.enc.Encrypt(req.Auth, credentialAAD(sid, credID))
		if err != nil {
			s.log.Error("encrypt credential failed", "error", err)
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "凭证加密失败")
			return
		}
		cred := model.Credential{
			ID:          credID,
			SpaceID:     sid,
			OwnerUserID: user.ID,
			Visibility:  "space",
			Type:        payload.AuthType,
			AllowedUses: defaultAllowedUses(payload.AuthType),
			PayloadEnc:  enc,
			Fingerprint: crypto.Fingerprint(req.Auth),
		}
		target.APIServer = server
		target.CredentialID = credID
		created, err := s.store.CreateTargetWithCredential(r.Context(), target, cred)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		s.audit(r, &sid, "target.create", "target", created.ID.String(), "SUCCESS")
		writeJSON(w, http.StatusCreated, decorateTarget(created))
		return
	}

	credID, err := uuid.Parse(strings.TrimSpace(req.CredentialID))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "credential_id 不是合法 UUID")
		return
	}
	cred, err := s.store.GetCredential(r.Context(), sid, credID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if cred.Visibility == "private" && cred.OwnerUserID != user.ID {
		// private 凭证不可被其他成员引用，返回 404 避免泄露存在性。
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return
	}
	payload, err := s.decryptAuthPayload(cred)
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	server, err := payload.ServerURL()
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	target.APIServer = server
	target.CredentialID = credID
	created, err := s.store.CreateTarget(r.Context(), target)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "target.create", "target", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, decorateTarget(created))
}

func (s *Server) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "资源不存在")
	if !ok {
		return
	}
	if err := s.store.DeleteTarget(r.Context(), sid, tid); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, CodeConflict, "target 已被项目环境、部署计划或部署记录引用，无法删除")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "target.delete", "target", tid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleProbeTarget(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "资源不存在")
	if !ok {
		return
	}
	target, payload, err := s.loadTargetCredential(r.Context(), sid, tid)
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, probeErr := s.probe(ctx, payload, target.Namespace)
	if probeErr != nil {
		_, _ = s.store.UpdateTargetProbe(r.Context(), sid, tid, model.TargetDegraded, json.RawMessage(`{}`), s.now())
		s.transition(r, sid, "k3s_target", tid, target.Status, model.TargetDegraded)
		s.audit(r, &sid, "target.probe", "target", tid.String(), "FAILURE")
		s.writeKubeError(w, r, probeErr)
		return
	}

	updated, err := s.store.UpdateTargetProbe(r.Context(), sid, tid, model.TargetVerified, result.Quota, s.now())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.transition(r, sid, "k3s_target", tid, target.Status, model.TargetVerified)
	s.audit(r, &sid, "target.probe", "target", tid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"target": decorateTarget(updated), "probe": result})
}

func (s *Server) handleTargetNamespaces(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "资源不存在")
	if !ok {
		return
	}
	target, payload, err := s.loadTargetCredential(r.Context(), sid, tid)
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	namespaces, limited, warning, err := kube.ListVisibleNamespaces(r.Context(), payload, target.Namespace)
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	resp := map[string]any{
		"items":   namespaces,
		"limited": limited,
	}
	if warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) loadTargetCredential(ctx context.Context, spaceID, targetID uuid.UUID) (model.Target, kube.AuthPayload, error) {
	target, err := s.store.GetTarget(ctx, spaceID, targetID)
	if err != nil {
		return model.Target{}, kube.AuthPayload{}, kube.NewError("NOT_FOUND", "target 不存在")
	}
	cred, err := s.store.GetCredential(ctx, spaceID, target.CredentialID)
	if err != nil {
		return model.Target{}, kube.AuthPayload{}, kube.NewError("CREDENTIAL_UNAVAILABLE", "target 的凭证不存在或已撤销")
	}
	payload, err := s.decryptAuthPayload(cred)
	if err != nil {
		return model.Target{}, kube.AuthPayload{}, err
	}
	return target, payload, nil
}

func (s *Server) decryptAuthPayload(cred model.Credential) (kube.AuthPayload, error) {
	plaintext, err := s.enc.Decrypt(cred.PayloadEnc, credentialAAD(cred.SpaceID, cred.ID))
	if err != nil {
		s.log.Error("decrypt credential failed", "credential_id", cred.ID, "error", err)
		return kube.AuthPayload{}, kube.NewError("CREDENTIAL_DECRYPT_FAILED", "凭证解密失败，请重新导入")
	}
	payload, err := kube.ParseAuthPayload(plaintext)
	if err != nil {
		return kube.AuthPayload{}, err
	}
	return payload, nil
}
