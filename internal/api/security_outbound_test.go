// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/netguard"
	"github.com/fast-cicd/fast-cicd/internal/settings"
)

func privateIPLiteral() string {
	return netip.AddrFrom4([4]byte{10, 20, 30, 40}).String()
}

// seedCredentialWithBase 插入一条可解密、带 base_url 的凭证。
func seedCredentialWithBase(t *testing.T, srv *Server, fs *fakeStore, spaceID uuid.UUID, credType, baseURL string) model.Credential {
	t.Helper()
	id := uuid.New()
	plain, _ := json.Marshal(map[string]string{
		"token": "stored-token", "username": "git", "private_key": "stored-key",
	})
	enc, err := srv.enc.Encrypt(plain, credentialAAD(spaceID, id))
	if err != nil {
		t.Fatal(err)
	}
	cred := model.Credential{
		ID: id, SpaceID: spaceID, OwnerUserID: fs.user.ID, Visibility: "space",
		Type: credType, BaseURL: baseURL, PayloadEnc: enc, Fingerprint: "fp-test",
		AllowedUses: []string{"git_read", "ssh_read"},
	}
	fs.credentials = append(fs.credentials, cred)
	return cred
}

func TestStoredCredentialBaseURLCannotBeOverridden(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	cred := seedCredentialWithBase(t, srv, fs, spaceA, model.CredentialGitLab, "https://gitlab.example.com")

	var captured credentialTestRequest
	srv.credentialTester = func(_ context.Context, req credentialTestRequest) credentialTestResult {
		captured = req
		return credentialTestResult{OK: true, Provider: "gitlab"}
	}

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", map[string]any{
		"credential_id": cred.ID.String(),
		"provider":      "gitlab",
		"base_url":      "http://169.254.169.254/latest/meta-data",
		"host":          "attacker.example.com:22",
		"token":         "",
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if captured.BaseURL != "https://gitlab.example.com" {
		t.Fatalf("base_url was overridden: %q", captured.BaseURL)
	}
	if captured.Host != "https://gitlab.example.com" {
		t.Fatalf("host must come from stored credential: %q", captured.Host)
	}
	if captured.Token != "stored-token" {
		t.Fatalf("token should fall back to stored payload, got %q", captured.Token)
	}
}

func TestCreateCredentialRejectsInternalOutbound(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()

	blocked := []map[string]any{
		{"type": "gitlab", "visibility": "private", "payload": map[string]string{"token": "glpat-x", "base_url": "http://127.0.0.1:8080"}},
		{"type": "gitlab", "visibility": "private", "payload": map[string]string{"token": "glpat-x", "base_url": "https://" + privateIPLiteral()}},
		{"type": "ssh", "visibility": "private", "payload": map[string]string{"username": "git", "private_key": testSSHPrivateKey(t), "host": "169.254.169.254:22"}},
	}
	for _, body := range blocked {
		rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", body, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("internal target should be rejected: status=%d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "169.254") || strings.Contains(rec.Body.String(), privateIPLiteral()) {
			t.Fatalf("response must not echo internal addresses: %s", rec.Body.String())
		}
	}

	// 公网 HTTPS 地址可以保存；SSH 公网 host 会归一化为 host:port 并落到 base_url。
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type": "gitlab", "visibility": "private",
		"payload": map[string]string{"token": "glpat-x", "base_url": "https://198.51.100.10"},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("public gitlab credential status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type": "ssh", "visibility": "private",
		"payload": map[string]string{"username": "git", "private_key": testSSHPrivateKey(t), "host": "198.51.100.10"},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("public ssh credential status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created model.Credential
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.BaseURL != "198.51.100.10:22" {
		t.Fatalf("ssh base_url = %q, want 198.51.100.10:22", created.BaseURL)
	}

	// 生成 SSH 密钥时同样校验 host，避免保存一条指向环回/私网的凭证。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/ssh-key", map[string]any{
		"visibility": "private", "username": "git", "host": "127.0.0.1:22",
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("ssh-key with loopback host status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestCredentialProbeBlocksInternalTargets(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()

	cases := []struct {
		name string
		body map[string]any
	}{
		{"loopback", map[string]any{"provider": "gitlab", "token": "x", "base_url": "http://127.0.0.1:8080"}},
		{"metadata", map[string]any{"provider": "gitlab", "token": "x", "base_url": "http://169.254.169.254/latest/meta-data"}},
		{"private", map[string]any{"provider": "gitlab", "token": "x", "base_url": "https://" + privateIPLiteral()}},
		{"ssh-loopback", map[string]any{"provider": "ssh", "private_key": testSSHPrivateKey(t), "host": "127.0.0.1:22", "known_hosts": "x ssh-ed25519 AAAA"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", tc.body, token)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
			}
			var res credentialTestResult
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			if res.OK {
				t.Fatalf("internal target must be blocked: %+v", res)
			}
			switch res.Code {
			case netguard.CodeAddressDenied, netguard.CodeSchemeDenied, netguard.CodePortDenied:
			default:
				t.Fatalf("code = %q, want outbound deny", res.Code)
			}
			if strings.Contains(res.Message, "127.0.0.1") || strings.Contains(res.Message, privateIPLiteral()) {
				t.Fatalf("message leaks internal address: %q", res.Message)
			}
		})
	}
}

func TestCredentialProbeIsRateLimited(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	srv.credentialTester = func(context.Context, credentialTestRequest) credentialTestResult {
		return credentialTestResult{OK: true, Provider: "gitlab"}
	}
	h := srv.Handler()
	body := map[string]any{"provider": "gitlab", "token": "x", "base_url": "https://gitlab.example.com"}

	for i := 0; i < 10; i++ {
		rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", body, token)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials/test", body, token)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 must include Retry-After")
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeRateLimited {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}

func attemptLogin(t *testing.T, h http.Handler, remote, forwarded, email, password string) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = remote
	if forwarded != "" {
		req.Header.Set("X-Forwarded-For", forwarded)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func newLoginServer(t *testing.T) (*Server, *fakeStore, http.Handler) {
	t.Helper()
	fs := newFakeStore()
	srv, _, _, _ := newTestServer(t, fs)
	hash, err := auth.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	fs.user.PasswordHash = hash
	fs.user.Status = "ACTIVE"
	fs.users[fs.user.Email] = fs.user
	return srv, fs, srv.Handler()
}

func TestLoginRateLimitLocksIPAndEmail(t *testing.T) {
	_, fs, h := newLoginServer(t)
	remote := "203.0.113.5:4321"

	for i := 0; i < 4; i++ {
		rec := attemptLogin(t, h, remote, "", fs.user.Email, "wrong-password")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	// 第 5 次失败触发锁定，本身仍返回 401；下一次请求返回 429。
	if rec := attemptLogin(t, h, remote, "", fs.user.Email, "wrong-password"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("5th attempt status = %d", rec.Code)
	}
	rec := attemptLogin(t, h, remote, "", fs.user.Email, "wrong-password")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body=%s", rec.Code, rec.Body.String())
	}
	if retry := rec.Header().Get("Retry-After"); retry == "" || retry == "0" {
		t.Fatalf("Retry-After = %q", retry)
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeRateLimited {
		t.Fatalf("code = %q", resp.Error.Code)
	}

	lockedAudit := false
	failureAudit := 0
	for _, event := range fs.auditEvents {
		if event.Action == "auth.login" && event.Result == "FAILURE" {
			failureAudit++
		}
		if event.Action == "auth.login.locked" && event.Result == "LOCKED" {
			lockedAudit = true
		}
	}
	if failureAudit < 5 || !lockedAudit {
		t.Fatalf("audit failures=%d locked=%v", failureAudit, lockedAudit)
	}
}

func TestLoginRateLimitEmailDimensionAcrossIPs(t *testing.T) {
	_, fs, h := newLoginServer(t)
	for i := 0; i < 5; i++ {
		remote := "203.0.113." + string(rune('0'+i)) + ":4000"
		if rec := attemptLogin(t, h, remote, "", "victim@example.com", "wrong"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i+1, rec.Code)
		}
	}
	rec := attemptLogin(t, h, "198.51.100.77:4000", "", "victim@example.com", "wrong")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("email dimension should lock across IPs, status = %d body=%s", rec.Code, rec.Body.String())
	}
	_ = fs
}

func TestLoginRateLimitIPDimensionAcrossEmails(t *testing.T) {
	_, _, h := newLoginServer(t)
	remote := "203.0.113.99:4000"
	for i := 0; i < 5; i++ {
		email := "user" + string(rune('a'+i)) + "@example.com"
		if rec := attemptLogin(t, h, remote, "", email, "wrong"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i+1, rec.Code)
		}
	}
	rec := attemptLogin(t, h, remote, "", "another@example.com", "wrong")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("IP dimension should lock across emails, status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestLoginDoesNotRevealUnknownEmail(t *testing.T) {
	_, fs, h := newLoginServer(t)
	unknown := attemptLogin(t, h, "203.0.113.8:4000", "", "nobody@example.com", "wrong")
	known := attemptLogin(t, h, "203.0.113.8:4000", "", fs.user.Email, "wrong")
	if unknown.Code != http.StatusUnauthorized || known.Code != http.StatusUnauthorized {
		t.Fatalf("unknown=%d known=%d, want both 401", unknown.Code, known.Code)
	}
	var unknownBody, knownBody errorEnvelope
	_ = json.Unmarshal(unknown.Body.Bytes(), &unknownBody)
	_ = json.Unmarshal(known.Body.Bytes(), &knownBody)
	if unknownBody.Error.Code != CodeInvalidCredentials || knownBody.Error.Code != CodeInvalidCredentials {
		t.Fatalf("codes = %q / %q", unknownBody.Error.Code, knownBody.Error.Code)
	}
	if unknownBody.Error.Message != knownBody.Error.Message {
		t.Fatalf("messages differ: %q / %q", unknownBody.Error.Message, knownBody.Error.Message)
	}
}

func TestDisabledAccountRequiresCorrectPassword(t *testing.T) {
	_, fs, h := newLoginServer(t)
	fs.user.Status = "DISABLED"
	fs.users[fs.user.Email] = fs.user

	wrong := attemptLogin(t, h, "203.0.113.7:4000", "", fs.user.Email, "wrong")
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("disabled + wrong password status = %d, want 401", wrong.Code)
	}
	right := attemptLogin(t, h, "203.0.113.7:4000", "", fs.user.Email, "correct-password")
	if right.Code != http.StatusForbidden {
		t.Fatalf("disabled + correct password status = %d, want 403", right.Code)
	}
}

func TestForgedXFFIgnoredWithoutTrustedProxy(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()
	// 未配置可信代理时，旋转伪造 XFF 不应绕过凭证测试限流。
	for i := 0; i < 10; i++ {
		req := httptest.NewRequest(http.MethodPost,
			"/api/v1/spaces/"+spaceA.String()+"/credentials/test",
			bytes.NewReader([]byte(`{"provider":"gitlab","token":"x"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "198.51.100."+string(rune('1'+i)))
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		req.RemoteAddr = "203.0.113.50:4000"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("attempt %d status = %d", i+1, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/spaces/"+spaceA.String()+"/credentials/test",
		bytes.NewReader([]byte(`{"provider":"gitlab","token":"x"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", "198.51.100.99")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	req.RemoteAddr = "203.0.113.50:4000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("forged XFF should not bypass limiter, status = %d", rec.Code)
	}
}

func TestClientIPTrustedProxy(t *testing.T) {
	fs := newFakeStore()

	srv, _, _, _ := newTestServer(t, fs)
	fs.settings[settings.KeyTrustedProxies] = model.SystemSetting{
		Key: settings.KeyTrustedProxies, Value: "198.51.100.0/24",
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "198.51.100.5:4000"
	req.Header.Set("X-Forwarded-For", "203.0.113.9, 198.51.100.5")
	if got := srv.clientIP(context.Background(), req); got != "203.0.113.9" {
		t.Fatalf("clientIP = %q, want 203.0.113.9", got)
	}

	// 链路中出现非法项时回退到远端地址，避免被部分伪造的 XFF 欺骗。
	req.Header.Set("X-Forwarded-For", "203.0.113.9, not-an-ip")
	if got := srv.clientIP(context.Background(), req); got != "198.51.100.5" {
		t.Fatalf("clientIP with malformed chain = %q, want remote", got)
	}

	// 非可信 RemoteAddr 即使带 XFF 也只使用远端地址。
	req.RemoteAddr = "203.0.113.66:4000"
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	if got := srv.clientIP(context.Background(), req); got != "203.0.113.66" {
		t.Fatalf("clientIP untrusted = %q, want remote", got)
	}
}

func TestSystemSettingsExposeSecurityGroupAndValidateWhitelist(t *testing.T) {
	fs := newFakeStore()
	srv, token, _, _ := newTestServer(t, fs)
	fs.user.IsPlatformAdmin = true
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodGet, "/api/v1/system/settings", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET settings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view settings.View
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	foundGroup, foundKey := false, false
	for _, group := range view.Groups {
		if group.ID == "security" {
			foundGroup = true
			for _, item := range group.Items {
				if item.Key == settings.KeyAllowedOutboundHosts {
					foundKey = true
					if item.Secret {
						t.Fatal("outbound whitelist must not be secret")
					}
				}
			}
		}
	}
	if !foundGroup || !foundKey {
		t.Fatalf("security group exposed=%v key=%v", foundGroup, foundKey)
	}

	rec = doRequest(t, h, http.MethodPut, "/api/v1/system/settings", map[string]any{
		"values": map[string]string{settings.KeyAllowedOutboundHosts: "0.0.0.0/0:443"},
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid whitelist status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeValidation {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}
