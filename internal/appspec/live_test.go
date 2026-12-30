// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildBaselineWithLiveInheritsClusterState(t *testing.T) {
	files := map[string][]byte{
		"Dockerfile":   []byte("FROM node:20\nEXPOSE 3000\n"),
		".env.example": []byte("APP_ENV=dev\nNEW_VAR=1\n"),
	}
	facts := ExtractFacts(files, Options{
		AppName:         "web",
		ImageRepository: "harbor.example.com/team/web",
		ImageDigest:     "sha256:" + strings.Repeat("a", 64),
		ImageArtifactID: "artifact-1",
		BaseDomain:      "apps.example.com",
	})
	live := &LiveState{
		Found:           true,
		Namespace:       "app-a",
		AppName:         "web",
		ResourceKinds:   []string{"deployment", "service", "ingress", "configmap:web-config", "secret:web-secret"},
		Image:           "harbor.example.com/team/web@sha256:" + strings.Repeat("b", 64),
		ImageDigest:     "sha256:" + strings.Repeat("b", 64),
		ImagePullPolicy: "IfNotPresent",
		Replicas:        3,
		Ports:           []Port{{Name: "http", ContainerPort: 3000, ServicePort: 80, Protocol: "TCP"}},
		Env: []EnvVar{
			{Name: "APP_ENV", Value: "prod"},
			{Name: "API_TOKEN", SecretRef: &SecretRef{Name: "existing-secret", Key: "token"}},
		},
		EnvFrom: []EnvFromSource{{ConfigMapRef: "web-config"}},
		Resources: &Resources{
			Requests: ResourceList{CPU: "250m", Memory: "256Mi"},
			Limits:   ResourceList{CPU: "1", Memory: "1Gi"},
		},
		Probes: &Probes{
			Readiness: &Probe{Path: "/healthz", Port: 3000, InitialDelaySeconds: 5, PeriodSeconds: 10},
		},
		Ingress: &Ingress{
			Enabled:  true,
			Host:     "web.prod.example.com",
			Path:     "/",
			PathType: "Prefix",
			TLS:      true,
		},
		Strategy:     &Strategy{Type: "RollingUpdate", MaxSurge: "25%", MaxUnavailable: "0"},
		Volumes:      []Volume{{Name: "data", PersistentVolumeClaim: &PersistentVolumeClaim{ClaimName: "web-data"}}},
		VolumeMounts: []VolumeMount{{Name: "data", MountPath: "/data"}},
		ConfigMaps:   []ConfigMap{{Name: "web-config", Data: map[string]string{"APP_MODE": "prod"}}},
		Secrets:      []ManagedSecret{{Name: "web-secret", StringData: map[string]string{"PASSWORD": "cluster-secret-value"}}},
		FetchedAt:    time.Unix(1700000000, 0).UTC(),
	}

	base := BuildBaselineWithLive(facts, live)
	spec := base.Spec
	if spec.Replicas != 3 {
		t.Fatalf("replicas = %d, want 3", spec.Replicas)
	}
	if len(spec.Ports) != 1 || spec.Ports[0].ServicePort != 80 {
		t.Fatalf("ports = %+v", spec.Ports)
	}
	if !spec.Ingress.Enabled || spec.Ingress.Host != "web.prod.example.com" {
		t.Fatalf("ingress = %+v", spec.Ingress)
	}
	if spec.Image.ImagePullPolicy != "IfNotPresent" {
		t.Fatalf("pull policy = %s", spec.Image.ImagePullPolicy)
	}
	// 镜像 digest 仍以本次构建产物为准。
	if spec.Image.Digest != facts.ImageDigest {
		t.Fatalf("digest = %s, want artifact digest %s", spec.Image.Digest, facts.ImageDigest)
	}
	if len(spec.Env) != 2 || spec.Env[0].Value != "prod" || spec.Env[1].SecretRef == nil {
		t.Fatalf("env = %+v", spec.Env)
	}
	// envFrom 生效时不能追加显式 env（会覆盖 ConfigMap 注入），只在警告中提示仓库新增变量。
	for _, env := range spec.Env {
		if env.Name == "NEW_VAR" {
			t.Fatalf("envFrom live should not append explicit env NEW_VAR: %+v", spec.Env)
		}
	}
	if !strings.Contains(strings.Join(base.Evidence.ClusterSync.Warnings, " "), "NEW_VAR") {
		t.Fatalf("expected envFrom warning mentioning NEW_VAR, got %v", base.Evidence.ClusterSync.Warnings)
	}
	if len(spec.EnvFrom) != 1 || spec.EnvFrom[0].ConfigMapRef != "web-config" {
		t.Fatalf("envFrom = %+v", spec.EnvFrom)
	}
	if len(spec.ConfigMaps) != 1 || spec.ConfigMaps[0].Data["APP_MODE"] != "prod" {
		t.Fatalf("configMaps = %+v", spec.ConfigMaps)
	}
	if len(spec.Secrets) != 1 || spec.Secrets[0].StringData["PASSWORD"] != "cluster-secret-value" {
		t.Fatalf("secrets = %+v", spec.Secrets)
	}
	if len(spec.Volumes) != 1 || spec.VolumeMounts[0].MountPath != "/data" {
		t.Fatalf("volumes = %+v mounts=%+v", spec.Volumes, spec.VolumeMounts)
	}
	if base.Evidence.ClusterSync == nil || !base.Evidence.ClusterSync.Found || base.Evidence.ClusterSync.SyncedFields == 0 {
		t.Fatalf("cluster sync meta = %+v", base.Evidence.ClusterSync)
	}
	if len(base.Evidence.ClusterSync.Warnings) == 0 || !strings.Contains(strings.Join(base.Evidence.ClusterSync.Warnings, " "), "digest") {
		t.Fatalf("expected digest warning, got %v", base.Evidence.ClusterSync.Warnings)
	}
	for _, path := range []string{"replicas", "ports[0].service_port", "ingress.host", "env[0].value"} {
		meta, ok := base.Evidence.Get(path)
		if !ok || meta.Origin != OriginCluster || meta.Confidence != 1 {
			t.Fatalf("evidence %s = %+v (ok=%v)", path, meta, ok)
		}
	}
	// 证据（会随 API 返回给前端）不得包含 Secret 明文。
	evidenceJSON, _ := json.Marshal(base.Evidence)
	if strings.Contains(string(evidenceJSON), "cluster-secret-value") {
		t.Fatalf("evidence leaked secret value")
	}

	allowed := []string{facts.ImageDigest}
	validation := Validate(ValidationInput{
		Spec:           spec,
		Evidence:       base.Evidence,
		AllowedDigests: allowed,
		RawJSON:        mustJSON(spec),
	})
	if validation.Status != StatusPendingConfirm {
		t.Fatalf("validation status = %s issues=%+v", validation.Status, validation.Issues)
	}
}

func TestRenderEnvConfigMapKeyRef(t *testing.T) {
	files := map[string][]byte{"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n")}
	facts := ExtractFacts(files, Options{AppName: "web", ImageRepository: "team/web", ImageDigest: "sha256:" + strings.Repeat("a", 64)})
	base := BuildBaseline(facts)
	base.Spec.Env = append(base.Spec.Env, EnvVar{
		Name:         "BOOTSTRAP_EMAIL",
		ConfigMapRef: &ConfigMapKeyRef{Name: "web-config", Key: "bootstrap_email"},
	})
	base.Evidence.Set("env[0].value", FieldMeta{Source: "cluster", Confidence: 1, Required: true, Origin: OriginCluster})
	manifest, err := Render(base.Spec, RenderOptions{Namespace: "app-a", SpecHash: "hash"})
	if err != nil {
		t.Fatal(err)
	}
	text := string(manifest)
	if !strings.Contains(text, "configMapKeyRef:") || !strings.Contains(text, "name: web-config") || !strings.Contains(text, "key: bootstrap_email") {
		t.Fatalf("manifest missing configMapKeyRef:\n%s", text)
	}
	validation := Validate(ValidationInput{
		Spec:           base.Spec,
		Evidence:       base.Evidence,
		AllowedDigests: []string{facts.ImageDigest},
		RawJSON:        mustJSON(base.Spec),
	})
	if validation.Status != StatusPendingConfirm {
		t.Fatalf("validation = %s issues=%+v", validation.Status, validation.Issues)
	}
	// secret_ref 与 config_map_ref 互斥。
	bad := base.Spec
	bad.Env = []EnvVar{{Name: "X", SecretRef: &SecretRef{Name: "s", Key: "k"}, ConfigMapRef: &ConfigMapKeyRef{Name: "c", Key: "k"}}}
	badValidation := Validate(ValidationInput{Spec: bad, Evidence: base.Evidence, AllowedDigests: []string{facts.ImageDigest}, RawJSON: mustJSON(bad)})
	if badValidation.Status != StatusNeedsInput || len(badValidation.Issues) == 0 {
		t.Fatalf("expected ambiguity error: %+v", badValidation)
	}
}

func TestBuildBaselineWithLiveNotFoundKeepsRules(t *testing.T) {
	files := map[string][]byte{"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n")}
	facts := ExtractFacts(files, Options{AppName: "web", ImageRepository: "team/web", ImageDigest: "sha256:" + strings.Repeat("a", 64)})
	base := BuildBaselineWithLive(facts, &LiveState{Found: false, Namespace: "app-a", AppName: "web"})
	if base.Spec.Replicas != 1 || len(base.Spec.Ports) != 1 || base.Spec.Ports[0].ContainerPort != 3000 {
		t.Fatalf("spec = %+v", base.Spec)
	}
	if base.Evidence.ClusterSync == nil || base.Evidence.ClusterSync.Found {
		t.Fatalf("cluster sync = %+v", base.Evidence.ClusterSync)
	}
}
