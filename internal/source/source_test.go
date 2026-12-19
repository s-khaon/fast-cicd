// SPDX-License-Identifier: Apache-2.0

package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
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

func TestGitHubProvider(t *testing.T) {
	archive := tarGz(t, map[string]string{"acme-main/Dockerfile": "FROM scratch\n"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/repos/acme/app/branches":
			_, _ = io.WriteString(w, `[{"name":"main"},{"name":"release/1.0"}]`)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/app/commits/"):
			_, _ = io.WriteString(w, `{"sha":"abc123def456"}`)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/app/contents/"):
			if r.URL.Query().Get("ref") == "missing" {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"name":"Dockerfile"}`)
		case strings.HasPrefix(r.URL.Path, "/repos/acme/app/tarball/"):
			w.Header().Set("Content-Type", "application/x-gzip")
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := New(Config{Kind: "github", Endpoint: srv.URL, RepoRef: "acme/app", Credential: []byte(`{"token":"test-token"}`)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()

	refs, err := p.ListRefs(context.Background())
	if err != nil || len(refs) != 2 || refs[0] != "main" {
		t.Fatalf("refs = %v err=%v", refs, err)
	}
	commit, err := p.ResolveRef(context.Background(), "release/1.0")
	if err != nil || commit != "abc123def456" {
		t.Fatalf("commit = %q err=%v", commit, err)
	}
	found, err := p.DetectDockerfile(context.Background(), "main", "Dockerfile")
	if err != nil || !found {
		t.Fatalf("DetectDockerfile = %v err=%v", found, err)
	}
	found, err = p.DetectDockerfile(context.Background(), "missing", "Dockerfile")
	if err != nil || found {
		t.Fatalf("missing DetectDockerfile = %v err=%v", found, err)
	}

	rc, err := p.OpenSnapshot(context.Background(), "abc123def456")
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "acme-main/Dockerfile" {
		t.Fatalf("snapshot header = %v err=%v", hdr, err)
	}
}

func TestGitHubProviderAuthError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad credentials", http.StatusUnauthorized)
	}))
	defer srv.Close()
	p, err := New(Config{Kind: "github", Endpoint: srv.URL, RepoRef: "acme/app", Credential: []byte(`{"token":"bad"}`)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = p.ListRefs(context.Background())
	var codeErr *Error
	if !errors.As(err, &codeErr) || codeErr.Code != CodeAuthFailed {
		t.Fatalf("err = %v, want %s", err, CodeAuthFailed)
	}
}

func TestGitHubProviderInvalidConfig(t *testing.T) {
	if _, err := New(Config{Kind: "github", RepoRef: "acme/app"}); err == nil {
		t.Fatal("missing credential should fail")
	}
	if _, err := New(Config{Kind: "github", RepoRef: "not-a-repo", Credential: []byte(`{"token":"t"}`)}); err == nil {
		t.Fatal("invalid repo_ref should fail")
	}
	if _, err := New(Config{
		Kind:       "github",
		Endpoint:   "http://169.254.169.254",
		RepoRef:    "acme/app",
		Credential: []byte(`{"token":"t"}`),
	}); err == nil {
		t.Fatal("non-official GitHub endpoint should be rejected (SSRF)")
	}
}

func TestGitLabProvider(t *testing.T) {
	archive := tarGz(t, map[string]string{"group-app-main/Dockerfile": "FROM scratch\n"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "pat" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		escaped := r.URL.EscapedPath()
		switch {
		case strings.HasSuffix(escaped, "/repository/branches"):
			_, _ = io.WriteString(w, `[{"name":"main"}]`)
		case strings.Contains(escaped, "/repository/commits/"):
			_, _ = io.WriteString(w, `{"id":"fe9876"}`)
		case strings.Contains(escaped, "/repository/files/"):
			if r.URL.Query().Get("ref") == "missing" {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"file_path":"Dockerfile"}`)
		case strings.HasSuffix(escaped, "/repository/archive.tar.gz"):
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := New(Config{Kind: "gitlab", Endpoint: srv.URL, RepoRef: "group/app", Credential: []byte(`{"token":"pat"}`)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	refs, err := p.ListRefs(context.Background())
	if err != nil || len(refs) != 1 || refs[0] != "main" {
		t.Fatalf("refs = %v err=%v", refs, err)
	}
	if commit, err := p.ResolveRef(context.Background(), "main"); err != nil || commit != "fe9876" {
		t.Fatalf("commit = %q err=%v", commit, err)
	}
	if found, err := p.DetectDockerfile(context.Background(), "main", "Dockerfile"); err != nil || !found {
		t.Fatalf("DetectDockerfile = %v err=%v", found, err)
	}
	if found, err := p.DetectDockerfile(context.Background(), "missing", "Dockerfile"); err != nil || found {
		t.Fatalf("missing DetectDockerfile = %v err=%v", found, err)
	}
	rc, err := p.OpenSnapshot(context.Background(), "fe9876")
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	defer rc.Close()
	if _, err := tar.NewReader(rc).Next(); err != nil {
		t.Fatalf("read snapshot tar: %v", err)
	}
}

func TestGitLabRequiresEndpointAndToken(t *testing.T) {
	if _, err := New(Config{Kind: "gitlab", RepoRef: "group/app", Credential: []byte(`{"token":"t"}`)}); err == nil {
		t.Fatal("missing endpoint should fail")
	}
	if _, err := New(Config{Kind: "gitlab", Endpoint: "https://gitlab.example.com", RepoRef: "group/app"}); err == nil {
		t.Fatal("missing token should fail")
	}
	if _, err := New(Config{
		Kind: "gitlab", Endpoint: "http://gitlab.example.com", RepoRef: "group/app",
		Credential: []byte(`{"token":"t"}`),
	}); err == nil {
		t.Fatal("cleartext GitLab endpoint should be rejected")
	}
}

func TestNewUnknownKind(t *testing.T) {
	_, err := New(Config{Kind: "svn"})
	var codeErr *Error
	if !errors.As(err, &codeErr) || codeErr.Code != CodeInvalidConfig {
		t.Fatalf("err = %v", err)
	}
}

func TestEscapeRepoPath(t *testing.T) {
	got := escapeRepoPath("dir with space/Dockerfile")
	if got != "dir%20with%20space/Dockerfile" {
		t.Fatalf("escaped = %q", got)
	}
}
