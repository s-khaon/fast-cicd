// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/config"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const testRunnerToken = "runner-token-for-tests-0123456789"

// m1Store 在 M0 fakeStore 之上补齐 M1 需要的存储方法（内存实现）。
type m1Store struct {
	*fakeStore
	spaces          map[uuid.UUID]model.Space
	projects        map[uuid.UUID]model.Project
	sources         map[uuid.UUID]model.SourceConnection
	builds          map[uuid.UUID]model.Build
	logs            map[uuid.UUID][]model.BuildLog
	artifacts       map[uuid.UUID][]model.ImageArtifact
	runners         map[string]model.Runner
	environments    map[uuid.UUID][]model.ProjectEnvironment
	approvals       map[uuid.UUID]model.PromotionApproval
	approvalVotes   map[uuid.UUID][]model.PromotionApprovalVote
	transitions     []model.StateTransition
	rateBuckets     map[string]testRateBucket
	loginAttempts   map[string]testLoginAttempt
	previews        map[uuid.UUID]model.ProjectPreview
	autoDeployRules map[uuid.UUID][]model.AutoDeployRule
	dataTasks       map[uuid.UUID]model.DataTask
	dataTaskRuns    map[uuid.UUID]model.DataTaskRun
}

type testRateBucket struct {
	windowStart time.Time
	count       int
	updatedAt   time.Time
}

type testLoginAttempt struct {
	windowStart time.Time
	failures    int
	lockedUntil time.Time
	updatedAt   time.Time
}

func newM1Store() *m1Store {
	return &m1Store{
		fakeStore:       newFakeStore(),
		spaces:          map[uuid.UUID]model.Space{},
		projects:        map[uuid.UUID]model.Project{},
		sources:         map[uuid.UUID]model.SourceConnection{},
		builds:          map[uuid.UUID]model.Build{},
		logs:            map[uuid.UUID][]model.BuildLog{},
		artifacts:       map[uuid.UUID][]model.ImageArtifact{},
		runners:         map[string]model.Runner{},
		environments:    map[uuid.UUID][]model.ProjectEnvironment{},
		approvals:       map[uuid.UUID]model.PromotionApproval{},
		approvalVotes:   map[uuid.UUID][]model.PromotionApprovalVote{},
		rateBuckets:     map[string]testRateBucket{},
		loginAttempts:   map[string]testLoginAttempt{},
		previews:        map[uuid.UUID]model.ProjectPreview{},
		autoDeployRules: map[uuid.UUID][]model.AutoDeployRule{},
		dataTasks:       map[uuid.UUID]model.DataTask{},
		dataTaskRuns:    map[uuid.UUID]model.DataTaskRun{},
	}
}

func (m *m1Store) GetSpace(_ context.Context, id uuid.UUID) (model.Space, error) {
	sp, ok := m.spaces[id]
	if !ok {
		return model.Space{}, store.ErrNotFound
	}
	return sp, nil
}

func (m *m1Store) GetCredential(_ context.Context, spaceID, id uuid.UUID) (model.Credential, error) {
	for _, c := range m.credentials {
		if c.ID == id && c.SpaceID == spaceID {
			return c, nil
		}
	}
	return model.Credential{}, store.ErrNotFound
}

func (m *m1Store) CreateProject(_ context.Context, p model.Project, sc model.SourceConnection) (model.Project, error) {
	for _, existing := range m.projects {
		if existing.SpaceID == p.SpaceID && existing.Name == p.Name {
			return model.Project{}, store.ErrConflict
		}
	}
	p.CreatedAt = time.Unix(1000, 0)
	p.UpdatedAt = p.CreatedAt
	sc.ID = uuid.New()
	sc.ProjectID = p.ID
	sc.CreatedAt = p.CreatedAt
	sc.UpdatedAt = p.CreatedAt
	m.projects[p.ID] = p
	m.sources[p.ID] = sc
	return p, nil
}

func (m *m1Store) GetProject(_ context.Context, spaceID, projectID uuid.UUID) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return model.Project{}, store.ErrNotFound
	}
	return p, nil
}

func (m *m1Store) GetProjectByID(_ context.Context, projectID uuid.UUID) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok {
		return model.Project{}, store.ErrNotFound
	}
	return p, nil
}

func (m *m1Store) UpdateProjectWebhook(_ context.Context, spaceID, projectID uuid.UUID, enabled bool, refs []string, secretEnc *string) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return model.Project{}, store.ErrNotFound
	}
	p.WebhookEnabled = enabled
	if refs == nil {
		refs = []string{}
	}
	p.WebhookRefs = append([]string{}, refs...)
	if secretEnc != nil {
		p.WebhookSecretEnc = *secretEnc
	}
	p.UpdatedAt = time.Unix(1000, 0)
	m.projects[projectID] = p
	return p, nil
}

func (m *m1Store) MarkProjectWebhookTriggered(_ context.Context, projectID, buildID uuid.UUID, at time.Time) error {
	p, ok := m.projects[projectID]
	if !ok {
		return store.ErrNotFound
	}
	p.WebhookLastTriggeredAt = &at
	p.WebhookLastBuildID = &buildID
	p.UpdatedAt = at
	m.projects[projectID] = p
	return nil
}

func (m *m1Store) ListProjects(_ context.Context, spaceID uuid.UUID) ([]model.Project, error) {
	out := []model.Project{}
	for _, p := range m.projects {
		if p.SpaceID == spaceID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *m1Store) UpdateProjectPreview(_ context.Context, spaceID, projectID uuid.UUID, enabled bool, ttlMinutes int, settings model.PreviewSettings) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return model.Project{}, store.ErrNotFound
	}
	if ttlMinutes < 15 {
		ttlMinutes = 1440
	}
	p.PreviewEnabled = enabled
	p.PreviewTTLMinutes = ttlMinutes
	p.PreviewEnv = settings.Env
	p.PreviewReplicas = settings.Replicas
	p.PreviewCPURequest = settings.CPURequest
	p.PreviewCPULimit = settings.CPULimit
	p.PreviewMemoryRequest = settings.MemoryRequest
	p.PreviewMemoryLimit = settings.MemoryLimit
	p.PRGateEnabled = settings.GateEnabled
	p.PRGateRequiredApprovals = settings.GateRequiredApprovals
	p.UpdatedAt = time.Unix(1000, 0)
	m.projects[projectID] = p
	return p, nil
}

func (m *m1Store) UpsertProjectPreview(_ context.Context, in model.ProjectPreview) (model.ProjectPreview, error) {
	if in.ID == uuid.Nil {
		in.ID = uuid.New()
	}
	if in.Status == "" {
		in.Status = model.PreviewPending
	}
	if in.LastEventAt.IsZero() {
		in.LastEventAt = time.Unix(1000, 0)
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = in.LastEventAt
	}
	if in.UpdatedAt.IsZero() {
		in.UpdatedAt = in.LastEventAt
	}
	for id, existing := range m.previews {
		if existing.ProjectID == in.ProjectID && existing.PRNumber == in.PRNumber {
			in.ID = id
			in.CreatedAt = existing.CreatedAt
			if in.DeploymentID == nil {
				in.DeploymentID = existing.DeploymentID
			}
			in.ClosedAt = nil
			in.ErrorCode = ""
			in.ErrorDetail = ""
			in.ExpiresRemindedAt = nil
			in.GateStatus = ""
			in.GateApprovals = 0
			in.GateRequired = 0
			in.GateDetail = ""
			in.GateUpdatedAt = nil
			in.GateSHA = ""
			m.previews[id] = in
			return in, nil
		}
	}
	m.previews[in.ID] = in
	return in, nil
}

func (m *m1Store) GetProjectPreviewByNumber(_ context.Context, projectID uuid.UUID, prNumber int) (model.ProjectPreview, error) {
	for _, p := range m.previews {
		if p.ProjectID == projectID && p.PRNumber == prNumber {
			return p, nil
		}
	}
	return model.ProjectPreview{}, store.ErrNotFound
}

func (m *m1Store) GetProjectPreviewByBuild(_ context.Context, buildID uuid.UUID) (model.ProjectPreview, error) {
	var found model.ProjectPreview
	ok := false
	for _, p := range m.previews {
		if p.BuildID != nil && *p.BuildID == buildID {
			if !ok || p.UpdatedAt.After(found.UpdatedAt) {
				found = p
				ok = true
			}
		}
	}
	if !ok {
		return model.ProjectPreview{}, store.ErrNotFound
	}
	return found, nil
}

func (m *m1Store) UpdateProjectPreviewDeploy(_ context.Context, id uuid.UUID, status string, deploymentID *uuid.UUID, url, errorCode, errorDetail string, at time.Time) (model.ProjectPreview, error) {
	p, ok := m.previews[id]
	if !ok {
		return model.ProjectPreview{}, store.ErrNotFound
	}
	p.Status = status
	if deploymentID != nil {
		p.DeploymentID = deploymentID
	}
	p.URL = url
	p.ErrorCode = errorCode
	p.ErrorDetail = errorDetail
	p.UpdatedAt = at
	m.previews[id] = p
	return p, nil
}

func (m *m1Store) UpdateProjectPreviewGate(_ context.Context, id uuid.UUID, status string, approvals, required int, detail, sha string, at time.Time) (model.ProjectPreview, error) {
	p, ok := m.previews[id]
	if !ok {
		return model.ProjectPreview{}, store.ErrNotFound
	}
	p.GateStatus = status
	p.GateApprovals = approvals
	p.GateRequired = required
	p.GateDetail = detail
	p.GateSHA = sha
	updatedAt := at
	p.GateUpdatedAt = &updatedAt
	p.UpdatedAt = at
	m.previews[id] = p
	return p, nil
}

func (m *m1Store) RenewProjectPreview(_ context.Context, id uuid.UUID, expiresAt, at time.Time) (model.ProjectPreview, error) {
	p, ok := m.previews[id]
	if !ok || p.Status == model.PreviewClosed || p.Status == model.PreviewExpired {
		return model.ProjectPreview{}, store.ErrNotFound
	}
	p.ExpiresAt = expiresAt
	p.ExpiresRemindedAt = nil
	p.UpdatedAt = at
	m.previews[id] = p
	return p, nil
}

func (m *m1Store) CloseProjectPreview(_ context.Context, id uuid.UUID, status, errorDetail string, at time.Time) (model.ProjectPreview, error) {
	p, ok := m.previews[id]
	if !ok {
		return model.ProjectPreview{}, store.ErrNotFound
	}
	p.Status = status
	if errorDetail != "" {
		p.ErrorDetail = errorDetail
	}
	p.ClosedAt = &at
	p.UpdatedAt = at
	m.previews[id] = p
	return p, nil
}

func (m *m1Store) ListProjectPreviews(_ context.Context, spaceID, projectID uuid.UUID, limit int) ([]model.ProjectPreview, error) {
	out := []model.ProjectPreview{}
	for _, p := range m.previews {
		if p.SpaceID == spaceID && p.ProjectID == projectID {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *m1Store) ClaimExpiredProjectPreviews(_ context.Context, now time.Time, limit int) ([]model.ProjectPreview, error) {
	out := []model.ProjectPreview{}
	for id, p := range m.previews {
		if p.Status == model.PreviewClosed || p.Status == model.PreviewExpired || p.ExpiresAt.After(now) {
			continue
		}
		p.Status = model.PreviewExpired
		closed := now
		p.ClosedAt = &closed
		p.UpdatedAt = now
		m.previews[id] = p
		out = append(out, p)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *m1Store) ClaimExpiringProjectPreviews(_ context.Context, now, before time.Time, limit int) ([]model.ProjectPreview, error) {
	out := []model.ProjectPreview{}
	for id, p := range m.previews {
		if p.Status != model.PreviewPending && p.Status != model.PreviewDeploying && p.Status != model.PreviewActive {
			continue
		}
		if p.ExpiresRemindedAt != nil || !p.ExpiresAt.After(now) || p.ExpiresAt.After(before) {
			continue
		}
		notified := now
		p.ExpiresRemindedAt = &notified
		p.UpdatedAt = now
		m.previews[id] = p
		out = append(out, p)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *m1Store) UpdateProjectValidated(_ context.Context, projectID uuid.UUID, status string, validatedAt time.Time) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok {
		return model.Project{}, store.ErrNotFound
	}
	p.Status = status
	p.UpdatedAt = validatedAt
	m.projects[projectID] = p
	if sc, ok := m.sources[projectID]; ok {
		sc.LastValidatedAt = &validatedAt
		m.sources[projectID] = sc
	}
	return p, nil
}

func (m *m1Store) GetSourceConnection(_ context.Context, projectID uuid.UUID) (model.SourceConnection, error) {
	sc, ok := m.sources[projectID]
	if !ok {
		return model.SourceConnection{}, store.ErrNotFound
	}
	return sc, nil
}

func (m *m1Store) ListProjectEnvironments(_ context.Context, spaceID, projectID uuid.UUID) ([]model.ProjectEnvironment, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return nil, store.ErrNotFound
	}
	out := append([]model.ProjectEnvironment(nil), m.environments[projectID]...)
	return out, nil
}

func (m *m1Store) ListAutoDeployRules(_ context.Context, spaceID, projectID uuid.UUID) ([]model.AutoDeployRule, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return nil, store.ErrNotFound
	}
	out := append([]model.AutoDeployRule(nil), m.autoDeployRules[projectID]...)
	return out, nil
}

func (m *m1Store) CreateAutoDeployRule(_ context.Context, rule model.AutoDeployRule) (model.AutoDeployRule, error) {
	p, ok := m.projects[rule.ProjectID]
	if !ok || p.SpaceID != rule.SpaceID {
		return model.AutoDeployRule{}, store.ErrNotFound
	}
	if rule.ID == uuid.Nil {
		rule.ID = uuid.New()
	}
	now := time.Unix(1000, 0).Add(time.Duration(len(m.autoDeployRules[rule.ProjectID])) * time.Second)
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = now
	}
	rule.UpdatedAt = now
	m.autoDeployRules[rule.ProjectID] = append(m.autoDeployRules[rule.ProjectID], rule)
	return rule, nil
}

func (m *m1Store) UpdateAutoDeployRule(_ context.Context, rule model.AutoDeployRule) (model.AutoDeployRule, error) {
	rules := m.autoDeployRules[rule.ProjectID]
	for i := range rules {
		if rules[i].ID != rule.ID {
			continue
		}
		rule.CreatedAt = rules[i].CreatedAt
		rule.UpdatedAt = rules[i].CreatedAt.Add(time.Second)
		rules[i] = rule
		m.autoDeployRules[rule.ProjectID] = rules
		return rule, nil
	}
	return model.AutoDeployRule{}, store.ErrNotFound
}

func (m *m1Store) DeleteAutoDeployRule(_ context.Context, spaceID, projectID, ruleID uuid.UUID) error {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return store.ErrNotFound
	}
	rules := m.autoDeployRules[projectID]
	for i := range rules {
		if rules[i].ID != ruleID {
			continue
		}
		m.autoDeployRules[projectID] = append(rules[:i], rules[i+1:]...)
		return nil
	}
	return store.ErrNotFound
}

func (m *m1Store) approvalWithVotes(a model.PromotionApproval) model.PromotionApproval {
	votes := append([]model.PromotionApprovalVote{}, m.approvalVotes[a.ID]...)
	a.Votes = votes
	return a
}

func (m *m1Store) CreatePromotionApproval(_ context.Context, a model.PromotionApproval) (model.PromotionApproval, error) {
	for _, existing := range m.approvals {
		if existing.SpecID == a.SpecID && existing.TargetEnvironment == a.TargetEnvironment && existing.Status == model.ApprovalPending {
			return m.approvalWithVotes(existing), nil
		}
	}
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	if a.RequiredApprovals < 1 {
		a.RequiredApprovals = 1
	}
	if a.Status == "" {
		a.Status = model.ApprovalPending
	}
	now := time.Unix(1000, 0)
	if a.ExpiresAt.IsZero() {
		a.ExpiresAt = now.Add(24 * time.Hour)
	}
	a.CreatedAt = now
	a.UpdatedAt = now
	m.approvals[a.ID] = a
	m.approvalVotes[a.ID] = []model.PromotionApprovalVote{}
	return m.approvalWithVotes(a), nil
}

func (m *m1Store) GetPromotionApproval(_ context.Context, spaceID, projectID, approvalID uuid.UUID) (model.PromotionApproval, error) {
	a, ok := m.approvals[approvalID]
	if !ok || a.SpaceID != spaceID || a.ProjectID != projectID {
		return model.PromotionApproval{}, store.ErrNotFound
	}
	return m.approvalWithVotes(a), nil
}

func (m *m1Store) ListPromotionApprovals(_ context.Context, spaceID, projectID uuid.UUID, status string, limit int) ([]model.PromotionApproval, error) {
	out := []model.PromotionApproval{}
	for _, a := range m.approvals {
		if a.SpaceID != spaceID || a.ProjectID != projectID {
			continue
		}
		if status != "" && a.Status != status {
			continue
		}
		out = append(out, m.approvalWithVotes(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *m1Store) VotePromotionApproval(_ context.Context, approvalID, userID uuid.UUID, email, displayName, decision, comment string, at time.Time) (model.PromotionApproval, error) {
	a, ok := m.approvals[approvalID]
	if !ok {
		return model.PromotionApproval{}, store.ErrNotFound
	}
	if a.Status != model.ApprovalPending {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(at) {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if a.RequestedBy != nil && *a.RequestedBy == userID {
		return model.PromotionApproval{}, store.ErrApprovalSelfVote
	}
	for _, vote := range m.approvalVotes[approvalID] {
		if vote.UserID == userID {
			return model.PromotionApproval{}, store.ErrApprovalAlreadyVoted
		}
	}
	vote := model.PromotionApprovalVote{
		ApprovalID: approvalID, UserID: userID, ApproverEmail: email, ApproverName: displayName,
		Decision: decision, Comment: comment, CreatedAt: at,
	}
	m.approvalVotes[approvalID] = append(m.approvalVotes[approvalID], vote)
	if strings.TrimSpace(comment) != "" {
		a.DecisionNote = strings.TrimSpace(comment)
	}
	if decision == model.ApprovalVoteReject {
		a.Status = model.ApprovalRejected
		decided := at
		a.DecidedAt = &decided
	} else {
		approvals := 0
		for _, item := range m.approvalVotes[approvalID] {
			if item.Decision == model.ApprovalVoteApprove {
				approvals++
			}
		}
		if approvals >= a.RequiredApprovals {
			a.Status = model.ApprovalApproved
			decided := at
			a.DecidedAt = &decided
		}
	}
	a.UpdatedAt = at
	m.approvals[approvalID] = a
	return m.approvalWithVotes(a), nil
}

func (m *m1Store) CancelPromotionApproval(_ context.Context, spaceID, projectID, approvalID uuid.UUID, note string, at time.Time) (model.PromotionApproval, error) {
	a, ok := m.approvals[approvalID]
	if !ok || a.SpaceID != spaceID || a.ProjectID != projectID {
		return model.PromotionApproval{}, store.ErrNotFound
	}
	if a.Status != model.ApprovalPending {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(at) {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	a.Status = model.ApprovalCanceled
	if strings.TrimSpace(note) == "" {
		note = "发起人取消"
	}
	a.DecisionNote = strings.TrimSpace(note)
	decided := at
	a.DecidedAt = &decided
	a.UpdatedAt = at
	m.approvals[approvalID] = a
	return m.approvalWithVotes(a), nil
}

func (m *m1Store) SetPromotionApprovalExecution(_ context.Context, approvalID uuid.UUID, deploymentID *uuid.UUID, execError string, at time.Time) (model.PromotionApproval, error) {
	a, ok := m.approvals[approvalID]
	if !ok {
		return model.PromotionApproval{}, store.ErrNotFound
	}
	a.DeploymentID = deploymentID
	a.ExecutionError = execError
	a.UpdatedAt = at
	m.approvals[approvalID] = a
	return m.approvalWithVotes(a), nil
}

func (m *m1Store) ExpirePromotionApprovals(_ context.Context, now time.Time) ([]model.PromotionApproval, error) {
	expired := []model.PromotionApproval{}
	for id, a := range m.approvals {
		if a.Status != model.ApprovalPending || a.ExpiresAt.IsZero() || a.ExpiresAt.After(now) {
			continue
		}
		a.Status = model.ApprovalExpired
		if strings.TrimSpace(a.DecisionNote) == "" {
			a.DecisionNote = "审批超时自动过期"
		}
		decided := now
		a.DecidedAt = &decided
		a.UpdatedAt = now
		m.approvals[id] = a
		expired = append(expired, m.approvalWithVotes(a))
	}
	sort.Slice(expired, func(i, j int) bool { return expired[i].CreatedAt.Before(expired[j].CreatedAt) })
	return expired, nil
}

func (m *m1Store) RemindPromotionApproval(_ context.Context, spaceID, projectID, approvalID uuid.UUID, at time.Time, cooldown time.Duration) (model.PromotionApproval, error) {
	a, ok := m.approvals[approvalID]
	if !ok || a.SpaceID != spaceID || a.ProjectID != projectID {
		return model.PromotionApproval{}, store.ErrNotFound
	}
	if a.Status != model.ApprovalPending || (!a.ExpiresAt.IsZero() && !a.ExpiresAt.After(at)) {
		return model.PromotionApproval{}, store.ErrApprovalNotPending
	}
	if a.LastRemindedAt != nil && at.Sub(*a.LastRemindedAt) < cooldown {
		return model.PromotionApproval{}, store.ErrApprovalRemindCool
	}
	reminded := at
	a.LastRemindedAt = &reminded
	a.ReminderCount++
	a.UpdatedAt = at
	m.approvals[approvalID] = a
	return m.approvalWithVotes(a), nil
}

func (m *m1Store) ClaimPromotionApprovalReminders(_ context.Context, now time.Time) ([]model.PromotionApproval, error) {
	out := []model.PromotionApproval{}
	for id, a := range m.approvals {
		if a.Status != model.ApprovalPending || a.ExpiryRemindedAt != nil || !a.ExpiresAt.After(now) {
			continue
		}
		ttl := a.ExpiresAt.Sub(a.CreatedAt)
		if ttl <= 0 || now.Before(a.CreatedAt.Add(ttl/2)) {
			continue
		}
		threshold := ttl / 4
		if threshold > time.Hour {
			threshold = time.Hour
		}
		if a.ExpiresAt.Sub(now) > threshold {
			continue
		}
		reminded := now
		a.ExpiryRemindedAt = &reminded
		a.UpdatedAt = now
		m.approvals[id] = a
		out = append(out, m.approvalWithVotes(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *m1Store) ReplaceProjectEnvironments(_ context.Context, spaceID, projectID uuid.UUID, envs []model.ProjectEnvironment) (model.Project, []model.ProjectEnvironment, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return model.Project{}, nil, store.ErrNotFound
	}
	now := time.Unix(1000, 0)
	out := make([]model.ProjectEnvironment, 0, len(envs))
	for i, env := range envs {
		id := env.ID
		if id == uuid.Nil {
			id = uuid.New()
		}
		out = append(out, model.ProjectEnvironment{
			ID: id, SpaceID: spaceID, ProjectID: projectID, Name: env.Name,
			TargetID: env.TargetID, Position: i, AutoPromote: env.AutoPromote,
			ApprovalRequired: env.ApprovalRequired, ApprovalCount: env.ApprovalCount,
			ApprovalTTLMinutes: env.ApprovalTTLMinutes,
			CreatedAt:          now, UpdatedAt: now,
		})
	}
	m.environments[projectID] = out
	if len(out) > 0 {
		tid := out[0].TargetID
		p.TargetID = &tid
	} else {
		p.TargetID = nil
	}
	p.UpdatedAt = now
	m.projects[projectID] = p
	return p, out, nil
}

func (m *m1Store) UpdateProjectConfig(_ context.Context, spaceID, projectID uuid.UUID, name, dockerfilePath, imageRepo string, targetID, registryCredentialID *uuid.UUID, buildTimeoutSeconds *int, maxConcurrentBuilds int, autoDeployEnabled bool, autoDeployRefs []string, defaultBranch, status string, validatedAt *time.Time, window model.ProjectDeployWindow) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return model.Project{}, store.ErrNotFound
	}
	if targetID == nil {
		delete(m.environments, projectID)
	} else if envs := m.environments[projectID]; len(envs) > 0 {
		envs[0].TargetID = *targetID
		m.environments[projectID] = envs
	}
	p.Name = name
	p.DockerfilePath = dockerfilePath
	p.ImageRepository = imageRepo
	p.TargetID = targetID
	p.RegistryCredentialID = registryCredentialID
	p.BuildTimeoutSeconds = buildTimeoutSeconds
	p.MaxConcurrentBuilds = maxConcurrentBuilds
	p.AutoDeployEnabled = autoDeployEnabled
	p.AutoDeployRefs = autoDeployRefs
	p.DeployWindowEnabled = window.Enabled
	p.DeployWindowStart = window.Start
	p.DeployWindowEnd = window.End
	p.DeployWindowDays = window.Days
	p.DeployWindowTZ = window.TZ
	p.Status = status
	if validatedAt != nil {
		p.UpdatedAt = *validatedAt
	}
	m.projects[projectID] = p
	if sc, ok := m.sources[projectID]; ok {
		sc.DefaultBranch = defaultBranch
		sc.LastValidatedAt = validatedAt
		m.sources[projectID] = sc
	}
	return p, nil
}

func (m *m1Store) ListProjectImages(_ context.Context, projectID uuid.UUID) ([]model.ProjectImage, error) {
	latest := map[string]model.ProjectImage{}
	for buildID, list := range m.artifacts {
		build, ok := m.builds[buildID]
		if !ok || build.ProjectID != projectID || build.Status != model.BuildSucceeded {
			continue
		}
		for _, a := range list {
			key := a.Repository + "|" + a.DockerfilePath
			img := model.ProjectImage{ImageArtifact: a, CommitSHA: build.CommitSHA, Ref: build.Ref, BuildCreatedAt: build.CreatedAt}
			prev, exists := latest[key]
			if !exists || img.BuildCreatedAt.After(prev.BuildCreatedAt) || (img.BuildCreatedAt.Equal(prev.BuildCreatedAt) && img.CreatedAt.After(prev.CreatedAt)) {
				latest[key] = img
			}
		}
	}
	out := make([]model.ProjectImage, 0, len(latest))
	for _, img := range latest {
		out = append(out, img)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].BuildCreatedAt.Equal(out[j].BuildCreatedAt) {
			return out[i].BuildCreatedAt.After(out[j].BuildCreatedAt)
		}
		if out[i].Repository != out[j].Repository {
			return out[i].Repository < out[j].Repository
		}
		return out[i].DockerfilePath < out[j].DockerfilePath
	})
	return out, nil
}

func (m *m1Store) CreateBuild(_ context.Context, b model.Build) (model.Build, bool, error) {
	for _, existing := range m.builds {
		if existing.IdempotencyKey == b.IdempotencyKey {
			return existing, true, nil
		}
	}
	b.CreatedAt = time.Unix(1000, 0)
	b.UpdatedAt = b.CreatedAt
	m.builds[b.ID] = b
	return b, false, nil
}

func (m *m1Store) GetBuild(_ context.Context, buildID uuid.UUID) (model.Build, error) {
	b, ok := m.builds[buildID]
	if !ok {
		return model.Build{}, store.ErrNotFound
	}
	return b, nil
}

func (m *m1Store) GetBuildByIdempotencyKey(_ context.Context, key string) (model.Build, error) {
	for _, b := range m.builds {
		if b.IdempotencyKey == key {
			return b, nil
		}
	}
	return model.Build{}, store.ErrNotFound
}

func (m *m1Store) ListBuildsByProject(_ context.Context, projectID uuid.UUID, limit int) ([]model.Build, error) {
	out := []model.Build{}
	for _, b := range m.builds {
		if b.ProjectID == projectID {
			out = append(out, b)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *m1Store) ClaimBuild(_ context.Context, runnerID string, lease time.Duration) (model.Build, bool, error) {
	for id, b := range m.builds {
		if b.Status != model.BuildQueued {
			continue
		}
		now := time.Unix(1000, 0)
		exp := now.Add(lease)
		b.Status = model.BuildBuilding
		b.RunnerID = runnerID
		b.LeaseExpiresAt = &exp
		b.StartedAt = &now
		m.builds[id] = b
		return b, true, nil
	}
	return model.Build{}, false, nil
}

func (m *m1Store) UpdateBuildStatus(_ context.Context, buildID uuid.UUID, from, to, errorCode, errorDetail string, finished bool) (model.Build, error) {
	b, ok := m.builds[buildID]
	if !ok {
		return model.Build{}, store.ErrNotFound
	}
	if from != "" && b.Status != from {
		return model.Build{}, store.ErrConflict
	}
	b.Status = to
	b.ErrorCode = errorCode
	b.ErrorDetail = errorDetail
	if finished {
		now := time.Unix(1000, 0)
		b.FinishedAt = &now
	}
	b.UpdatedAt = time.Unix(1000, 0)
	m.builds[buildID] = b
	return b, nil
}

func (m *m1Store) UpdateBuildStage(_ context.Context, buildID uuid.UUID, from, to string) (model.Build, error) {
	return m.UpdateBuildStatus(context.Background(), buildID, from, to, "", "", false)
}

func (m *m1Store) UpdateBuildSnapshot(_ context.Context, buildID uuid.UUID, snapshotHash string, size int64) error {
	b, ok := m.builds[buildID]
	if !ok {
		return store.ErrNotFound
	}
	b.SnapshotHash = snapshotHash
	b.SnapshotBytes = size
	m.builds[buildID] = b
	return nil
}

func (m *m1Store) SetBuildCanceled(_ context.Context, buildID uuid.UUID) (model.Build, error) {
	b, ok := m.builds[buildID]
	if !ok {
		return model.Build{}, store.ErrNotFound
	}
	if b.Status == model.BuildQueued {
		b.Status = model.BuildFailed
		b.ErrorCode = model.ErrCanceled
	}
	b.CancelRequested = true
	m.builds[buildID] = b
	return b, nil
}

func (m *m1Store) HeartbeatBuild(_ context.Context, buildID uuid.UUID, runnerID string, lease time.Duration) (bool, error) {
	b, ok := m.builds[buildID]
	if !ok {
		return false, store.ErrNotFound
	}
	exp := time.Unix(1000, 0).Add(lease)
	b.LeaseExpiresAt = &exp
	if runnerID != "" {
		b.RunnerID = runnerID
	}
	m.builds[buildID] = b
	return b.CancelRequested, nil
}

func (m *m1Store) UpsertRunnerHeartbeat(_ context.Context, runnerID, version, hostname string, at time.Time) (model.Runner, error) {
	r, ok := m.runners[runnerID]
	if !ok {
		r = model.Runner{ID: runnerID, CreatedAt: at}
	}
	if version != "" {
		r.Version = version
	}
	if hostname != "" {
		r.Hostname = hostname
	}
	r.LastSeenAt = at
	r.UpdatedAt = at
	m.runners[runnerID] = r
	return r, nil
}

func (m *m1Store) ListRunners(_ context.Context) ([]model.Runner, error) {
	out := make([]model.Runner, 0, len(m.runners))
	for _, r := range m.runners {
		for id, b := range m.builds {
			if b.RunnerID == r.ID && (b.Status == model.BuildBuilding || b.Status == model.BuildPushing) {
				copyID := id
				r.ActiveBuildID = &copyID
				break
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (m *m1Store) SetRunnerDraining(_ context.Context, runnerID string, draining bool) (model.Runner, error) {
	r, ok := m.runners[runnerID]
	if !ok {
		return model.Runner{}, store.ErrNotFound
	}
	r.Draining = draining
	r.UpdatedAt = time.Unix(1000, 0)
	m.runners[runnerID] = r
	return r, nil
}

func (m *m1Store) IssueRunnerToken(_ context.Context, runnerID, tokenHash, tokenPrefix string, at time.Time) (model.Runner, bool, error) {
	r, ok := m.runners[runnerID]
	had := ok && r.TokenHash != ""
	if !ok {
		r = model.Runner{ID: runnerID, CreatedAt: at}
	}
	created := at
	r.TokenHash = tokenHash
	r.TokenPrefix = tokenPrefix
	r.HasToken = true
	r.TokenCreatedAt = &created
	r.TokenLastUsedAt = nil
	r.TokenRevokedAt = nil
	r.UpdatedAt = at
	m.runners[runnerID] = r
	return r, had, nil
}

func (m *m1Store) RevokeRunnerToken(_ context.Context, runnerID string, at time.Time) (model.Runner, error) {
	r, ok := m.runners[runnerID]
	if !ok || r.TokenHash == "" {
		return model.Runner{}, store.ErrNotFound
	}
	revoked := at
	r.TokenHash = ""
	r.HasToken = false
	r.TokenRevokedAt = &revoked
	r.UpdatedAt = at
	m.runners[runnerID] = r
	return r, nil
}

func (m *m1Store) VerifyRunnerToken(_ context.Context, tokenHash string, at time.Time) (model.Runner, error) {
	for id, r := range m.runners {
		if r.TokenHash != "" && r.TokenHash == tokenHash && r.TokenRevokedAt == nil {
			used := at
			r.TokenLastUsedAt = &used
			m.runners[id] = r
			return r, nil
		}
	}
	return model.Runner{}, store.ErrNotFound
}

func (m *m1Store) IncrementRateLimitBucket(_ context.Context, key string, window time.Duration, now time.Time) (int, error) {
	bucket, ok := m.rateBuckets[key]
	if !ok || !bucket.windowStart.After(now.Add(-window)) {
		bucket = testRateBucket{windowStart: now, count: 1}
	} else {
		bucket.count++
	}
	bucket.updatedAt = now
	m.rateBuckets[key] = bucket
	return bucket.count, nil
}

func (m *m1Store) LoginLockRemaining(_ context.Context, keys []string, now time.Time) (time.Duration, error) {
	var remaining time.Duration
	for _, key := range keys {
		entry, ok := m.loginAttempts[key]
		if ok && entry.lockedUntil.After(now) {
			if wait := entry.lockedUntil.Sub(now); wait > remaining {
				remaining = wait
			}
		}
	}
	return remaining, nil
}

func (m *m1Store) RecordLoginFailures(_ context.Context, keys []string, maxFailures int, window, lockout time.Duration, now time.Time) (bool, time.Duration, error) {
	if maxFailures < 1 {
		maxFailures = 1
	}
	justLocked := false
	var lockFor time.Duration
	for _, key := range keys {
		entry := m.loginAttempts[key]
		if entry.lockedUntil.After(now) {
			if wait := entry.lockedUntil.Sub(now); wait > lockFor {
				lockFor = wait
			}
			continue
		}
		entry.lockedUntil = time.Time{}
		if entry.windowStart.IsZero() || now.Sub(entry.windowStart) >= window {
			entry.windowStart = now
			entry.failures = 0
		}
		entry.failures++
		if entry.failures >= maxFailures {
			entry.lockedUntil = now.Add(lockout)
			entry.failures = 0
			entry.windowStart = now
			justLocked = true
			if lockout > lockFor {
				lockFor = lockout
			}
		}
		entry.updatedAt = now
		m.loginAttempts[key] = entry
	}
	return justLocked, lockFor, nil
}

func (m *m1Store) ResetLoginAttempts(_ context.Context, keys []string) error {
	for _, key := range keys {
		delete(m.loginAttempts, key)
	}
	return nil
}

func (m *m1Store) PruneRateLimitState(_ context.Context, before time.Time) error {
	for key, bucket := range m.rateBuckets {
		if bucket.updatedAt.Before(before) {
			delete(m.rateBuckets, key)
		}
	}
	for key, entry := range m.loginAttempts {
		if entry.updatedAt.Before(before) {
			delete(m.loginAttempts, key)
		}
	}
	return nil
}

func (m *m1Store) AppendBuildLogs(_ context.Context, buildID uuid.UUID, lines []string) error {
	for _, line := range lines {
		m.logs[buildID] = append(m.logs[buildID], model.BuildLog{
			ID:        int64(len(m.logs[buildID]) + 1),
			BuildID:   buildID,
			Line:      line,
			CreatedAt: time.Unix(1000, 0),
		})
	}
	return nil
}

func (m *m1Store) ListBuildLogs(_ context.Context, buildID uuid.UUID, afterID int64, limit int) ([]model.BuildLog, error) {
	out := []model.BuildLog{}
	for _, l := range m.logs[buildID] {
		if l.ID > afterID {
			out = append(out, l)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *m1Store) InsertImageArtifact(_ context.Context, a model.ImageArtifact) (model.ImageArtifact, error) {
	a.ID = uuid.New()
	a.CreatedAt = time.Unix(1000, 0)
	m.artifacts[a.BuildID] = append(m.artifacts[a.BuildID], a)
	return a, nil
}

func (m *m1Store) ListArtifactsByBuild(_ context.Context, buildID uuid.UUID) ([]model.ImageArtifact, error) {
	return m.artifacts[buildID], nil
}

func (m *m1Store) UpdateImageArtifactAttestation(_ context.Context, a model.ImageArtifact) (model.ImageArtifact, error) {
	for buildID, list := range m.artifacts {
		for i := range list {
			if list[i].ID == a.ID {
				if a.CreatedAt.IsZero() {
					a.CreatedAt = list[i].CreatedAt
				}
				m.artifacts[buildID][i] = a
				return a, nil
			}
		}
	}
	return model.ImageArtifact{}, store.ErrNotFound
}

func (m *m1Store) GetImageArtifact(_ context.Context, artifactID uuid.UUID) (model.ImageArtifact, error) {
	for _, list := range m.artifacts {
		for _, a := range list {
			if a.ID == artifactID {
				return a, nil
			}
		}
	}
	return model.ImageArtifact{}, store.ErrNotFound
}

func (m *m1Store) InsertStateTransition(_ context.Context, t model.StateTransition) error {
	t.ID = uuid.New()
	t.CreatedAt = time.Unix(1000, 0)
	m.transitions = append(m.transitions, t)
	return nil
}

func (m *m1Store) ListStateTransitions(_ context.Context, resourceType string, resourceID uuid.UUID) ([]model.StateTransition, error) {
	out := []model.StateTransition{}
	for _, t := range m.transitions {
		if t.ResourceType == resourceType && t.ResourceID == resourceID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *m1Store) GetTarget(ctx context.Context, spaceID, targetID uuid.UUID) (model.Target, error) {
	return m.fakeStore.GetTarget(ctx, spaceID, targetID)
}

// stubProvider 是确定性的源码适配器，避免测试依赖外部 Git 服务。
type commitStatusCall struct {
	SHA, State, Context, Description, URL string
}

type stubProvider struct {
	refs          []string
	tags          []string
	commit        string
	found         bool
	snapshot      []byte
	dockerfiles   []string
	refErr        error
	approvalCount int
	approvalErr   error
	commitStatus  []commitStatusCall
}

func (p *stubProvider) PullRequestApprovalCount(context.Context, int) (int, error) {
	return p.approvalCount, p.approvalErr
}

func (p *stubProvider) SetCommitStatus(_ context.Context, sha, state, contextName, description, targetURL string) error {
	p.commitStatus = append(p.commitStatus, commitStatusCall{
		SHA: sha, State: state, Context: contextName, Description: description, URL: targetURL,
	})
	return nil
}

func (p *stubProvider) ListDockerfiles(context.Context, string) ([]string, error) {
	return p.dockerfiles, nil
}

func (p *stubProvider) ListTags(context.Context) ([]string, error) { return p.tags, nil }

func (p *stubProvider) ListRefs(context.Context) ([]string, error) { return p.refs, nil }

func (p *stubProvider) ResolveRef(_ context.Context, ref string) (string, error) {
	if p.refErr != nil {
		return "", p.refErr
	}
	if ref != "" && p.commit == "" {
		return "", source.NewError(source.CodePathNotFound, "分支不存在")
	}
	return p.commit, nil
}

func (p *stubProvider) DetectDockerfile(context.Context, string, string) (bool, error) {
	return p.found, nil
}

func (p *stubProvider) OpenSnapshot(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(string(p.snapshot))), nil
}

func (p *stubProvider) Close() error { return nil }

func newM1Server(t *testing.T, st *m1Store, provider *stubProvider) (*Server, string, uuid.UUID) {
	t.Helper()
	srv, err := New(config.Config{
		MasterKey:       []byte(strings.Repeat("k", 32)),
		SessionSecret:   []byte(strings.Repeat("s", 32)),
		SessionTTL:      time.Hour,
		CookieSecure:    false,
		RunnerToken:     testRunnerToken,
		BuildTimeout:    20 * time.Minute,
		MaxSnapshotSize: 1 << 20,
		RunnerLease:     10 * time.Minute,
	}, st, slog.New(slog.NewTextHandler(io.Discard, nil)), BuildInfo{Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.now = func() time.Time { return time.Unix(1000, 0) }
	srv.notifySync = true
	if provider != nil {
		srv.sourceFactory = func(source.Config) (source.Provider, error) { return provider, nil }
	}
	spaceID := uuid.New()
	st.spaces[spaceID] = model.Space{ID: spaceID, Type: model.SpaceTeam, Name: "Team", Slug: "team"}
	st.memberships = map[uuid.UUID]model.Membership{
		spaceID: {SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleOwner},
	}
	token := srv.sessions.Issue(st.user.ID.String(), 1000)
	return srv, token, spaceID
}

func createCredential(t *testing.T, h http.Handler, token string, spaceID uuid.UUID, body map[string]any) model.Credential {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/credentials", body, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create credential status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cred model.Credential
	if err := json.Unmarshal(rec.Body.Bytes(), &cred); err != nil {
		t.Fatal(err)
	}
	return cred
}

// TestM1BuildChain 覆盖 项目接入 → 构建触发 → Runner 领取 → 快照 → 日志 → 结果 → artifact 全链路。
func TestM1BuildChain(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main", "dev"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()

	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test-token"},
	})
	if len(gitCred.AllowedUses) != 1 || gitCred.AllowedUses[0] != "git_read" {
		t.Fatalf("default allowed_uses = %v", gitCred.AllowedUses)
	}
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "registry",
		"payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "robot-pw"},
	})

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name":                   "Demo App",
		"source_kind":            "gitlab",
		"repo_ref":               "group/app",
		"endpoint":               "https://gitlab.example.com",
		"dockerfile_path":        "Dockerfile",
		"credential_id":          gitCred.ID.String(),
		"registry_credential_id": regCred.ID.String(),
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project status = %d body=%s", rec.Code, rec.Body.String())
	}
	var projectResp struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &projectResp); err != nil {
		t.Fatal(err)
	}
	project := projectResp.Project
	if project.Status != model.ProjectReady || project.ImageRepository == "" {
		t.Fatalf("project = %+v", project)
	}

	// 构建触发：首次 201，重复请求幂等返回同一 build。
	buildBody := map[string]any{"ref": "main", "build_args": map[string]string{"VERSION": "1.0.0"}}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects/"+project.ID.String()+"/builds", buildBody, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create build status = %d body=%s", rec.Code, rec.Body.String())
	}
	var buildResp struct {
		Build model.Build `json:"build"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &buildResp); err != nil {
		t.Fatal(err)
	}
	build := buildResp.Build
	if build.Status != model.BuildQueued || build.CommitSHA != provider.commit {
		t.Fatalf("build = %+v", build)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects/"+project.ID.String()+"/builds", buildBody, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("dedupe status = %d body=%s", rec.Code, rec.Body.String())
	}
	var dedupeResp struct {
		Build        model.Build `json:"build"`
		Deduplicated bool        `json:"deduplicated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dedupeResp); err != nil {
		t.Fatal(err)
	}
	if !dedupeResp.Deduplicated || dedupeResp.Build.ID != build.ID {
		t.Fatalf("expected idempotent build, got %+v", dedupeResp)
	}

	// Runner 认证：缺少 token 返回 401。
	rec = doRequest(t, h, http.MethodPost, "/internal/v1/runner/claim", map[string]string{"runner_id": "r1"}, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("claim without token = %d", rec.Code)
	}

	claim := func() *http.Response {
		raw, _ := json.Marshal(map[string]string{"runner_id": "r1"})
		req := newRunnerRequest(t, http.MethodPost, "/internal/v1/runner/claim", raw)
		rec := newResponseRecorder()
		h.ServeHTTP(rec, req)
		return rec.Result()
	}
	resp := claim()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("claim = %d", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(body), "glpat-test-token") {
		t.Fatal("source credential must not be sent to runner")
	}
	var task map[string]any
	if err := json.Unmarshal(body, &task); err != nil {
		t.Fatal(err)
	}
	if task["registry"] != "harbor.example.com" || task["repository"] != "team/demo-app" {
		t.Fatalf("task = %v", task)
	}
	if task["strip_top_level"] != true {
		t.Fatalf("gitlab snapshot should strip top level: %v", task["strip_top_level"])
	}
	if tags, _ := task["tags"].([]any); len(tags) == 0 {
		t.Fatalf("task tags = %v", task["tags"])
	}

	// 快照下载：控制面流式转发，不落盘。
	req := newRunnerRequest(t, http.MethodGet, "/internal/v1/builds/"+build.ID.String()+"/snapshot", nil)
	recSnap := newResponseRecorder()
	h.ServeHTTP(recSnap, req)
	if recSnap.Code != http.StatusOK {
		t.Fatalf("snapshot = %d body=%s", recSnap.Code, recSnap.Body.String())
	}
	if recSnap.Body.String() != string(provider.snapshot) {
		t.Fatalf("snapshot body = %q", recSnap.Body.String())
	}
	if got := st.builds[build.ID]; got.SnapshotHash == "" || got.SnapshotBytes != int64(len(provider.snapshot)) {
		t.Fatalf("snapshot metadata = %+v", got)
	}

	// 日志上报。
	logBody, _ := json.Marshal(map[string]any{"lines": []string{"#1 building", "#2 done"}})
	req = newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/logs", logBody)
	recLog := newResponseRecorder()
	h.ServeHTTP(recLog, req)
	if recLog.Code != http.StatusNoContent {
		t.Fatalf("logs = %d body=%s", recLog.Code, recLog.Body.String())
	}

	// 阶段推进到 PUSHING。
	stageBody, _ := json.Marshal(map[string]string{"status": model.BuildPushing})
	req = newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/stage", stageBody)
	recStage := newResponseRecorder()
	h.ServeHTTP(recStage, req)
	if recStage.Code != http.StatusOK {
		t.Fatalf("stage = %d body=%s", recStage.Code, recStage.Body.String())
	}
	if st.builds[build.ID].Status != model.BuildPushing {
		t.Fatalf("build status = %s", st.builds[build.ID].Status)
	}

	// 结果回传：digest 必须合法。
	badDigest, _ := json.Marshal(map[string]any{"status": model.BuildSucceeded, "digest": "sha256:xyz"})
	req = newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/result", badDigest)
	recBad := newResponseRecorder()
	h.ServeHTTP(recBad, req)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad digest = %d", recBad.Code)
	}

	const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	// 非法 SBOM 会被拒绝，避免不合法供应链证明材料落库。
	badSBOM, _ := json.Marshal(map[string]any{
		"status":      model.BuildSucceeded,
		"digest":      digest,
		"tags":        []string{"main-0123456"},
		"registry":    "harbor.example.com",
		"repository":  "team/demo-app",
		"sbom_format": "spdx",
		"sbom":        map[string]any{"bomFormat": "SPDX"},
	})
	req = newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/result", badSBOM)
	recBadSBOM := newResponseRecorder()
	h.ServeHTTP(recBadSBOM, req)
	if recBadSBOM.Code != http.StatusBadRequest {
		t.Fatalf("bad sbom = %d body=%s", recBadSBOM.Code, recBadSBOM.Body.String())
	}
	resultBody, _ := json.Marshal(map[string]any{
		"status":      model.BuildSucceeded,
		"digest":      digest,
		"tags":        []string{"main-0123456"},
		"registry":    "harbor.example.com",
		"repository":  "team/demo-app",
		"sbom_format": "cyclonedx-json",
		"sbom": map[string]any{
			"bomFormat":   "CycloneDX",
			"specVersion": "1.5",
			"version":     1,
			"components": []map[string]string{{
				"type": "library", "name": "lodash", "version": "4.17.21", "purl": "pkg:npm/lodash@4.17.21",
			}},
		},
	})
	req = newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/result", resultBody)
	recResult := newResponseRecorder()
	h.ServeHTTP(recResult, req)
	if recResult.Code != http.StatusOK {
		t.Fatalf("result = %d body=%s", recResult.Code, recResult.Body.String())
	}
	final := st.builds[build.ID]
	if final.Status != model.BuildSucceeded || final.FinishedAt == nil {
		t.Fatalf("final build = %+v", final)
	}
	arts := st.artifacts[build.ID]
	if len(arts) != 1 || arts[0].Digest != digest || arts[0].Repository != "team/demo-app" {
		t.Fatalf("artifacts = %+v", arts)
	}
	if arts[0].AttestationAlgorithm != attestationAlgorithm || arts[0].AttestationKeyID == "" ||
		arts[0].AttestationSignature == "" || arts[0].SBOMComponentCount != 1 || arts[0].SBOMDigest == "" {
		t.Fatalf("artifact supply chain fields = %+v", arts[0])
	}

	// 构建详情：session 鉴权返回 artifact + 时间线。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/builds/"+build.ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get build = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Artifacts []model.ImageArtifact   `json:"artifacts"`
		Timeline  []model.StateTransition `json:"timeline"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Artifacts) != 1 || len(detail.Timeline) < 2 {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.Artifacts[0].AttestationStatus != attestationStatusSigned || detail.Artifacts[0].SBOMComponentCount != 1 {
		t.Fatalf("detail supply chain = %+v", detail.Artifacts[0])
	}

	// SSE：终态构建立即回放 done，支持 after 断点续传。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/builds/"+build.ID.String()+"/logs?after=1", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("sse = %d", rec.Code)
	}
	sse := rec.Body.String()
	for _, want := range []string{"event: ready", "#2 done", "event: status", "event: done"} {
		if !strings.Contains(sse, want) {
			t.Fatalf("SSE missing %q:\n%s", want, sse)
		}
	}
	if strings.Contains(sse, "#1 building") {
		t.Fatalf("after=1 should skip first log line:\n%s", sse)
	}
}

func TestM1DraftProjectRejectsBuild(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, &stubProvider{refs: []string{"main"}, commit: "abc", found: true})
	project := model.Project{
		ID:      uuid.New(),
		SpaceID: spaceID,
		Name:    "draft",
		Status:  model.ProjectDraft,
	}
	st.projects[project.ID] = project
	rec := doRequest(t, srv.Handler(), http.MethodPost,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+project.ID.String()+"/builds", map[string]any{"ref": "main"}, token)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestM1CreateProjectRejectsWrongCredentialType(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, &stubProvider{refs: []string{"main"}, commit: "abc", found: true})
	h := srv.Handler()
	cred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "registry",
		"payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "pw"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name": "x", "source_kind": "github", "repo_ref": "acme/app", "credential_id": cred.ID.String(),
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestM1CreateProjectReportsMissingDockerfile(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, &stubProvider{refs: []string{"main"}, commit: "abc", found: false})
	h := srv.Handler()
	cred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "gitlab",
		"payload": map[string]string{"token": "pat"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name": "x", "source_kind": "gitlab", "repo_ref": "group/app",
		"endpoint": "https://gitlab.example.com", "credential_id": cred.ID.String(),
	}, token)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error.Code != model.ErrNoDockerfile {
		t.Fatalf("code = %q", resp.Error.Code)
	}
	if len(st.projects) != 0 {
		t.Fatal("failed validation must not persist project")
	}
}

func TestM1BuildRejectsCredentialWithoutUse(t *testing.T) {
	st := newM1Store()
	provider := &stubProvider{refs: []string{"main"}, commit: "abc1234", found: true}
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "gitlab",
		"payload": map[string]string{"token": "pat"},
	})
	// registry 凭证只授权 kube_deploy，不应允许推送。
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":         "registry",
		"allowed_uses": []string{"registry_push"},
		"payload":      map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "pw"},
	})
	if len(regCred.AllowedUses) != 1 || regCred.AllowedUses[0] != "registry_push" {
		t.Fatalf("allowed_uses = %v", regCred.AllowedUses)
	}
	project := model.Project{
		ID:                   uuid.New(),
		SpaceID:              spaceID,
		Name:                 "demo",
		SourceKind:           model.SourceGitLab,
		RepoRef:              "group/app",
		DockerfilePath:       "Dockerfile",
		SourceCredentialID:   &gitCred.ID,
		RegistryCredentialID: &regCred.ID,
		Status:               model.ProjectReady,
	}
	st.projects[project.ID] = project
	st.sources[project.ID] = model.SourceConnection{ProjectID: project.ID, Kind: model.SourceGitLab, DefaultBranch: "main"}

	// 篡改凭证用途，模拟凭证被收回 registry_push。
	for i := range st.credentials {
		if st.credentials[i].ID == regCred.ID {
			st.credentials[i].AllowedUses = []string{"kube_deploy"}
		}
	}
	rec := doRequest(t, h, http.MethodPost,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+project.ID.String()+"/builds", map[string]any{"ref": "main"}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "CREDENTIAL_USE_NOT_ALLOWED") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestM1BuildTimeoutPrecedence(t *testing.T) {
	st := newM1Store()
	provider := &stubProvider{refs: []string{"main"}, commit: "abc1234", found: true}
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "gitlab",
		"payload": map[string]string{"token": "pat"},
	})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "registry",
		"payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "pw"},
	})
	projectTimeout := 1500
	project := model.Project{
		ID:                   uuid.New(),
		SpaceID:              spaceID,
		Name:                 "demo",
		SourceKind:           model.SourceGitLab,
		RepoRef:              "group/app",
		DockerfilePath:       "Dockerfile",
		SourceCredentialID:   &gitCred.ID,
		RegistryCredentialID: &regCred.ID,
		BuildTimeoutSeconds:  &projectTimeout,
		Status:               model.ProjectReady,
	}
	st.projects[project.ID] = project
	st.sources[project.ID] = model.SourceConnection{ProjectID: project.ID, Kind: model.SourceGitLab, DefaultBranch: "main"}

	createBuild := func(t *testing.T, body map[string]any) int {
		t.Helper()
		rec := doRequest(t, h, http.MethodPost,
			"/api/v1/spaces/"+spaceID.String()+"/projects/"+project.ID.String()+"/builds", body, token)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Build model.Build `json:"build"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		var cfg model.BuildConfig
		if err := json.Unmarshal(st.builds[resp.Build.ID].ConfigJSON, &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg.TimeoutSeconds
	}

	// 项目级超时优先于全局兜底（settings 默认 runtime.build_timeout 为 40m）。
	if got := createBuild(t, map[string]any{"ref": "main"}); got != projectTimeout {
		t.Fatalf("project timeout = %d, want %d", got, projectTimeout)
	}
	// 单次请求覆盖项目级。
	if got := createBuild(t, map[string]any{"ref": "main", "timeout_seconds": 900, "build_args": map[string]string{"A": "1"}}); got != 900 {
		t.Fatalf("request timeout = %d, want 900", got)
	}
	// 项目未设置时回退全局 40m。
	p := st.projects[project.ID]
	p.BuildTimeoutSeconds = nil
	st.projects[project.ID] = p
	if got := createBuild(t, map[string]any{"ref": "main", "build_args": map[string]string{"A": "2"}}); got != 2400 {
		t.Fatalf("global fallback = %d, want 2400", got)
	}
}

func TestM1ClaimsAreSerialized(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, &stubProvider{refs: []string{"main"}, commit: "abc1234", found: true})
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{"type": "gitlab", "payload": map[string]string{"token": "pat"}})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "registry", "payload": map[string]string{"registry": "harbor.example.com", "username": "r", "password": "p"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name": "demo", "source_kind": "gitlab", "repo_ref": "group/app", "endpoint": "https://gitlab.example.com",
		"credential_id": gitCred.ID.String(), "registry_credential_id": regCred.ID.String(),
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("project = %d", rec.Code)
	}
	var pr struct {
		Project model.Project `json:"project"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pr)
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects/"+pr.Project.ID.String()+"/builds", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("build = %d body=%s", rec.Code, rec.Body.String())
	}

	claim := func() int {
		raw, _ := json.Marshal(map[string]string{"runner_id": "r1"})
		req := newRunnerRequest(t, http.MethodPost, "/internal/v1/runner/claim", raw)
		rec := newResponseRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := claim(); code != http.StatusOK {
		t.Fatalf("first claim = %d", code)
	}
	if code := claim(); code != http.StatusNoContent {
		t.Fatalf("second claim = %d, want 204", code)
	}
}

func TestM1CredentialAllowedUses(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/credentials", map[string]any{
		"type":    "build_secret",
		"payload": map[string]string{"value": "npm-token-value"},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("build_secret status = %d body=%s", rec.Code, rec.Body.String())
	}
	var cred model.Credential
	if err := json.Unmarshal(rec.Body.Bytes(), &cred); err != nil {
		t.Fatal(err)
	}
	if len(cred.AllowedUses) != 1 || cred.AllowedUses[0] != "build_secret" {
		t.Fatalf("allowed_uses = %v", cred.AllowedUses)
	}
	if strings.Contains(rec.Body.String(), "npm-token-value") {
		t.Fatal("credential response must not contain plaintext")
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/credentials", map[string]any{
		"type":         "registry",
		"allowed_uses": []string{"git_read"},
		"payload":      map[string]string{"registry": "harbor.example.com", "username": "u", "password": "p"},
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid allowed_uses status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/credentials", map[string]any{
		"type":    "build_secret",
		"payload": map[string]string{"value": ""},
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty build_secret value status = %d", rec.Code)
	}
}

func TestBuildTags(t *testing.T) {
	tags := buildTags("feature/login", "0123456789abcdef")
	if len(tags) != 2 || tags[0] != "feature-login-0123456" || tags[1] != "0123456" {
		t.Fatalf("tags = %v", tags)
	}
	if got := buildTags("main", "short"); got[1] != "short" {
		t.Fatalf("tags = %v", got)
	}
}

func TestNormalizeBuildTags(t *testing.T) {
	if got, err := normalizeBuildTags(nil); err != nil || got != nil {
		t.Fatalf("empty tags = %v err=%v", got, err)
	}
	got, err := normalizeBuildTags([]string{" v0.1.44 ", "v0.1.44", "latest"})
	if err != nil || len(got) != 2 || got[0] != "v0.1.44" || got[1] != "latest" {
		t.Fatalf("normalized tags = %v err=%v", got, err)
	}
	for _, bad := range []string{"v1:2", "bad tag", ".hidden", "-dash", "a/b"} {
		if _, err := normalizeBuildTags([]string{bad}); err == nil {
			t.Fatalf("bad tag %q accepted", bad)
		}
	}
	tooMany := make([]string, maxBuildTags+1)
	for i := range tooMany {
		tooMany[i] = "tag" + strconv.Itoa(i)
	}
	if _, err := normalizeBuildTags(tooMany); err == nil {
		t.Fatal("too many tags accepted")
	}
}

func TestSlugifyAndRepoValidation(t *testing.T) {
	if got := slugify("Demo App!"); got != "demo-app" {
		t.Fatalf("slugify = %q", got)
	}
	if got := slugify("***"); got != "app" {
		t.Fatalf("slugify fallback = %q", got)
	}
	if !validImageRepository("team/demo-app") {
		t.Fatal("valid repo rejected")
	}
	if validImageRepository("Team/Demo") || validImageRepository("team/../x") {
		t.Fatal("invalid repo accepted")
	}
	if _, ok := safeDockerfilePath("../Dockerfile"); ok {
		t.Fatal("traversal dockerfile path accepted")
	}
}

// newRunnerRequest 构造带 Runner 认证头的请求。
func newRunnerRequest(t *testing.T, method, path string, body []byte) *http.Request {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("X-Runner-Token", testRunnerToken)
	req.Header.Set("X-Runner-Id", "r1")
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func newResponseRecorder() *httptest.ResponseRecorder {
	return httptest.NewRecorder()
}

func TestArtifactImageRefIncludesRegistry(t *testing.T) {
	artifact := model.ImageArtifact{Registry: "ccr.ccs.tencentyun.com", Repository: "skhaon/app"}
	if got := artifactImageRef(artifact); got != "ccr.ccs.tencentyun.com/skhaon/app" {
		t.Fatalf("image ref = %q", got)
	}
	artifact.Repository = "ccr.ccs.tencentyun.com/skhaon/app"
	if got := artifactImageRef(artifact); got != artifact.Repository {
		t.Fatalf("already prefixed = %q", got)
	}
	artifact.Registry = ""
	if got := artifactImageRef(artifact); got != "ccr.ccs.tencentyun.com/skhaon/app" {
		t.Fatalf("empty registry = %q", got)
	}
}
