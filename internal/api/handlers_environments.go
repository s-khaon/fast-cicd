// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	maxProjectEnvironments    = 10
	defaultApprovalTTLMinutes = 1440 // 24 小时
	maxApprovalTTLMinutes     = 10080
	minApprovalTTLMinutes     = 5
)

var environmentNamePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,30}[a-z0-9])?$`)

var errEnvironmentNotFound = errors.New("环境不存在")

// projectEnvironments 返回项目环境；旧项目尚未持久化环境时，用 project.target_id 合成 default 环境。
func (s *Server) projectEnvironments(ctx context.Context, project model.Project) ([]model.ProjectEnvironment, error) {
	envs, err := s.store.ListProjectEnvironments(ctx, project.SpaceID, project.ID)
	if err != nil {
		return nil, err
	}
	if len(envs) == 0 && project.TargetID != nil {
		envs = []model.ProjectEnvironment{{
			SpaceID:            project.SpaceID,
			ProjectID:          project.ID,
			Name:               "default",
			TargetID:           *project.TargetID,
			Position:           0,
			ApprovalCount:      1,
			ApprovalTTLMinutes: defaultApprovalTTLMinutes,
			Virtual:            true,
		}}
	}
	return envs, nil
}

// resolveProjectTarget 按环境名解析部署目标；环境名为空时保持旧行为（项目绑定 target）。
func (s *Server) resolveProjectTarget(ctx context.Context, project model.Project, environment string) (model.Target, bool, string, error) {
	environment = strings.TrimSpace(environment)
	if environment == "" {
		target, hasTarget, err := s.projectTarget(ctx, project)
		return target, hasTarget, "", err
	}
	envs, err := s.projectEnvironments(ctx, project)
	if err != nil {
		return model.Target{}, false, "", err
	}
	for _, env := range envs {
		if env.Name != environment {
			continue
		}
		target, err := s.store.GetTarget(ctx, project.SpaceID, env.TargetID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return model.Target{}, false, "", errEnvironmentNotFound
			}
			return model.Target{}, false, "", err
		}
		return target, true, environment, nil
	}
	return model.Target{}, false, "", errEnvironmentNotFound
}

// primaryEnvironmentTarget 返回项目首个已配置环境（用于自动/定时发布）；
// 旧项目没有环境记录时回退到 project.target_id，环境名为空。
func (s *Server) primaryEnvironmentTarget(ctx context.Context, project model.Project) (string, model.Target, bool, error) {
	envs, err := s.store.ListProjectEnvironments(ctx, project.SpaceID, project.ID)
	if err != nil {
		return "", model.Target{}, false, err
	}
	if len(envs) > 0 {
		target, err := s.store.GetTarget(ctx, project.SpaceID, envs[0].TargetID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", model.Target{}, false, nil
			}
			return "", model.Target{}, false, err
		}
		return envs[0].Name, target, true, nil
	}
	target, hasTarget, err := s.projectTarget(ctx, project)
	return "", target, hasTarget, err
}

func (s *Server) writeEnvironmentAwareStoreError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errEnvironmentNotFound) {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "环境不存在或绑定的 target 已删除")
		return
	}
	s.writeStoreError(w, r, err)
}

func (s *Server) handleListEnvironments(w http.ResponseWriter, r *http.Request) {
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
	envs, err := s.projectEnvironments(r.Context(), project)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if token := agentTokenFrom(r.Context()); token != nil && len(token.EnvironmentNames) > 0 {
		filtered := make([]model.ProjectEnvironment, 0, len(envs))
		for _, env := range envs {
			if tokenAllowsEnv(token, env.Name) {
				filtered = append(filtered, env)
			}
		}
		envs = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":             envs,
		"primary_target_id": project.TargetID,
		"max_environments":  maxProjectEnvironments,
	})
}

type environmentInput struct {
	Name               string `json:"name"`
	TargetID           string `json:"target_id"`
	AutoPromote        bool   `json:"auto_promote"`
	ApprovalRequired   bool   `json:"approval_required"`
	ApprovalCount      int    `json:"approval_count"`
	ApprovalTTLMinutes int    `json:"approval_ttl_minutes"`
}

type replaceEnvironmentsRequest struct {
	Environments *[]environmentInput `json:"environments"`
}

func (s *Server) handleReplaceEnvironments(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	var req replaceEnvironmentsRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Environments == nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "必须提供 environments 数组")
		return
	}
	inputs := *req.Environments
	if len(inputs) > maxProjectEnvironments {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "最多配置 10 个部署环境")
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	envs := make([]model.ProjectEnvironment, 0, len(inputs))
	seenNames := map[string]bool{}
	for i, input := range inputs {
		name := strings.ToLower(strings.TrimSpace(input.Name))
		if !environmentNamePattern.MatchString(name) {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "环境名称只能包含小写字母、数字和连字符，长度 1-32 且不能以连字符开头/结尾")
			return
		}
		if seenNames[name] {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "环境名称不能重复: "+name)
			return
		}
		seenNames[name] = true
		tid, err := uuid.Parse(strings.TrimSpace(input.TargetID))
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "environments["+name+"].target_id 不是合法 UUID")
			return
		}
		if _, err := s.store.GetTarget(r.Context(), sid, tid); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, r, http.StatusBadRequest, CodeValidation, "环境 "+name+" 引用的 target 不存在：需要 target.read")
				return
			}
			s.writeStoreError(w, r, err)
			return
		}
		approvalCount := input.ApprovalCount
		if approvalCount == 0 {
			approvalCount = 1
		}
		if approvalCount < 1 || approvalCount > 5 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "approval_count 必须在 1 到 5 之间")
			return
		}
		ttlMinutes := input.ApprovalTTLMinutes
		if ttlMinutes == 0 {
			ttlMinutes = defaultApprovalTTLMinutes
		}
		if ttlMinutes < 5 || ttlMinutes > 10080 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "approval_ttl_minutes 必须在 5 到 10080 之间")
			return
		}
		envs = append(envs, model.ProjectEnvironment{
			SpaceID: sid, ProjectID: pid, Name: name, TargetID: tid, Position: i, AutoPromote: input.AutoPromote,
			ApprovalRequired: input.ApprovalRequired, ApprovalCount: approvalCount, ApprovalTTLMinutes: ttlMinutes,
		})
	}
	if len(envs) > 0 && envs[len(envs)-1].AutoPromote {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "最后一个环境没有下一环境，不能开启自动晋级")
		return
	}
	updatedProject, saved, err := s.store.ReplaceProjectEnvironments(r.Context(), sid, pid, envs)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "project.environments.update", "project", pid.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{
		"items":             saved,
		"project":           updatedProject,
		"primary_target_id": updatedProject.TargetID,
	})
}
