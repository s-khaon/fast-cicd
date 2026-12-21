// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
)

var exposePattern = regexp.MustCompile(`(?mi)^\s*EXPOSE\s+(.+)$`)

func parseExpose(dockerfile []byte) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, match := range exposePattern.FindAllStringSubmatch(string(dockerfile), -1) {
		for _, token := range strings.Fields(match[1]) {
			token = strings.Split(token, "/")[0]
			port, err := strconv.Atoi(token)
			if err != nil || port < 1 || port > 65535 || seen[port] {
				continue
			}
			seen[port] = true
			out = append(out, port)
		}
	}
	sort.Ints(out)
	return out
}

func repoBaseName(repo string) string {
	repo = strings.TrimSuffix(strings.Trim(repo, "/"), ".git")
	if i := strings.LastIndex(repo, "/"); i >= 0 {
		repo = repo[i+1:]
	}
	return slugify(repo)
}

func (s *Server) handleProjectDockerfiles(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sc, err := s.store.GetSourceConnection(r.Context(), pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = sc.DefaultBranch
	}
	if ref == "" {
		ref = "main"
	}
	provider, err := s.projectSource(r.Context(), project, sc, userFrom(r.Context()))
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	defer provider.Close()
	items := []string{}
	if lister, ok := provider.(source.DockerfileLister); ok {
		items, err = lister.ListDockerfiles(r.Context(), ref)
		if err != nil {
			s.writeSourceError(w, r, err)
			return
		}
	} else if project.DockerfilePath != "" {
		items = []string{project.DockerfilePath}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "ref": ref, "current": project.DockerfilePath})
}

func (s *Server) handleDetectProject(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req struct {
		CredentialID   string `json:"credential_id"`
		Repo           string `json:"repo"`
		Endpoint       string `json:"endpoint"`
		Ref            string `json:"ref"`
		DockerfilePath string `json:"dockerfile_path"`
		SourceKind     string `json:"source_kind"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	credID, err := uuid.Parse(strings.TrimSpace(req.CredentialID))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "credential_id 不是合法 UUID")
		return
	}
	kind := strings.TrimSpace(req.SourceKind)
	if kind == "" {
		cred, err := s.store.GetCredential(r.Context(), sid, credID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		switch cred.Type {
		case model.CredentialGit:
			kind = model.SourceGitHub
		case model.CredentialGitLab:
			kind = model.SourceGitLab
		case model.CredentialSSH:
			kind = model.SourceSSH
		}
	}
	if kind != model.SourceGitHub && kind != model.SourceGitLab && kind != model.SourceSSH {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "该凭证类型不支持项目探测")
		return
	}
	_, plaintext, err := s.credentialPayload(r.Context(), sid, credID, sourceUse(kind), userFrom(r.Context()))
	if err != nil {
		s.writeKubeError(w, r, err)
		return
	}
	provider, err := s.newSourceProvider(r.Context(), source.Config{
		Kind:       kind,
		Endpoint:   strings.TrimSpace(req.Endpoint),
		RepoRef:    strings.TrimSpace(req.Repo),
		Path:       strings.TrimSpace(req.Repo),
		Credential: plaintext,
	})
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	defer provider.Close()

	refs, err := provider.ListRefs(r.Context())
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	branch := strings.TrimSpace(req.Ref)
	if branch == "" {
		if def, ok := provider.(source.DefaultBranchProvider); ok {
			if detected, err := def.DefaultBranch(r.Context()); err == nil {
				branch = strings.TrimSpace(detected)
			}
		}
	}
	if branch == "" && len(refs) > 0 {
		branch = refs[0]
	}
	if branch == "" {
		branch = "main"
	}
	dockerfilePath := strings.TrimSpace(req.DockerfilePath)
	if dockerfilePath == "" {
		dockerfilePath = "Dockerfile"
	}
	found, err := provider.DetectDockerfile(r.Context(), branch, dockerfilePath)
	if err != nil {
		s.writeSourceError(w, r, err)
		return
	}
	ports := []int{}
	healthPath := ""
	if found {
		if reader, ok := provider.(source.FileReader); ok {
			if body, err := reader.ReadFile(r.Context(), branch, dockerfilePath); err == nil {
				ports = parseExpose(body)
			}
		}
		if ports == nil {
			ports = []int{}
		}
	}
	port := 8080
	portSource := "默认值"
	if len(ports) > 0 {
		port = ports[0]
		portSource = "来自 Dockerfile EXPOSE"
	}
	if strings.Contains(strings.ToLower(req.Repo), "demo-node") && len(ports) > 0 {
		// 仅为保持与内置示例一致；真实仓库仍以 EXPOSE 为准。
		port = ports[0]
	}
	name := repoBaseName(req.Repo)
	if name == "" {
		name = "app"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":               name,
		"namespace":          name,
		"default_branch":     branch,
		"branches":           refs,
		"dockerfile_path":    dockerfilePath,
		"dockerfile_found":   found,
		"expose_ports":       ports,
		"port":               port,
		"port_source":        portSource,
		"health_path":        healthPath,
		"recommended_target": map[string]any{"namespace": name, "quota_preset": "small", "ingress_class": "traefik", "base_domain": ""},
		"recommended_quota":  map[string]any{"cpu_request": "100m", "memory_request": "128Mi", "cpu_limit": "1", "memory_limit": "1Gi"},
	})
}

func (s *Server) handleRecommendProject(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	space, err := s.store.GetSpace(r.Context(), sid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	targets, _ := s.store.ListTargets(r.Context(), sid)
	name := slugify(r.URL.Query().Get("name"))
	if name == "" || name == "app" {
		name = "demo-app"
	}
	resp := map[string]any{
		"name":         name,
		"namespace":    name,
		"quota_preset": "small",
		"port":         8080,
		"space_slug":   space.Slug,
	}
	if len(targets) > 0 {
		resp["target_id"] = targets[0].ID
		resp["namespace"] = targets[0].Namespace
	}
	writeJSON(w, http.StatusOK, resp)
}
