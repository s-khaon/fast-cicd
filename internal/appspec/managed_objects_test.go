// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func managedTestSpec(t *testing.T) AppSpec {
	t.Helper()
	base := baselineFor(map[string][]byte{
		"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n"),
	}, Options{
		DockerfilePath:  "Dockerfile",
		AppName:         "web",
		ImageRepository: "team/web",
		ImageDigest:     testDigest,
		ImageArtifactID: "artifact-web",
	})
	spec := base.Spec
	spec.ConfigMaps = []ConfigMap{{
		Name:      "web-config",
		Data:      map[string]string{"LOG_LEVEL": "info", "app.yaml": "server:\n  port: 3000\n"},
		MountPath: "/etc/web",
	}}
	spec.Secrets = []ManagedSecret{{
		Name:       "web-secret",
		StringData: map[string]string{"DATABASE_PASSWORD": "s3cr3t"},
		MountPath:  "/etc/web-secret",
	}}
	return spec
}

func TestRenderEnvFrom(t *testing.T) {
	spec := managedTestSpec(t)
	spec.EnvFrom = []EnvFromSource{
		{SecretRef: "web-secret"},
		{ConfigMapRef: "web-config", Prefix: "APP_"},
	}
	opts := RenderOptions{Namespace: "app-a", IngressClass: "traefik", SpecHash: spec.Hash()}
	first, err := Render(spec, opts)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := Render(spec, opts)
	if err != nil {
		t.Fatalf("render twice: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("envFrom render is not deterministic")
	}
	text := string(first)
	for _, want := range []string{"envFrom:", "configMapRef:", "secretRef:", "prefix: APP_", "name: web-config", "name: web-secret"} {
		if !strings.Contains(text, want) {
			t.Fatalf("manifest missing %q:\n%s", want, text)
		}
	}
	if problems := SchemaIssues(spec); len(problems) != 0 {
		t.Fatalf("valid envFrom rejected: %+v", problems)
	}
}

func TestEnvFromValidation(t *testing.T) {
	base := managedTestSpec(t)
	cases := []struct {
		name string
		item EnvFromSource
		code string
	}{
		{name: "both refs", item: EnvFromSource{ConfigMapRef: "web-config", SecretRef: "web-secret"}, code: "ENV_FROM_REF_INVALID"},
		{name: "neither ref", item: EnvFromSource{Prefix: "APP_"}, code: "ENV_FROM_REF_INVALID"},
		{name: "bad configmap name", item: EnvFromSource{ConfigMapRef: "Bad_Name"}, code: "ENV_FROM_NAME_INVALID"},
		{name: "bad prefix", item: EnvFromSource{ConfigMapRef: "web-config", Prefix: "1APP"}, code: "ENV_FROM_PREFIX_INVALID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := base
			spec.EnvFrom = []EnvFromSource{tc.item}
			found := false
			for _, problem := range SchemaIssues(spec) {
				if problem.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected %s, got %+v", tc.code, SchemaIssues(spec))
			}
		})
	}
}

func TestRenderManagedObjects(t *testing.T) {
	spec := managedTestSpec(t)
	opts := RenderOptions{Namespace: "app-a", IngressClass: "traefik", SpecHash: spec.Hash()}
	first, err := Render(spec, opts)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := Render(spec, opts)
	if err != nil {
		t.Fatalf("render twice: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("managed objects render is not deterministic")
	}
	text := string(first)
	for _, want := range []string{
		"kind: ConfigMap",
		"kind: Secret",
		"name: web-config",
		"name: web-secret",
		"type: Opaque",
		"LOG_LEVEL: info",
		"secretName: web-secret",
		"configMap:",
		"mountPath: /etc/web",
		"mountPath: /etc/web-secret",
		"readOnly: true",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("manifest missing %q:\n%s", want, text)
		}
	}
	// Secret 明文绝不能出现在渲染清单里。
	if strings.Contains(text, "s3cr3t") {
		t.Fatalf("manifest leaks secret value:\n%s", text)
	}
	if !strings.Contains(text, base64.StdEncoding.EncodeToString([]byte("s3cr3t"))) {
		t.Fatalf("secret data must be base64 encoded:\n%s", text)
	}
	// 卷名带前缀，避免与 PVC 卷冲突。
	for _, want := range []string{"name: cm-web-config", "name: sec-web-secret"} {
		if !strings.Contains(text, want) {
			t.Fatalf("manifest missing volume %q:\n%s", want, text)
		}
	}
}

func TestManagedObjectsChangeHash(t *testing.T) {
	spec := managedTestSpec(t)
	before := spec.Hash()
	changed := spec
	changed.Secrets = []ManagedSecret{{Name: "web-secret", StringData: map[string]string{"DATABASE_PASSWORD": "rotated"}}}
	if changed.Hash() == before {
		t.Fatal("secret 值变化必须改变 spec hash，否则 plan/revision 无法区分")
	}
	first, err := Render(spec, RenderOptions{Namespace: "app-a", SpecHash: spec.Hash()})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Render(changed, RenderOptions{Namespace: "app-a", SpecHash: changed.Hash()})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("secret 值变化必须改变渲染清单")
	}
	if diff := Diff(first, second); !strings.Contains(diff, "DATABASE_PASSWORD") {
		t.Fatalf("diff 应展示 Secret 变化: %s", diff)
	}
}

func TestManagedObjectsValidation(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*AppSpec)
		wantBad string
	}{
		{
			name:    "名称缺少应用名前缀",
			mutate:  func(spec *AppSpec) { spec.ConfigMaps = []ConfigMap{{Name: "shared-config"}} },
			wantBad: CodeConfigMapInvalid,
		},
		{
			name:    "挂载到禁止路径",
			mutate:  func(spec *AppSpec) { spec.ConfigMaps = []ConfigMap{{Name: "web-config", MountPath: "/proc"}} },
			wantBad: CodeConfigMapInvalid,
		},
		{
			name: "挂载路径与 PVC 挂载冲突",
			mutate: func(spec *AppSpec) {
				spec.VolumeMounts = []VolumeMount{{Name: "data", MountPath: "/etc/web"}}
				spec.Volumes = []Volume{{Name: "data", PersistentVolumeClaim: &PersistentVolumeClaim{ClaimName: "data"}}}
				spec.ConfigMaps = []ConfigMap{{Name: "web-config", MountPath: "/etc/web"}}
			},
			wantBad: CodeConfigMapInvalid,
		},
		{
			name: "Secret 键名非法",
			mutate: func(spec *AppSpec) {
				spec.Secrets = []ManagedSecret{{Name: "web-secret", StringData: map[string]string{"bad key!": "v"}}}
			},
			wantBad: CodeSecretInvalid,
		},
		{
			name: "Secret 名称重复",
			mutate: func(spec *AppSpec) {
				spec.Secrets = []ManagedSecret{{Name: "web-secret"}, {Name: "web-secret"}}
			},
			wantBad: CodeSecretInvalid,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := managedTestSpec(t)
			spec.ConfigMaps, spec.Secrets = nil, nil
			tc.mutate(&spec)
			raw, _ := json.Marshal(spec)
			in := ValidationInput{
				Spec:           spec,
				Evidence:       baselineFor(map[string][]byte{"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n")}, testOptions("web")).Evidence,
				AllowedDigests: []string{testDigest},
				RawJSON:        raw,
			}
			assertIssueCode(t, Validate(in), tc.wantBad)
		})
	}
}

func TestMaskAndMergeSecrets(t *testing.T) {
	spec := managedTestSpec(t)
	masked := spec.MaskSecrets()
	if masked.Secrets[0].StringData["DATABASE_PASSWORD"] != MaskedSecretValue {
		t.Fatalf("返回给前端前必须打码: %+v", masked.Secrets)
	}
	if spec.Secrets[0].StringData["DATABASE_PASSWORD"] != "s3cr3t" {
		t.Fatal("MaskSecrets 不能修改原 spec")
	}
	// 前端原样回传打码值时，服务端恢复旧值。
	patched := masked
	patched.Replicas = 3
	merged := MergeMaskedSecrets(spec, patched)
	if merged.Secrets[0].StringData["DATABASE_PASSWORD"] != "s3cr3t" {
		t.Fatalf("打码值必须恢复为旧值: %+v", merged.Secrets)
	}
	// 用户显式写入新值时保留新值。
	rotated := masked
	rotated.Secrets = []ManagedSecret{{Name: "web-secret", StringData: map[string]string{"DATABASE_PASSWORD": "new"}}}
	if got := MergeMaskedSecrets(spec, rotated).Secrets[0].StringData["DATABASE_PASSWORD"]; got != "new" {
		t.Fatalf("显式新值不应被覆盖: %s", got)
	}
}
