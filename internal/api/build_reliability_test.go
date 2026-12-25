// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestProjectMaxConcurrentBuildsUpdateAndValidation(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()

	projectID := uuid.New()
	st.projects[projectID] = model.Project{
		ID: projectID, SpaceID: spaceID, Name: "conc", AppName: "conc",
		SourceKind: model.SourceGitLab, RepoRef: "group/app", DockerfilePath: "Dockerfile",
		Status: model.ProjectReady, AutoDeployRefs: []string{}, WebhookRefs: []string{},
	}
	st.sources[projectID] = model.SourceConnection{
		ID: uuid.New(), ProjectID: projectID, Kind: model.SourceGitLab,
		Endpoint: "https://gitlab.example.com", Path: "group/app", DefaultBranch: "main",
	}
	path := "/api/v1/spaces/" + spaceID.String() + "/projects/" + projectID.String()

	rec := doRequest(t, h, http.MethodPatch, path, map[string]any{"max_concurrent_builds": 3}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("update max_concurrent_builds = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Project.MaxConcurrentBuilds != 3 {
		t.Fatalf("max_concurrent_builds = %d, want 3", resp.Project.MaxConcurrentBuilds)
	}
	if got := st.projects[projectID].MaxConcurrentBuilds; got != 3 {
		t.Fatalf("stored max_concurrent_builds = %d, want 3", got)
	}

	// 未提交该字段时保持原值。
	rec = doRequest(t, h, http.MethodPatch, path, map[string]any{"name": "renamed"}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rename = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := st.projects[projectID].MaxConcurrentBuilds; got != 3 {
		t.Fatalf("max_concurrent_builds changed after unrelated patch: %d", got)
	}

	for _, invalid := range []int{-1, 21} {
		rec = doRequest(t, h, http.MethodPatch, path, map[string]any{"max_concurrent_builds": invalid}, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid max_concurrent_builds=%d status = %d body=%s", invalid, rec.Code, rec.Body.String())
		}
	}
}

func TestRunnerLateResultForRequeuedBuildConflict(t *testing.T) {
	st := newM1Store()
	srv, _, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()

	build := model.Build{
		ID: uuid.New(), SpaceID: spaceID, ProjectID: uuid.New(),
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", Ref: "main",
		Status: model.BuildQueued, ConfigJSON: json.RawMessage(`{}`), ClaimCount: 1,
		CreatedAt: time.Unix(1000, 0), UpdatedAt: time.Unix(1000, 0),
	}
	st.builds[build.ID] = build

	raw, _ := json.Marshal(map[string]any{
		"runner_id": "runner-old", "status": model.BuildSucceeded, "error_code": "",
		"digest": "sha256:" + "abc", "tags": []string{"main-0000000"},
		"registry": "harbor.example.com", "repository": "team/web",
	})
	req := newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/result", raw)
	rec := newResponseRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("late result status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := st.builds[build.ID].Status; got != model.BuildQueued {
		t.Fatalf("build status = %s, want QUEUED", got)
	}
}
