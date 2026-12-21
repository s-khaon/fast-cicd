// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

// 项目创建与构建快照都必须拒绝未授权的源码地址，Runner 无法绕过控制面校验。
func TestProjectCreateRejectsUnauthorizedSourceAddress(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test"},
	})

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name":            "SSRF",
		"source_kind":     "gitlab",
		"repo_ref":        "group/app",
		"endpoint":        "http://169.254.169.254",
		"credential_id":   gitCred.ID.String(),
		"dockerfile_path": "Dockerfile",
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error.Code != "OUTBOUND_DENIED" {
		t.Fatalf("code = %q, want OUTBOUND_DENIED", resp.Error.Code)
	}
}

func TestBuildSnapshotRejectsUnauthorizedSourceAddress(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test"},
	})

	cfg := model.BuildConfig{
		SourceKind:         model.SourceGitLab,
		Endpoint:           "https://169.254.169.254",
		RepoRef:            "group/app",
		CommitSHA:          "0123456789abcdef0123456789abcdef01234567",
		SourceCredentialID: gitCred.ID,
	}
	raw, _ := json.Marshal(cfg)
	build := model.Build{
		ID:         uuid.New(),
		SpaceID:    spaceID,
		ProjectID:  uuid.New(),
		Status:     model.BuildBuilding,
		ConfigJSON: raw,
	}
	st.builds[build.ID] = build

	req := httptest.NewRequest(http.MethodGet, "/internal/v1/builds/"+build.ID.String()+"/snapshot", nil)
	req.Header.Set("X-Runner-Token", testRunnerToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error.Code != "OUTBOUND_DENIED" {
		t.Fatalf("code = %q, want OUTBOUND_DENIED", resp.Error.Code)
	}
}
