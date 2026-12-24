// SPDX-License-Identifier: Apache-2.0

package api

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/ai"
	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// m2Store 在 m1Store 之上补齐 AppSpec / DeployPlan 的内存实现。
type m2Store struct {
	*m1Store
	targets            map[uuid.UUID]model.Target
	specs              map[uuid.UUID]model.DeploymentSpec
	plans              map[string]model.DeployPlan
	order              []string
	deployments        map[uuid.UUID]model.Deployment
	deploymentEvents   map[uuid.UUID][]model.DeploymentEvent
	autoDeploys        map[uuid.UUID]model.AutoDeployAttempt
	autoPromoteClaimed map[uuid.UUID]bool
	eventSeq           int64
	createDeployErr    error
}

func newM2Store() *m2Store {
	return &m2Store{
		m1Store:            newM1Store(),
		targets:            map[uuid.UUID]model.Target{},
		specs:              map[uuid.UUID]model.DeploymentSpec{},
		plans:              map[string]model.DeployPlan{},
		deployments:        map[uuid.UUID]model.Deployment{},
		deploymentEvents:   map[uuid.UUID][]model.DeploymentEvent{},
		autoDeploys:        map[uuid.UUID]model.AutoDeployAttempt{},
		autoPromoteClaimed: map[uuid.UUID]bool{},
	}
}

func (m *m2Store) GetTarget(_ context.Context, spaceID, targetID uuid.UUID) (model.Target, error) {
	t, ok := m.targets[targetID]
	if !ok || t.SpaceID != spaceID {
		return model.Target{}, store.ErrNotFound
	}
	return t, nil
}

func (m *m2Store) CreateDeploymentSpec(_ context.Context, spec model.DeploymentSpec) (model.DeploymentSpec, error) {
	for _, existing := range m.specs {
		if existing.ProjectID == spec.ProjectID && existing.Revision == spec.Revision {
			return model.DeploymentSpec{}, store.ErrConflict
		}
	}
	spec.ID = uuid.New()
	spec.CreatedAt = time.Unix(1000, 0)
	spec.UpdatedAt = spec.CreatedAt
	m.specs[spec.ID] = spec
	return spec, nil
}

func (m *m2Store) GetDeploymentSpec(_ context.Context, specID uuid.UUID) (model.DeploymentSpec, error) {
	spec, ok := m.specs[specID]
	if !ok {
		return model.DeploymentSpec{}, store.ErrNotFound
	}
	return spec, nil
}

func (m *m2Store) LatestDeploymentSpec(_ context.Context, projectID uuid.UUID) (model.DeploymentSpec, error) {
	var latest model.DeploymentSpec
	found := false
	for _, spec := range m.specs {
		if spec.ProjectID != projectID {
			continue
		}
		if !found || spec.Revision > latest.Revision {
			latest = spec
			found = true
		}
	}
	if !found {
		return model.DeploymentSpec{}, store.ErrNotFound
	}
	return latest, nil
}

func (m *m2Store) UpdateDeploymentSpec(_ context.Context, spec model.DeploymentSpec) (model.DeploymentSpec, error) {
	if _, ok := m.specs[spec.ID]; !ok {
		return model.DeploymentSpec{}, store.ErrNotFound
	}
	spec.UpdatedAt = time.Unix(1000, 0)
	m.specs[spec.ID] = spec
	return spec, nil
}

func (m *m2Store) SupersedeOpenSpecs(_ context.Context, projectID, keepID uuid.UUID) ([]uuid.UUID, error) {
	out := []uuid.UUID{}
	for id, spec := range m.specs {
		if spec.ProjectID != projectID || id == keepID {
			continue
		}
		switch spec.Status {
		case model.SpecDraft, model.SpecNeedsInput, model.SpecPendingConfirm, model.SpecConfirmed:
			spec.Status = model.SpecSuperseded
			m.specs[id] = spec
			out = append(out, id)
		}
	}
	return out, nil
}

func (m *m2Store) CreateDeployPlan(_ context.Context, plan model.DeployPlan) (model.DeployPlan, error) {
	if _, exists := m.plans[plan.PlanHash]; exists {
		return model.DeployPlan{}, store.ErrConflict
	}
	plan.ID = uuid.New()
	plan.CreatedAt = time.Unix(1000, 0)
	m.plans[plan.PlanHash] = plan
	m.order = append(m.order, plan.PlanHash)
	return plan, nil
}

func (m *m2Store) GetDeployPlanByHash(_ context.Context, hash string) (model.DeployPlan, error) {
	plan, ok := m.plans[hash]
	if !ok {
		return model.DeployPlan{}, store.ErrNotFound
	}
	return plan, nil
}

func (m *m2Store) GetLatestPlanForProject(_ context.Context, projectID, targetID uuid.UUID, namespace string) (model.DeployPlan, error) {
	for i := len(m.order) - 1; i >= 0; i-- {
		plan := m.plans[m.order[i]]
		spec, ok := m.specs[plan.SpecID]
		if !ok || spec.ProjectID != projectID || plan.TargetID != targetID || plan.Namespace != namespace {
			continue
		}
		return plan, nil
	}
	return model.DeployPlan{}, store.ErrNotFound
}

func (m *m2Store) InvalidateOpenPlansForSpec(_ context.Context, specID uuid.UUID, reason string) (int, error) {
	count := 0
	for hash, plan := range m.plans {
		if plan.SpecID != specID || plan.InvalidatedAt != nil || plan.UsedAt != nil {
			continue
		}
		now := time.Unix(1000, 0)
		plan.InvalidatedAt = &now
		plan.InvalidatedReason = reason
		m.plans[hash] = plan
		count++
	}
	return count, nil
}

func (m *m2Store) ListPlanHosts(_ context.Context, spaceID, targetID uuid.UUID, namespace string, excludeProjectID uuid.UUID) ([]string, error) {
	hosts := []string{}
	for _, plan := range m.plans {
		spec, ok := m.specs[plan.SpecID]
		if !ok || spec.ProjectID == excludeProjectID {
			continue
		}
		if plan.SpaceID != spaceID || plan.TargetID != targetID || plan.Namespace != namespace ||
			plan.IngressHost == "" || plan.InvalidatedAt != nil {
			continue
		}
		hosts = append(hosts, plan.IngressHost)
	}
	sort.Strings(hosts)
	return hosts, nil
}

func (m *m2Store) GetImageArtifact(_ context.Context, artifactID uuid.UUID) (model.ImageArtifact, error) {
	for _, list := range m.artifacts {
		for _, artifact := range list {
			if artifact.ID == artifactID {
				return artifact, nil
			}
		}
	}
	return model.ImageArtifact{}, store.ErrNotFound
}

func (m *m2Store) LatestSucceededBuild(_ context.Context, projectID uuid.UUID) (model.Build, error) {
	var latest model.Build
	found := false
	previewBuilds := map[uuid.UUID]bool{}
	for _, preview := range m.previews {
		if preview.BuildID != nil {
			previewBuilds[*preview.BuildID] = true
		}
	}
	for _, build := range m.builds {
		if build.ProjectID != projectID || build.Status != model.BuildSucceeded || previewBuilds[build.ID] {
			continue
		}
		if !found || build.CreatedAt.After(latest.CreatedAt) {
			latest = build
			found = true
		}
	}
	if !found {
		return model.Build{}, store.ErrNotFound
	}
	return latest, nil
}

// failingAI 模拟不可用的云端 Provider。
type failingAI struct{}

func (f *failingAI) Name() string  { return "failing-cloud" }
func (f *failingAI) Model() string { return "unavailable-1" }
func (f *failingAI) Complete(context.Context, ai.Request) (ai.Response, error) {
	return ai.Response{}, ai.NewError(ai.CodeTimeout, "AI 服务超时")
}

func tarGzFiles(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		body := files[name]
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type seededProject struct {
	project  model.Project
	target   model.Target
	build    model.Build
	artifact model.ImageArtifact
}

func seedM2Project(t *testing.T, st *m2Store, spaceID uuid.UUID, files map[string]string, baseDomain string) seededProject {
	t.Helper()
	target := model.Target{
		ID:           uuid.New(),
		SpaceID:      spaceID,
		Name:         "dev",
		Namespace:    "app-a",
		IngressClass: "traefik",
		BaseDomain:   baseDomain,
		Status:       model.TargetVerified,
	}
	st.targets[target.ID] = target

	project := model.Project{
		ID:             uuid.New(),
		SpaceID:        spaceID,
		Name:           "Web App",
		SourceKind:     model.SourceGitLab,
		RepoRef:        "group/web",
		DockerfilePath: "Dockerfile",
		TargetID:       &target.ID,
		Status:         model.ProjectReady,
	}
	st.projects[project.ID] = project
	st.sources[project.ID] = model.SourceConnection{
		ID:            uuid.New(),
		ProjectID:     project.ID,
		Kind:          model.SourceGitLab,
		Endpoint:      "https://gitlab.example.com",
		DefaultBranch: "main",
	}

	build := model.Build{
		ID:        uuid.New(),
		SpaceID:   spaceID,
		ProjectID: project.ID,
		CommitSHA: "0123456789abcdef0123456789abcdef01234567",
		Status:    model.BuildSucceeded,
		CreatedAt: time.Unix(900, 0),
		UpdatedAt: time.Unix(900, 0),
	}
	st.builds[build.ID] = build
	artifact := model.ImageArtifact{
		ID:         uuid.New(),
		BuildID:    build.ID,
		Registry:   "harbor.example.com",
		Repository: "team/web",
		Tag:        "main-0123456",
		Tags:       []string{"main-0123456"},
		Digest:     "sha256:" + strings.Repeat("a", 64),
	}
	st.artifacts[build.ID] = []model.ImageArtifact{artifact}
	return seededProject{project: project, target: target, build: build, artifact: artifact}
}

func newM2Server(t *testing.T, st *m2Store, files map[string]string) (*Server, string, uuid.UUID, seededProject) {
	t.Helper()
	provider := &stubProvider{
		refs:     []string{"main"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: tarGzFiles(t, files),
	}
	srv, token, spaceID := newM1Server(t, st.m1Store, provider)
	seeded := seedM2Project(t, st, spaceID, files, "")
	// M2 方法由 m2Store 实现，测试里直接替换 Server 的 store。
	srv.store = st

	credID := uuid.New()
	encrypted, err := srv.enc.Encrypt([]byte(`{"token":"glpat-test"}`), credentialAAD(spaceID, credID))
	if err != nil {
		t.Fatal(err)
	}
	st.credentials = append(st.credentials, model.Credential{
		ID:          credID,
		SpaceID:     spaceID,
		OwnerUserID: st.user.ID,
		Visibility:  "space",
		Type:        model.CredentialGitLab,
		AllowedUses: []string{"git_read"},
		PayloadEnc:  encrypted,
		Fingerprint: "sha256:test",
	})
	seeded.project.SourceCredentialID = &credID
	st.projects[seeded.project.ID] = seeded.project
	return srv, token, spaceID, seeded
}

type generateResponse struct {
	Spec        model.DeploymentSpec     `json:"spec"`
	Validation  appspec.ValidationResult `json:"validation"`
	Evidence    appspec.Evidence         `json:"evidence"`
	FillRate    float64                  `json:"fill_rate"`
	ClusterSync *appspec.ClusterSync     `json:"cluster_sync"`
	AI          struct {
		Mode          string   `json:"mode"`
		Provider      string   `json:"provider"`
		Model         string   `json:"model"`
		Configured    bool     `json:"configured"`
		Used          bool     `json:"used"`
		Fallback      bool     `json:"fallback"`
		AdoptedFields []string `json:"adopted_fields"`
	} `json:"ai"`
}

type confirmResponse struct {
	Plan     model.DeployPlan     `json:"plan"`
	Spec     model.DeploymentSpec `json:"spec"`
	Manifest string               `json:"manifest"`
	Diff     string               `json:"diff"`
	State    appspec.PlanState    `json:"state"`
}

func generateSpec(t *testing.T, h http.Handler, token string, spaceID, projectID uuid.UUID, body map[string]any) generateResponse {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+projectID.String()+"/specs/generate", body, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("generate status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp generateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestM2SpecGenerateConfirmInvalidate(t *testing.T) {
	st := newM2Store()
	files := map[string]string{
		"Dockerfile":   "FROM node:20\nEXPOSE 3000\n",
		"package.json": `{"name":"web"}`,
		".env.example": "LOG_LEVEL=info\n",
	}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	h := srv.Handler()

	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	if generated.Spec.Status != model.SpecPendingConfirm {
		t.Fatalf("status = %s issues=%+v", generated.Spec.Status, generated.Validation.Issues)
	}
	if generated.FillRate < 0.8 {
		t.Fatalf("fill rate = %.2f", generated.FillRate)
	}
	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Image.Digest != seeded.artifact.Digest || spec.Ports[0].ContainerPort != 3000 {
		t.Fatalf("spec = %+v", spec)
	}
	meta, ok := generated.Evidence.Get("ports[0].container_port")
	if !ok || !strings.Contains(meta.Source, "Dockerfile:2") {
		t.Fatalf("evidence = %+v", meta)
	}

	rec := doRequest(t, h, http.MethodGet, "/api/v1/specs/"+generated.Spec.ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get spec = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	if len(confirmed.Plan.PlanHash) != 64 || !confirmed.State.Usable {
		t.Fatalf("plan = %+v state=%+v", confirmed.Plan, confirmed.State)
	}
	for _, want := range []string{"kind: Deployment", "kind: Service", "namespace: app-a", "image: harbor.example.com/team/web@" + seeded.artifact.Digest} {
		if !strings.Contains(confirmed.Manifest, want) {
			t.Fatalf("manifest missing %q:\n%s", want, confirmed.Manifest)
		}
	}
	if confirmed.Diff == "" {
		t.Fatal("first plan diff should show additions")
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/plans/"+confirmed.Plan.PlanHash, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get plan = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/plans/"+confirmed.Plan.PlanHash+"/manifest", nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "kind: Deployment") {
		t.Fatalf("manifest endpoint = %d body=%s", rec.Code, rec.Body.String())
	}

	// PATCH 字段改动必须使旧 plan 立即失效。
	spec.Replicas = 3
	rec = doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(),
		map[string]any{"app_spec": spec}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d body=%s", rec.Code, rec.Body.String())
	}
	var patched struct {
		Spec       model.DeploymentSpec     `json:"spec"`
		Validation appspec.ValidationResult `json:"validation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Spec.Status != model.SpecPendingConfirm {
		t.Fatalf("patched status = %s issues=%+v", patched.Spec.Status, patched.Validation.Issues)
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/plans/"+confirmed.Plan.PlanHash, nil, token)
	var planView struct {
		State appspec.PlanState `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &planView); err != nil {
		t.Fatal(err)
	}
	if planView.State.Usable || !planView.State.Invalidated {
		t.Fatalf("plan state = %+v", planView.State)
	}

	// 重新确认生成新 plan，旧 plan 仍然不可用。
	if patched.Spec.ID == generated.Spec.ID {
		t.Fatal("editing a confirmed spec must create a new revision")
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+patched.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("reconfirm = %d body=%s", rec.Code, rec.Body.String())
	}
	var reconfirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reconfirmed); err != nil {
		t.Fatal(err)
	}
	if reconfirmed.Plan.PlanHash == confirmed.Plan.PlanHash {
		t.Fatal("field change must produce a new plan hash")
	}
	if !strings.Contains(reconfirmed.Manifest, "replicas: 3") {
		t.Fatalf("manifest replicas not updated:\n%s", reconfirmed.Manifest)
	}
}

func TestM2LowConfidenceBlocksConfirm(t *testing.T) {
	st := newM2Store()
	files := map[string]string{
		"Dockerfile":   "FROM node:20\nEXPOSE 3000\n",
		".env.example": "LOG_LEVEL=info\n",
	}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	// 重新 seed 一个带 base domain 的 target。
	seeded.target.BaseDomain = "apps.example.com"
	st.targets[seeded.target.ID] = seeded.target
	h := srv.Handler()

	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	if generated.Spec.Status != model.SpecNeedsInput {
		t.Fatalf("status = %s issues=%+v", generated.Spec.Status, generated.Validation.Issues)
	}
	rec := doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("confirm should be blocked, got %d body=%s", rec.Code, rec.Body.String())
	}

	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	spec.Ingress.Host = "web.apps.example.com"
	rec = doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(),
		map[string]any{"app_spec": spec}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d body=%s", rec.Code, rec.Body.String())
	}
	var patched struct {
		Spec       model.DeploymentSpec     `json:"spec"`
		Validation appspec.ValidationResult `json:"validation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Spec.Status != model.SpecPendingConfirm {
		t.Fatalf("status = %s issues=%+v", patched.Spec.Status, patched.Validation.Issues)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm after edit = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestM2SemanticInterceptionAPI(t *testing.T) {
	st := newM2Store()
	files := map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}

	// 端口不在 EXPOSE。
	spec.Ports[0].ContainerPort = 9999
	spec.Ports[0].ServicePort = 9999
	spec.Probes.Readiness.Port = 9999
	rec := doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(),
		map[string]any{"app_spec": spec}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d body=%s", rec.Code, rec.Body.String())
	}
	var patched struct {
		Spec       model.DeploymentSpec     `json:"spec"`
		Validation appspec.ValidationResult `json:"validation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Spec.Status != model.SpecNeedsInput {
		t.Fatalf("status = %s", patched.Spec.Status)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "PORT_NOT_EXPOSED") {
		t.Fatalf("confirm = %d body=%s", rec.Code, rec.Body.String())
	}

	// 危险字段通过未知字段直接拒绝。
	bad := map[string]any{
		"schema_version":  "v1",
		"app":             map[string]string{"name": "web"},
		"image":           map[string]string{"repository": "team/web", "digest": seeded.artifact.Digest},
		"replicas":        1,
		"ports":           []any{map[string]any{"name": "http", "container_port": 3000, "service_port": 3000}},
		"resources":       map[string]any{"requests": map[string]string{"cpu": "100m", "memory": "128Mi"}, "limits": map[string]string{"cpu": "500m", "memory": "512Mi"}},
		"probes":          map[string]any{"readiness": map[string]any{"path": "/healthz", "port": 3000}},
		"ingress":         map[string]any{"enabled": false, "tls": false},
		"strategy":        map[string]any{"type": "RollingUpdate"},
		"securityContext": map[string]any{"privileged": true},
	}
	rec = doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(),
		map[string]any{"app_spec": bad}, token)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "FORBIDDEN_FIELD") {
		t.Fatalf("forbidden field patch = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestM2AIFallbackKeepsRuleResult(t *testing.T) {
	st := newM2Store()
	files := map[string]string{
		"Dockerfile": "FROM node:20\n",
	}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	srv.aiProvider = &failingAI{}
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	if !generated.AI.Fallback {
		t.Fatalf("ai fallback = false, response=%+v", generated.AI)
	}
	if generated.Spec.Status != model.SpecNeedsInput {
		t.Fatalf("status = %s", generated.Spec.Status)
	}
	found := false
	for _, warning := range generated.Evidence.Warnings {
		if strings.Contains(warning, "AI_TIMEOUT") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %v", generated.Evidence.Warnings)
	}
}

func TestM2PlanForgedAndExpired(t *testing.T) {
	st := newM2Store()
	files := map[string]string{"Dockerfile": "FROM node:20\nEXPOSE 3000\n"}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})

	// 伪造 plan hash：不存在即 404。
	forged := strings.Repeat("f", 64)
	rec := doRequest(t, h, http.MethodGet, "/api/v1/plans/"+forged, nil, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("forged plan = %d", rec.Code)
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	// 将 plan 改为已过期，GET 必须明确标记不可用。
	plan := st.plans[confirmed.Plan.PlanHash]
	plan.ExpiresAt = time.Unix(999, 0)
	st.plans[confirmed.Plan.PlanHash] = plan
	rec = doRequest(t, h, http.MethodGet, "/api/v1/plans/"+confirmed.Plan.PlanHash, nil, token)
	var view struct {
		State appspec.PlanState `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.State.Expired || view.State.Usable {
		t.Fatalf("expired state = %+v", view.State)
	}
}

func TestM2CrossSpaceSpecHidden(t *testing.T) {
	st := newM2Store()
	files := map[string]string{"Dockerfile": "FROM node:20\nEXPOSE 3000\n"}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})

	// 把当前用户从原空间移除，模拟越权访问。
	otherSpace := uuid.New()
	st.memberships = map[uuid.UUID]model.Membership{
		otherSpace: {SpaceID: otherSpace, UserID: st.user.ID, Role: model.RoleOwner},
	}
	rec := doRequest(t, h, http.MethodGet, "/api/v1/specs/"+generated.Spec.ID.String(), nil, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-space get = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-space confirm = %d", rec.Code)
	}
}
