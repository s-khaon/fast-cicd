// SPDX-License-Identifier: Apache-2.0

package appspec

import (
	"bytes"
	"strings"
	"testing"
)

// legacyNoVolumesGolden 是引入存储能力之前的渲染结果，用于字节级回归。
const legacyNoVolumesGolden = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: app-a
  labels:
    app.kubernetes.io/instance: web
    app.kubernetes.io/managed-by: fast-cicd
    app.kubernetes.io/name: web
  annotations:
    fast-cicd.io/app-spec-hash: deadbeef
    fast-cicd.io/managed-by: fast-cicd
spec:
  replicas: 2
  selector:
    matchLabels:
      app.kubernetes.io/instance: web
      app.kubernetes.io/name: web
  strategy:
    type: RollingUpdate
    rollingUpdate:
      maxSurge: 25%
      maxUnavailable: 25%
  template:
    metadata:
      name: ""
      labels:
        app.kubernetes.io/instance: web
        app.kubernetes.io/managed-by: fast-cicd
        app.kubernetes.io/name: web
      annotations:
        fast-cicd.io/app-spec-hash: deadbeef
        fast-cicd.io/managed-by: fast-cicd
    spec:
      containers:
        - name: web
          image: team/web@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
          imagePullPolicy: IfNotPresent
          ports:
            - name: http
              containerPort: 3000
              protocol: TCP
            - name: metrics
              containerPort: 9090
              protocol: TCP
          env:
            - name: DB_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: web-secrets
                  key: db-password
            - name: LOG_LEVEL
              value: info
          resources:
            requests:
              cpu: 100m
              memory: 128Mi
            limits:
              cpu: 500m
              memory: 512Mi
          readinessProbe:
            httpGet:
              path: /healthz
              port: 3000
            initialDelaySeconds: 5
            periodSeconds: 10
            timeoutSeconds: 2
            failureThreshold: 3
          livenessProbe:
            httpGet:
              path: /livez
              port: 3000
            initialDelaySeconds: 15
            periodSeconds: 10
            timeoutSeconds: 2
            failureThreshold: 3
          securityContext:
            allowPrivilegeEscalation: false
            runAsNonRoot: true
            readOnlyRootFilesystem: false
      securityContext:
        runAsNonRoot: true
        seccompProfile:
          type: RuntimeDefault
      imagePullSecrets:
        - name: fast-cicd-registry
  progressDeadlineSeconds: 300
---
apiVersion: v1
kind: Service
metadata:
  name: web
  namespace: app-a
  labels:
    app.kubernetes.io/instance: web
    app.kubernetes.io/managed-by: fast-cicd
    app.kubernetes.io/name: web
  annotations:
    fast-cicd.io/app-spec-hash: deadbeef
    fast-cicd.io/managed-by: fast-cicd
spec:
  type: ClusterIP
  selector:
    app.kubernetes.io/instance: web
    app.kubernetes.io/name: web
  ports:
    - name: http
      port: 80
      targetPort: 3000
      protocol: TCP
    - name: metrics
      port: 9090
      targetPort: 9090
      protocol: TCP
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: web
  namespace: app-a
  labels:
    app.kubernetes.io/instance: web
    app.kubernetes.io/managed-by: fast-cicd
    app.kubernetes.io/name: web
  annotations:
    fast-cicd.io/app-spec-hash: deadbeef
    fast-cicd.io/managed-by: fast-cicd
spec:
  ingressClassName: traefik
  rules:
    - host: web.apps.example.com
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: web
                port:
                  number: 80
  tls:
    - hosts:
        - web.apps.example.com
      secretName: web-tls
`

func legacySpec() AppSpec {
	return AppSpec{
		SchemaVersion: SchemaVersion,
		App:           AppInfo{Name: "web"},
		Image:         ImageSpec{Repository: "team/web", Digest: testDigest, ImagePullPolicy: "IfNotPresent"},
		Replicas:      2,
		Ports: []Port{
			{Name: "http", ContainerPort: 3000, ServicePort: 80, Protocol: "TCP"},
			{Name: "metrics", ContainerPort: 9090, ServicePort: 9090, Protocol: "TCP"},
		},
		Env: []EnvVar{
			{Name: "LOG_LEVEL", Value: "info"},
			{Name: "DB_PASSWORD", SecretRef: &SecretRef{Name: "web-secrets", Key: "db-password"}},
		},
		Resources: Resources{
			Requests: ResourceList{CPU: "100m", Memory: "128Mi"},
			Limits:   ResourceList{CPU: "500m", Memory: "512Mi"},
		},
		Probes: Probes{
			Readiness: &Probe{Path: "/healthz", Port: 3000, InitialDelaySeconds: 5, PeriodSeconds: 10, TimeoutSeconds: 2, FailureThreshold: 3},
			Liveness:  &Probe{Path: "/livez", Port: 3000, InitialDelaySeconds: 15, PeriodSeconds: 10, TimeoutSeconds: 2, FailureThreshold: 3},
		},
		Ingress:  Ingress{Enabled: true, Host: "web.apps.example.com", Path: "/", PathType: "Prefix", TLS: true, TLSSecret: "web-tls"},
		Strategy: Strategy{Type: "RollingUpdate", MaxSurge: "25%", MaxUnavailable: "25%"},
	}
}

func legacyRenderOptions() RenderOptions {
	return RenderOptions{
		Namespace: "app-a", IngressClass: "traefik", SpecHash: "deadbeef", ImagePullSecret: "fast-cicd-registry",
		ProgressDeadlineSecond: 300,
	}
}

// TestRenderLegacySpecGolden 保证不填 volumes 时渲染结果与引入存储能力之前逐字节一致。
func TestRenderLegacySpecGolden(t *testing.T) {
	want := []byte(legacyNoVolumesGolden)
	got, err := Render(legacySpec(), legacyRenderOptions())
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("legacy render changed:\n--- want ---\n%s\n--- got ---\n%s", want, got)
	}
}

func volumeSpec() AppSpec {
	spec := legacySpec()
	spec.Ingress = Ingress{Enabled: false}
	spec.Volumes = []Volume{
		{Name: "zeta", PersistentVolumeClaim: &PersistentVolumeClaim{ClaimName: "pvc-zeta"}},
		{Name: "alpha", PersistentVolumeClaim: &PersistentVolumeClaim{ClaimName: "pvc-alpha", ReadOnly: true}},
	}
	spec.VolumeMounts = []VolumeMount{
		{Name: "zeta", MountPath: "/var/lib/zeta", SubPath: "tenant-a"},
		{Name: "alpha", MountPath: "/etc/alpha", ReadOnly: true},
	}
	return spec
}

func TestRenderVolumesDeterministicAndSorted(t *testing.T) {
	spec := volumeSpec()
	opts := legacyRenderOptions()
	first, err := Render(spec, opts)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := Render(spec, opts)
	if err != nil {
		t.Fatalf("render twice: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("render with volumes is not deterministic")
	}
	text := string(first)
	for _, want := range []string{
		"volumes:\n        - name: alpha\n          persistentVolumeClaim:\n            claimName: pvc-alpha\n            readOnly: true\n        - name: zeta\n          persistentVolumeClaim:\n            claimName: pvc-zeta",
		"volumeMounts:\n            - name: alpha\n              mountPath: /etc/alpha\n              readOnly: true\n            - name: zeta\n              mountPath: /var/lib/zeta\n              subPath: tenant-a",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("manifest missing %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "volumes:") > strings.Index(text, "containers:") {
		t.Fatal("pod volumes must be rendered before containers")
	}
	// 反序输入必须得到相同字节，避免 map/数组顺序影响 plan hash。
	reversed := volumeSpec()
	reversed.Volumes = []Volume{reversed.Volumes[1], reversed.Volumes[0]}
	reversed.VolumeMounts = []VolumeMount{reversed.VolumeMounts[1], reversed.VolumeMounts[0]}
	third, err := Render(reversed, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, third) {
		t.Fatal("volume order must not change rendered bytes")
	}
}

func TestSpecAndPlanHashCoverVolumes(t *testing.T) {
	plain := legacySpec()
	withVolumes := volumeSpec()
	if plain.Hash() == withVolumes.Hash() {
		t.Fatal("spec hash must cover volumes")
	}
	base := PlanInput{SpecHash: plain.Hash(), TargetID: "t1", Namespace: "app-a", ImageDigest: testDigest, IssuedAt: "2026-01-01T00:00:00Z"}
	changed := base
	changed.SpecHash = withVolumes.Hash()
	if ComputePlanHash(base) == ComputePlanHash(changed) {
		t.Fatal("plan hash must change when volumes change")
	}
}

func TestVolumeSchemaValidation(t *testing.T) {
	base := baselineFor(map[string][]byte{
		"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n"),
	}, testOptions("web"))
	makeInput := func(mutate func(*AppSpec)) ValidationInput {
		spec := base.Spec
		spec.Volumes = []Volume{{Name: "data", PersistentVolumeClaim: &PersistentVolumeClaim{ClaimName: "app-data"}}}
		spec.VolumeMounts = []VolumeMount{{Name: "data", MountPath: "/data"}}
		mutate(&spec)
		return ValidationInput{
			Spec:           spec,
			Evidence:       base.Evidence,
			AllowedDigests: []string{testDigest},
			RawJSON:        mustJSON(spec),
		}
	}
	cases := []struct {
		name   string
		mutate func(*AppSpec)
		code   string
	}{
		{"volume_name_invalid", func(s *AppSpec) { s.Volumes[0].Name = "Data_1" }, CodeVolumeInvalid},
		{"volume_name_duplicate", func(s *AppSpec) { s.Volumes = append(s.Volumes, s.Volumes[0]) }, CodeVolumeInvalid},
		{"claim_invalid", func(s *AppSpec) { s.Volumes[0].PersistentVolumeClaim.ClaimName = "App_Data" }, CodeVolumeInvalid},
		{"host_path_forbidden", func(s *AppSpec) {
			s.Volumes[0].PersistentVolumeClaim = nil
			s.Volumes[0].HostPath = &HostPathVolume{Path: "/etc"}
		}, CodeVolumeInvalid},
		{"host_path_relative", func(s *AppSpec) {
			s.Volumes[0].PersistentVolumeClaim = nil
			s.Volumes[0].HostPath = &HostPathVolume{Path: "data/app"}
		}, CodeVolumeInvalid},
		{"host_path_dotdot", func(s *AppSpec) {
			s.Volumes[0].PersistentVolumeClaim = nil
			s.Volumes[0].HostPath = &HostPathVolume{Path: "/data/../etc"}
		}, CodeVolumeInvalid},
		{"host_path_type_unsupported", func(s *AppSpec) {
			s.Volumes[0].PersistentVolumeClaim = nil
			s.Volumes[0].HostPath = &HostPathVolume{Path: "/data/app", Type: "Socket"}
		}, CodeVolumeInvalid},
		{"volume_source_missing", func(s *AppSpec) { s.Volumes[0].PersistentVolumeClaim = nil }, CodeVolumeInvalid},
		{"volume_source_both", func(s *AppSpec) { s.Volumes[0].HostPath = &HostPathVolume{Path: "/data/app"} }, CodeVolumeInvalid},
		{"mount_missing_volume", func(s *AppSpec) { s.VolumeMounts[0].Name = "other" }, CodeVolumeMountInvalid},
		{"mount_duplicate_name", func(s *AppSpec) {
			s.VolumeMounts = append(s.VolumeMounts, VolumeMount{Name: "data", MountPath: "/data-2"})
		}, CodeVolumeMountInvalid},
		{"mount_path_relative", func(s *AppSpec) { s.VolumeMounts[0].MountPath = "data" }, CodeVolumeMountInvalid},
		{"mount_path_root", func(s *AppSpec) { s.VolumeMounts[0].MountPath = "/" }, CodeVolumeMountInvalid},
		{"mount_path_proc", func(s *AppSpec) { s.VolumeMounts[0].MountPath = "/proc/sys" }, CodeVolumeMountInvalid},
		{"mount_path_dev", func(s *AppSpec) { s.VolumeMounts[0].MountPath = "/dev" }, CodeVolumeMountInvalid},
		{"mount_path_dotdot", func(s *AppSpec) { s.VolumeMounts[0].MountPath = "/data/../etc" }, CodeVolumeMountInvalid},
		{"mount_path_duplicate", func(s *AppSpec) {
			s.Volumes = append(s.Volumes, Volume{Name: "logs", PersistentVolumeClaim: &PersistentVolumeClaim{ClaimName: "app-logs"}})
			s.VolumeMounts = append(s.VolumeMounts, VolumeMount{Name: "logs", MountPath: "/data"})
		}, CodeVolumeMountInvalid},
		{"sub_path_absolute", func(s *AppSpec) { s.VolumeMounts[0].SubPath = "/tenant" }, CodeVolumeMountInvalid},
		{"sub_path_dotdot", func(s *AppSpec) { s.VolumeMounts[0].SubPath = "a/../../b" }, CodeVolumeMountInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertIssueCode(t, Validate(makeInput(tc.mutate)), tc.code)
		})
	}

	valid := Validate(makeInput(func(*AppSpec) {}))
	if valid.Status != StatusPendingConfirm {
		t.Fatalf("valid volumes status = %s issues=%+v", valid.Status, valid.Issues)
	}

	hostPathSpec := base.Spec
	hostPathSpec.Volumes = []Volume{{Name: "data", HostPath: &HostPathVolume{Path: "/data/esp-control-web", Type: "DirectoryOrCreate"}}}
	hostPathSpec.VolumeMounts = []VolumeMount{{Name: "data", MountPath: "/data"}}
	if got := Validate(ValidationInput{
		Spec: hostPathSpec, Evidence: base.Evidence, AllowedDigests: []string{testDigest}, RawJSON: mustJSON(hostPathSpec),
	}); got.Status != StatusPendingConfirm {
		t.Fatalf("valid hostPath status = %s issues=%+v", got.Status, got.Issues)
	}
}

func TestRenderHostPathVolume(t *testing.T) {
	spec := legacySpec()
	spec.Ingress = Ingress{Enabled: false}
	spec.Volumes = []Volume{{Name: "data", HostPath: &HostPathVolume{Path: "/data/esp-control-web", Type: "DirectoryOrCreate"}}}
	spec.VolumeMounts = []VolumeMount{{Name: "data", MountPath: "/data"}}
	manifest, err := Render(spec, legacyRenderOptions())
	if err != nil {
		t.Fatal(err)
	}
	text := string(manifest)
	for _, want := range []string{
		"volumes:\n        - name: data\n          hostPath:\n            path: /data/esp-control-web\n            type: DirectoryOrCreate",
		"volumeMounts:\n            - name: data\n              mountPath: /data",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("manifest missing %q:\n%s", want, text)
		}
	}
}

func TestVolumePolicyRawJSON(t *testing.T) {
	base := baselineFor(map[string][]byte{
		"Dockerfile": []byte("FROM node:20\nEXPOSE 3000\n"),
	}, testOptions("web"))
	valid := makeInputRaw(t, base, mustJSON(base.Spec))
	if err := Validate(valid); err.Status != StatusPendingConfirm {
		t.Fatalf("legacy spec status = %s issues=%+v", err.Status, err.Issues)
	}

	hostPathSpec := base.Spec
	hostPathSpec.Volumes = []Volume{{Name: "data", HostPath: &HostPathVolume{Path: "/etc"}}}
	hostPath := ValidationInput{
		Spec:           hostPathSpec,
		Evidence:       base.Evidence,
		AllowedDigests: []string{testDigest},
		RawJSON:        mustJSON(hostPathSpec),
	}
	assertIssueCode(t, Validate(hostPath), CodeVolumeInvalid)

	hostPathExtra := ValidationInput{
		Spec:           base.Spec,
		Evidence:       base.Evidence,
		AllowedDigests: []string{testDigest},
		RawJSON:        []byte(`{"volumes":[{"name":"data","host_path":{"path":"/data/app","read_only":true}}]}`),
	}
	assertIssueCode(t, Validate(hostPathExtra), CodeVolumeInvalid)

	nfs := ValidationInput{
		Spec:           base.Spec,
		Evidence:       base.Evidence,
		AllowedDigests: []string{testDigest},
		RawJSON:        []byte(`{"volumes":[{"name":"data","nfs":{"server":"x","path":"/y"}}]}`),
	}
	assertIssueCode(t, Validate(nfs), CodeVolumeInvalid)

	claimOnMount := ValidationInput{
		Spec:           base.Spec,
		Evidence:       base.Evidence,
		AllowedDigests: []string{testDigest},
		RawJSON:        []byte(`{"volume_mounts":[{"name":"data","mount_path":"/data","claim_name":"app-data"}]}`),
	}
	assertIssueCode(t, Validate(claimOnMount), CodeVolumeMountInvalid)
}

func makeInputRaw(t *testing.T, base Baseline, raw []byte) ValidationInput {
	t.Helper()
	return ValidationInput{
		Spec:           base.Spec,
		Evidence:       base.Evidence,
		AllowedDigests: []string{testDigest},
		RawJSON:        raw,
	}
}
