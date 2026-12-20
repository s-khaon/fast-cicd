// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netguard"
)

func TestParseExpose(t *testing.T) {
	body := []byte("FROM node:20\nEXPOSE 3000 8080/tcp\nEXPOSE 3000\n")
	ports := parseExpose(body)
	if len(ports) != 2 || ports[0] != 3000 || ports[1] != 8080 {
		t.Fatalf("parseExpose = %v", ports)
	}
}

// probeValidator 构造只允许 http://gitlab.test:80 的校验器，并把真实拨号指向本地测试服务。
func probeValidator(t *testing.T, target string) *netguard.Validator {
	t.Helper()
	rules, err := netguard.ParseRules("gitlab.test:80")
	if err != nil {
		t.Fatal(err)
	}
	return netguard.New(rules,
		netguard.WithResolver(func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.51.100.10")}, nil
		}),
		netguard.WithDial(func(ctx context.Context, network, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, target)
		}),
	)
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
	validator := probeValidator(t, srv.Listener.Addr().String())

	res := testGitLab(context.Background(), credentialTestRequest{
		BaseURL: "http://gitlab.test",
		Token:   "glpat-test",
		Repo:    "group/demo",
	}, time.Now(), validator)
	if !res.OK || !res.DockerfileFound || res.DefaultBranch != "main" || res.RepoCount != 1 {
		t.Fatalf("unexpected gitlab probe: %+v", res)
	}
	if gotToken != "glpat-test" {
		t.Fatalf("token header = %q", gotToken)
	}

	missing := testGitLab(context.Background(), credentialTestRequest{
		BaseURL: "http://gitlab.test",
		Token:   "glpat-test",
		Repo:    "group/missing",
	}, time.Now(), validator)
	if missing.OK || missing.Code != "REPO_NOT_FOUND" {
		t.Fatalf("missing repo probe = %+v", missing)
	}
}

func TestGitLabProbeRejectsLoopbackByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("loopback probe must not reach the server: %s", r.URL.Path)
	}))
	defer srv.Close()

	res := testGitLab(context.Background(), credentialTestRequest{
		BaseURL: srv.URL,
		Token:   "glpat-test",
	}, time.Now(), netguard.New(nil))
	if res.OK {
		t.Fatalf("loopback probe should be blocked: %+v", res)
	}
	if res.Code != netguard.CodeSchemeDenied && res.Code != netguard.CodeAddressDenied {
		t.Fatalf("code = %q, want outbound deny", res.Code)
	}
}

func TestGitLabProbeRejectsRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/", http.StatusFound)
	}))
	defer srv.Close()

	res := testGitLab(context.Background(), credentialTestRequest{
		BaseURL: "http://gitlab.test",
		Token:   "glpat-test",
	}, time.Now(), probeValidator(t, srv.Listener.Addr().String()))
	if res.OK || res.Code != netguard.CodeRedirectDenied {
		t.Fatalf("redirect probe = %+v", res)
	}
}
