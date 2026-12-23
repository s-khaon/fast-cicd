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
	spaces      map[uuid.UUID]model.Space
	projects    map[uuid.UUID]model.Project
	sources     map[uuid.UUID]model.SourceConnection
	builds      map[uuid.UUID]model.Build
	logs        map[uuid.UUID][]model.BuildLog
	artifacts   map[uuid.UUID][]model.ImageArtifact
	transitions []model.StateTransition
}

func newM1Store() *m1Store {
	return &m1Store{
		fakeStore: newFakeStore(),
		spaces:    map[uuid.UUID]model.Space{},
		projects:  map[uuid.UUID]model.Project{},
		sources:   map[uuid.UUID]model.SourceConnection{},
		builds:    map[uuid.UUID]model.Build{},
		logs:      map[uuid.UUID][]model.BuildLog{},
		artifacts: map[uuid.UUID][]model.ImageArtifact{},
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

func (m *m1Store) ListProjects(_ context.Context, spaceID uuid.UUID) ([]model.Project, error) {
	out := []model.Project{}
	for _, p := range m.projects {
		if p.SpaceID == spaceID {
			out = append(out, p)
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

func (m *m1Store) UpdateProjectConfig(_ context.Context, spaceID, projectID uuid.UUID, name, dockerfilePath, imageRepo string, targetID, registryCredentialID *uuid.UUID, buildTimeoutSeconds *int, autoDeployEnabled bool, autoDeployRefs []string, defaultBranch, status string, validatedAt *time.Time, window model.ProjectDeployWindow) (model.Project, error) {
	p, ok := m.projects[projectID]
	if !ok || p.SpaceID != spaceID {
		return model.Project{}, store.ErrNotFound
	}
	p.Name = name
	p.DockerfilePath = dockerfilePath
	p.ImageRepository = imageRepo
	p.TargetID = targetID
	p.RegistryCredentialID = registryCredentialID
	p.BuildTimeoutSeconds = buildTimeoutSeconds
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

func (m *m1Store) GetTarget(_ context.Context, spaceID, targetID uuid.UUID) (model.Target, error) {
	return model.Target{}, store.ErrNotFound
}

// stubProvider 是确定性的源码适配器，避免测试依赖外部 Git 服务。
type stubProvider struct {
	refs        []string
	tags        []string
	commit      string
	found       bool
	snapshot    []byte
	dockerfiles []string
	refErr      error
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
	resultBody, _ := json.Marshal(map[string]any{
		"status":     model.BuildSucceeded,
		"digest":     digest,
		"tags":       []string{"main-0123456"},
		"registry":   "harbor.example.com",
		"repository": "team/demo-app",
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
