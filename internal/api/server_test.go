// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/config"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

type fakeStore struct {
	store.Store
	user            model.User
	memberships     map[uuid.UUID]model.Membership
	credentials     []model.Credential
	targets         []model.Target
	targetDeleteErr error
	auditEvents     []model.AuditEvent
}

func (f *fakeStore) Ping(context.Context) error { return nil }

func (f *fakeStore) GetUser(_ context.Context, id uuid.UUID) (model.User, error) {
	if id != f.user.ID {
		return model.User{}, store.ErrNotFound
	}
	return f.user, nil
}

func (f *fakeStore) GetMembership(_ context.Context, spaceID, userID uuid.UUID) (model.Membership, error) {
	m, ok := f.memberships[spaceID]
	if !ok || m.UserID != userID {
		return model.Membership{}, store.ErrNotFound
	}
	return m, nil
}

func (f *fakeStore) ListCredentials(_ context.Context, spaceID uuid.UUID) ([]model.Credential, error) {
	out := []model.Credential{}
	for _, c := range f.credentials {
		if c.SpaceID == spaceID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeStore) CreateCredential(_ context.Context, c model.Credential) (model.Credential, error) {
	c.CreatedAt = time.Unix(1000, 0)
	c.UpdatedAt = c.CreatedAt
	f.credentials = append(f.credentials, c)
	return c, nil
}

func (f *fakeStore) GetCredential(_ context.Context, spaceID, id uuid.UUID) (model.Credential, error) {
	for _, c := range f.credentials {
		if c.ID == id && c.SpaceID == spaceID {
			return c, nil
		}
	}
	return model.Credential{}, store.ErrNotFound
}

func (f *fakeStore) CreateTarget(_ context.Context, t model.Target) (model.Target, error) {
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	t.CreatedAt = time.Unix(1000, 0)
	t.UpdatedAt = t.CreatedAt
	f.targets = append(f.targets, t)
	return t, nil
}

func (f *fakeStore) CreateTargetWithCredential(ctx context.Context, t model.Target, c model.Credential) (model.Target, error) {
	c.CreatedAt = time.Unix(1000, 0)
	c.UpdatedAt = c.CreatedAt
	f.credentials = append(f.credentials, c)
	t.CredentialID = c.ID
	return f.CreateTarget(ctx, t)
}

func (f *fakeStore) ListTargets(_ context.Context, spaceID uuid.UUID) ([]model.Target, error) {
	out := []model.Target{}
	for _, t := range f.targets {
		if t.SpaceID == spaceID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (f *fakeStore) GetTarget(_ context.Context, spaceID, targetID uuid.UUID) (model.Target, error) {
	for _, t := range f.targets {
		if t.SpaceID == spaceID && t.ID == targetID {
			return t, nil
		}
	}
	return model.Target{}, store.ErrNotFound
}

func (f *fakeStore) DeleteTarget(_ context.Context, spaceID, targetID uuid.UUID) error {
	if f.targetDeleteErr != nil {
		return f.targetDeleteErr
	}
	for i, t := range f.targets {
		if t.SpaceID == spaceID && t.ID == targetID {
			f.targets = append(f.targets[:i], f.targets[i+1:]...)
			return nil
		}
	}
	return store.ErrNotFound
}

func (f *fakeStore) InsertAuditEvent(_ context.Context, e model.AuditEvent) error {
	f.auditEvents = append(f.auditEvents, e)
	return nil
}

func (f *fakeStore) ListSpacesForUser(_ context.Context, userID uuid.UUID) ([]model.SpaceWithRole, error) {
	out := []model.SpaceWithRole{}
	for sid, m := range f.memberships {
		if m.UserID != userID {
			continue
		}
		out = append(out, model.SpaceWithRole{
			Space: model.Space{ID: sid, Type: model.SpaceTeam, Name: "team", Slug: "team"},
			Role:  m.Role,
		})
	}
	return out, nil
}

func newTestServer(t *testing.T, fs *fakeStore) (*Server, string, uuid.UUID, uuid.UUID) {
	t.Helper()
	srv, err := New(config.Config{
		MasterKey:     bytes.Repeat([]byte{0x11}, 32),
		SessionSecret: []byte(strings.Repeat("s", 32)),
		SessionTTL:    time.Hour,
		CookieSecure:  false,
	}, fs, slog.New(slog.NewTextHandler(io.Discard, nil)), BuildInfo{Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv.now = func() time.Time { return time.Unix(1000, 0) }
	spaceA := uuid.New()
	spaceB := uuid.New()
	fs.memberships = map[uuid.UUID]model.Membership{
		spaceA: {SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleOwner},
	}
	token := srv.sessions.Issue(fs.user.ID.String(), 1000)
	return srv, token, spaceA, spaceB
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		user: model.User{
			ID:          uuid.New(),
			Email:       "owner@example.com",
			DisplayName: "Owner",
			Status:      "ACTIVE",
		},
	}
}

func doRequest(t *testing.T, h http.Handler, method, path string, body any, token string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCrossSpaceAccessReturns404(t *testing.T) {
	fs := newFakeStore()
	srv, token, _, spaceB := newTestServer(t, fs)
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceB.String()+"/credentials", nil, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeNotFound {
		t.Fatalf("code = %q, want %q", resp.Error.Code, CodeNotFound)
	}
}

func TestViewerCannotCreateCredential(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleViewer}
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type":    "sa_token",
		"payload": map[string]string{"auth_type": "sa_token", "api_server": "https://example.com:6443", "token": "x"},
	}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
}

func TestOwnerCreateCredentialStoresCiphertext(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()

	const secretToken = "super-secret-sa-token"
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", map[string]any{
		"type": "sa_token",
		"payload": map[string]string{
			"auth_type":  "sa_token",
			"api_server": "https://k3s.example.com:6443",
			"token":      secretToken,
		},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretToken) {
		t.Fatal("响应不应包含凭证明文")
	}
	if strings.Contains(rec.Body.String(), "payload_enc") {
		t.Fatal("响应不应包含密文字段")
	}
	if len(fs.credentials) != 1 {
		t.Fatalf("credentials = %d", len(fs.credentials))
	}
	cred := fs.credentials[0]
	if cred.PayloadEnc == "" || strings.Contains(cred.PayloadEnc, secretToken) {
		t.Fatalf("payload must be encrypted: %q", cred.PayloadEnc)
	}
	if !strings.HasPrefix(cred.PayloadEnc, "v1:") {
		t.Errorf("unexpected ciphertext format: %q", cred.PayloadEnc)
	}
	if cred.Fingerprint == "" || strings.Contains(cred.Fingerprint, secretToken) {
		t.Errorf("unexpected fingerprint: %q", cred.Fingerprint)
	}

	// 重新读取时能够解密回原文（AAD = space_id:credential_id）。
	plaintext, err := srv.enc.Decrypt(cred.PayloadEnc, credentialAAD(spaceA, cred.ID))
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !strings.Contains(string(plaintext), secretToken) {
		t.Fatal("解密结果与原文不一致")
	}
}

func TestUnauthenticatedRequestRejected(t *testing.T) {
	fs := newFakeStore()
	srv, _, spaceA, _ := newTestServer(t, fs)
	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/credentials", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestJSONContentTypeRequired(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/credentials", strings.NewReader("{}"))
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415", rec.Code)
	}
}

func TestHealthEndpoints(t *testing.T) {
	fs := newFakeStore()
	srv, _, _, _ := newTestServer(t, fs)
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodGet, "/healthz", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", rec.Code)
	}
	rec = doRequest(t, h, http.MethodGet, "/readyz", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz status = %d; body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, "/", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fast-cicd") {
		t.Fatalf("console status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("console content-type = %q", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("missing CSP: %q", csp)
	}
}

func TestPrivateCredentialsHiddenFromOtherMembers(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.credentials = []model.Credential{{
		ID:          uuid.New(),
		SpaceID:     spaceA,
		OwnerUserID: uuid.New(),
		Visibility:  "private",
		Type:        "sa_token",
		Fingerprint: "sha256:deadbeef",
	}}
	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/credentials", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp struct {
		Items []model.Credential `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("private credential should be hidden, got %d", len(resp.Items))
	}
}

func TestMemberCannotManageMembers(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleMember}
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members", map[string]string{
		"email": "new@example.com", "role": "viewer",
	}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestInlineTargetCredentialGrantsKubeDeploy(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/targets", map[string]any{
		"name":      "dev",
		"namespace": "app-a",
		"auth": map[string]string{
			"auth_type":  "sa_token",
			"api_server": "https://k3s.example.com:6443",
			"token":      "inline-sa-token",
		},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	if len(fs.credentials) != 1 {
		t.Fatalf("credentials = %d, want 1", len(fs.credentials))
	}
	cred := fs.credentials[0]
	if cred.Type != model.CredentialSAToken {
		t.Fatalf("type = %q", cred.Type)
	}
	if len(cred.AllowedUses) != 1 || cred.AllowedUses[0] != "kube_deploy" {
		t.Fatalf("allowed_uses = %v, want [kube_deploy]", cred.AllowedUses)
	}
	// 部署执行前的用途校验必须放行内联创建的凭证。
	if _, _, err := srv.credentialPayload(context.Background(), spaceA, cred.ID, "kube_deploy", nil); err != nil {
		t.Fatalf("credentialPayload(kube_deploy): %v", err)
	}
}

func TestDeleteTarget(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	tid := uuid.New()
	fs.targets = []model.Target{{
		ID: tid, SpaceID: spaceA, Name: "k3s-default", Namespace: "default",
		CredentialID: uuid.New(), Status: model.TargetDegraded,
	}}

	rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/targets/"+tid.String(), map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(fs.targets) != 0 {
		t.Fatalf("targets = %d, want 0", len(fs.targets))
	}
	if len(fs.auditEvents) != 1 || fs.auditEvents[0].Action != "target.delete" {
		t.Fatalf("audit = %+v", fs.auditEvents)
	}
}

func TestDeleteTargetNotFoundOrInUse(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()

	rec := doRequest(t, h, http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/targets/"+uuid.NewString(), map[string]any{}, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing target status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}

	tid := uuid.New()
	fs.targets = []model.Target{{ID: tid, SpaceID: spaceA, Name: "used", Namespace: "default", CredentialID: uuid.New()}}
	fs.targetDeleteErr = store.ErrConflict
	rec = doRequest(t, h, http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/targets/"+tid.String(), map[string]any{}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("in-use target status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeConflict {
		t.Fatalf("code = %q, want %q", resp.Error.Code, CodeConflict)
	}
}
