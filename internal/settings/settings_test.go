// SPDX-License-Identifier: Apache-2.0

package settings

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/crypto"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

type memStore struct {
	rows    map[string]model.SystemSetting
	upserts int
}

func (m *memStore) ListSystemSettings(context.Context) ([]model.SystemSetting, error) {
	out := make([]model.SystemSetting, 0, len(m.rows))
	for _, row := range m.rows {
		out = append(out, row)
	}
	return out, nil
}

func (m *memStore) UpsertSystemSetting(_ context.Context, s model.SystemSetting) (model.SystemSetting, error) {
	m.upserts++
	if prev, ok := m.rows[s.Key]; ok {
		s.Version = prev.Version + 1
	} else {
		s.Version = 1
	}
	s.UpdatedAt = time.Unix(1000, 0)
	m.rows[s.Key] = s
	return s, nil
}

func newService(t *testing.T, env map[string]string) (*Service, *memStore, *crypto.Encryptor) {
	t.Helper()
	enc, err := crypto.New([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	store := &memStore{rows: map[string]model.SystemSetting{}}
	svc := New(store, enc, nil)
	svc.LookupEnv = func(key string) string { return env[key] }
	return svc, store, enc
}

func strPtr(v string) *string { return &v }

func TestPublicURLPrecedenceDBEnvDefault(t *testing.T) {
	ctx := context.Background()
	svc, store, _ := newService(t, map[string]string{"FAST_CICD_PUBLIC_URL": " https://env.example.com/ "})

	value, err := svc.PublicURL(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if value != "https://env.example.com" {
		t.Fatalf("env public url = %q", value)
	}
	view, err := svc.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := itemByKey(t, view, KeyPublicURL); got.Source != SourceEnv || got.Value != "https://env.example.com" {
		t.Fatalf("env source = %+v", got)
	}

	if _, err := svc.Update(ctx, map[string]*string{KeyPublicURL: strPtr("https://db.example.com/")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	value, _ = svc.PublicURL(ctx)
	if value != "https://db.example.com" {
		t.Fatalf("db public url = %q", value)
	}
	view, _ = svc.Snapshot(ctx)
	if got := itemByKey(t, view, KeyPublicURL); got.Source != SourceDB || got.Value != "https://db.example.com" {
		t.Fatalf("db source = %+v", got)
	}

	delete(store.rows, KeyPublicURL)
	view, _ = svc.Snapshot(ctx)
	if got := itemByKey(t, view, KeyPublicURL); got.Source != SourceEnv {
		t.Fatalf("fallback source = %+v", got)
	}
}

func TestSecretEncryptedAtRestAndMasked(t *testing.T) {
	ctx := context.Background()
	svc, store, enc := newService(t, nil)
	const password = "smtp-p@ssw0rd"

	if _, err := svc.Update(ctx, map[string]*string{
		KeyMailHost:     strPtr("smtp.example.com"),
		KeyMailFrom:     strPtr("noreply@example.com"),
		KeyMailPassword: strPtr(password),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	row := store.rows[KeyMailPassword]
	if !row.IsSecret || !strings.HasPrefix(row.Value, "v1:") {
		t.Fatalf("secret not encrypted: %+v", row)
	}
	if strings.Contains(row.Value, password) {
		t.Fatal("ciphertext must not contain plaintext")
	}
	plaintext, err := enc.Decrypt(row.Value, "system_setting:"+KeyMailPassword)
	if err != nil || string(plaintext) != password {
		t.Fatalf("decrypt = %q, %v", plaintext, err)
	}

	view, err := svc.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	item := itemByKey(t, view, KeyMailPassword)
	if item.Value != "" || !item.Configured || item.Source != SourceDB {
		t.Fatalf("secret view = %+v", item)
	}
	if !view.MailReady {
		t.Fatal("mail should be ready")
	}

	// 空字符串表示保留已有 secret，不产生更新。
	changed, err := svc.Update(ctx, map[string]*string{KeyMailPassword: strPtr("")}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 0 {
		t.Fatalf("empty secret should be ignored, changed=%v", changed)
	}
	if store.rows[KeyMailPassword].Value != row.Value {
		t.Fatal("empty secret overwrote stored value")
	}

	// 显式清除：写入空值密文，configured=false，且不会被环境变量重新启用。
	changed, err = svc.Update(ctx, nil, []string{KeyMailPassword}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 1 || changed[0] != KeyMailPassword {
		t.Fatalf("changed = %v", changed)
	}
	view, _ = svc.Snapshot(ctx)
	if item := itemByKey(t, view, KeyMailPassword); item.Configured || item.Value != "" {
		t.Fatalf("cleared secret view = %+v", item)
	}
}

func TestUpdateValidation(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, nil)
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{"bad port", KeyMailPort, "70000"},
		{"bad url", KeyPublicURL, "ftp://example.com"},
		{"bad duration", KeyPlanTTL, "2m"},
		{"bad bool", KeyMailTLS, "yes"},
		{"newline secret", KeyMailPassword, "a\nb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Update(ctx, map[string]*string{tc.key: strPtr(tc.value)}, nil, nil)
			var verr *ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("err = %v, want ValidationError", err)
			}
		})
	}
	var verr *ValidationError
	if _, err := svc.Update(ctx, map[string]*string{"unknown.key": strPtr("x")}, nil, nil); !errors.As(err, &verr) {
		t.Fatalf("unknown key err = %v", err)
	}
	if _, err := svc.Update(ctx, map[string]*string{KeyMailHost: strPtr("a")}, []string{KeyMailHost}, nil); !errors.As(err, &verr) {
		t.Fatalf("duplicate clear err = %v", err)
	}
}

func TestMailConfigRuntimeToggle(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, nil)

	cfg, enabled, err := svc.MailConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if enabled || cfg.Host != "" {
		t.Fatalf("default mail should be disabled: %+v enabled=%v", cfg, enabled)
	}

	actor := uuid.New()
	if _, err := svc.Update(ctx, map[string]*string{
		KeyMailHost: strPtr("smtp.example.com"),
		KeyMailFrom: strPtr("noreply@example.com"),
		KeyMailPort: strPtr("465"),
	}, nil, &actor); err != nil {
		t.Fatal(err)
	}
	cfg, enabled, err = svc.MailConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled || cfg.Host != "smtp.example.com" || cfg.Port != 465 || !cfg.TLS {
		t.Fatalf("mail config = %+v enabled=%v", cfg, enabled)
	}

	if _, err := svc.Update(ctx, map[string]*string{KeyMailEnabled: strPtr("false")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, enabled, _ = svc.MailConfig(ctx); enabled {
		t.Fatal("mail should be disabled by toggle")
	}
}

func TestMailConfigEnvSeedAndDBOverride(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, map[string]string{
		"FAST_CICD_SMTP_HOST": "env.smtp.example.com",
		"FAST_CICD_SMTP_FROM": "env@example.com",
		"FAST_CICD_SMTP_PORT": "2525",
	})
	cfg, enabled, err := svc.MailConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled || cfg.Host != "env.smtp.example.com" || cfg.Port != 2525 {
		t.Fatalf("env mail config = %+v enabled=%v", cfg, enabled)
	}
	if _, err := svc.Update(ctx, map[string]*string{KeyMailHost: strPtr("db.smtp.example.com")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	cfg, enabled, _ = svc.MailConfig(ctx)
	if !enabled || cfg.Host != "db.smtp.example.com" || cfg.Port != 2525 {
		t.Fatalf("db override mail config = %+v enabled=%v", cfg, enabled)
	}
}

func TestAIConfigAndRuntimeDurations(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, map[string]string{
		"FAST_CICD_AI_TIMEOUT": "30s",
	})

	cfg, err := svc.AIConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Endpoint != "" || cfg.Timeout != 30*time.Second {
		t.Fatalf("ai config = %+v", cfg)
	}
	if d, err := svc.Duration(ctx, KeyBuildTimeout); err != nil || d != 40*time.Minute {
		t.Fatalf("build timeout = %v, %v", d, err)
	}

	if _, err := svc.Update(ctx, map[string]*string{
		KeyAIEndpoint:    strPtr("https://ai.example.com/v1/"),
		KeyAIModel:       strPtr("model-x"),
		KeyBuildTimeout:  strPtr("45m"),
		KeyDeployTimeout: strPtr("3m"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ = svc.AIConfig(ctx)
	if cfg.Endpoint != "https://ai.example.com/v1" || cfg.Model != "model-x" {
		t.Fatalf("ai config after update = %+v", cfg)
	}
	if d, _ := svc.Duration(ctx, KeyBuildTimeout); d != 45*time.Minute {
		t.Fatalf("build timeout after update = %v", d)
	}
	if d, _ := svc.Duration(ctx, KeyDeployTimeout); d != 3*time.Minute {
		t.Fatalf("deploy timeout after update = %v", d)
	}
	view, _ := svc.Snapshot(ctx)
	if !view.AIReady {
		t.Fatal("ai_ready should be true")
	}
	if _, err := svc.Update(ctx, map[string]*string{KeyAIEnabled: strPtr("false")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	cfg, _ = svc.AIConfig(ctx)
	if cfg.Enabled {
		t.Fatalf("ai.enabled=false should disable AI: %+v", cfg)
	}
	view, _ = svc.Snapshot(ctx)
	if view.AIReady {
		t.Fatal("ai_ready should be false when disabled")
	}
}

func TestCorruptSecretDoesNotBreakUnrelatedSettings(t *testing.T) {
	ctx := context.Background()
	svc, store, _ := newService(t, map[string]string{"FAST_CICD_PUBLIC_URL": "https://env.example.com"})
	store.rows[KeyAIAPIKey] = model.SystemSetting{Key: KeyAIAPIKey, Value: "v1:not-valid", IsSecret: true}

	if value, err := svc.PublicURL(ctx); err != nil || value != "https://env.example.com" {
		t.Fatalf("public url = %q, %v", value, err)
	}
	if _, err := svc.AIConfig(ctx); err == nil {
		t.Fatal("corrupt AI secret should return an error")
	}
}

func itemByKey(t *testing.T, view View, key string) Item {
	t.Helper()
	for _, group := range view.Groups {
		for _, item := range group.Items {
			if item.Key == key {
				return item
			}
		}
	}
	t.Fatalf("item %s not found", key)
	return Item{}
}

func TestSecuritySettingsValidation(t *testing.T) {
	ctx := context.Background()
	svc, store, _ := newService(t, nil)
	if _, err := svc.Update(ctx, map[string]*string{
		KeyAllowedOutboundHosts: strPtr(" gitlab.internal.example.com:443, 198.51.100.0/24:22 "),
		KeyTrustedProxies:       strPtr("198.51.100.7"),
		KeyLoginMaxFailures:     strPtr("7"),
		KeyLoginWindow:          strPtr("30s"),
		KeyLoginLockout:         strPtr("2m"),
	}, nil, nil); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := store.rows[KeyAllowedOutboundHosts].Value; got != "gitlab.internal.example.com:443,198.51.100.0/24:22" {
		t.Fatalf("outbound whitelist normalized = %q", got)
	}
	if got := store.rows[KeyTrustedProxies].Value; got != "198.51.100.7/32" {
		t.Fatalf("trusted proxies normalized = %q", got)
	}
	if n, err := svc.Int(ctx, KeyLoginMaxFailures); err != nil || n != 7 {
		t.Fatalf("login max failures = %d, %v", n, err)
	}

	invalid := []struct {
		key   string
		value string
	}{
		{KeyAllowedOutboundHosts, "0.0.0.0/0:443"},
		{KeyAllowedOutboundHosts, "gitlab.example.com"},
		{KeyAllowedOutboundHosts, "http://gitlab.example.com:443"},
		{KeyTrustedProxies, "0.0.0.0/0"},
		{KeyTrustedProxies, "proxy.example.com"},
		{KeyLoginMaxFailures, "0"},
		{KeyLoginMaxFailures, "51"},
		{KeyLoginWindow, "5s"},
		{KeyLoginLockout, "30s"},
	}
	for _, tc := range invalid {
		if _, err := svc.Update(ctx, map[string]*string{tc.key: strPtr(tc.value)}, nil, nil); err == nil {
			t.Fatalf("Update(%s=%q) should fail", tc.key, tc.value)
		}
	}
}

func TestSecuritySettingsEnvSeed(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newService(t, map[string]string{
		"FAST_CICD_ALLOWED_OUTBOUND_HOSTS": "gitlab.internal.example.com:443",
		"FAST_CICD_TRUSTED_PROXIES":        "198.51.100.0/24",
	})
	if v, err := svc.String(ctx, KeyAllowedOutboundHosts); err != nil || v != "gitlab.internal.example.com:443" {
		t.Fatalf("env seed whitelist = %q, %v", v, err)
	}
	if v, err := svc.String(ctx, KeyTrustedProxies); err != nil || v != "198.51.100.0/24" {
		t.Fatalf("env seed trusted proxies = %q, %v", v, err)
	}
	if n, err := svc.Int(ctx, KeyLoginMaxFailures); err != nil || n != 5 {
		t.Fatalf("default login max failures = %d, %v", n, err)
	}
}
