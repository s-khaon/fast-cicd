// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (f *fakeStore) CreateCLIAuthRequest(_ context.Context, req model.CLIAuthRequest) (model.CLIAuthRequest, error) {
	if f.cliAuth == nil {
		f.cliAuth = map[uuid.UUID]model.CLIAuthRequest{}
	}
	for _, existing := range f.cliAuth {
		if existing.UserCode == req.UserCode || existing.DeviceCodeHash == req.DeviceCodeHash {
			return model.CLIAuthRequest{}, store.ErrConflict
		}
	}
	f.cliAuth[req.ID] = req
	return req, nil
}

func (f *fakeStore) GetCLIAuthRequestByUserCode(_ context.Context, userCode string) (model.CLIAuthRequest, error) {
	for _, req := range f.cliAuth {
		if req.UserCode == userCode {
			return req, nil
		}
	}
	return model.CLIAuthRequest{}, store.ErrNotFound
}

func (f *fakeStore) GetCLIAuthRequestByDeviceCodeHash(_ context.Context, hash string) (model.CLIAuthRequest, error) {
	for _, req := range f.cliAuth {
		if req.DeviceCodeHash == hash {
			return req, nil
		}
	}
	return model.CLIAuthRequest{}, store.ErrNotFound
}

func (f *fakeStore) ApproveCLIAuthRequest(_ context.Context, userCode string, userID, spaceID, roleID uuid.UUID, scopes []string, now time.Time) (model.CLIAuthRequest, error) {
	for id, req := range f.cliAuth {
		if req.UserCode != userCode {
			continue
		}
		if req.Status != "PENDING" || !req.ExpiresAt.After(now) {
			return model.CLIAuthRequest{}, store.ErrCLIAuthNotPending
		}
		req.Status = "APPROVED"
		req.UserID = &userID
		req.SpaceID = &spaceID
		req.RoleID = &roleID
		req.Scopes = append([]string{}, scopes...)
		req.ApprovedAt = &now
		req.UpdatedAt = now
		f.cliAuth[id] = req
		return req, nil
	}
	return model.CLIAuthRequest{}, store.ErrNotFound
}

func (f *fakeStore) DenyCLIAuthRequest(_ context.Context, userCode string, now time.Time) (model.CLIAuthRequest, error) {
	for id, req := range f.cliAuth {
		if req.UserCode != userCode {
			continue
		}
		if req.Status != "PENDING" || !req.ExpiresAt.After(now) {
			return model.CLIAuthRequest{}, store.ErrCLIAuthNotPending
		}
		req.Status = "DENIED"
		req.UpdatedAt = now
		f.cliAuth[id] = req
		return req, nil
	}
	return model.CLIAuthRequest{}, store.ErrNotFound
}

func (f *fakeStore) ConsumeCLIAuthRequest(_ context.Context, deviceCodeHash string, now time.Time, token model.AgentToken) (model.CLIAuthRequest, model.AgentToken, error) {
	for id, req := range f.cliAuth {
		if req.DeviceCodeHash != deviceCodeHash {
			continue
		}
		if req.Status != "APPROVED" || !req.ExpiresAt.After(now) {
			return req, model.AgentToken{}, store.ErrCLIAuthNotPending
		}
		if f.agentTokens == nil {
			f.agentTokens = map[uuid.UUID]model.AgentToken{}
		}
		f.agentTokens[token.ID] = token
		req.Status = "CONSUMED"
		req.ConsumedAt = &now
		req.UpdatedAt = now
		f.cliAuth[id] = req
		return req, token, nil
	}
	return model.CLIAuthRequest{}, model.AgentToken{}, store.ErrNotFound
}

func (f *fakeStore) ListAgentTokensByCreator(_ context.Context, creatorID uuid.UUID) ([]model.AgentToken, error) {
	out := []model.AgentToken{}
	for _, token := range f.agentTokens {
		if token.CreatedBy == creatorID {
			out = append(out, token)
		}
	}
	return out, nil
}

func (f *fakeStore) RevokeAgentTokenByCreator(_ context.Context, tokenID, creatorID uuid.UUID, at time.Time) (model.AgentToken, error) {
	token, ok := f.agentTokens[tokenID]
	if !ok || token.CreatedBy != creatorID {
		return model.AgentToken{}, store.ErrNotFound
	}
	if token.RevokedAt == nil {
		token.RevokedAt = &at
		token.UpdatedAt = at
		f.agentTokens[tokenID] = token
	}
	return token, nil
}

func startCLIAuth(t *testing.T, h http.Handler, clientName string) (deviceCode, userCode string) {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/start", map[string]any{"client_name": clientName}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("start status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		DeviceCode  string `json:"device_code"`
		UserCode    string `json:"user_code"`
		ExpiresIn   int    `json:"expires_in"`
		Interval    int    `json:"interval"`
		VerifyURI   string `json:"verification_uri"`
		CompleteURI string `json:"verification_uri_complete"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.DeviceCode == "" || resp.UserCode == "" || resp.ExpiresIn != 600 || resp.Interval != 2 {
		t.Fatalf("unexpected start response: %s", rec.Body.String())
	}
	if resp.VerifyURI == "" || resp.CompleteURI == "" {
		t.Fatalf("missing verification uri: %s", rec.Body.String())
	}
	return resp.DeviceCode, resp.UserCode
}

func TestCLIAuthDeviceFlowOwnerMapsToAdmin(t *testing.T) {
	fs := newFakeStore()
	srv, session, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()
	deviceCode, userCode := startCLIAuth(t, h, "agent-cli")

	rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/token", map[string]any{"device_code": deviceCode}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("pending status = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := decodeStatus(t, rec.Body.Bytes()); got != "pending" {
		t.Fatalf("status = %q, want pending", got)
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/auth/cli/requests/"+userCode, nil, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("get request status = %d body=%s", rec.Code, rec.Body.String())
	}
	var view struct {
		Status string `json:"status"`
		Spaces []struct {
			ID         uuid.UUID `json:"id"`
			RoleName   string    `json:"role_name"`
			MemberRole string    `json:"member_role"`
			Scopes     []string  `json:"scopes"`
		} `json:"spaces"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Status != "PENDING" || len(view.Spaces) != 1 {
		t.Fatalf("unexpected authorize view: %s", rec.Body.String())
	}
	if view.Spaces[0].RoleName != model.RoleAdmin || len(view.Spaces[0].Scopes) != len(agentScopesForTest()) {
		t.Fatalf("owner should map to admin with all scopes, got %+v", view.Spaces[0])
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/requests/"+userCode+"/approve", map[string]any{"space_id": spaceA}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/token", map[string]any{"device_code": deviceCode}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("exchange status = %d body=%s", rec.Code, rec.Body.String())
	}
	var exchange struct {
		Status string           `json:"status"`
		Secret string           `json:"secret"`
		Token  model.AgentToken `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &exchange); err != nil {
		t.Fatal(err)
	}
	if exchange.Status != "approved" || exchange.Secret == "" || exchange.Token.ID == uuid.Nil {
		t.Fatalf("unexpected exchange response: %s", rec.Body.String())
	}
	if exchange.Token.SpaceID != spaceA || exchange.Token.RoleID != fakeSystemRoleID(model.RoleAdmin) {
		t.Fatalf("unexpected token binding: %+v", exchange.Token)
	}
	if exchange.Token.CreatedBy != fs.user.ID || exchange.Token.ExpiresAt == nil {
		t.Fatalf("token should be owned by approver and expire: %+v", exchange.Token)
	}
	if len(exchange.Token.Scopes) != len(agentScopesForTest()) {
		t.Fatalf("scopes = %v", exchange.Token.Scopes)
	}

	// 已兑换后再次轮询返回 consumed。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/token", map[string]any{"device_code": deviceCode}, "")
	if got := decodeStatus(t, rec.Body.Bytes()); got != "consumed" {
		t.Fatalf("status = %q, want consumed", got)
	}

	// 兑换出的 Token 可直接访问 Agent API。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/me", nil)
	req.Header.Set("Authorization", "Bearer "+exchange.Secret)
	agentRec := httptest.NewRecorder()
	h.ServeHTTP(agentRec, req)
	if agentRec.Code != http.StatusOK {
		t.Fatalf("agent/me status = %d body=%s", agentRec.Code, agentRec.Body.String())
	}

	// 普通用户自服务列表与撤销。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/me/agent-tokens", nil, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("my tokens status = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []model.AgentToken `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Items) != 1 || list.Items[0].ID != exchange.Token.ID {
		t.Fatalf("unexpected my tokens: %s", rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/me/agent-tokens/"+exchange.Token.ID.String()+"/revoke", map[string]any{}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke my token status = %d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/agent/me", nil)
	req.Header.Set("Authorization", "Bearer "+exchange.Secret)
	agentRec = httptest.NewRecorder()
	h.ServeHTTP(agentRec, req)
	if agentRec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token status = %d, want 401", agentRec.Code)
	}
}

func TestCLIAuthViewerGetsReadOnlyScopesWithoutSpacePermission(t *testing.T) {
	fs := newFakeStore()
	srv, session, spaceA, _ := newTestServer(t, fs)
	// 把用户降为 viewer：没有 agent_token.* 权限，但仍可通过设备授权登录自己的 CLI。
	fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: model.RoleViewer}
	h := srv.Handler()
	deviceCode, userCode := startCLIAuth(t, h, "viewer-cli")

	rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/requests/"+userCode+"/approve", map[string]any{"space_id": spaceA}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("approve status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/token", map[string]any{"device_code": deviceCode}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("exchange status = %d body=%s", rec.Code, rec.Body.String())
	}
	var exchange struct {
		Token model.AgentToken `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &exchange)
	if exchange.Token.RoleID != fakeSystemRoleID(model.RoleViewer) {
		t.Fatalf("role = %v, want viewer", exchange.Token.RoleID)
	}
	if len(exchange.Token.Scopes) != 3 {
		t.Fatalf("viewer scopes = %v, want 3 read scopes", exchange.Token.Scopes)
	}
}

func TestCLIAuthDenyAndExpiry(t *testing.T) {
	fs := newFakeStore()
	srv, session, _, _ := newTestServer(t, fs)
	h := srv.Handler()

	deviceCode, userCode := startCLIAuth(t, h, "deny-cli")
	rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/requests/"+userCode+"/deny", map[string]any{}, session)
	if rec.Code != http.StatusOK {
		t.Fatalf("deny status = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/token", map[string]any{"device_code": deviceCode}, "")
	if got := decodeStatus(t, rec.Body.Bytes()); got != "denied" {
		t.Fatalf("status = %q, want denied", got)
	}

	deviceCode, userCode = startCLIAuth(t, h, "expired-cli")
	srv.now = func() time.Time { return time.Unix(1000, 0).Add(11 * time.Minute) }
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/token", map[string]any{"device_code": deviceCode}, "")
	if got := decodeStatus(t, rec.Body.Bytes()); got != "expired" {
		t.Fatalf("status = %q, want expired", got)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/cli/requests/"+userCode+"/approve", map[string]any{}, session)
	if rec.Code != http.StatusConflict {
		t.Fatalf("approve expired status = %d, want 409", rec.Code)
	}
}

func TestMeAgentTokensRequiresSession(t *testing.T) {
	fs := newFakeStore()
	srv, _, _, _ := newTestServer(t, fs)
	rec := doRequest(t, srv.Handler(), http.MethodGet, "/api/v1/me/agent-tokens", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func decodeStatus(t *testing.T, body []byte) string {
	t.Helper()
	var resp struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode status: %v body=%s", err, body)
	}
	return resp.Status
}

func agentScopesForTest() []string {
	return []string{
		"project.read", "build.read", "deployment.read", "build.trigger", "build.cancel",
		"project.build", "deployment.create", "deployment.confirm", "deployment.rollback",
	}
}
