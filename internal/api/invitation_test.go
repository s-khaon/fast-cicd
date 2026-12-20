// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func newRequestWithCookie(method, path string, cookie *http.Cookie) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.AddCookie(cookie)
	return req
}

func doRaw(t *testing.T, h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

type inviteResponse struct {
	Status     string           `json:"status"`
	Invitation model.Invitation `json:"invitation"`
	InviteURL  string           `json:"invite_url"`
	EmailSent  bool             `json:"email_sent"`
}

func newInviteServer(t *testing.T) (*Server, string, uuid.UUID, uuid.UUID, *fakeStore) {
	t.Helper()
	fs := newFakeStore()
	srv, _, spaceA, spaceB := newTestServer(t, fs)
	srv.now = time.Now
	token := srv.sessions.Issue(fs.user.ID.String(), srv.now().Unix())
	return srv, token, spaceA, spaceB, fs
}

func addUser(fs *fakeStore, srv *Server, email string) (model.User, string) {
	user := model.User{ID: uuid.New(), Email: email, DisplayName: "Invitee", Status: "ACTIVE"}
	if fs.users == nil {
		fs.users = map[string]model.User{}
	}
	fs.users[email] = user
	return user, srv.sessions.Issue(user.ID.String(), srv.now().Unix())
}

func createInvite(t *testing.T, h http.Handler, ownerToken string, spaceID uuid.UUID, email, role string) inviteResponse {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/members", map[string]string{
		"email": email, "role": role,
	}, ownerToken)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create invite status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp inviteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "invited" {
		t.Fatalf("status = %q, want invited", resp.Status)
	}
	return resp
}

func inviteToken(inviteURL string) string {
	_, token, _ := strings.Cut(inviteURL, "/#/invite/")
	return token
}

func TestAddRegisteredMemberDirectly(t *testing.T) {
	srv, ownerToken, spaceA, _, fs := newInviteServer(t)
	target := model.User{ID: uuid.New(), Email: "known@example.com", DisplayName: "Known", Status: "ACTIVE"}
	fs.users[target.Email] = target

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members",
		map[string]string{"email": target.Email, "role": model.RoleMember}, ownerToken)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status string       `json:"status"`
		Member model.Member `json:"member"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "added" || resp.Member.UserID != target.ID {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if len(fs.auditEvents) != 1 || fs.auditEvents[0].Action != "member.added" {
		t.Fatalf("audit = %+v", fs.auditEvents)
	}
}

func TestAddExistingMemberReturns409(t *testing.T) {
	srv, token, spaceA, _, fs := newInviteServer(t)
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members",
		map[string]string{"email": fs.user.Email, "role": model.RoleViewer}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeAlreadyMember {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}

func TestCreateInvitationHashesTokenAndHidesIt(t *testing.T) {
	srv, token, spaceA, _, fs := newInviteServer(t)
	before := time.Now()
	resp := createInvite(t, srv.Handler(), token, spaceA, "new@example.com", model.RoleViewer)
	rawToken := inviteToken(resp.InviteURL)
	if !validInviteToken(rawToken) {
		t.Fatalf("invalid token in url: %q", resp.InviteURL)
	}
	if strings.Contains(resp.InviteURL, "token_hash") {
		t.Fatal("response must not expose token hash")
	}
	stored := fs.invitations[resp.Invitation.ID]
	if stored.TokenHash == rawToken || stored.TokenHash != hashInviteToken(rawToken) {
		t.Fatalf("token must be stored as sha256 hash")
	}
	if stored.ExpiresAt.Sub(before) < 71*time.Hour || stored.ExpiresAt.Sub(before) > 73*time.Hour {
		t.Fatalf("unexpected expiry: %v", stored.ExpiresAt)
	}
	if !strings.Contains(recBody(t, srv, "/api/v1/spaces/"+spaceA.String()+"/audit-events", token), "invitation.created") {
		t.Fatal("audit should include invitation.created")
	}
}

func recBody(t *testing.T, srv *Server, path, token string) string {
	t.Helper()
	rec := doRequest(t, srv.Handler(), http.MethodGet, path, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d", path, rec.Code)
	}
	return rec.Body.String()
}

func TestInviteOwnerRoleRejectedForUnknownEmail(t *testing.T) {
	srv, token, spaceA, _, _ := newInviteServer(t)
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/members",
		map[string]string{"email": "new@example.com", "role": model.RoleOwner}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
}

func TestInvitationTokenRedactedInAccessLog(t *testing.T) {
	srv, token, spaceA, _, _ := newInviteServer(t)
	created := createInvite(t, srv.Handler(), token, spaceA, "log@example.com", model.RoleMember)
	raw := inviteToken(created.InviteURL)
	var buf bytes.Buffer
	srv.log = slog.New(slog.NewTextHandler(&buf, nil))

	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/invitations/"+raw, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	logged := buf.String()
	if strings.Contains(logged, raw) {
		t.Fatalf("access log leaked invitation token: %s", logged)
	}
	if !strings.Contains(logged, "/api/v1/invitations/{token}") {
		t.Fatalf("access log should use route template: %s", logged)
	}
}

func TestPublicInvitationMasksEmail(t *testing.T) {
	srv, token, spaceA, _, _ := newInviteServer(t)
	created := createInvite(t, srv.Handler(), token, spaceA, "alice@example.com", model.RoleMember)
	rawToken := inviteToken(created.InviteURL)

	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/invitations/"+rawToken, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["email_masked"] != "a***@example.com" {
		t.Fatalf("email_masked = %v", body["email_masked"])
	}
	raw := rec.Body.String()
	if strings.Contains(raw, "alice@example.com") || strings.Contains(raw, "token_hash") {
		t.Fatalf("public response leaked details: %s", raw)
	}
	if body["status"] != model.InvitationPending {
		t.Fatalf("status = %v", body["status"])
	}
}

func TestInvitationExpiredRejected(t *testing.T) {
	srv, _, spaceA, _, fs := newInviteServer(t)
	raw, rawHash, err := newInviteToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.CreateInvitation(t.Context(), model.Invitation{
		SpaceID: spaceA, Email: "late@example.com", Role: model.RoleMember,
		TokenHash: rawHash, InvitedBy: fs.user.ID, ExpiresAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	_, userToken := addUser(fs, srv, "late@example.com")
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/invitations/"+raw+"/accept", map[string]any{}, userToken)
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeInvitationExpired {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}

func TestInvitationRevokeThenAcceptFails(t *testing.T) {
	srv, token, spaceA, _, fs := newInviteServer(t)
	created := createInvite(t, srv.Handler(), token, spaceA, "bob@example.com", model.RoleViewer)

	rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/invitations/"+created.Invitation.ID.String(), map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d; body=%s", rec.Code, rec.Body.String())
	}
	_, userToken := addUser(fs, srv, "bob@example.com")
	rec = doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/invitations/"+inviteToken(created.InviteURL)+"/accept", map[string]any{}, userToken)
	if rec.Code != http.StatusGone {
		t.Fatalf("accept revoked status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(recBody(t, srv, "/api/v1/spaces/"+spaceA.String()+"/audit-events", token), "invitation.revoked") {
		t.Fatal("audit should include invitation.revoked")
	}
}

func TestInvitationResendInvalidatesOldToken(t *testing.T) {
	srv, token, spaceA, _, _ := newInviteServer(t)
	created := createInvite(t, srv.Handler(), token, spaceA, "carol@example.com", model.RoleMember)
	oldToken := inviteToken(created.InviteURL)

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/invitations/"+created.Invitation.ID.String()+"/resend", map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("resend status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resent inviteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resent); err != nil {
		t.Fatal(err)
	}
	newToken := inviteToken(resent.InviteURL)
	if newToken == oldToken {
		t.Fatal("resend must rotate token")
	}
	if rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/invitations/"+oldToken, nil, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("old token status = %d, want 404", rec.Code)
	}
	if rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/invitations/"+newToken, nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("new token status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(recBody(t, srv, "/api/v1/spaces/"+spaceA.String()+"/audit-events", token), "invitation.resent") {
		t.Fatal("audit should include invitation.resent")
	}
}

func TestAcceptInvitationEmailMismatch(t *testing.T) {
	srv, ownerToken, spaceA, _, fs := newInviteServer(t)
	created := createInvite(t, srv.Handler(), ownerToken, spaceA, "dave@example.com", model.RoleMember)
	_, otherToken := addUser(fs, srv, "other@example.com")

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/invitations/"+inviteToken(created.InviteURL)+"/accept", map[string]any{}, otherToken)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeInvitationEmailMismatch {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}

func TestAcceptInvitationSuccessAndDuplicate(t *testing.T) {
	srv, ownerToken, spaceA, _, fs := newInviteServer(t)
	created := createInvite(t, srv.Handler(), ownerToken, spaceA, "erin@example.com", model.RoleMember)
	_, userToken := addUser(fs, srv, "erin@example.com")
	path := "/api/v1/invitations/" + inviteToken(created.InviteURL) + "/accept"

	rec := doRequest(t, srv.Handler(), http.MethodPost, path, map[string]any{}, userToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	foundAccepted, foundMember := false, false
	for _, event := range fs.auditEvents {
		foundAccepted = foundAccepted || event.Action == "invitation.accepted"
		foundMember = foundMember || event.Action == "member.added"
	}
	if !foundAccepted || !foundMember {
		t.Fatalf("audit = %+v", fs.auditEvents)
	}
	rec = doRequest(t, srv.Handler(), http.MethodPost, path, map[string]any{}, userToken)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate accept status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeInvitationAccepted {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}

func TestAcceptInvitationAlreadyMember(t *testing.T) {
	srv, ownerToken, spaceA, _, fs := newInviteServer(t)
	raw, rawHash, err := newInviteToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.CreateInvitation(t.Context(), model.Invitation{
		SpaceID: spaceA, Email: fs.user.Email, Role: model.RoleViewer,
		TokenHash: rawHash, InvitedBy: fs.user.ID, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/invitations/"+raw+"/accept", map[string]any{}, ownerToken)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Error.Code != CodeAlreadyMember {
		t.Fatalf("code = %q", resp.Error.Code)
	}
}

func TestListInvitationsReturnsDerivedStatuses(t *testing.T) {
	srv, ownerToken, spaceA, _, fs := newInviteServer(t)
	createInvite(t, srv.Handler(), ownerToken, spaceA, "pending@example.com", model.RoleMember)
	now := time.Now()
	for _, item := range []struct {
		email  string
		status string
		mutate func(*model.Invitation)
	}{
		{"expired@example.com", model.InvitationExpired, func(inv *model.Invitation) { inv.ExpiresAt = now.Add(-time.Hour) }},
		{"revoked@example.com", model.InvitationRevoked, func(inv *model.Invitation) { inv.RevokedAt = &now }},
		{"accepted@example.com", model.InvitationAccepted, func(inv *model.Invitation) { inv.AcceptedAt = &now }},
	} {
		inv := model.Invitation{
			SpaceID: spaceA, Email: item.email, Role: model.RoleViewer,
			TokenHash: "hash-" + uuid.NewString(), InvitedBy: fs.user.ID, ExpiresAt: now.Add(time.Hour),
		}
		item.mutate(&inv)
		if _, err := fs.CreateInvitation(t.Context(), inv); err != nil {
			t.Fatal(err)
		}
	}

	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/invitations", nil, ownerToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []model.Invitation `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, inv := range resp.Items {
		got[inv.Email] = inv.Status
		if inv.TokenHash != "" {
			t.Fatal("token hash must not be serialized")
		}
	}
	for _, want := range []struct{ email, status string }{
		{"pending@example.com", model.InvitationPending},
		{"expired@example.com", model.InvitationExpired},
		{"revoked@example.com", model.InvitationRevoked},
		{"accepted@example.com", model.InvitationAccepted},
	} {
		if got[want.email] != want.status {
			t.Fatalf("%s status = %q, want %q (all=%v)", want.email, got[want.email], want.status, got)
		}
	}
}

func TestViewerCannotListOrRevokeInvitations(t *testing.T) {
	srv, token, spaceA, _, fs := newInviteServer(t)
	created := createInvite(t, srv.Handler(), token, spaceA, "frank@example.com", model.RoleMember)
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleViewer}

	if rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/invitations", nil, token); rec.Code != http.StatusForbidden {
		t.Fatalf("list status = %d", rec.Code)
	}
	if rec := doRequest(t, srv.Handler(), http.MethodDelete, "/api/v1/spaces/"+spaceA.String()+"/invitations/"+created.Invitation.ID.String(), map[string]any{}, token); rec.Code != http.StatusForbidden {
		t.Fatalf("revoke status = %d", rec.Code)
	}
}

func TestRegisterWithInvitation(t *testing.T) {
	srv, ownerToken, spaceA, _, fs := newInviteServer(t)
	created := createInvite(t, srv.Handler(), ownerToken, spaceA, "grace@example.com", model.RoleMember)
	raw := inviteToken(created.InviteURL)

	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email": "grace@example.com", "password": "strong-pass-123", "display_name": "Grace", "invite_token": raw,
	}, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("register should issue session cookie")
	}
	req := newRequestWithCookie(http.MethodGet, "/api/v1/me", cookies[0])
	me := doRaw(t, srv.Handler(), req)
	if me.Code != http.StatusOK {
		t.Fatalf("me status = %d; body=%s", me.Code, me.Body.String())
	}
	if _, ok := fs.users["grace@example.com"]; !ok {
		t.Fatal("user not persisted")
	}
}

func TestRegisterRequiresMatchingInviteEmail(t *testing.T) {
	srv, ownerToken, spaceA, _, _ := newInviteServer(t)
	created := createInvite(t, srv.Handler(), ownerToken, spaceA, "heidi@example.com", model.RoleMember)
	rec := doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email": "someone@example.com", "password": "strong-pass-123", "invite_token": inviteToken(created.InviteURL),
	}, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}

	// 不带 token 的注册必须被拒绝，邀请 token 不能变成通用注册后门。
	rec = doRequest(t, srv.Handler(), http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email": "open@example.com", "password": "strong-pass-123",
	}, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d; body=%s", rec.Code, rec.Body.String())
	}
}
