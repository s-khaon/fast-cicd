// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/ai"
	"github.com/fast-cicd/fast-cicd/internal/mail"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/settings"
)

type sentMail struct {
	To      string
	Subject string
	Body    string
	Config  mail.Config
}

type fakeMailSender struct {
	sent []sentMail
	err  error
}

func (f *fakeMailSender) factory(cfg mail.Config) mail.Sender {
	return &fakeMailSenderBinding{parent: f, cfg: cfg}
}

type fakeMailSenderBinding struct {
	parent *fakeMailSender
	cfg    mail.Config
}

func (b *fakeMailSenderBinding) Send(_ context.Context, to, subject, body string) error {
	b.parent.sent = append(b.parent.sent, sentMail{To: to, Subject: subject, Body: body, Config: b.cfg})
	return b.parent.err
}

func newSystemSettingsServer(t *testing.T) (*Server, *fakeStore, string, uuid.UUID, uuid.UUID, *fakeMailSender) {
	t.Helper()
	fs := newFakeStore()
	srv, token, spaceA, spaceB := newTestServer(t, fs)
	fs.user.IsPlatformAdmin = true
	srv.settings.LookupEnv = func(string) string { return "" }
	sender := &fakeMailSender{}
	srv.mailSender = sender.factory
	return srv, fs, token, spaceA, spaceB, sender
}

func findSetting(t *testing.T, view settings.View, key string) settings.Item {
	t.Helper()
	for _, group := range view.Groups {
		for _, item := range group.Items {
			if item.Key == key {
				return item
			}
		}
	}
	t.Fatalf("setting %s not found", key)
	return settings.Item{}
}

func TestSystemSettingsRequiresPlatformAdmin(t *testing.T) {
	for _, role := range []string{model.RoleOwner, model.RoleMember, model.RoleViewer} {
		t.Run(role, func(t *testing.T) {
			fs := newFakeStore()
			srv, token, spaceA, _ := newTestServer(t, fs)
			fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: role}
			h := srv.Handler()

			for _, tc := range []struct {
				method string
				path   string
				body   any
			}{
				{http.MethodGet, "/api/v1/system/settings", nil},
				{http.MethodPut, "/api/v1/system/settings", map[string]any{"values": map[string]string{"general.public_url": "https://x.example.com"}}},
				{http.MethodPost, "/api/v1/system/settings/test-email", map[string]string{"to": "a@example.com"}},
				{http.MethodPost, "/api/v1/system/settings/test-ai", map[string]string{}},
			} {
				rec := doRequest(t, h, tc.method, tc.path, tc.body, token)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("%s %s status = %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
				}
				var resp errorEnvelope
				_ = json.Unmarshal(rec.Body.Bytes(), &resp)
				if resp.Error.Code != CodeForbidden {
					t.Fatalf("code = %q", resp.Error.Code)
				}
			}
		})
	}
}

func TestSystemSettingsUpdateMasksSecretsAndAuditsKeysOnly(t *testing.T) {
	srv, fs, token, _, _, _ := newSystemSettingsServer(t)
	h := srv.Handler()

	const secret = "super-secret-smtp-password"
	rec := doRequest(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"values": map[string]string{
			"general.public_url": "https://fast-cicd.example.com/",
			"mail.host":          "smtp.example.com",
			"mail.from":          "noreply@example.com",
			"mail.password":      secret,
		},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("update response leaked secret")
	}

	if row := fs.settings[settings.KeyMailPassword]; !row.IsSecret || !strings.HasPrefix(row.Value, "v1:") || strings.Contains(row.Value, secret) {
		t.Fatalf("stored secret not encrypted: %+v", row)
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/system/settings", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, secret) || strings.Contains(body, "v1:") {
		t.Fatalf("get leaked secret material: %s", body)
	}
	var view settings.View
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if item := findSetting(t, view, settings.KeyMailPassword); !item.Secret || !item.Configured || item.Value != "" || item.Source != settings.SourceDB {
		t.Fatalf("secret view = %+v", item)
	}
	if item := findSetting(t, view, settings.KeyPublicURL); item.Value != "https://fast-cicd.example.com" {
		t.Fatalf("public url = %+v", item)
	}
	if !view.MailReady {
		t.Fatal("mail_ready should be true")
	}

	// 审计只记录 key，不包含 secret 值。
	updates := 0
	for _, event := range fs.auditEvents {
		if event.Action != "system_setting.updated" {
			continue
		}
		updates++
		if strings.Contains(event.ResourceID, secret) || strings.Contains(fmt.Sprintf("%+v", event), secret) {
			t.Fatalf("audit leaked secret: %+v", event)
		}
	}
	if updates != 4 {
		t.Fatalf("audit updates = %d, want 4 (%+v)", updates, fs.auditEvents)
	}

	// 空字符串=保留；显式 clear 才清除。
	before := fs.settings[settings.KeyMailPassword].Value
	rec = doRequest(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"values": map[string]string{"mail.password": ""},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("empty secret status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if fs.settings[settings.KeyMailPassword].Value != before {
		t.Fatal("empty secret should keep stored value")
	}
	rec = doRequest(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"clear": []string{"mail.password"},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var cleared struct {
		Groups []settings.Group `json:"groups"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cleared)
	for _, group := range cleared.Groups {
		for _, item := range group.Items {
			if item.Key == settings.KeyMailPassword && item.Configured {
				t.Fatal("cleared secret still configured")
			}
		}
	}
}

func TestSystemSettingsValidation(t *testing.T) {
	srv, _, token, _, _, _ := newSystemSettingsServer(t)
	h := srv.Handler()
	cases := []map[string]any{
		{"values": map[string]string{"mail.port": "0"}},
		{"values": map[string]string{"general.public_url": "ftp://example.com"}},
		{"values": map[string]string{"runtime.plan_ttl": "1m"}},
		{"values": map[string]string{"unknown.key": "x"}},
		{},
	}
	for _, body := range cases {
		rec := doRequest(t, h, http.MethodPut, "/api/v1/system/settings", body, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body=%v status = %d; body=%s", body, rec.Code, rec.Body.String())
		}
		var resp errorEnvelope
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Error.Code != CodeValidation {
			t.Fatalf("body=%v code = %q", body, resp.Error.Code)
		}
	}
}

func configureMail(t *testing.T, srv *Server) {
	t.Helper()
	if _, err := srv.settings.Update(t.Context(), map[string]*string{
		settings.KeyMailHost:     ptr("smtp.example.com"),
		settings.KeyMailFrom:     ptr("noreply@example.com"),
		settings.KeyMailPassword: ptr("smtp-secret"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func ptr(v string) *string { return &v }

func TestSystemTestEmail(t *testing.T) {
	srv, _, token, _, _, sender := newSystemSettingsServer(t)
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-email", map[string]string{"to": "ops@example.com"}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unconfigured status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeSMTPNotConfigured {
		t.Fatalf("code = %q", resp.Error.Code)
	}

	configureMail(t, srv)
	rec = doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-email", map[string]string{"to": "ops@example.com"}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("success status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if len(sender.sent) != 1 || sender.sent[0].To != "ops@example.com" || sender.sent[0].Config.Host != "smtp.example.com" {
		t.Fatalf("sent = %+v", sender.sent)
	}
	if sender.sent[0].Config.Password != "smtp-secret" {
		t.Fatal("sender should receive decrypted password")
	}
	if strings.Contains(rec.Body.String(), "smtp-secret") {
		t.Fatal("response leaked password")
	}

	sender.err = &mail.Error{Kind: mail.KindAuth, Message: "SMTP 认证失败"}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-email", map[string]string{"to": "ops@example.com"}, token)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("auth failure status = %d; body=%s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeSMTPAuthFailed {
		t.Fatalf("code = %q", resp.Error.Code)
	}
	if strings.Contains(rec.Body.String(), "smtp-secret") {
		t.Fatal("error leaked password")
	}
}

func TestSystemTestEmailRateLimited(t *testing.T) {
	srv, _, token, _, _, _ := newSystemSettingsServer(t)
	configureMail(t, srv)
	h := srv.Handler()
	for i := 0; i < 5; i++ {
		rec := doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-email", map[string]string{"to": "ops@example.com"}, token)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d; body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-email", map[string]string{"to": "ops@example.com"}, token)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th status = %d; body=%s", rec.Code, rec.Body.String())
	}
}

func TestAIProviderUsesRuntimeSettings(t *testing.T) {
	srv, _, _, _, _, _ := newSystemSettingsServer(t)
	if _, err := srv.settings.Update(t.Context(), map[string]*string{
		settings.KeyAIEndpoint: ptr("https://ai.example.com/v1"),
		settings.KeyAIModel:    ptr("model-x"),
		settings.KeyAIAPIKey:   ptr("ai-secret"),
		settings.KeyAITimeout:  ptr("45s"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	var got ai.Config
	srv.aiFactory = func(cfg ai.Config) ai.Provider {
		got = cfg
		return &ai.MockProvider{}
	}
	provider, timeout, err := srv.selectAIProvider(t.Context(), "auto")
	if err != nil || provider == nil {
		t.Fatalf("provider=%v err=%v", provider, err)
	}
	if got.Endpoint != "https://ai.example.com/v1" || got.Model != "model-x" || got.APIKey != "ai-secret" {
		t.Fatalf("ai config not from DB: %+v", got)
	}
	if timeout != 45*time.Second {
		t.Fatalf("timeout = %v", timeout)
	}
}

type stubConnectAI struct{}

func (stubConnectAI) Name() string  { return "openai-compatible" }
func (stubConnectAI) Model() string { return "model-x" }
func (stubConnectAI) Complete(context.Context, ai.Request) (ai.Response, error) {
	return ai.Response{Provider: "openai-compatible", Model: "model-x"}, nil
}

func TestSystemAITestEndpoint(t *testing.T) {
	srv, _, token, _, _, _ := newSystemSettingsServer(t)
	h := srv.Handler()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-ai", map[string]string{}, token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), ai.CodeNotConfigured) {
		t.Fatalf("unconfigured test-ai = %d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := srv.settings.Update(t.Context(), map[string]*string{
		settings.KeyAIEnabled:  ptr("true"),
		settings.KeyAIEndpoint: ptr("https://ai.example.com/v1"),
		settings.KeyAIModel:    ptr("model-x"),
		settings.KeyAIAPIKey:   ptr("ai-secret"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	srv.aiProvider = stubConnectAI{}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/system/settings/test-ai", map[string]string{}, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "model-x") || strings.Contains(rec.Body.String(), "ai-secret") {
		t.Fatalf("test-ai = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestInvitationUsesDBSettingsAndPublicURL(t *testing.T) {
	srv, fs, token, spaceA, spaceB, sender := newSystemSettingsServer(t)
	fs.memberships[spaceB] = model.Membership{SpaceID: spaceB, UserID: fs.user.ID, Role: model.RoleOwner}
	h := srv.Handler()

	if _, err := srv.settings.Update(t.Context(), map[string]*string{
		settings.KeyPublicURL:    ptr("https://db.example.com/"),
		settings.KeyMailHost:     ptr("smtp.db.example.com"),
		settings.KeyMailFrom:     ptr("noreply@db.example.com"),
		settings.KeyMailPassword: ptr("db-secret"),
	}, nil, nil); err != nil {
		t.Fatal(err)
	}

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members",
		map[string]string{"email": "invitee@example.com", "role": model.RoleViewer}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var created inviteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.InviteURL, "https://db.example.com/#/invite/") {
		t.Fatalf("invite url = %q", created.InviteURL)
	}
	if !created.EmailSent || len(sender.sent) != 1 {
		t.Fatalf("email_sent=%v sent=%+v", created.EmailSent, sender.sent)
	}
	if sender.sent[0].Config.Host != "smtp.db.example.com" || sender.sent[0].Config.From != "noreply@db.example.com" {
		t.Fatalf("mail config not from DB: %+v", sender.sent[0].Config)
	}
	if !strings.Contains(sender.sent[0].Body, "https://db.example.com/#/invite/") {
		t.Fatal("email body should contain DB public url")
	}

	// 关闭邮件后仍然创建邀请并返回链接。
	if _, err := srv.settings.Update(t.Context(), map[string]*string{settings.KeyMailEnabled: ptr("false")}, nil, nil); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceB.String()+"/members",
		map[string]string{"email": "second@example.com", "role": model.RoleViewer}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("disabled mail create status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var disabled inviteResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &disabled)
	if disabled.EmailSent || disabled.InviteURL == "" {
		t.Fatalf("disabled mail should still return link: %+v", disabled)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("no extra email expected, sent=%d", len(sender.sent))
	}
}
