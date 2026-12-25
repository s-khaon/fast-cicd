// SPDX-License-Identifier: Apache-2.0

package kube

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func saPayload(server, token, caPEM string) AuthPayload {
	return AuthPayload{AuthType: AuthSAToken, APIServer: server, Token: token, CAPEM: caPEM}
}

func TestProbeAcceptsNamespaceScopedSAToken(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	res, err := Probe(context.Background(), saPayload(srv.URL, "sa-good", caPEM), "app-a")
	if err != nil {
		t.Fatalf("Probe: %v details=%v", err, AsError(err).Details)
	}
	if !res.NamespaceExists {
		t.Error("namespace should exist")
	}
	if len(res.Checks) != len(requiredResources) {
		t.Fatalf("checks = %d, want %d", len(res.Checks), len(requiredResources))
	}
	for _, c := range res.Checks {
		if !c.Allowed {
			t.Errorf("resource %s/%s denied: %v", c.Group, c.Resource, c.DeniedVerbs)
		}
	}
	if !res.NamespaceListLimited {
		t.Error("namespace list should be limited for namespace-scoped SA")
	}
	if len(res.Namespaces) != 1 || res.Namespaces[0] != "app-a" {
		t.Errorf("unexpected namespaces: %v", res.Namespaces)
	}
	if !strings.Contains(string(res.Quota), "pods") || !strings.Contains(string(res.Quota), "default-limits") || !strings.Contains(string(res.Quota), "128Mi") {
		t.Errorf("quota/limitrange snapshot missing: %s", res.Quota)
	}
	if !strings.Contains(res.Identity, "serviceaccount:app-a") {
		t.Errorf("unexpected identity: %q", res.Identity)
	}
	if len(res.Warnings) == 0 {
		t.Error("expected warnings about limited namespace list")
	}
	for _, c := range res.Checks {
		if c.Resource != "persistentvolumeclaims" {
			continue
		}
		if len(c.Verbs) != 1 || c.Verbs[0] != "get" {
			t.Errorf("PVC check verbs = %v, want [get]", c.Verbs)
		}
	}
}

func TestProbeRejectsMissingPVCPermission(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	_, err := Probe(context.Background(), saPayload(srv.URL, "sa-missing-pvc", caPEM), "app-a")
	assertKubeCode(t, err, "RBAC_DENIED")
	details := strings.Join(AsError(err).Details, " ")
	if !strings.Contains(details, "persistentvolumeclaims") || !strings.Contains(details, "Role") {
		t.Errorf("details should hint adding PVC get to Role: %s", details)
	}
}

func TestProbeAcceptsKubeconfigWithoutExec(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	payload := AuthPayload{AuthType: AuthKubeconfig, Kubeconfig: kubeconfigFor(srv.URL, "sa-good", caPEM)}
	res, err := Probe(context.Background(), payload, "app-a")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !res.NamespaceExists {
		t.Error("namespace should exist")
	}
}

func TestProbeRejectsClusterAdmin(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	_, err := Probe(context.Background(), saPayload(srv.URL, "sa-admin", caPEM), "app-a")
	assertKubeCode(t, err, "CLUSTER_ADMIN_REJECTED")
}

func TestProbeRejectsNamespaceWritePrivilege(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	_, err := Probe(context.Background(), saPayload(srv.URL, "sa-ns-writer", caPEM), "app-a")
	assertKubeCode(t, err, "CLUSTER_ADMIN_REJECTED")
}

func TestProbeRejectsMissingRBAC(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	_, err := Probe(context.Background(), saPayload(srv.URL, "sa-missing-secret", caPEM), "app-a")
	assertKubeCode(t, err, "RBAC_DENIED")
	ke := AsError(err)
	if !strings.Contains(strings.Join(ke.Details, " "), "secrets") {
		t.Errorf("details should mention secrets: %v", ke.Details)
	}
}

func TestProbeRejectsMissingNamespace(t *testing.T) {
	srv, caPEM := newFakeCluster(t)
	_, err := Probe(context.Background(), saPayload(srv.URL, "sa-good", caPEM), "missing")
	assertKubeCode(t, err, "NAMESPACE_NOT_FOUND")
}

func TestProbeRejectsInvalidNamespace(t *testing.T) {
	_, err := Probe(context.Background(), AuthPayload{AuthType: AuthSAToken}, "Bad_NS")
	assertKubeCode(t, err, "INVALID_NAMESPACE")
}

func TestAuthPayloadRejectsExecPlugin(t *testing.T) {
	execKubeconfig := `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://127.0.0.1:6443
users:
- name: u
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/sh
      args: ["-c", "true"]
contexts:
- name: c
  context: {cluster: c, user: u}
current-context: c
`
	p, err := ParseAuthPayload([]byte(`{"auth_type":"kubeconfig","kubeconfig":` + quoteJSON(execKubeconfig) + `}`))
	if err != nil {
		t.Fatalf("ParseAuthPayload: %v", err)
	}
	_, err = p.RestConfig()
	assertKubeCode(t, err, "EXEC_AUTH_REJECTED")
}

func TestAuthPayloadRejectsInsecureTLS(t *testing.T) {
	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: https://127.0.0.1:6443
    insecure-skip-tls-verify: true
users:
- name: u
  user:
    token: abc
contexts:
- name: c
  context: {cluster: c, user: u}
current-context: c
`
	p, err := ParseAuthPayload([]byte(`{"auth_type":"kubeconfig","kubeconfig":` + quoteJSON(kubeconfig) + `}`))
	if err != nil {
		t.Fatalf("ParseAuthPayload: %v", err)
	}
	_, err = p.RestConfig()
	assertKubeCode(t, err, "TLS_INSECURE_REJECTED")
}

func TestAuthPayloadRejectsPlainHTTP(t *testing.T) {
	p := AuthPayload{AuthType: AuthSAToken, APIServer: "http://127.0.0.1:6443", Token: "x"}
	_, err := p.RestConfig()
	assertKubeCode(t, err, "CLEARTEXT_REJECTED")
}

func TestAuthPayloadRequiresFields(t *testing.T) {
	cases := []string{
		`{}`,
		`{"auth_type":"sa_token"}`,
		`{"auth_type":"sa_token","api_server":"https://example.com"}`,
		`{"auth_type":"kubeconfig"}`,
		`{"auth_type":"unknown"}`,
	}
	for _, raw := range cases {
		if _, err := ParseAuthPayload([]byte(raw)); err == nil {
			t.Errorf("expected error for %s", raw)
		}
	}
}

func TestRestConfigAppliesServerOverride(t *testing.T) {
	t.Setenv(envKubeServerOverrides, " 198.51.100.11:6443=host-a:6443 , 198.51.100.10:6443=k3s-api.example.com:6443 ")
	payload := saPayload("https://198.51.100.10:6443", "token-1", "")
	cfg, err := payload.RestConfig()
	if err != nil {
		t.Fatalf("RestConfig: %v", err)
	}
	if cfg.Host != "https://k3s-api.example.com:6443" {
		t.Fatalf("Host = %q, want https://k3s-api.example.com:6443", cfg.Host)
	}
	if cfg.BearerToken != "token-1" {
		t.Fatalf("BearerToken = %q, want token-1", cfg.BearerToken)
	}
	if server, err := payload.ServerURL(); err != nil || server != "https://198.51.100.10:6443" {
		t.Fatalf("ServerURL = %q, %v; stored address must stay unchanged", server, err)
	}
}

func TestRestConfigServerOverrideCaseInsensitiveAndUnmatched(t *testing.T) {
	t.Setenv(envKubeServerOverrides, "other:6443=unused:6443")
	cfg, err := saPayload("https://198.51.100.10:6443", "token-1", "").RestConfig()
	if err != nil {
		t.Fatalf("RestConfig: %v", err)
	}
	if cfg.Host != "https://198.51.100.10:6443" {
		t.Fatalf("Host = %q, want unchanged", cfg.Host)
	}

	t.Setenv(envKubeServerOverrides, "K3S-API.Example.COM:6443=127.0.0.1:16443")
	cfg, err = saPayload("https://k3s-api.example.com:6443", "token-1", "").RestConfig()
	if err != nil {
		t.Fatalf("RestConfig: %v", err)
	}
	if cfg.Host != "https://127.0.0.1:16443" {
		t.Fatalf("Host = %q, want https://127.0.0.1:16443", cfg.Host)
	}
}

func TestConfiguredServerOverridesAndEffectiveServerURL(t *testing.T) {
	t.Setenv(envKubeServerOverrides, "198.51.100.10:6443=k3s-api.example.com:6443")
	overrides, err := ConfiguredServerOverrides()
	if err != nil {
		t.Fatalf("ConfiguredServerOverrides: %v", err)
	}
	if len(overrides) != 1 || overrides[0].From != "198.51.100.10:6443" || overrides[0].To != "https://k3s-api.example.com:6443" {
		t.Fatalf("overrides = %+v", overrides)
	}
	effective, err := EffectiveServerURL("https://198.51.100.10:6443")
	if err != nil || effective != "https://k3s-api.example.com:6443" {
		t.Fatalf("EffectiveServerURL = %q, %v", effective, err)
	}
	unchanged, err := EffectiveServerURL("https://other.example.com:6443")
	if err != nil || unchanged != "https://other.example.com:6443" {
		t.Fatalf("EffectiveServerURL unmatched = %q, %v", unchanged, err)
	}
}

func TestRestConfigRejectsInvalidServerOverride(t *testing.T) {
	for _, raw := range []string{"198.51.100.10:6443", "198.51.100.10:6443=http://k3s-api.example.com:6443", "=k3s-api.example.com:6443"} {
		t.Setenv(envKubeServerOverrides, raw)
		_, err := saPayload("https://198.51.100.10:6443", "token-1", "").RestConfig()
		assertKubeCode(t, err, "INVALID_SERVER_OVERRIDE")
		if _, err := ConfiguredServerOverrides(); err == nil {
			t.Errorf("ConfiguredServerOverrides should reject %q", raw)
		}
	}
}

func assertKubeCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", want)
	}
	ke := AsError(err)
	if ke.Code != want {
		t.Fatalf("code = %s, want %s (%v)", ke.Code, want, err)
	}
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
