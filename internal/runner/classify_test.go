// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"errors"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestClassifyFailureCategories(t *testing.T) {
	cases := []struct {
		name     string
		tail     []string
		timedOut bool
		canceled bool
		want     string
	}{
		{name: "编译失败", tail: []string{"#5 [2/3] RUN go build", "#5 0.512 main.go:12:2: undefined: foo"}, want: model.ErrBuildFailed},
		{name: "Dockerfile 语法", tail: []string{"dockerfile parse error line 3: unknown instruction: FROOM"}, want: model.ErrDockerfileSyntax},
		{name: "基础镜像拉取失败", tail: []string{"failed to resolve source metadata for docker.io/library/golang:1.25"}, want: model.ErrBaseImagePull},
		{name: "代理不可达", tail: []string{"proxyconnect tcp: dial tcp 198.51.100.10:7890: connect: connection refused"}, want: model.ErrProxyUnreachable},
		{name: "Harbor 401", tail: []string{"unauthorized: authentication required"}, want: model.ErrRegistryAuth},
		{name: "Harbor 配额", tail: []string{"quota exceeded for project"}, want: model.ErrRegistryQuota},
		{name: "磁盘满", tail: []string{"write /var/lib/buildkit: no space left on device"}, want: model.ErrDiskFull},
		{name: "超时", tail: []string{"building..."}, timedOut: true, want: model.ErrBuildTimeout},
		{name: "取消", tail: []string{"building..."}, canceled: true, want: model.ErrCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, detail := Classify(errors.New("exit status 1"), tc.tail, tc.timedOut, tc.canceled)
			if got != tc.want {
				t.Fatalf("code = %q, want %q", got, tc.want)
			}
			if detail == "" {
				t.Fatal("detail should contain log tail")
			}
		})
	}
}

func TestClassifyPrefersErrorCode(t *testing.T) {
	code, detail := Classify(&Error{Code: model.ErrRegistryUnreachable, Message: "Harbor 不可达"}, []string{"dial tcp: i/o timeout"}, false, false)
	if code != model.ErrRegistryUnreachable {
		t.Fatalf("code = %q", code)
	}
	if !strings.Contains(detail, "i/o timeout") {
		t.Fatalf("detail = %q", detail)
	}
}

func TestClassifyTruncatesDetail(t *testing.T) {
	tail := make([]string, 100)
	for i := range tail {
		tail[i] = strings.Repeat("x", 1000)
	}
	_, detail := Classify(errors.New("boom"), tail, false, false)
	if len(detail) > 16000 {
		t.Fatalf("detail length = %d, want <= 16000", len(detail))
	}
}

func TestRedactorMasksSecrets(t *testing.T) {
	r := NewRedactor("s3cr3t-value", "abc")
	line := r.Redact("token=s3cr3t-value and abc stays")
	if strings.Contains(line, "s3cr3t-value") {
		t.Fatalf("secret not redacted: %q", line)
	}
	if !strings.Contains(line, "abc stays") {
		t.Fatalf("short values should not be redacted: %q", line)
	}
}

func TestMergeNoProxy(t *testing.T) {
	got := mergeNoProxy("localhost,127.0.0.1", "harbor.example.com")
	if !strings.Contains(got, "harbor.example.com") || !strings.Contains(got, "localhost") {
		t.Fatalf("no_proxy = %q", got)
	}
	got = mergeNoProxy("localhost,harbor.example.com", "harbor.example.com")
	if strings.Count(got, "harbor.example.com") != 1 {
		t.Fatalf("duplicate host in no_proxy: %q", got)
	}
	got = mergeNoProxy("*", "harbor.example.com")
	if got != "*" {
		t.Fatalf("wildcard should win: %q", got)
	}
}

func TestBuildkitConfigTOML(t *testing.T) {
	cfg := buildkitConfigTOML(map[string][]string{
		"docker.io": {"https://mirror.example.com", "https://mirror2.example.com"},
		"ghcr.io":   {"https://ghcr-mirror.example.com"},
	})
	for _, want := range []string{
		"[worker.oci]",
		`[registry."docker.io"]`,
		`"https://mirror.example.com"`,
		`[registry."ghcr.io"]`,
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("config missing %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(buildkitConfigTOML(nil), "[registry.") {
		t.Fatal("empty mirrors should not emit registry sections")
	}
}

func TestBuildctlArgsHideSecrets(t *testing.T) {
	args := buildctlArgs("/run/buildkit.sock", &Task{
		Registry:       "harbor.example.com",
		Repository:     "team/app",
		Tags:           []string{"main-abc1234"},
		DockerfilePath: "Dockerfile",
		BuildArgs:      map[string]string{"VERSION": "1.2.3"},
	}, []string{"id=npm_token,src=/tmp/secrets/npm_token"}, "/tmp/meta.json")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--secret id=npm_token,src=/tmp/secrets/npm_token") {
		t.Fatalf("secret args missing: %s", joined)
	}
	if !strings.Contains(joined, "name=harbor.example.com/team/app:main-abc1234") {
		t.Fatalf("image name missing: %s", joined)
	}
	if !strings.Contains(joined, "--opt build-arg:VERSION=1.2.3") {
		t.Fatalf("build arg missing: %s", joined)
	}
}
