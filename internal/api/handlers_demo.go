// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const demoDefaultName = "demo-node"

// pickRegistryCredential 返回当前用户可用的最新 registry 凭证。
func (s *Server) pickRegistryCredential(r *http.Request, sid uuid.UUID) *model.Credential {
	items, err := s.store.ListCredentials(r.Context(), sid)
	if err != nil {
		return nil
	}
	user := userFrom(r.Context())
	for i := range items {
		item := &items[i]
		if item.Type != model.CredentialRegistry || item.RevokedAt != nil {
			continue
		}
		if item.Visibility == "private" && user != nil && item.OwnerUserID != user.ID {
			continue
		}
		return item
	}
	return nil
}

func (s *Server) demoProjectName(r *http.Request, sid uuid.UUID) string {
	projects, err := s.store.ListProjects(r.Context(), sid)
	if err != nil {
		return demoDefaultName
	}
	used := map[string]bool{}
	for _, project := range projects {
		used[project.Name] = true
	}
	if !used[demoDefaultName] {
		return demoDefaultName
	}
	for i := 2; i < 100; i++ {
		name := demoDefaultName + "-" + itoa(i)
		if !used[name] {
			return name
		}
	}
	return demoDefaultName + "-" + uuid.NewString()[:8]
}

func (s *Server) handleCreateDemoProject(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req struct {
		Template             string `json:"template"`
		TargetID             string `json:"target_id"`
		RegistryCredentialID string `json:"registry_credential_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	template := strings.TrimSpace(req.Template)
	if template == "" {
		template = "demo-node"
	}
	if template != "demo-node" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "目前只内置 demo-node 示例")
		return
	}

	projects, err := s.store.ListProjects(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	for _, project := range projects {
		if project.SourceKind != model.SourceDemo {
			continue
		}
		// 幂等：重复点击返回已有示例项目，不产生重复资源。
		writeJSON(w, http.StatusOK, map[string]any{"project": project, "existing": true})
		return
	}

	var targetID *uuid.UUID
	if strings.TrimSpace(req.TargetID) != "" {
		tid, err := uuid.Parse(strings.TrimSpace(req.TargetID))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "target_id 不是合法 UUID")
			return
		}
		if _, err := s.store.GetTarget(r.Context(), sid, tid); err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		targetID = &tid
	} else {
		targets, err := s.store.ListTargets(r.Context(), sid)
		if err == nil && len(targets) > 0 {
			tid := targets[0].ID
			targetID = &tid
		}
	}

	var registryCredID *uuid.UUID
	if strings.TrimSpace(req.RegistryCredentialID) != "" {
		cid, err := uuid.Parse(strings.TrimSpace(req.RegistryCredentialID))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "registry_credential_id 不是合法 UUID")
			return
		}
		cred, err := s.store.GetCredential(r.Context(), sid, cid)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		if cred.Type != model.CredentialRegistry {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "registry_credential_id 不是 registry 类型凭证")
			return
		}
		registryCredID = &cid
	} else if picked := s.pickRegistryCredential(r, sid); picked != nil {
		cid := picked.ID
		registryCredID = &cid
	}

	space, err := s.store.GetSpace(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	name := s.demoProjectName(r, sid)
	project := model.Project{
		ID:                   uuid.New(),
		SpaceID:              sid,
		Name:                 name,
		AppName:              slugify(name),
		SourceKind:           model.SourceDemo,
		RepoRef:              "demo-node",
		DockerfilePath:       "Dockerfile",
		TargetID:             targetID,
		RegistryCredentialID: registryCredID,
		ImageRepository:      space.Slug + "/" + name,
		Status:               model.ProjectReady,
	}
	created, err := s.store.CreateProject(r.Context(), project, model.SourceConnection{
		Kind:          model.SourceDemo,
		Endpoint:      "embedded://demo-node",
		Path:          "",
		DefaultBranch: "main",
	})
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "demo.create", "project", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{
		"project": created,
		"demo":    map[string]any{"template": template, "source": "embedded", "branch": "main", "port": 3000},
	})
}

func (s *Server) loadDemoProject(w http.ResponseWriter, r *http.Request) (model.Project, bool) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return model.Project{}, false
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return model.Project{}, false
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.Project{}, false
	}
	if project.SourceKind != model.SourceDemo {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "只有内置示例项目支持该操作")
		return model.Project{}, false
	}
	return project, true
}

func (s *Server) handleResetDemoProject(w http.ResponseWriter, r *http.Request) {
	project, ok := s.loadDemoProject(w, r)
	if !ok {
		return
	}
	if err := s.store.ResetDemoProject(r.Context(), project.SpaceID, project.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "示例项目不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &project.SpaceID, "demo.reset", "project", project.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"status": "reset", "project": project})
}

func (s *Server) handleDeleteDemoProject(w http.ResponseWriter, r *http.Request) {
	project, ok := s.loadDemoProject(w, r)
	if !ok {
		return
	}
	if err := s.store.DeleteDemoProject(r.Context(), project.SpaceID, project.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "示例项目不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &project.SpaceID, "demo.delete", "project", project.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}
