// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseExpose(t *testing.T) {
	body := []byte("FROM node:20\nEXPOSE 3000 8080/tcp\nEXPOSE 3000\n")
	ports := parseExpose(body)
	if len(ports) != 2 || ports[0] != 3000 || ports[1] != 8080 {
		t.Fatalf("parseExpose = %v", ports)
	}
}

func TestGitLabConnectionProbe(t *testing.T) {
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotToken = r.Header.Get("PRIVATE-TOKEN")
		switch r.URL.Path {
		case "/api/v4/projects/group/demo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch":"main"}`))
		case "/api/v4/projects/group/demo/repository/files/Dockerfile":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("FROM node:20\nEXPOSE 3000\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	res := testGitLab(context.Background(), credentialTestRequest{
		BaseURL: srv.URL,
		Token:   "glpat-test",
		Repo:    "group/demo",
	}, time.Now())
	if !res.OK || !res.DockerfileFound || res.DefaultBranch != "main" || res.RepoCount != 1 {
		t.Fatalf("unexpected gitlab probe: %+v", res)
	}
	if gotToken != "glpat-test" {
		t.Fatalf("token header = %q", gotToken)
	}

	missing := testGitLab(context.Background(), credentialTestRequest{
		BaseURL: srv.URL,
		Token:   "glpat-test",
		Repo:    "group/missing",
	}, time.Now())
	if missing.OK || missing.Code != "REPO_NOT_FOUND" {
		t.Fatalf("missing repo probe = %+v", missing)
	}
}
