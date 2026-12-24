// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	maxAutoDeployRules          = 50
	maxAutoDeployRuleNameSize   = 80
	maxAutoDeployRulePatternMax = 255
	defaultAutoDeployPriority   = 100
)

type autoDeployRuleValidationError struct {
	message string
}

func (e autoDeployRuleValidationError) Error() string { return e.message }

func ruleValidationError(format string, args ...any) error {
	return autoDeployRuleValidationError{message: fmt.Sprintf(format, args...)}
}

func writeAutoDeployRuleError(w http.ResponseWriter, r *http.Request, s *Server, err error) {
	var validation autoDeployRuleValidationError
	if errors.As(err, &validation) {
		writeError(w, r, http.StatusBadRequest, CodeValidation, validation.Error())
		return
	}
	s.writeStoreError(w, r, err)
}

// autoDeployRuleStore 由 Postgres 与测试内存实现提供；未实现时退化为旧版开关。
type autoDeployRuleStore interface {
	ListAutoDeployRules(ctx context.Context, spaceID, projectID uuid.UUID) ([]model.AutoDeployRule, error)
	CreateAutoDeployRule(ctx context.Context, rule model.AutoDeployRule) (model.AutoDeployRule, error)
	UpdateAutoDeployRule(ctx context.Context, rule model.AutoDeployRule) (model.AutoDeployRule, error)
	DeleteAutoDeployRule(ctx context.Context, spaceID, projectID, ruleID uuid.UUID) error
}

type autoDeployRuleInput struct {
	Name        string `json:"name"`
	RefKind     string `json:"ref_kind"`
	MatchMode   string `json:"match_mode"`
	Pattern     string `json:"pattern"`
	Environment string `json:"environment"`
	Priority    *int   `json:"priority"`
	Enabled     *bool  `json:"enabled"`
}

func (s *Server) autoDeployRulesStore() (autoDeployRuleStore, bool) {
	rs, ok := s.store.(autoDeployRuleStore)
	return rs, ok
}

func (s *Server) listAutoDeployRules(ctx context.Context, project model.Project) ([]model.AutoDeployRule, bool, error) {
	rs, ok := s.autoDeployRulesStore()
	if !ok {
		return nil, false, nil
	}
	rules, err := rs.ListAutoDeployRules(ctx, project.SpaceID, project.ID)
	return rules, true, err
}

// autoDeployRuleAllowsRef 判断是否有启用规则命中该 ref，用于放行被 Webhook 精确白名单排除的规则驱动分支/Tag。
func (s *Server) autoDeployRuleAllowsRef(ctx context.Context, project model.Project, ref, refKind string) bool {
	rules, supported, err := s.listAutoDeployRules(ctx, project)
	if err != nil {
		if s.log != nil {
			s.log.Warn("auto deploy rule: list failed", "project_id", project.ID, "error", err)
		}
		return false
	}
	if !supported || len(rules) == 0 {
		return false
	}
	return matchAutoDeployRule(rules, ref, refKind) != nil
}

// normalizeRuleRef 去掉常见 ref 前缀，并在调用方未提供类型时按前缀推断分支/Tag。
func normalizeRuleRef(ref, kind string) (string, string) {
	ref = strings.TrimSpace(ref)
	switch {
	case strings.HasPrefix(ref, "refs/heads/"):
		ref = strings.TrimPrefix(ref, "refs/heads/")
		if kind == "" || kind == model.AutoDeployRefAny {
			kind = model.BuildRefKindBranch
		}
	case strings.HasPrefix(ref, "refs/tags/"):
		ref = strings.TrimPrefix(ref, "refs/tags/")
		if kind == "" || kind == model.AutoDeployRefAny {
			kind = model.BuildRefKindTag
		}
	case strings.HasPrefix(ref, "tags/"):
		ref = strings.TrimPrefix(ref, "tags/")
		if kind == "" || kind == model.AutoDeployRefAny {
			kind = model.BuildRefKindTag
		}
	}
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind != model.BuildRefKindBranch && kind != model.BuildRefKindTag {
		kind = ""
	}
	return ref, kind
}

func autoDeployGlobRegexp(pattern string) string {
	var b strings.Builder
	b.WriteString("^")
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return b.String()
}

// autoDeployRuleMatches 判断单条规则是否命中；refKind 为空（旧构建）时只按 ref 模式判断。
func autoDeployRuleMatches(rule model.AutoDeployRule, ref, refKind string) bool {
	if !rule.Enabled {
		return false
	}
	refName, kind := normalizeRuleRef(ref, refKind)
	if refName == "" {
		return false
	}
	switch rule.RefKind {
	case "", model.AutoDeployRefAny:
	case model.AutoDeployRefBranch, model.AutoDeployRefTag:
		if kind != "" && rule.RefKind != kind {
			return false
		}
	default:
		return false
	}
	switch rule.MatchMode {
	case model.AutoDeployMatchExact:
		return refName == rule.Pattern
	case model.AutoDeployMatchRegex:
		re, err := regexp.Compile(rule.Pattern)
		return err == nil && re.MatchString(refName)
	default:
		re, err := regexp.Compile(autoDeployGlobRegexp(rule.Pattern))
		return err == nil && re.MatchString(refName)
	}
}

// matchAutoDeployRule 按 priority 升序、创建时间升序选第一条命中的启用规则。
func matchAutoDeployRule(rules []model.AutoDeployRule, ref, refKind string) *model.AutoDeployRule {
	candidates := append([]model.AutoDeployRule(nil), rules...)
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Priority != candidates[j].Priority {
			return candidates[i].Priority < candidates[j].Priority
		}
		if !candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
		}
		return candidates[i].ID.String() < candidates[j].ID.String()
	})
	for i := range candidates {
		if autoDeployRuleMatches(candidates[i], ref, refKind) {
			matched := candidates[i]
			return &matched
		}
	}
	return nil
}

func (s *Server) validateAutoDeployRuleInput(ctx context.Context, project model.Project, in autoDeployRuleInput) (model.AutoDeployRule, error) {
	rule := model.AutoDeployRule{
		SpaceID:     project.SpaceID,
		ProjectID:   project.ID,
		Name:        strings.TrimSpace(in.Name),
		RefKind:     strings.ToLower(strings.TrimSpace(in.RefKind)),
		MatchMode:   strings.ToLower(strings.TrimSpace(in.MatchMode)),
		Pattern:     strings.TrimSpace(in.Pattern),
		Environment: strings.TrimSpace(in.Environment),
		Priority:    defaultAutoDeployPriority,
		Enabled:     true,
	}
	if rule.Name == "" {
		return model.AutoDeployRule{}, ruleValidationError("规则名称不能为空")
	}
	if len(rule.Name) > maxAutoDeployRuleNameSize {
		return model.AutoDeployRule{}, ruleValidationError("规则名称不能超过 %d 个字符", maxAutoDeployRuleNameSize)
	}
	if rule.RefKind == "" {
		rule.RefKind = model.AutoDeployRefAny
	}
	switch rule.RefKind {
	case model.AutoDeployRefAny, model.AutoDeployRefBranch, model.AutoDeployRefTag:
	default:
		return model.AutoDeployRule{}, ruleValidationError("ref_kind 只能是 any、branch 或 tag")
	}
	if rule.MatchMode == "" {
		rule.MatchMode = model.AutoDeployMatchGlob
	}
	switch rule.MatchMode {
	case model.AutoDeployMatchGlob, model.AutoDeployMatchExact, model.AutoDeployMatchRegex:
	default:
		return model.AutoDeployRule{}, ruleValidationError("match_mode 只能是 glob、exact 或 regex")
	}
	if rule.Pattern == "" {
		return model.AutoDeployRule{}, ruleValidationError("匹配模式不能为空")
	}
	if len(rule.Pattern) > maxAutoDeployRulePatternMax {
		return model.AutoDeployRule{}, ruleValidationError("匹配模式不能超过 %d 个字符", maxAutoDeployRulePatternMax)
	}
	if strings.ContainsAny(rule.Pattern, "\r\n\x00") {
		return model.AutoDeployRule{}, ruleValidationError("匹配模式不能包含控制字符")
	}
	if rule.MatchMode == model.AutoDeployMatchRegex {
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return model.AutoDeployRule{}, ruleValidationError("正则表达式非法：%v", err)
		}
	}
	if rule.Environment != "" {
		envs, err := s.projectEnvironments(ctx, project)
		if err != nil {
			return model.AutoDeployRule{}, err
		}
		found := false
		for _, env := range envs {
			if env.Name == rule.Environment {
				found = true
				break
			}
		}
		if !found {
			return model.AutoDeployRule{}, ruleValidationError("部署环境不存在：%s", rule.Environment)
		}
	}
	if in.Priority != nil {
		if *in.Priority < 0 || *in.Priority > 9999 {
			return model.AutoDeployRule{}, ruleValidationError("优先级必须在 0-9999 之间")
		}
		rule.Priority = *in.Priority
	}
	if in.Enabled != nil {
		rule.Enabled = *in.Enabled
	}
	return rule, nil
}

func (s *Server) handleListAutoDeployRules(w http.ResponseWriter, r *http.Request) {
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
	rules, supported, err := s.listAutoDeployRules(r.Context(), project)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !supported {
		writeError(w, r, http.StatusNotImplemented, CodeInternal, "当前存储不支持自动发布规则")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rules, "max_rules": maxAutoDeployRules})
}

func (s *Server) handleCreateAutoDeployRule(w http.ResponseWriter, r *http.Request) {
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
	rs, supported := s.autoDeployRulesStore()
	if !supported {
		writeError(w, r, http.StatusNotImplemented, CodeInternal, "当前存储不支持自动发布规则")
		return
	}
	var in autoDeployRuleInput
	if !decodeJSON(w, r, &in) {
		return
	}
	rule, err := s.validateAutoDeployRuleInput(r.Context(), project, in)
	if err != nil {
		writeAutoDeployRuleError(w, r, s, err)
		return
	}
	existing, err := rs.ListAutoDeployRules(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if len(existing) >= maxAutoDeployRules {
		writeError(w, r, http.StatusBadRequest, CodeValidation, fmt.Sprintf("每个项目最多配置 %d 条自动发布规则", maxAutoDeployRules))
		return
	}
	rule.ID = uuid.New()
	created, err := rs.CreateAutoDeployRule(r.Context(), rule)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "auto_deploy_rule.create", "auto_deploy_rule", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{"rule": created})
}

func (s *Server) handleUpdateAutoDeployRule(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	rid, ok := pathUUID(w, r, "rid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	rs, supported := s.autoDeployRulesStore()
	if !supported {
		writeError(w, r, http.StatusNotImplemented, CodeInternal, "当前存储不支持自动发布规则")
		return
	}
	rules, err := rs.ListAutoDeployRules(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	found := false
	for _, item := range rules {
		if item.ID == rid {
			found = true
			break
		}
	}
	if !found {
		s.writeStoreError(w, r, store.ErrNotFound)
		return
	}
	var in autoDeployRuleInput
	if !decodeJSON(w, r, &in) {
		return
	}
	rule, err := s.validateAutoDeployRuleInput(r.Context(), project, in)
	if err != nil {
		writeAutoDeployRuleError(w, r, s, err)
		return
	}
	rule.ID = rid
	updated, err := rs.UpdateAutoDeployRule(r.Context(), rule)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "auto_deploy_rule.update", "auto_deploy_rule", updated.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"rule": updated})
}

func (s *Server) handleDeleteAutoDeployRule(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	rid, ok := pathUUID(w, r, "rid", "资源不存在")
	if !ok {
		return
	}
	if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	rs, supported := s.autoDeployRulesStore()
	if !supported {
		writeError(w, r, http.StatusNotImplemented, CodeInternal, "当前存储不支持自动发布规则")
		return
	}
	if err := rs.DeleteAutoDeployRule(r.Context(), sid, pid, rid); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "auto_deploy_rule.delete", "auto_deploy_rule", rid.String(), "SUCCESS")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handlePreviewAutoDeployRule(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		Ref     string `json:"ref"`
		RefKind string `json:"ref_kind"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	refName, refKind := normalizeRuleRef(req.Ref, req.RefKind)
	if refName == "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, "必须提供要测试的 ref")
		return
	}
	rules, supported, err := s.listAutoDeployRules(r.Context(), project)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if supported && len(rules) > 0 {
		matched := matchAutoDeployRule(rules, refName, refKind)
		resp := map[string]any{
			"ref":               refName,
			"ref_kind":          refKind,
			"mode":              "rules",
			"matched_rule":      matched,
			"would_auto_deploy": matched != nil,
		}
		if matched != nil {
			resp["environment"] = matched.Environment
			resp["reason"] = fmt.Sprintf("命中规则「%s」，自动发布到%s", matched.Name, environmentDisplayName(matched.Environment))
		} else {
			resp["reason"] = "没有命中任何已启用的自动发布规则"
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	wouldDeploy := project.AutoDeployEnabled && autoDeployRefMatch(project.AutoDeployRefs, refName)
	reason := "未配置自动发布规则，沿用旧版自动发布开关与精确白名单"
	if !project.AutoDeployEnabled {
		reason = "未配置自动发布规则，且旧版自动发布开关未开启"
	} else if !wouldDeploy {
		reason = "未命中旧版自动发布白名单"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":               refName,
		"ref_kind":          refKind,
		"mode":              "legacy",
		"matched_rule":      nil,
		"would_auto_deploy": wouldDeploy,
		"reason":            reason,
	})
}

func environmentDisplayName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "主环境"
	}
	return "环境 " + name
}
