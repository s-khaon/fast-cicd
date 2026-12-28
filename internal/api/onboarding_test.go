// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (f *fakeStore) ListProjects(_ context.Context, spaceID uuid.UUID) ([]model.Project, error) {
	if f.projectsList != nil {
		out := make([]model.Project, 0, len(f.projectsList))
		for _, p := range f.projectsList {
			if p.SpaceID == spaceID {
				out = append(out, p)
			}
		}
		return out, nil
	}
	return []model.Project{}, nil
}

func (f *fakeStore) ListBuildsByProject(context.Context, uuid.UUID, int) ([]model.Build, error) {
	return []model.Build{}, nil
}

func (f *fakeStore) ListDeploymentsByProject(context.Context, uuid.UUID, int) ([]model.Deployment, error) {
	return []model.Deployment{}, nil
}

func (f *fakeStore) GetOnboardingState(_ context.Context, spaceID, userID uuid.UUID) (model.OnboardingState, error) {
	if state, ok := f.onboarding[spaceID.String()+":"+userID.String()]; ok {
		return state, nil
	}
	return model.OnboardingState{}, store.ErrNotFound
}

func (f *fakeStore) UpsertOnboardingState(_ context.Context, state model.OnboardingState) (model.OnboardingState, error) {
	if f.onboarding == nil {
		f.onboarding = map[string]model.OnboardingState{}
	}
	state.UpdatedAt = time.Unix(1000, 0)
	f.onboarding[state.SpaceID.String()+":"+state.UserID.String()] = state
	return state, nil
}

func (f *fakeStore) ResetDemoProject(context.Context, uuid.UUID, uuid.UUID) error { return nil }
func (f *fakeStore) DeleteDemoProject(context.Context, uuid.UUID, uuid.UUID) error {
	return nil
}

func TestOnboardingSkipAndResume(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)

	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/onboarding", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET onboarding status = %d body=%s", rec.Code, rec.Body.String())
	}
	var view onboardingView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Total != 4 || view.DoneCount != 0 || view.NextStep != "source" {
		t.Fatalf("unexpected initial onboarding: %+v", view)
	}

	rec = doRequest(t, srv.Handler(), http.MethodPatch, "/api/v1/spaces/"+spaceA.String()+"/onboarding", map[string]string{"action": "skip"}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH skip status = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.SkippedAt == nil {
		t.Fatal("skipped_at should be set")
	}

	rec = doRequest(t, srv.Handler(), http.MethodPatch, "/api/v1/spaces/"+spaceA.String()+"/onboarding", map[string]string{"action": "resume"}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH resume status = %d body=%s", rec.Code, rec.Body.String())
	}
	view = onboardingView{}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.SkippedAt != nil {
		t.Fatal("skipped_at should be cleared")
	}
}

func TestGenerateSSHKeyDoesNotEchoPrivateKey(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/ssh-key",
		map[string]string{"visibility": "shared", "username": "git"}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("ssh-key status = %d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["public_key"] == nil || body["public_key"] == "" {
		t.Fatal("public_key missing")
	}
	raw := rec.Body.String()
	if json.Valid([]byte(raw)) && (contains(raw, "private_key") || contains(raw, "BEGIN PRIVATE KEY")) {
		t.Fatal("response must not include private key material")
	}
	if len(fs.credentials) != 1 || fs.credentials[0].Type != model.CredentialSSH || fs.credentials[0].Visibility != "space" {
		t.Fatalf("unexpected credential: %+v", fs.credentials)
	}
}

func contains(haystack, needle string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// TestDemoProjectBuildChain 验证示例项目无需源码凭证即可创建并触发构建；
// Runner 的实际构建仍由 M1 fake runner 链路覆盖，不伪造成功结果。
func TestDemoProjectBuildChain(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()

	createCredential(t, h, token, spaceID, map[string]any{
		"type":       "registry",
		"visibility": "space",
		"payload":    map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "secret"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/demo-projects",
		map[string]string{"template": "demo-node"}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create demo status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Project.SourceKind != model.SourceDemo || created.Project.SourceCredentialID != nil {
		t.Fatalf("unexpected demo project: %+v", created.Project)
	}

	rec = doRequest(t, h, http.MethodPost,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+created.Project.ID.String()+"/builds",
		map[string]any{"ref": "main", "build_args": map[string]string{}}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("demo build status = %d body=%s", rec.Code, rec.Body.String())
	}
	var buildBody struct {
		Build model.Build `json:"build"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &buildBody); err != nil {
		t.Fatal(err)
	}
	if buildBody.Build.Status != model.BuildQueued {
		t.Fatalf("build should be queued, got %s", buildBody.Build.Status)
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceID.String()+"/onboarding", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("onboarding status = %d body=%s", rec.Code, rec.Body.String())
	}
	var view onboardingView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Steps[0].Done || !view.Steps[1].Done {
		t.Fatalf("demo should complete source/project steps: %+v", view.Steps)
	}
}
