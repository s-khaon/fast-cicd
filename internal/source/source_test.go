// SPDX-License-Identifier: Apache-2.0

package source

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/fast-cicd/fast-cicd/internal/netguard"
)

func testSSHCredential(t *testing.T) []byte {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(privateKey, "")
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(privateKey.Public())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]string{
		"username":    "git",
		"private_key": string(pem.EncodeToMemory(block)),
		"host_key":    string(ssh.MarshalAuthorizedKey(pub)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// testGuard 把合成的公网 host 固定到本地 httptest 服务，用于验证真实拨号链路。
func testGuard(t *testing.T, target string, rules string) *netguard.Validator {
	t.Helper()
	parsed, err := netguard.ParseRules(rules)
	if err != nil {
		t.Fatalf("ParseRules: %v", err)
	}
	addr := netip.MustParseAddr("198.51.100.10")
	return netguard.New(parsed,
		netguard.WithResolver(func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{addr}, nil
		}),
		netguard.WithDial(func(ctx context.Context, network, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, target)
		}),
		netguard.WithTLSConfig(&tls.Config{InsecureSkipVerify: true}))
}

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
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/repos/acme/app/branches":
			_, _ = io.WriteString(w, `[{"name":"main"},{"name":"release/1.0"}]`)
		case r.URL.Path == "/repos/acme/app/tags":
			_, _ = io.WriteString(w, `[{"name":"v1.1.2"},{"name":"v1.1.1"}]`)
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

	p, err := New(Config{Kind: "github", Endpoint: "https://api.github.com", RepoRef: "acme/app",
		Credential: []byte(`{"token":"test-token"}`), Validator: testGuard(t, srv.Listener.Addr().String(), "")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer p.Close()

	refs, err := p.ListRefs(context.Background())
	if err != nil || len(refs) != 2 || refs[0] != "main" {
		t.Fatalf("refs = %v err=%v", refs, err)
	}
	tagLister, ok := p.(TagLister)
	if !ok {
		t.Fatal("provider does not implement TagLister")
	}
	tags, err := tagLister.ListTags(context.Background())
	if err != nil || len(tags) != 2 || tags[0] != "v1.1.2" {
		t.Fatalf("tags = %v err=%v", tags, err)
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

// GitHub 的 tarball 接口固定 302 到 codeload，快照下载必须能跟随该重定向。
func TestGitHubSnapshotFollowsRedirect(t *testing.T) {
	archive := tarGz(t, map[string]string{"acme-main/Dockerfile": "FROM scratch\n"})
	var forwardedAuth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/app/tarball/abc123def456":
			http.Redirect(w, r, "https://codeload.test/acme/app.tar.gz?token=signed", http.StatusFound)
		case "/acme/app.tar.gz":
			forwardedAuth = r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "application/x-gzip")
			_, _ = w.Write(archive)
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
	rc, err := p.OpenSnapshot(context.Background(), "abc123def456")
	if err != nil {
		t.Fatalf("OpenSnapshot: %v", err)
	}
	defer rc.Close()
	hdr, err := tar.NewReader(rc).Next()
	if err != nil || hdr.Name != "acme-main/Dockerfile" {
		t.Fatalf("snapshot header = %v err=%v", hdr, err)
	}
	if forwardedAuth != "" {
		t.Fatalf("令牌不能转发给重定向目标，got %q", forwardedAuth)
	}
}

// 重定向目标仍必须通过出站校验，不能被用来访问云元数据等受限地址。
func TestGitHubSnapshotRedirectBlocked(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer srv.Close()

	p, err := New(Config{Kind: "github", Endpoint: "https://api.github.com", RepoRef: "acme/app",
		Credential: []byte(`{"token":"test-token"}`), Validator: testGuard(t, srv.Listener.Addr().String(), "")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = p.OpenSnapshot(context.Background(), "abc123def456")
	requireSourceCode(t, err, CodeOutboundDenied)
}

func TestGitHubProviderAuthError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad credentials", http.StatusUnauthorized)
	}))
	defer srv.Close()
	p, err := New(Config{Kind: "github", Endpoint: "https://api.github.com", RepoRef: "acme/app",
		Credential: []byte(`{"token":"bad"}`), Validator: testGuard(t, srv.Listener.Addr().String(), "")})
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
		case strings.HasSuffix(escaped, "/repository/tags"):
			_, _ = io.WriteString(w, `[{"name":"v2.0.0"}]`)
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

	p, err := New(Config{Kind: "gitlab", Endpoint: "http://gitlab.test", RepoRef: "group/app",
		Credential: []byte(`{"token":"pat"}`), Validator: testGuard(t, srv.Listener.Addr().String(), "gitlab.test:80")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	refs, err := p.ListRefs(context.Background())
	if err != nil || len(refs) != 1 || refs[0] != "main" {
		t.Fatalf("refs = %v err=%v", refs, err)
	}
	tagLister, ok := p.(TagLister)
	if !ok {
		t.Fatal("provider does not implement TagLister")
	}
	tags, err := tagLister.ListTags(context.Background())
	if err != nil || len(tags) != 1 || tags[0] != "v2.0.0" {
		t.Fatalf("tags = %v err=%v", tags, err)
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

func requireSourceCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got nil", code)
	}
	if got := AsError(err); got.Code != code {
		t.Fatalf("code = %s, want %s (%v)", got.Code, code, err)
	}
}

func TestGitLabOutboundPolicy(t *testing.T) {
	cred := []byte(`{"token":"pat"}`)
	// 元数据地址永远拒绝，即使调用方显式提供 endpoint。
	_, err := New(Config{Kind: "gitlab", Endpoint: "http://169.254.169.254", RepoRef: "g/a", Credential: cred})
	requireSourceCode(t, err, CodeOutboundDenied)

	// http 默认拒绝，必须命中白名单。
	private := netguard.New(nil, netguard.WithResolver(func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.AddrFrom4([4]byte{10, 1, 2, 3})}, nil
	}))
	_, err = New(Config{Kind: "gitlab", Endpoint: "http://gitlab.internal.example.com", RepoRef: "g/a",
		Credential: cred, Validator: private})
	requireSourceCode(t, err, CodeOutboundDenied)

	// 私网 + HTTP 显式加入白名单后允许（仍不会放行环回/元数据）。
	allowed, rulesErr := netguard.ParseRules("gitlab.internal.example.com:80")
	if rulesErr != nil {
		t.Fatal(rulesErr)
	}
	validator := netguard.New(allowed, netguard.WithResolver(func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.AddrFrom4([4]byte{10, 1, 2, 3})}, nil
	}))
	if _, err := New(Config{Kind: "gitlab", Endpoint: "http://gitlab.internal.example.com", RepoRef: "g/a",
		Credential: cred, Validator: validator}); err != nil {
		t.Fatalf("whitelisted private http GitLab should pass construction: %v", err)
	}

	// 白名单也不能放行环回。
	loopRules, _ := netguard.ParseRules("loop.example.com:443")
	loop := netguard.New(loopRules, netguard.WithResolver(func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}))
	_, err = New(Config{Kind: "gitlab", Endpoint: "https://loop.example.com", RepoRef: "g/a",
		Credential: cred, Validator: loop})
	requireSourceCode(t, err, CodeOutboundDenied)
}

func TestGitLabRedirectIsNotFollowed(t *testing.T) {
	followed := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/followed" {
			followed = true
			_, _ = io.WriteString(w, "[]")
			return
		}
		http.Redirect(w, r, "/followed", http.StatusFound)
	}))
	defer srv.Close()
	p, err := New(Config{Kind: "gitlab", Endpoint: "http://gitlab.test", RepoRef: "g/a",
		Credential: []byte(`{"token":"pat"}`),
		Validator:  testGuard(t, srv.Listener.Addr().String(), "gitlab.test:80")})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := p.ListRefs(context.Background()); err == nil {
		t.Fatal("redirect response must not be treated as success")
	}
	if followed {
		t.Fatal("source client must not follow redirects")
	}
}

func TestGitLabDialRevalidatesDNSRebinding(t *testing.T) {
	calls := 0
	dialed := false
	validator := netguard.New(nil,
		netguard.WithResolver(func(context.Context, string) ([]netip.Addr, error) {
			calls++
			if calls == 1 {
				return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
			}
			return []netip.Addr{netip.AddrFrom4([4]byte{10, 0, 0, 7})}, nil
		}),
		netguard.WithDial(func(context.Context, string, string) (net.Conn, error) {
			dialed = true
			return nil, context.DeadlineExceeded
		}))
	p, err := New(Config{Kind: "gitlab", Endpoint: "https://gitlab.test", RepoRef: "g/a",
		Credential: []byte(`{"token":"pat"}`), Validator: validator})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = p.ListRefs(context.Background())
	requireSourceCode(t, err, CodeOutboundDenied)
	if dialed {
		t.Fatal("dial must not run after DNS rebinding is detected")
	}
}

func TestSSHOutboundPolicy(t *testing.T) {
	_, err := New(Config{Kind: "ssh_path", Endpoint: "127.0.0.1:22", Path: "/srv/repo", Credential: testSSHCredential(t)})
	requireSourceCode(t, err, CodeOutboundDenied)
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
