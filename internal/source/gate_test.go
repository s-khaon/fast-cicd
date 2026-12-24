// SPDX-License-Identifier: Apache-2.0

package source

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGitHubPullRequestGate(t *testing.T) {
	var statusBody map[string]string
	var statusPath string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/app/pulls/42/reviews":
			_, _ = io.WriteString(w, `[
				{"user":{"login":"alice"},"state":"APPROVED"},
				{"user":{"login":"bob"},"state":"APPROVED"},
				{"user":{"login":"bob"},"state":"COMMENTED"},
				{"user":{"login":"carol"},"state":"CHANGES_REQUESTED"},
				{"user":{"login":"dave"},"state":"APPROVED"},
				{"user":{"login":"alice"},"state":"APPROVED"}
			]`)
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/statuses/abcdef0123456789":
			statusPath = r.URL.Path
			if r.Header.Get("Content-Type") != "application/json" {
				http.Error(w, "bad content type", http.StatusBadRequest)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&statusBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := New(Config{Kind: "github", Endpoint: "https://api.github.com", RepoRef: "acme/app",
		Credential: []byte(`{"token":"test-token"}`), Validator: testGuard(t, srv.Listener.Addr().String(), "")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()
	gate, ok := p.(PullRequestGateProvider)
	if !ok {
		t.Fatal("github provider does not implement PullRequestGateProvider")
	}
	count, err := gate.PullRequestApprovalCount(context.Background(), 42)
	if err != nil || count != 2 {
		t.Fatalf("approval count = %d err=%v, want 2", count, err)
	}
	if err := gate.SetCommitStatus(context.Background(), "abcdef0123456789", "success", "fast-cicd/preview", "预览已就绪", "https://preview.example.com/"); err != nil {
		t.Fatalf("SetCommitStatus: %v", err)
	}
	if statusPath == "" || statusBody["state"] != "success" || statusBody["context"] != "fast-cicd/preview" ||
		statusBody["description"] != "预览已就绪" || statusBody["target_url"] != "https://preview.example.com/" {
		t.Fatalf("status request path=%q body=%+v", statusPath, statusBody)
	}
	if err := gate.SetCommitStatus(context.Background(), "abcdef0123456789", "bogus", "fast-cicd/preview", "", ""); err == nil {
		t.Fatal("invalid state should fail")
	}
}

func TestGitLabPullRequestGate(t *testing.T) {
	var statusBody map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := r.URL.EscapedPath()
		switch {
		case r.Method == http.MethodGet && escaped == "/api/v4/projects/group%2Fapp/merge_requests/7/approvals":
			_, _ = io.WriteString(w, `{"approved_by":[{"user":{"id":1}},{"user":{"id":2}},{"user":{"id":1}}]}`)
		case r.Method == http.MethodPost && escaped == "/api/v4/projects/group%2Fapp/statuses/abcdef0123456789":
			_ = json.NewDecoder(r.Body).Decode(&statusBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":1}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := New(Config{Kind: "gitlab", Endpoint: "http://gitlab.test", RepoRef: "group/app",
		Credential: []byte(`{"token":"pat"}`), Validator: testGuard(t, srv.Listener.Addr().String(), "gitlab.test:80")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()
	gate, ok := p.(PullRequestGateProvider)
	if !ok {
		t.Fatal("gitlab provider does not implement PullRequestGateProvider")
	}
	count, err := gate.PullRequestApprovalCount(context.Background(), 7)
	if err != nil || count != 2 {
		t.Fatalf("approval count = %d err=%v, want 2", count, err)
	}
	if err := gate.SetCommitStatus(context.Background(), "abcdef0123456789", "failure", "fast-cicd/preview", "预览失败", "https://fast-cicd.example.com/"); err != nil {
		t.Fatalf("SetCommitStatus: %v", err)
	}
	if statusBody["state"] != "failed" || statusBody["name"] != "fast-cicd/preview" ||
		statusBody["description"] != "预览失败" || statusBody["target_url"] != "https://fast-cicd.example.com/" {
		t.Fatalf("status body = %+v", statusBody)
	}
}
