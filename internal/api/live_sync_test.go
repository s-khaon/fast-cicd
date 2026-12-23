// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/settings"
)

func TestGenerateSpecSyncsLiveClusterState(t *testing.T) {
	st := newM2Store()
	files := map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	}
	srv, token, spaceID, seeded, fake := newM3Server(t, st, files)
	appName := projectAppName(seeded.project)
	fake.Live = appspec.LiveState{
		Found:           true,
		ResourceKinds:   []string{"deployment", "service", "ingress", "configmap:" + appName + "-config", "secret:" + appName + "-secret"},
		Replicas:        3,
		ImagePullPolicy: "IfNotPresent",
		Ports:           []appspec.Port{{Name: "http", ContainerPort: 3000, ServicePort: 80, Protocol: "TCP"}},
		Env: []appspec.EnvVar{
			{Name: "APP_ENV", Value: "prod"},
			{Name: "API_TOKEN", SecretRef: &appspec.SecretRef{Name: appName + "-secret", Key: "token"}},
		},
		EnvFrom: []appspec.EnvFromSource{{ConfigMapRef: appName + "-config"}},
		Resources: &appspec.Resources{
			Requests: appspec.ResourceList{CPU: "250m", Memory: "256Mi"},
			Limits:   appspec.ResourceList{CPU: "1", Memory: "1Gi"},
		},
		Probes: &appspec.Probes{Readiness: &appspec.Probe{Path: "/healthz", Port: 3000}},
		Ingress: &appspec.Ingress{
			Enabled: true, Host: "web.prod.example.com", Path: "/", PathType: "Prefix", TLS: true,
		},
		Strategy:   &appspec.Strategy{Type: "RollingUpdate", MaxSurge: "25%", MaxUnavailable: "0"},
		ConfigMaps: []appspec.ConfigMap{{Name: appName + "-config", Data: map[string]string{"APP_MODE": "prod"}}},
		Secrets:    []appspec.ManagedSecret{{Name: appName + "-secret", StringData: map[string]string{"token": "cluster-secret-value"}}},
		FetchedAt:  time.Unix(1700000000, 0).UTC(),
	}
	h := srv.Handler()

	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	if generated.Spec.Status != "PENDING_CONFIRM" {
		t.Fatalf("status = %s issues=%+v", generated.Spec.Status, generated.Validation.Issues)
	}
	if generated.ClusterSync == nil || !generated.ClusterSync.Found || generated.ClusterSync.SyncedFields == 0 {
		t.Fatalf("cluster sync = %+v", generated.ClusterSync)
	}
	if reply := generated.AI; reply.Mode != "rules" || reply.Provider != "rules-only" || reply.Configured || reply.Used {
		t.Fatalf("ai summary = %+v", reply)
	}
	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Replicas != 3 || len(spec.Ports) != 1 || spec.Ports[0].ServicePort != 80 {
		t.Fatalf("spec replicas/ports = %d %+v", spec.Replicas, spec.Ports)
	}
	if !spec.Ingress.Enabled || spec.Ingress.Host != "web.prod.example.com" {
		t.Fatalf("ingress = %+v", spec.Ingress)
	}
	if spec.Image.Digest != seeded.artifact.Digest {
		t.Fatalf("digest should stay with new artifact: %s", spec.Image.Digest)
	}
	if len(spec.Env) != 2 || spec.Env[0].Value != "prod" || spec.Env[1].SecretRef == nil {
		t.Fatalf("env = %+v", spec.Env)
	}
	if len(spec.ConfigMaps) != 1 || len(spec.Secrets) != 1 || len(spec.EnvFrom) != 1 {
		t.Fatalf("managed objects = cm:%+v sec:%+v envFrom:%+v", spec.ConfigMaps, spec.Secrets, spec.EnvFrom)
	}
	// API 返回的 spec 中 Secret 值必须打码，且证据中不得出现明文。
	if got := spec.Secrets[0].StringData["token"]; got != appspec.MaskedSecretValue {
		t.Fatalf("secret value in response = %q, want masked", got)
	}
	evidenceJSON, _ := json.Marshal(generated.Evidence)
	if strings.Contains(string(evidenceJSON), "cluster-secret-value") {
		t.Fatal("evidence leaked cluster secret value")
	}
	if meta, ok := generated.Evidence.Get("ingress.host"); !ok || meta.Origin != appspec.OriginCluster {
		t.Fatalf("ingress.host evidence = %+v (ok=%v)", meta, ok)
	}

	// 关闭集群同步时只按仓库规则生成。
	fake.Live = appspec.LiveState{
		Found:    true,
		Replicas: 3,
		Ingress:  &appspec.Ingress{Enabled: true, Host: "web.prod.example.com", Path: "/", PathType: "Prefix", TLS: true},
	}
	disabled := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{"sync_cluster": false})
	if disabled.ClusterSync != nil {
		t.Fatalf("cluster sync should be nil when disabled: %+v", disabled.ClusterSync)
	}
	var disabledSpec appspec.AppSpec
	if err := json.Unmarshal(disabled.Spec.AppSpecJSON, &disabledSpec); err != nil {
		t.Fatal(err)
	}
	if disabledSpec.Replicas == 3 || disabledSpec.Ingress.Host == "web.prod.example.com" {
		t.Fatalf("disabled sync still inherited cluster values: %+v", disabledSpec)
	}
}

func TestGenerateSpecClusterReadFailureFallsBack(t *testing.T) {
	st := newM2Store()
	files := map[string]string{"Dockerfile": "FROM node:20\nEXPOSE 3000\n"}
	srv, token, spaceID, seeded, fake := newM3Server(t, st, files)
	fake.ReadLiveErr = deploy.NewError(deploy.ErrRBACDenied, "无权读取线上 Deployment")
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	if generated.Spec.Status != "PENDING_CONFIRM" {
		t.Fatalf("status = %s issues=%+v", generated.Spec.Status, generated.Validation.Issues)
	}
	if generated.ClusterSync == nil || generated.ClusterSync.Found || len(generated.ClusterSync.Warnings) == 0 {
		t.Fatalf("cluster sync = %+v", generated.ClusterSync)
	}
	if !strings.Contains(strings.Join(generated.ClusterSync.Warnings, " "), "RBAC_DENIED") {
		t.Fatalf("warnings = %v", generated.ClusterSync.Warnings)
	}
}

func TestAIStatusEndpoint(t *testing.T) {
	srv, _, token, _, _, _ := newSystemSettingsServer(t)
	h := srv.Handler()
	rec := doRequest(t, h, http.MethodGet, "/api/v1/ai/status", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		Ready    bool   `json:"ready"`
		Mode     string `json:"mode"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Ready || status.Mode != "rules" || status.Provider != "rules-only" || status.Reason == "" {
		t.Fatalf("default ai status = %+v", status)
	}
	if _, err := srv.settings.Update(t.Context(), map[string]*string{
		settings.KeyAIEnabled:  ptr("true"),
		settings.KeyAIEndpoint: ptr("https://ai.example.com/v1"),
		settings.KeyAIModel:    ptr("model-x"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/ai/status", nil, token)
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if !status.Ready || status.Mode != "ai" || status.Provider != "openai-compatible" || status.Model != "model-x" {
		t.Fatalf("configured ai status = %+v", status)
	}
	if _, err := srv.settings.Update(t.Context(), map[string]*string{settings.KeyAIEnabled: ptr("false")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/ai/status", nil, token)
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Ready || status.Mode != "rules" || !strings.Contains(status.Reason, "关闭") {
		t.Fatalf("disabled ai status = %+v", status)
	}
	// 普通成员也能看到状态，但拿不到 endpoint/key。
	fs := newFakeStore()
	normal, normalToken, _, _ := newTestServer(t, fs)
	rec = doRequest(t, normal.Handler(), http.MethodGet, "/api/v1/ai/status", nil, normalToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("non-admin status = %d body=%s", rec.Code, rec.Body.String())
	}
}
