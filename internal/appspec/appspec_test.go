// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var testDigest = "sha256:" + strings.Repeat("a", 64)

func testOptions(appName string) Options {
	return Options{
		DockerfilePath:  "Dockerfile",
		AppName:         appName,
		ImageRepository: "team/" + appName,
		ImageDigest:     testDigest,
		ImageArtifactID: "artifact-" + appName,
	}
}

func baselineFor(files map[string][]byte, opts Options) Baseline {
	return BuildBaseline(ExtractFacts(files, opts))
}

func TestFiveRepoAutoFill(t *testing.T) {
	cases := []struct {
		name          string
		appName       string
		files         map[string][]byte
		wantType      string
		wantPort      int
		wantSensitive string
	}{
		{
			name:    "node",
			appName: "node-app",
			files: map[string][]byte{
				"Dockerfile":   []byte("FROM node:20\nENV NODE_ENV=production\nEXPOSE 3000\nCMD [\"node\",\"server.js\"]\n"),
				"package.json": []byte(`{"name":"node-app"}`),
				".env.example": []byte("LOG_LEVEL=info\nDATABASE_PASSWORD=changeme\n"),
			},
			wantType:      "node",
			wantPort:      3000,
			wantSensitive: "DATABASE_PASSWORD",
		},
		{
			name:    "python",
			appName: "python-app",
			files: map[string][]byte{
				"Dockerfile":       []byte("FROM python:3.12\nEXPOSE 8000\n"),
				"requirements.txt": []byte("flask==3.0.0\n"),
				".env.example":     []byte("LOG_LEVEL=debug\nAPI_TOKEN=your-token-here\n"),
			},
			wantType:      "python",
			wantPort:      8000,
			wantSensitive: "API_TOKEN",
		},
		{
			name:    "go",
			appName: "go-app",
			files: map[string][]byte{
				"Dockerfile": []byte("FROM golang:1.25\nEXPOSE 8080\n"),
				"go.mod":     []byte("module example.com/go-app\n"),
			},
			wantType: "go",
			wantPort: 8080,
		},
		{
			name:    "java",
			appName: "java-app",
			files: map[string][]byte{
				"Dockerfile": []byte("FROM eclipse-temurin:21\nENV JAVA_OPTS=-Xmx512m\nEXPOSE 8080\n"),
				"pom.xml":    []byte("<project></project>"),
			},
			wantType: "java",
			wantPort: 8080,
		},
		{
			name:    "static",
			appName: "static-site",
			files: map[string][]byte{
				"Dockerfile": []byte("FROM nginx:1.27\nEXPOSE 80\n"),
				"index.html": []byte("<html></html>"),
			},
			wantType: "static",
			wantPort: 80,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := testOptions(tc.appName)
			base := baselineFor(tc.files, opts)
			spec := base.Spec
			if base.Evidence.Facts.DetectedType != tc.wantType {
				t.Fatalf("detected type = %s, want %s", base.Evidence.Facts.DetectedType, tc.wantType)
			}
			if len(spec.Ports) == 0 || spec.Ports[0].ContainerPort != tc.wantPort {
				t.Fatalf("ports = %+v, want first %d", spec.Ports, tc.wantPort)
			}
			if got := base.Evidence.FillRate; got < 0.8 {
				t.Fatalf("fill rate = %.2f, want >= 0.8", got)
			}
			if problems := SchemaIssues(spec); len(problems) != 0 {
				t.Fatalf("schema problems: %+v", problems)
			}
			meta, ok := base.Evidence.Get("ports[0].container_port")
			if !ok || meta.Confidence < MinConfidence || !strings.Contains(meta.Source, "Dockerfile:") {
				t.Fatalf("port evidence = %+v", meta)
			}
			if tc.wantSensitive != "" {
				found := false
				for i, env := range spec.Env {
					if env.Name != tc.wantSensitive {
						continue
					}
					found = true
					if env.Value != "" {
						t.Fatalf("sensitive env %s must not be filled from example", env.Name)
					}
					envMeta, _ := base.Evidence.Get("env[" + itoa(i) + "].value")
					if envMeta.Confidence >= MinConfidence || !envMeta.Required {
						t.Fatalf("sensitive env evidence = %+v", envMeta)
					}
				}
				if !found {
					t.Fatalf("env %s not extracted", tc.wantSensitive)
				}
			}
			validation := Validate(ValidationInput{
				Spec:           spec,
				Evidence:       base.Evidence,
				AllowedDigests: []string{testDigest},
				RawJSON:        mustJSON(spec),
			})
			if tc.wantSensitive != "" {
				// 示例文件中的敏感值不会被回填，必须等待用户确认。
				if validation.Status != StatusNeedsInput {
					t.Fatalf("status = %s, want NEEDS_INPUT", validation.Status)
				}
			} else if validation.Status != StatusPendingConfirm {
				t.Fatalf("status = %s issues=%+v", validation.Status, validation.Issues)
			}
		})
	}
}

func TestManifestEvidenceUsesExistingResources(t *testing.T) {
	manifest := `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  replicas: 3
  template:
    spec:
      containers:
        - name: web
          image: harbor.example.com/team/web:old
          ports:
            - containerPort: 9090
          resources:
            requests:
              cpu: 250m
              memory: 256Mi
            limits:
              cpu: "1"
              memory: 1Gi
          readinessProbe:
            httpGet:
              path: /ready
              port: 9090
`
	ingress := `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: web
spec:
  rules:
    - host: web.apps.example.com
      http:
        paths:
          - path: /app
            pathType: Prefix
            backend:
              service:
                name: web
                port:
                  number: 9090
  tls:
    - hosts:
        - web.apps.example.com
      secretName: web-tls
`
	base := baselineFor(map[string][]byte{
		"Dockerfile":          []byte("FROM scratch\nEXPOSE 9090\n"),
		"k8s/deployment.yaml": []byte(manifest),
		"k8s/ingress.yaml":    []byte(ingress),
	}, testOptions("web"))
	spec := base.Spec
	if spec.Replicas != 3 {
		t.Fatalf("replicas = %d", spec.Replicas)
	}
	if spec.Ports[0].ContainerPort != 9090 {
		t.Fatalf("ports = %+v", spec.Ports)
	}
	if spec.Resources.Requests.CPU != "250m" || spec.Resources.Requests.Memory != "256Mi" {
		t.Fatalf("resources = %+v", spec.Resources)
	}
	if spec.Probes.Readiness == nil || spec.Probes.Readiness.Path != "/ready" {
		t.Fatalf("probes = %+v", spec.Probes)
	}
	if !spec.Ingress.Enabled || spec.Ingress.Host != "web.apps.example.com" || spec.Ingress.Path != "/app" || !spec.Ingress.TLS {
		t.Fatalf("ingress = %+v", spec.Ingress)
	}
	for _, path := range []string{"replicas", "resources.requests.cpu", "ingress.host"} {
		meta, ok := base.Evidence.Get(path)
		if !ok || meta.Confidence != 1 || meta.Origin != OriginManifest {
			t.Fatalf("%s evidence = %+v", path, meta)
		}
	}
	if !strings.Contains(base.Evidence.Fields["ingress.host"].Source, "k8s/ingress.yaml:") {
		t.Fatalf("ingress source = %s", base.Evidence.Fields["ingress.host"].Source)
	}
}

func TestValidateSemanticInterceptions(t *testing.T) {
	base := baselineFor(map[string][]byte{
		"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n"),
	}, testOptions("web"))
	base.Spec.Ingress = Ingress{Enabled: true, Host: "web.apps.example.com", Path: "/", PathType: "Prefix"}
	base.Evidence.Set("ingress.host", FieldMeta{Source: "user", Confidence: 1, Required: true, Origin: OriginUser})
	base.Evidence.Set("ingress.path", FieldMeta{Source: "user", Confidence: 1, Required: true, Origin: OriginUser})

	makeInput := func() ValidationInput {
		spec := base.Spec
		raw, _ := json.Marshal(spec)
		return ValidationInput{
			Spec:           spec,
			Evidence:       base.Evidence,
			AllowedDigests: []string{testDigest},
			RawJSON:        raw,
		}
	}

	t.Run("port_not_exposed", func(t *testing.T) {
		in := makeInput()
		in.Spec.Ports[0].ContainerPort = 8080
		in.Spec.Ports[0].ServicePort = 8080
		in.Spec.Probes.Readiness.Port = 8080
		in.RawJSON, _ = json.Marshal(in.Spec)
		assertIssueCode(t, Validate(in), "PORT_NOT_EXPOSED")
	})
	t.Run("image_not_digest", func(t *testing.T) {
		in := makeInput()
		in.Spec.Image.Digest = "harbor.example.com/team/web:latest"
		in.RawJSON, _ = json.Marshal(in.Spec)
		assertIssueCode(t, Validate(in), "IMAGE_INVALID_DIGEST")
	})
	t.Run("image_not_pushed", func(t *testing.T) {
		in := makeInput()
		in.AllowedDigests = []string{"sha256:" + strings.Repeat("b", 64)}
		assertIssueCode(t, Validate(in), "IMAGE_NOT_PUSHED")
	})
	t.Run("privileged", func(t *testing.T) {
		in := makeInput()
		in.RawJSON = []byte(`{"spec":{"securityContext":{"privileged":true}}}`)
		assertIssueCode(t, Validate(in), "FORBIDDEN_FIELD")
	})
	t.Run("host_path", func(t *testing.T) {
		in := makeInput()
		in.RawJSON = []byte(`{"spec":{"volumes":[{"hostPath":{"path":"/etc"}}]}}`)
		assertIssueCode(t, Validate(in), "FORBIDDEN_FIELD")
	})
	t.Run("host_network", func(t *testing.T) {
		in := makeInput()
		in.RawJSON = []byte(`{"spec":{"hostNetwork":true}}`)
		assertIssueCode(t, Validate(in), "FORBIDDEN_FIELD")
	})
	t.Run("host_conflict", func(t *testing.T) {
		in := makeInput()
		in.ExistingHosts = []string{"web.apps.example.com"}
		assertIssueCode(t, Validate(in), "HOST_CONFLICT")
	})
	t.Run("docker_sock", func(t *testing.T) {
		in := makeInput()
		in.RawJSON = []byte(`{"volumes":[{"hostPath":{"path":"/var/run/docker.sock"}}]}`)
		assertIssueCode(t, Validate(in), "FORBIDDEN_FIELD")
	})
	t.Run("run_as_root", func(t *testing.T) {
		in := makeInput()
		in.RawJSON = []byte(`{"securityContext":{"runAsUser":0}}`)
		assertIssueCode(t, Validate(in), "FORBIDDEN_FIELD")
	})
	t.Run("quota_exceeded", func(t *testing.T) {
		in := makeInput()
		in.Quota = map[string]string{"requests.cpu": "50m", "requests.memory": "64Mi"}
		assertIssueCode(t, Validate(in), "QUOTA_EXCEEDED")
	})
}

func assertIssueCode(t *testing.T, result ValidationResult, code string) {
	t.Helper()
	if result.Status != StatusNeedsInput {
		t.Fatalf("status = %s, issues=%+v", result.Status, result.Issues)
	}
	for _, issue := range result.Issues {
		if issue.Code == code {
			return
		}
	}
	t.Fatalf("issue %s not found: %+v", code, result.Issues)
}

func TestRenderDeterministic(t *testing.T) {
	base := baselineFor(map[string][]byte{
		"Dockerfile":   []byte("FROM node:20\nEXPOSE 3000\n"),
		".env.example": []byte("LOG_LEVEL=info\n"),
	}, Options{
		DockerfilePath:  "Dockerfile",
		AppName:         "web",
		BaseDomain:      "apps.example.com",
		ImageRepository: "team/web",
		ImageDigest:     testDigest,
		ImageArtifactID: "artifact-web",
	})
	opts := RenderOptions{Namespace: "app-a", IngressClass: "traefik", SpecHash: base.Spec.Hash()}
	first, err := Render(base.Spec, opts)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := Render(base.Spec, opts)
	if err != nil {
		t.Fatalf("render twice: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("render is not deterministic")
	}
	text := string(first)
	for _, want := range []string{"kind: Deployment", "kind: Service", "kind: Ingress", "image: team/web@" + testDigest, "runAsNonRoot: true"} {
		if !strings.Contains(text, want) {
			t.Fatalf("manifest missing %q:\n%s", want, text)
		}
	}
	for _, forbidden := range []string{"creationTimestamp", "privileged", "hostPath", "hostNetwork", "helm.sh"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("manifest contains forbidden %q", forbidden)
		}
	}
	other, err := Render(base.Spec, RenderOptions{Namespace: "app-b", IngressClass: "traefik", SpecHash: base.Spec.Hash()})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, other) {
		t.Fatal("namespace must affect manifest")
	}
}

func TestDiffAndPlanLifecycle(t *testing.T) {
	previous := []byte("kind: Deployment\nmetadata:\n  name: web\nspec:\n  replicas: 1\n")
	next := []byte("kind: Deployment\nmetadata:\n  name: web\nspec:\n  replicas: 2\n")
	diff := Diff(previous, next)
	if !strings.Contains(diff, "-  replicas: 1") || !strings.Contains(diff, "+  replicas: 2") {
		t.Fatalf("diff = %s", diff)
	}
	if Diff(previous, previous) != "" {
		t.Fatal("identical manifest must have empty diff")
	}
	if Diff(nil, next) == "" {
		t.Fatal("first deployment diff must show additions")
	}

	base := PlanInput{SpecHash: "h1", TargetID: "t1", Namespace: "app-a", ImageDigest: testDigest, IssuedAt: "2026-01-01T00:00:00Z"}
	hash := ComputePlanHash(base)
	if hash != ComputePlanHash(base) {
		t.Fatal("plan hash must be deterministic")
	}
	changed := base
	changed.ImageDigest = "sha256:" + strings.Repeat("b", 64)
	if ComputePlanHash(changed) == hash {
		t.Fatal("digest change must change plan hash")
	}
	changed = base
	changed.Namespace = "app-b"
	if ComputePlanHash(changed) == hash {
		t.Fatal("namespace change must change plan hash")
	}

	now := time.Now()
	expires := now.Add(30 * time.Minute)
	if state := EvaluatePlan(now, expires, nil, nil); !state.Usable {
		t.Fatalf("state = %+v", state)
	}
	if err := VerifyPlan(now, now.Add(-time.Minute), nil, nil); err == nil {
		t.Fatal("expired plan must be rejected")
	}
	invalidated := now
	if err := VerifyPlan(now, expires, &invalidated, nil); err == nil {
		t.Fatal("invalidated plan must be rejected")
	}
	if err := VerifyPlan(now, expires, nil, &invalidated); err == nil {
		t.Fatal("used plan must be rejected")
	}
}

func TestMarkUserEditsClearsLowConfidence(t *testing.T) {
	base := baselineFor(map[string][]byte{
		"Dockerfile":   []byte("FROM node:20\nEXPOSE 3000\n"),
		".env.example": []byte("DB_PASSWORD=changeme\n"),
	}, testOptions("web"))
	base.Spec.Ingress = Ingress{Enabled: true, Host: "web.apps.example.com", Path: "/", PathType: "Prefix"}
	base.Evidence.Set("ingress.host", FieldMeta{Source: "rule:base-domain", Confidence: 0.55, Required: true, Origin: OriginRule})
	base.Evidence.Set("ingress.path", FieldMeta{Source: "rule:default-path", Confidence: 0.9, Required: true, Origin: OriginRule})
	base.Evidence.FillRate = FillRate(base.Spec, base.Evidence)

	before := Validate(ValidationInput{Spec: base.Spec, Evidence: base.Evidence, AllowedDigests: []string{testDigest}, RawJSON: mustJSON(base.Spec)})
	if before.Status != StatusNeedsInput {
		t.Fatalf("expected NEEDS_INPUT, got %s", before.Status)
	}
	edited := base.Spec
	edited.Ingress.Host = "confirmed.apps.example.com"
	for i := range edited.Env {
		if edited.Env[i].Name == "DB_PASSWORD" {
			edited.Env[i].SecretRef = &SecretRef{Name: "web-secrets", Key: "db-password"}
		}
	}
	appspecEvidence := base.Evidence
	MarkUserEdits(base.Spec, edited, &appspecEvidence)
	after := Validate(ValidationInput{Spec: edited, Evidence: appspecEvidence, AllowedDigests: []string{testDigest}, RawJSON: mustJSON(edited)})
	if after.Status != StatusPendingConfirm {
		t.Fatalf("after edit status = %s issues=%+v", after.Status, after.Issues)
	}
	if meta, _ := appspecEvidence.Get("ingress.host"); meta.Confidence != 1 || meta.Origin != OriginUser {
		t.Fatalf("ingress meta = %+v", meta)
	}
}

func TestMarkUserEditsPrunesRemovedEnv(t *testing.T) {
	base := baselineFor(map[string][]byte{
		"Dockerfile":   []byte("FROM node:20\nEXPOSE 3000\n"),
		".env.example": []byte("API_KEY=\nDB_URL=\n"),
	}, testOptions("web"))
	if len(base.Spec.Env) == 0 {
		t.Fatal("expected baseline env")
	}
	edited := base.Spec
	edited.Env = nil
	edited.EnvFrom = []EnvFromSource{{ConfigMapRef: "web-config"}}

	ev := base.Evidence
	MarkUserEdits(base.Spec, edited, &ev)
	for path := range ev.Fields {
		if strings.HasPrefix(path, "env[") {
			t.Fatalf("stale env evidence kept: %s", path)
		}
	}
	validation := Validate(ValidationInput{Spec: edited, Evidence: ev, AllowedDigests: []string{testDigest}, RawJSON: mustJSON(edited)})
	for _, issue := range validation.Issues {
		if strings.HasPrefix(issue.Field, "env[") {
			t.Fatalf("stale env issue: %+v", issue)
		}
	}
}

func TestSchemaJSONIsValid(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(SchemaJSON), &schema); err != nil {
		t.Fatalf("schema JSON invalid: %v", err)
	}
	if schema["$id"] == nil {
		t.Fatal("schema missing $id")
	}
}

func TestReadSnapshotFiles(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	files := map[string]string{
		"acme-main/Dockerfile":       "FROM node:20\nEXPOSE 3000\n",
		"acme-main/.env.example":     "LOG_LEVEL=info\n",
		"acme-main/k8s/service.yaml": "kind: Service\n",
		"acme-main/assets/photo.png": strings.Repeat("x", 2048),
	}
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
	got, err := ReadSnapshotFiles(bytes.NewReader(buf.Bytes()), DefaultSnapshotLimits())
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if _, ok := got["Dockerfile"]; !ok {
		t.Fatalf("top-level dir not stripped: %v", keys(got))
	}
	if _, ok := got["assets/photo.png"]; ok {
		t.Fatal("binary asset should be filtered")
	}
	facts := ExtractFacts(got, testOptions("web"))
	if len(facts.ExposedPorts) != 1 || facts.ExposedPorts[0] != 3000 {
		t.Fatalf("facts = %+v", facts)
	}
}

func mustJSON(v any) []byte {
	body, _ := json.Marshal(v)
	return body
}

func keys(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	digits := [20]byte{}
	pos := len(digits)
	for v > 0 {
		pos--
		digits[pos] = byte('0' + v%10)
		v /= 10
	}
	return string(digits[pos:])
}

// TestBaselineSkipsReservedRuntimeEnv 防止把 .env.example 里的 PATH/HOME 写进 Pod：
// PATH=/opt/venv/bin:${PATH} 不会被 Kubernetes 展开，容器会找不到 sh。
func TestBaselineSkipsReservedRuntimeEnv(t *testing.T) {
	baseline := BuildBaseline(Facts{
		AppName:         "app",
		ImageRepository: "team/app",
		ImageDigest:     testDigest,
		EnvExample: map[string]string{
			"PATH":    "/opt/venv/bin:${PATH}",
			"HOME":    "/app",
			"APP_ENV": "production",
		},
	})
	for _, env := range baseline.Spec.Env {
		if reservedRuntimeEnv[env.Name] {
			t.Fatalf("reserved env %s should be skipped", env.Name)
		}
	}
	if len(baseline.Spec.Env) != 1 || baseline.Spec.Env[0].Name != "APP_ENV" {
		t.Fatalf("env = %+v", baseline.Spec.Env)
	}
}

// TestValidateRejectsShellExpansion 校验 ${VAR} 字面量会在 apply 后被拒绝，而不是运行时才崩。
func TestValidateRejectsShellExpansion(t *testing.T) {
	spec := AppSpec{
		SchemaVersion: SchemaVersion,
		App:           AppInfo{Name: "app"},
		Image:         ImageSpec{Repository: "team/app", Digest: testDigest},
		Ports:         []Port{{ContainerPort: 8080}},
		Env:           []EnvVar{{Name: "PATH", Value: "/opt/venv/bin:${PATH}"}},
	}
	validation := Validate(ValidationInput{Spec: spec, RawJSON: mustJSON(spec)})
	found := false
	for _, issue := range validation.Issues {
		if issue.Code == "ENV_VALUE_NOT_EXPANDED" {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v", validation.Issues)
	}
}
