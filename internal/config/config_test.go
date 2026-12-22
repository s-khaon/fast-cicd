// SPDX-License-Identifier: Apache-2.0

package config

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func validEnv() map[string]string {
	return map[string]string{
		"FAST_CICD_DATABASE_URL":       "postgres://user:pass@localhost:5432/fastcicd",
		"FAST_CICD_MASTER_KEY":         base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")),
		"FAST_CICD_SESSION_SECRET":     strings.Repeat("s", 32),
		"FAST_CICD_SESSION_TTL":        "2h",
		"FAST_CICD_BOOTSTRAP_EMAIL":    "Admin@Example.com",
		"FAST_CICD_BOOTSTRAP_PASSWORD": "initial-password-123",
	}
}

func load(env map[string]string) (Config, error) {
	return Load(func(k string) string { return env[k] })
}

func TestLoadValid(t *testing.T) {
	cfg, err := load(validEnv())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Addr != ":8080" {
		t.Errorf("addr = %q, want :8080", cfg.Addr)
	}
	if cfg.SessionTTL != 2*time.Hour {
		t.Errorf("ttl = %v", cfg.SessionTTL)
	}
	if cfg.BootstrapEmail != "admin@example.com" {
		t.Errorf("email not normalized: %q", cfg.BootstrapEmail)
	}
	if !cfg.CookieSecure {
		t.Error("cookie secure should default true")
	}
}

func TestLoadRejectsBadMasterKey(t *testing.T) {
	cases := []string{
		"",
		"not-base64!!",
		base64.StdEncoding.EncodeToString([]byte("short")),
	}
	for _, key := range cases {
		env := validEnv()
		env["FAST_CICD_MASTER_KEY"] = key
		if _, err := load(env); err == nil {
			t.Errorf("expected error for key %q", key)
		}
	}
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	env := validEnv()
	delete(env, "FAST_CICD_DATABASE_URL")
	if _, err := load(env); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadRejectsPartialBootstrap(t *testing.T) {
	env := validEnv()
	delete(env, "FAST_CICD_BOOTSTRAP_PASSWORD")
	if _, err := load(env); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadInvitationMailDefaultsAndValidation(t *testing.T) {
	cfg, err := load(validEnv())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTPPort != 587 || !cfg.SMTPTLS || cfg.PublicURL != "" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	env := validEnv()
	env["FAST_CICD_PUBLIC_URL"] = "https://fast-cicd.example.com/"
	env["FAST_CICD_SMTP_HOST"] = "smtp.example.com"
	env["FAST_CICD_SMTP_FROM"] = "noreply@example.com"
	env["FAST_CICD_SMTP_PORT"] = "465"
	env["FAST_CICD_SMTP_TLS"] = "false"
	cfg, err = load(env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "https://fast-cicd.example.com" || cfg.SMTPPort != 465 || cfg.SMTPTLS {
		t.Fatalf("unexpected config: %+v", cfg)
	}

	env = validEnv()
	env["FAST_CICD_SMTP_HOST"] = "smtp.example.com"
	if _, err := load(env); err == nil {
		t.Fatal("host without from must fail")
	}
	env = validEnv()
	env["FAST_CICD_SMTP_USERNAME"] = "user"
	if _, err := load(env); err == nil {
		t.Fatal("username without password must fail")
	}
}

func TestLoadM1Defaults(t *testing.T) {
	cfg, err := load(validEnv())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.RunnerToken != "" {
		t.Errorf("runner token should be empty by default")
	}
	if cfg.BuildTimeout != 40*time.Minute {
		t.Errorf("build timeout = %v", cfg.BuildTimeout)
	}
	if cfg.MaxSnapshotSize != 200<<20 {
		t.Errorf("max snapshot = %d", cfg.MaxSnapshotSize)
	}
	if cfg.RunnerLease != 10*time.Minute {
		t.Errorf("runner lease = %v", cfg.RunnerLease)
	}
}

func TestLoadRunnerSettings(t *testing.T) {
	env := validEnv()
	env["FAST_CICD_RUNNER_TOKEN"] = strings.Repeat("r", 32)
	env["FAST_CICD_BUILD_TIMEOUT"] = "45m"
	env["FAST_CICD_MAX_SNAPSHOT_BYTES"] = "1048576"
	env["FAST_CICD_RUNNER_LEASE"] = "5m"
	cfg, err := load(env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.RunnerToken == "" || cfg.BuildTimeout != 45*time.Minute ||
		cfg.MaxSnapshotSize != 1<<20 || cfg.RunnerLease != 5*time.Minute {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadRejectsInvalidRunnerSettings(t *testing.T) {
	cases := []struct {
		key   string
		value string
	}{
		{"FAST_CICD_RUNNER_TOKEN", "too-short"},
		{"FAST_CICD_BUILD_TIMEOUT", "10s"},
		{"FAST_CICD_BUILD_TIMEOUT", "5h"},
		{"FAST_CICD_MAX_SNAPSHOT_BYTES", "1024"},
		{"FAST_CICD_MAX_SNAPSHOT_BYTES", "3GiB"},
		{"FAST_CICD_RUNNER_LEASE", "10s"},
		{"FAST_CICD_RUNNER_LEASE", "2h"},
	}
	for _, tc := range cases {
		env := validEnv()
		env[tc.key] = tc.value
		if _, err := load(env); err == nil {
			t.Errorf("%s=%q should be rejected", tc.key, tc.value)
		}
	}
}

func TestSelfLiteDefaultsDisabled(t *testing.T) {
	cfg, err := load(validEnv())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SelfLiteEnabled {
		t.Fatal("默认必须关闭")
	}
	if cfg.SelfLiteRepository != "" || cfg.SelfLiteTimeout != 20*time.Minute {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestSelfLiteReadyzURLValidation(t *testing.T) {
	env := validEnv()
	env["FAST_CICD_SELF_LITE_ENABLED"] = "true"
	env["FAST_CICD_SELF_LITE_READYZ_URL"] = "http://fast-cicd.fast-cicd.svc:8080/readyz"
	if _, err := load(env); err != nil {
		t.Fatalf("合法 readyz URL 应通过: %v", err)
	}
	for _, bad := range []string{"fast-cicd.fast-cicd.svc/readyz", "ftp://example.com/readyz"} {
		env := validEnv()
		env["FAST_CICD_SELF_LITE_ENABLED"] = "true"
		env["FAST_CICD_SELF_LITE_READYZ_URL"] = bad
		if _, err := load(env); err == nil {
			t.Fatalf("readyz URL %q 应被拒绝", bad)
		}
	}
}

func TestSelfLiteEnabledWithoutRepository(t *testing.T) {
	env := validEnv()
	env["FAST_CICD_SELF_LITE_ENABLED"] = "true"
	cfg, err := load(env)
	if err != nil {
		t.Fatalf("空 repository 应合法: %v", err)
	}
	if cfg.SelfLiteRepository != "" {
		t.Fatalf("repository = %q, want empty", cfg.SelfLiteRepository)
	}
}

func TestSelfLiteEnabledValidation(t *testing.T) {
	env := validEnv()
	env["FAST_CICD_SELF_LITE_ENABLED"] = "true"
	env["FAST_CICD_SELF_LITE_REPOSITORY"] = "ccr.ccs.tencentyun.com/skhaon/fast-cicd"
	env["FAST_CICD_SELF_LITE_NAMESPACE"] = "fast-cicd"
	env["FAST_CICD_SELF_LITE_DEPLOYMENT"] = "fast-cicd"
	env["FAST_CICD_SELF_LITE_TIMEOUT"] = "15m"
	cfg, err := load(env)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.SelfLiteEnabled || cfg.SelfLiteTimeout != 15*time.Minute {
		t.Fatalf("cfg = %+v", cfg)
	}

	for _, repo := range []string{"https://ccr.example.com/repo", "ccr.example.com/repo:tag", "ccr.example.com/repo@sha256:abc"} {
		env := validEnv()
		env["FAST_CICD_SELF_LITE_ENABLED"] = "true"
		env["FAST_CICD_SELF_LITE_REPOSITORY"] = repo
		if _, err := load(env); err == nil {
			t.Fatalf("repo %q 应被拒绝", repo)
		}
	}
	env = validEnv()
	env["FAST_CICD_SELF_LITE_ENABLED"] = "true"
	env["FAST_CICD_SELF_LITE_TIMEOUT"] = "1m"
	if _, err := load(env); err == nil {
		t.Fatal("过短 timeout 应被拒绝")
	}
}
