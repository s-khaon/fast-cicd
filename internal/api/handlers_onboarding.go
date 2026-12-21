// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type onboardingStep struct {
	Key   string     `json:"key"`
	Title string     `json:"title"`
	Hint  string     `json:"hint"`
	Href  string     `json:"href"`
	Done  bool       `json:"done"`
	Meta  string     `json:"meta,omitempty"`
	At    *time.Time `json:"at,omitempty"`
}

type onboardingDemo struct {
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	TargetID uuid.UUID `json:"target_id,omitempty"`
	Branch   string    `json:"branch"`
}

type onboardingView struct {
	Steps        []onboardingStep `json:"steps"`
	DoneCount    int              `json:"done_count"`
	Total        int              `json:"total"`
	NextStep     string           `json:"next_step"`
	SkippedAt    *time.Time       `json:"skipped_at,omitempty"`
	CompletedAt  *time.Time       `json:"completed_at,omitempty"`
	Completed    bool             `json:"completed"`
	Demo         *onboardingDemo  `json:"demo,omitempty"`
	TargetCount  int              `json:"target_count"`
	CredentialOK int              `json:"credential_count"`
}

func sourceCredentialLabel(kind string) string {
	switch kind {
	case model.CredentialGit:
		return "GitHub"
	case model.CredentialGitLab:
		return "GitLab"
	case model.CredentialSSH:
		return "SSH"
	default:
		return kind
	}
}

// deriveOnboarding 从真实资源推导四步状态；不伪造完成。
func (s *Server) deriveOnboarding(ctx context.Context, sid, uid uuid.UUID) (onboardingView, error) {
	state, err := s.store.GetOnboardingState(ctx, sid, uid)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return onboardingView{}, err
	}

	creds, err := s.store.ListCredentials(ctx, sid)
	if err != nil {
		return onboardingView{}, err
	}
	sourceCreds := []model.Credential{}
	for _, cred := range creds {
		if cred.RevokedAt != nil {
			continue
		}
		if cred.Type == model.CredentialGit || cred.Type == model.CredentialGitLab || cred.Type == model.CredentialSSH {
			if cred.Visibility == "private" && cred.OwnerUserID != uid {
				continue
			}
			sourceCreds = append(sourceCreds, cred)
		}
	}

	projects, err := s.store.ListProjects(ctx, sid)
	if err != nil {
		return onboardingView{}, err
	}
	targets, err := s.store.ListTargets(ctx, sid)
	if err != nil {
		return onboardingView{}, err
	}

	var firstBuild *model.Build
	var succeededBuild *model.Build
	var succeededDeploy *model.Deployment
	var demoProject *model.Project
	for i := range projects {
		project := &projects[i]
		if project.SourceKind == model.SourceDemo && demoProject == nil {
			demoProject = project
		}
		builds, err := s.store.ListBuildsByProject(ctx, project.ID, 10)
		if err != nil {
			return onboardingView{}, err
		}
		for j := range builds {
			build := &builds[j]
			if firstBuild == nil {
				firstBuild = build
			}
			if build.Status == model.BuildSucceeded && succeededBuild == nil {
				succeededBuild = build
			}
		}
		deps, err := s.store.ListDeploymentsByProject(ctx, project.ID, 10)
		if err != nil {
			return onboardingView{}, err
		}
		for j := range deps {
			if deps[j].Status == model.DeploySucceeded && succeededDeploy == nil {
				succeededDeploy = &deps[j]
			}
		}
	}
	if demoProject == nil {
		for i := range projects {
			if projects[i].SourceKind == model.SourceDemo {
				demoProject = &projects[i]
				break
			}
		}
	}

	steps := []onboardingStep{
		{Key: "source", Title: "连接代码源", Hint: "GitHub、自建 GitLab 或 SSH 只读凭证。", Href: "#/resources/credentials"},
		{Key: "project", Title: "创建或导入项目", Hint: "项目把仓库、Dockerfile 与部署目标绑在一起。", Href: "#/projects"},
		{Key: "build", Title: "首次构建", Hint: "用项目里的 Dockerfile 构建并推送镜像。", Href: "#/builds"},
		{Key: "deploy", Title: "首次部署", Hint: "确认 DeployPlan 后发布到 namespace。", Href: "#/deploy"},
	}
	if len(sourceCreds) > 0 {
		steps[0].Done = true
		labels := make([]string, 0, len(sourceCreds))
		for _, cred := range sourceCreds {
			labels = append(labels, sourceCredentialLabel(cred.Type))
		}
		steps[0].Meta = strings.Join(labels, " · ")
		steps[0].At = &sourceCreds[0].CreatedAt
	} else if demoProject != nil {
		// 示例项目使用内嵌只读源码，等同于「已连接代码源」这一引导步骤。
		steps[0].Done = true
		steps[0].Meta = "内置示例源 · 无需凭证"
		steps[0].At = &demoProject.CreatedAt
	}
	if len(projects) > 0 {
		steps[1].Done = true
		steps[1].Meta = projects[0].Name
		steps[1].At = &projects[0].CreatedAt
	}
	if succeededBuild != nil {
		steps[2].Done = true
		steps[2].Meta = shortCommit(succeededBuild.CommitSHA) + " · 成功"
		steps[2].Href = "#/builds/" + succeededBuild.ID.String()
		finished := succeededBuild.UpdatedAt
		steps[2].At = &finished
	} else if firstBuild != nil {
		steps[2].Meta = "构建已排队或进行中"
		steps[2].Href = "#/builds/" + firstBuild.ID.String()
	}
	if succeededDeploy != nil {
		steps[3].Done = true
		steps[3].Meta = "revision " + itoa(succeededDeploy.Revision) + " · " + succeededDeploy.Namespace
		steps[3].Href = "#/deployments/" + succeededDeploy.ID.String()
		steps[3].At = succeededDeploy.FinishedAt
	}

	done := 0
	next := ""
	for _, step := range steps {
		if step.Done {
			done++
		} else if next == "" {
			next = step.Key
		}
	}
	view := onboardingView{
		Steps:        steps,
		DoneCount:    done,
		Total:        len(steps),
		NextStep:     next,
		SkippedAt:    state.SkippedAt,
		CompletedAt:  state.CompletedAt,
		Completed:    done == len(steps) || state.CompletedAt != nil,
		TargetCount:  len(targets),
		CredentialOK: len(sourceCreds),
	}
	if demoProject != nil {
		sc, err := s.store.GetSourceConnection(ctx, demoProject.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return onboardingView{}, err
		}
		demo := &onboardingDemo{ID: demoProject.ID, Name: demoProject.Name, Branch: sc.DefaultBranch}
		if demoProject.TargetID != nil {
			demo.TargetID = *demoProject.TargetID
		}
		view.Demo = demo
	}
	return view, nil
}

func shortCommit(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	if sha == "" {
		return "—"
	}
	return sha
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (s *Server) handleGetOnboarding(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	view, err := s.deriveOnboarding(r.Context(), sid, user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handlePatchOnboarding(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	user := userFrom(r.Context())
	now := s.now()
	state, err := s.store.GetOnboardingState(r.Context(), sid, user.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.writeStoreError(w, r, err)
		return
	}
	state.SpaceID = sid
	state.UserID = user.ID
	switch req.Action {
	case "skip":
		state.SkippedAt = &now
	case "resume":
		state.SkippedAt = nil
	case "complete":
		state.CompletedAt = &now
	case "reset":
		state.SkippedAt = nil
		state.CompletedAt = nil
	default:
		writeError(w, r, http.StatusBadRequest, CodeValidation, "action 必须是 skip、resume、complete 或 reset")
		return
	}
	if _, err := s.store.UpsertOnboardingState(r.Context(), state); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "onboarding."+req.Action, "onboarding", user.ID.String(), "SUCCESS")
	view, err := s.deriveOnboarding(r.Context(), sid, user.ID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
