// SPDX-License-Identifier: Apache-2.0

package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

func sampleSpec(t *testing.T) appspec.AppSpec {
	t.Helper()
	base := appspec.BuildBaseline(appspec.ExtractFacts(map[string][]byte{
		"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n"),
	}, appspec.Options{
		DockerfilePath:  "Dockerfile",
		AppName:         "web",
		ImageRepository: "team/web",
		ImageDigest:     "sha256:" + strings.Repeat("a", 64),
		ImageArtifactID: "artifact-1",
	}))
	return base.Spec
}

func TestMockProviderDeterministic(t *testing.T) {
	provider := New(Config{})
	if _, ok := provider.(*MockProvider); !ok {
		t.Fatalf("default provider = %T, want *MockProvider", provider)
	}
	req := Request{
		Facts: appspec.Facts{
			ExposedPorts: []int{3000},
			BaseDomain:   "apps.example.com",
			HealthPath:   "/healthz",
		},
		Skeleton: appspec.AppSpec{App: appspec.AppInfo{Name: "web"}, SchemaVersion: appspec.SchemaVersion},
		Missing:  []string{"ports[0].container_port", "ingress.host"},
	}
	first, err := provider.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	second, err := provider.Complete(context.Background(), req)
	if err != nil {
		t.Fatalf("complete twice: %v", err)
	}
	if first.AppSpec.Hash() != second.AppSpec.Hash() {
		t.Fatal("mock output must be deterministic")
	}
	if len(first.AppSpec.Ports) != 1 || first.AppSpec.Ports[0].ContainerPort != 3000 {
		t.Fatalf("ports = %+v", first.AppSpec.Ports)
	}
	if !first.AppSpec.Ingress.Enabled || first.AppSpec.Ingress.Host != "web.apps.example.com" {
		t.Fatalf("ingress = %+v", first.AppSpec.Ingress)
	}
}

func TestHTTPProviderPayloadHasNoSecrets(t *testing.T) {
	specBody, _ := json.Marshal(sampleSpec(t))
	var captured string
	var authHeader string
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured = string(body)
		authHeader = r.Header.Get("Authorization")
		path = r.URL.Path
		content := "```json\n" + string(specBody) + "\n```"
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
	}))
	defer server.Close()

	provider := New(Config{
		Endpoint: server.URL + "/v1",
		Model:    "test-model",
		APIKey:   "super-secret-key",
		Timeout:  5 * time.Second,
	})
	resp, err := provider.Complete(context.Background(), Request{
		Facts:    appspec.Facts{DetectedType: "node", ExposedPorts: []int{3000}},
		Skeleton: sampleSpec(t),
		Missing:  []string{"ingress.host"},
	})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if resp.Model != "test-model" || resp.AppSpec.SchemaVersion != appspec.SchemaVersion {
		t.Fatalf("response = %+v", resp)
	}
	if path != "/v1/chat/completions" {
		t.Fatalf("path = %s", path)
	}
	if authHeader != "Bearer super-secret-key" {
		t.Fatalf("authorization header missing")
	}
	if strings.Contains(captured, "super-secret-key") {
		t.Fatal("API key must never appear in request body")
	}
	for _, forbidden := range []string{"kubeconfig", "client-key-data", "Bearer "} {
		if strings.Contains(captured, forbidden) {
			t.Fatalf("request body contains %q", forbidden)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPProviderOpenCodeGatewaySessionHeader(t *testing.T) {
	specBody, _ := json.Marshal(sampleSpec(t))
	var sessionHeader string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "opencode.ai" || r.URL.Path != "/inference/go/openai/v1/chat/completions" {
			t.Fatalf("request url = %s", r.URL.String())
		}
		sessionHeader = r.Header.Get("x-opencode-session")
		content := string(specBody)
		payload, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(string(payload))),
			Request:    r,
		}, nil
	})}
	provider := New(Config{
		Endpoint:   "https://opencode.ai/inference/go/openai/v1",
		Model:      "deepseek-v4.1-flash",
		APIKey:     "oc_test_key",
		Timeout:    5 * time.Second,
		HTTPClient: client,
	})
	if _, err := provider.Complete(context.Background(), Request{Facts: appspec.Facts{DetectedType: "node"}}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if sessionHeader == "" {
		t.Fatal("x-opencode-session header missing for opencode.ai gateway")
	}
}

func TestHTTPProviderNormalizesK8sStyleOutput(t *testing.T) {
	content := `{
		"schema_version": "v1",
		"app": {"name": "web"},
		"image": {"repository": "team/web", "digest": "sha256:` + strings.Repeat("a", 64) + `"},
		"replicas": 2,
		"ports": [{"name": "http", "containerPort": 3000, "servicePort": 3000}],
		"resources": {"requests": {}, "limits": {}},
		"probes": {
			"readiness": {"httpGet": {"path": "/readyz", "port": 3000}, "initialDelaySeconds": 5},
			"liveness": {"http_get": {"path": "/healthz", "port": 3000}, "periodSeconds": 10}
		},
		"ingress": {"enabled": true, "host": "web.example.com", "path": "/", "pathType": "Prefix", "tls": false},
		"strategy": {"type": "RollingUpdate", "maxSurge": "25%", "maxUnavailable": "0"}
	}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
	}))
	defer server.Close()
	provider := New(Config{Endpoint: server.URL, Model: "m", Timeout: 5 * time.Second})
	resp, err := provider.Complete(context.Background(), Request{})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	spec := resp.AppSpec
	if len(spec.Ports) != 1 || spec.Ports[0].ContainerPort != 3000 || spec.Ports[0].ServicePort != 3000 {
		t.Fatalf("ports = %+v", spec.Ports)
	}
	if spec.Probes.Readiness == nil || spec.Probes.Readiness.Path != "/readyz" || spec.Probes.Readiness.Port != 3000 || spec.Probes.Readiness.InitialDelaySeconds != 5 {
		t.Fatalf("readiness probe = %+v", spec.Probes.Readiness)
	}
	if spec.Probes.Liveness == nil || spec.Probes.Liveness.Path != "/healthz" || spec.Probes.Liveness.PeriodSeconds != 10 {
		t.Fatalf("liveness probe = %+v", spec.Probes.Liveness)
	}
	if spec.Ingress.PathType != "Prefix" || spec.Strategy.MaxUnavailable != "0" {
		t.Fatalf("ingress/strategy = %+v / %+v", spec.Ingress, spec.Strategy)
	}
}

func TestHTTPProviderRejectsUnknownFieldsInProbe(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"probes":{"readiness":{"httpGet":{"path":"/","port":8080,"hostPath":"/etc"}}}}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
	}))
	defer server.Close()
	provider := New(Config{Endpoint: server.URL, Model: "m", Timeout: 5 * time.Second})
	_, err := provider.Complete(context.Background(), Request{})
	if err == nil {
		t.Fatal("unknown field in probe must be rejected")
	}
	if AsError(err).Code != CodeInvalidOutput {
		t.Fatalf("code = %s", AsError(err).Code)
	}
}

func TestIsOpenCodeGateway(t *testing.T) {
	cases := map[string]bool{
		"https://opencode.ai/inference/go/openai/v1":     true,
		"https://api.opencode.ai/inference/go/openai/v1": true,
		"https://opencode.ai.example.com/v1":             false,
		"https://api.openai.com/v1":                      false,
		"not-a-url":                                      false,
	}
	for endpoint, want := range cases {
		if got := isOpenCodeGateway(endpoint); got != want {
			t.Errorf("isOpenCodeGateway(%q) = %v, want %v", endpoint, got, want)
		}
	}
}

func TestHTTPProviderRejectsUnknownFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content := `{"replicas":2,"hostPath":"/etc"}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
	}))
	defer server.Close()
	provider := New(Config{Endpoint: server.URL, Model: "m", Timeout: 5 * time.Second})
	_, err := provider.Complete(context.Background(), Request{})
	if err == nil {
		t.Fatal("unknown field must be rejected")
	}
	if AsError(err).Code != CodeInvalidOutput {
		t.Fatalf("code = %s", AsError(err).Code)
	}
}

func TestHTTPProviderTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer server.Close()
	provider := New(Config{Endpoint: server.URL, Model: "m", Timeout: 40 * time.Millisecond})
	_, err := provider.Complete(context.Background(), Request{})
	if err == nil {
		t.Fatal("timeout expected")
	}
	if AsError(err).Code != CodeTimeout {
		t.Fatalf("code = %s", AsError(err).Code)
	}
}

func TestHTTPProviderHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
	}))
	defer server.Close()
	provider := New(Config{Endpoint: server.URL, Model: "m", Timeout: 5 * time.Second})
	_, err := provider.Complete(context.Background(), Request{})
	if err == nil || AsError(err).Code != CodeUnavailable {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingFields(t *testing.T) {
	base := appspec.BuildBaseline(appspec.ExtractFacts(map[string][]byte{
		"Dockerfile": []byte("FROM node:20\n"),
	}, appspec.Options{
		DockerfilePath:  "Dockerfile",
		AppName:         "web",
		ImageRepository: "team/web",
		ImageDigest:     "sha256:" + strings.Repeat("a", 64),
	}))
	missing := MissingFields(base.Spec, base.Evidence)
	found := false
	for _, path := range missing {
		if path == "ports[0].container_port" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing = %v", missing)
	}
}
