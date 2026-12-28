// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (f *fakeStore) GetProject(_ context.Context, spaceID, projectID uuid.UUID) (model.Project, error) {
	if p, ok := f.projects[projectID]; ok && p.SpaceID == spaceID {
		return p, nil
	}
	return model.Project{}, store.ErrNotFound
}

func (f *fakeStore) GetSourceConnection(context.Context, uuid.UUID) (model.SourceConnection, error) {
	return model.SourceConnection{}, nil
}

func (f *fakeStore) GetPromotionApproval(_ context.Context, spaceID, projectID, approvalID uuid.UUID) (model.PromotionApproval, error) {
	if a, ok := f.approvals[approvalID]; ok && a.SpaceID == spaceID && a.ProjectID == projectID {
		return a, nil
	}
	return model.PromotionApproval{}, store.ErrNotFound
}

func (f *fakeStore) ListPromotionApprovals(_ context.Context, spaceID, projectID uuid.UUID, status string, limit int) ([]model.PromotionApproval, error) {
	out := []model.PromotionApproval{}
	for _, a := range f.approvals {
		if a.SpaceID != spaceID || a.ProjectID != projectID {
			continue
		}
		if status != "" && a.Status != status {
			continue
		}
		out = append(out, a)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) CancelPromotionApproval(_ context.Context, spaceID, projectID, approvalID uuid.UUID, note string, at time.Time) (model.PromotionApproval, error) {
	a, ok := f.approvals[approvalID]
	if !ok || a.SpaceID != spaceID || a.ProjectID != projectID {
		return model.PromotionApproval{}, store.ErrNotFound
	}
	if a.Status != model.ApprovalPending {
		return model.PromotionApproval{}, store.ErrConflict
	}
	f.cancelApprovalCnt++
	a.Status = model.ApprovalCanceled
	a.DecisionNote = note
	a.DecidedAt = &at
	a.UpdatedAt = at
	f.approvals[approvalID] = a
	return a, nil
}

func (f *fakeStore) CreateAgentToken(_ context.Context, token model.AgentToken) (model.AgentToken, error) {
	if f.agentTokens == nil {
		f.agentTokens = map[uuid.UUID]model.AgentToken{}
	}
	f.agentTokens[token.ID] = token
	return token, nil
}

func (f *fakeStore) GetAgentToken(_ context.Context, tokenID uuid.UUID) (model.AgentToken, error) {
	if token, ok := f.agentTokens[tokenID]; ok {
		return token, nil
	}
	return model.AgentToken{}, store.ErrNotFound
}

func (f *fakeStore) ListAgentTokens(_ context.Context, spaceID uuid.UUID) ([]model.AgentToken, error) {
	out := []model.AgentToken{}
	for _, token := range f.agentTokens {
		if token.SpaceID == spaceID {
			out = append(out, token)
		}
	}
	return out, nil
}

func (f *fakeStore) RevokeAgentToken(_ context.Context, spaceID, tokenID uuid.UUID, at time.Time) (model.AgentToken, error) {
	token, ok := f.agentTokens[tokenID]
	if !ok || token.SpaceID != spaceID {
		return model.AgentToken{}, store.ErrNotFound
	}
	if token.RevokedAt == nil {
		token.RevokedAt = &at
		token.UpdatedAt = at
		f.agentTokens[tokenID] = token
	}
	return token, nil
}

func (f *fakeStore) TouchAgentToken(_ context.Context, tokenID uuid.UUID, at time.Time) error {
	if token, ok := f.agentTokens[tokenID]; ok {
		token.LastUsedAt = &at
		f.agentTokens[tokenID] = token
	}
	return nil
}

func idemKey(tokenID uuid.UUID, method, path, key string) string {
	return tokenID.String() + "|" + method + "|" + path + "|" + key
}

func (f *fakeStore) BeginIdempotency(_ context.Context, rec store.IdempotencyRecord) (*store.IdempotencyRecord, bool, error) {
	if f.idempotency == nil {
		f.idempotency = map[string]store.IdempotencyRecord{}
	}
	k := idemKey(rec.TokenID, rec.Method, rec.Path, rec.Key)
	if existing, ok := f.idempotency[k]; ok && !existing.ExpiresAt.Before(rec.CreatedAt) {
		copied := existing
		return &copied, false, nil
	}
	rec.State = "IN_PROGRESS"
	f.idempotency[k] = rec
	return nil, true, nil
}

func (f *fakeStore) CompleteIdempotency(_ context.Context, tokenID uuid.UUID, method, path, key string, status int, contentType string, body []byte) error {
	k := idemKey(tokenID, method, path, key)
	rec, ok := f.idempotency[k]
	if !ok {
		return store.ErrNotFound
	}
	rec.State = "COMPLETED"
	rec.ResponseStatus = status
	rec.ResponseContentType = contentType
	rec.ResponseBody = append([]byte(nil), body...)
	f.idempotency[k] = rec
	return nil
}

func (f *fakeStore) DeleteIdempotency(_ context.Context, tokenID uuid.UUID, method, path, key string) error {
	delete(f.idempotency, idemKey(tokenID, method, path, key))
	return nil
}

func agentRole(id, spaceID uuid.UUID, perms ...string) model.Role {
	if len(perms) == 0 {
		perms = append([]string{}, authz.AgentScopes...)
	}
	return model.Role{ID: id, SpaceID: &spaceID, Name: "agent-ci-" + id.String()[:8], Permissions: perms}
}

func insertAgentToken(t *testing.T, fs *fakeStore, spaceID, roleID uuid.UUID, scopes []string, projectIDs []uuid.UUID, envs []string, expires *time.Time) (model.AgentToken, string) {
	t.Helper()
	id := uuid.New()
	full, prefix, hash, err := newAgentTokenSecret(id)
	if err != nil {
		t.Fatal(err)
	}
	token := model.AgentToken{
		ID: id, SpaceID: spaceID, Name: "ci-" + id.String()[:8], TokenPrefix: prefix,
		SecretHash: hash, RoleID: roleID, Scopes: scopes, ProjectIDs: projectIDs,
		EnvironmentNames: envs, ExpiresAt: expires, CreatedBy: fs.user.ID,
		CreatedAt: time.Unix(1000, 0), UpdatedAt: time.Unix(1000, 0),
	}
	if fs.agentTokens == nil {
		fs.agentTokens = map[uuid.UUID]model.AgentToken{}
	}
	fs.agentTokens[id] = token
	return token, full
}

func doBearer(t *testing.T, h http.Handler, method, path, bearer string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("响应不是合法错误 envelope: %v (%s)", err, rec.Body.String())
	}
	return env.Error
}

func TestAgentTokenCreateAuthLifecycleAndConstraints(t *testing.T) {
	fs := newFakeStore()
	srv, humanSession, spaceA, spaceB := newTestServer(t, fs)
	h := srv.Handler()
	roleID := uuid.New()
	fs.roles[roleID] = agentRole(roleID, spaceA)
	pidA := uuid.New()
	pidB := uuid.New()
	fs.projects = map[uuid.UUID]model.Project{
		pidA: {ID: pidA, SpaceID: spaceA, Name: "app-a"},
		pidB: {ID: pidB, SpaceID: spaceA, Name: "app-b"},
	}
	fs.projectsList = []model.Project{fs.projects[pidA], fs.projects[pidB]}

	expires := time.Unix(5000, 0).UTC()
	createBody := map[string]any{
		"name":              "ci token",
		"role_id":           roleID.String(),
		"scopes":            authz.AgentScopes,
		"project_ids":       []string{pidA.String()},
		"environment_names": []string{"dev"},
		"expires_at":        expires.Format(time.RFC3339),
	}
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/agent-tokens", createBody, humanSession)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create token status=%d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Token  model.AgentToken `json:"token"`
		Secret string           `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Secret, agentTokenPrefix) || created.Token.TokenPrefix == "" {
		t.Fatalf("secret/prefix 异常: %+v", created)
	}
	if strings.Contains(rec.Body.String(), "secret_hash") {
		t.Fatalf("创建响应不得包含 secret_hash: %s", rec.Body.String())
	}
	stored := fs.agentTokens[created.Token.ID]
	if stored.SecretHash == created.Secret || !strings.Contains(stored.SecretHash, "$") {
		t.Fatalf("存储必须是加盐哈希而非明文")
	}

	// 列表不得泄露 secret 或哈希。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/agent-tokens", nil, humanSession)
	if rec.Code != http.StatusOK {
		t.Fatalf("list tokens status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), created.Secret) || strings.Contains(rec.Body.String(), stored.SecretHash) || strings.Contains(rec.Body.String(), "secret_hash") {
		t.Fatalf("列表泄露密钥材料: %s", rec.Body.String())
	}

	// 自检通过，且响应不出现 token 明文。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/agent/me", created.Secret, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("agent me status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), created.Secret) || strings.Contains(rec.Body.String(), stored.SecretHash) {
		t.Fatalf("agent/me 泄露密钥材料: %s", rec.Body.String())
	}
	var me struct {
		Principal struct {
			Type       string   `json:"type"`
			TokenID    string   `json:"token_id"`
			Scopes     []string `json:"scopes"`
			ProjectIDs []string `json:"project_ids"`
		} `json:"principal"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &me)
	if me.Principal.Type != "agent_token" || me.Principal.TokenID != created.Token.ID.String() || len(me.Principal.ProjectIDs) != 1 {
		t.Fatalf("agent me principal 异常: %+v", me.Principal)
	}

	// 空间列表只返回自身空间，permissions 与 scopes 取交集。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/spaces", created.Secret, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("spaces status=%d body=%s", rec.Code, rec.Body.String())
	}
	var spacesResp struct {
		Items []struct {
			ID          string   `json:"id"`
			Permissions []string `json:"permissions"`
		} `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &spacesResp)
	if len(spacesResp.Items) != 1 || spacesResp.Items[0].ID != spaceA.String() {
		t.Fatalf("Agent 只能看到自身空间: %+v", spacesResp.Items)
	}

	// 项目列表按 project_ids 过滤。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/projects", created.Secret, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("projects status=%d body=%s", rec.Code, rec.Body.String())
	}
	var projResp struct {
		Items []model.Project `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &projResp)
	if len(projResp.Items) != 1 || projResp.Items[0].ID != pidA {
		t.Fatalf("项目过滤错误: %+v", projResp.Items)
	}

	// 允许的项目可读取。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/projects/"+pidA.String(), created.Secret, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed project status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 越权项目：404 且不泄露存在性。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/projects/"+pidB.String(), created.Secret, nil, nil)
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Code != CodeNotFound {
		t.Fatalf("越权项目应 404 NOT_FOUND: %d %s", rec.Code, rec.Body.String())
	}
	// 跨空间：404。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/spaces/"+spaceB.String()+"/projects/"+pidA.String(), created.Secret, nil, nil)
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Code != CodeNotFound {
		t.Fatalf("跨空间应 404 NOT_FOUND: %d %s", rec.Code, rec.Body.String())
	}
	// 跨环境：环境约束为 dev，请求 prod 返回 404 且不泄露。
	rec = doBearer(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/projects/"+pidA.String()+"/environments/prod/promote", created.Secret, map[string]any{"apply": false}, nil)
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Code != CodeNotFound {
		t.Fatalf("跨环境应 404 NOT_FOUND: %d %s", rec.Code, rec.Body.String())
	}
	// 审批接口禁止 Agent 调用。
	rec = doBearer(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/projects/"+pidA.String()+"/approvals/"+uuid.NewString()+"/approve", created.Secret, map[string]any{}, nil)
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Code != CodeAgentApprovalForbidden {
		t.Fatalf("approve 应 403 AGENT_APPROVAL_FORBIDDEN: %d %s", rec.Code, rec.Body.String())
	}
	// 白名单外接口拒绝。
	rec = doBearer(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/credentials", created.Secret, nil, nil)
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Code != CodeAgentScopeDenied {
		t.Fatalf("非白名单接口应 403 AGENT_SCOPE_DENIED: %d %s", rec.Code, rec.Body.String())
	}

	// scope 不足：project.read-only token 访问触发构建被拒。
	_, readOnly := insertAgentToken(t, fs, spaceA, roleID, []string{authz.ProjectRead}, []uuid.UUID{pidA}, []string{"dev"}, &expires)
	rec = doBearer(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/projects/"+pidA.String()+"/builds", readOnly, map[string]any{"ref": "main"}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("scope 不足应 403: %d %s", rec.Code, rec.Body.String())
	}
	if eb := decodeErr(t, rec); eb.Code != CodeAgentScopeDenied {
		t.Fatalf("scope 不足错误码 = %q", eb.Code)
	}

	// 过期 Token。
	past := time.Unix(500, 0).UTC()
	expiredTok, expiredSecret := insertAgentToken(t, fs, spaceA, roleID, []string{authz.ProjectRead}, nil, nil, &past)
	_ = expiredTok
	rec = doBearer(t, h, http.MethodGet, "/api/v1/agent/me", expiredSecret, nil, nil)
	if rec.Code != http.StatusUnauthorized || decodeErr(t, rec).Code != CodeAgentTokenExpired {
		t.Fatalf("过期应 401 AGENT_TOKEN_EXPIRED: %d %s", rec.Code, rec.Body.String())
	}
	revokedAt := time.Unix(1200, 0).UTC()
	revokedTok, revokedSecret := insertAgentToken(t, fs, spaceA, roleID, []string{authz.ProjectRead}, nil, nil, nil)
	revokedTok.RevokedAt = &revokedAt
	fs.agentTokens[revokedTok.ID] = revokedTok
	rec = doBearer(t, h, http.MethodGet, "/api/v1/agent/me", revokedSecret, nil, nil)
	if rec.Code != http.StatusUnauthorized || decodeErr(t, rec).Code != CodeAgentTokenRevoked {
		t.Fatalf("撤销应 401 AGENT_TOKEN_REVOKED: %d %s", rec.Code, rec.Body.String())
	}
	rec = doBearer(t, h, http.MethodGet, "/api/v1/agent/me", "fcag_bad", nil, nil)
	if rec.Code != http.StatusUnauthorized || decodeErr(t, rec).Code != CodeAuthRequired {
		t.Fatalf("非法格式应 401 AUTH_REQUIRED: %d %s", rec.Code, rec.Body.String())
	}

	// 人类通过 API 撤销后立即失效。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceA.String()+"/agent-tokens/"+created.Token.ID.String()+"/revoke", map[string]any{}, humanSession)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doBearer(t, h, http.MethodGet, "/api/v1/agent/me", created.Secret, nil, nil)
	if rec.Code != http.StatusUnauthorized || decodeErr(t, rec).Code != CodeAgentTokenRevoked {
		t.Fatalf("撤销后应 401 AGENT_TOKEN_REVOKED: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAgentApprovalCancelIdempotencyAndAudit(t *testing.T) {
	fs := newFakeStore()
	srv, _, spaceA, _ := newTestServer(t, fs)
	h := srv.Handler()
	roleID := uuid.New()
	fs.roles[roleID] = agentRole(roleID, spaceA)
	pid := uuid.New()
	fs.projects = map[uuid.UUID]model.Project{pid: {ID: pid, SpaceID: spaceA, Name: "app"}}
	token, secret := insertAgentToken(t, fs, spaceA, roleID, []string{authz.DeploymentCreate, authz.DeploymentRead}, nil, []string{"dev"}, nil)

	expires := time.Unix(9000, 0).UTC()
	ownApprovalID := uuid.New()
	otherApprovalID := uuid.New()
	prodApprovalID := uuid.New()
	fs.approvals = map[uuid.UUID]model.PromotionApproval{
		ownApprovalID: {
			ID: ownApprovalID, SpaceID: spaceA, ProjectID: pid, TargetEnvironment: "dev",
			Status: model.ApprovalPending, RequiredApprovals: 1, ExpiresAt: expires,
			RequestedByTokenID: &token.ID,
		},
		otherApprovalID: {
			ID: otherApprovalID, SpaceID: spaceA, ProjectID: pid, TargetEnvironment: "dev",
			Status: model.ApprovalPending, RequiredApprovals: 1, ExpiresAt: expires,
		},
		prodApprovalID: {
			ID: prodApprovalID, SpaceID: spaceA, ProjectID: pid, TargetEnvironment: "prod",
			Status: model.ApprovalPending, RequiredApprovals: 1, ExpiresAt: expires,
			RequestedByTokenID: &token.ID,
		},
	}

	// 审批列表只返回当前 Token 发起且环境允许的审批。
	rec := doBearer(t, h, http.MethodGet, "/api/v1/spaces/"+spaceA.String()+"/projects/"+pid.String()+"/approvals", secret, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list approvals status=%d body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Items []model.PromotionApproval `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].ID != ownApprovalID {
		t.Fatalf("审批列表过滤错误: %+v", listResp.Items)
	}

	cancelPath := "/api/v1/spaces/" + spaceA.String() + "/projects/" + pid.String() + "/approvals/" + ownApprovalID.String() + "/cancel"
	rec = doBearer(t, h, http.MethodPost, cancelPath, secret, map[string]any{"comment": "first"}, map[string]string{"Idempotency-Key": "k-1"})
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", rec.Code, rec.Body.String())
	}
	var firstBody string
	_ = json.Unmarshal(rec.Body.Bytes(), &struct{}{})
	firstBody = rec.Body.String()
	if fs.cancelApprovalCnt != 1 {
		t.Fatalf("cancel 调用次数 = %d", fs.cancelApprovalCnt)
	}
	if !strings.Contains(firstBody, `"status":"CANCELED"`) {
		t.Fatalf("cancel 响应 = %s", firstBody)
	}
	// 审计可追溯 Token 身份、幂等键与 operationId。
	var cancelAudit *model.AuditEvent
	for i := range fs.auditEvents {
		if fs.auditEvents[i].Action == "deployment.approval.cancel" {
			cancelAudit = &fs.auditEvents[i]
		}
	}
	if cancelAudit == nil {
		t.Fatalf("缺少 cancel 审计事件: %+v", fs.auditEvents)
	}
	if cancelAudit.ActorType != "agent_token" || cancelAudit.ActorID != nil ||
		cancelAudit.TokenID == nil || *cancelAudit.TokenID != token.ID || cancelAudit.TokenName != token.Name {
		t.Fatalf("审计 Token 身份字段错误: %+v", cancelAudit)
	}
	if cancelAudit.OperationID != "cancelApproval" || cancelAudit.IdempotencyKey != "k-1" || cancelAudit.Replayed {
		t.Fatalf("审计 operation/idempotency 字段错误: %+v", cancelAudit)
	}

	// 同 key 同请求体重放：返回原响应并标记 Idempotency-Replayed，不重复取消。
	rec = doBearer(t, h, http.MethodPost, cancelPath, secret, map[string]any{"comment": "first"}, map[string]string{"Idempotency-Key": "k-1"})
	if rec.Code != http.StatusOK || rec.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("重放应 200 且带 Idempotency-Replayed: %d hdr=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	if rec.Body.String() != firstBody {
		t.Fatalf("重放响应体应与首次一致: %q vs %q", rec.Body.String(), firstBody)
	}
	if fs.cancelApprovalCnt != 1 {
		t.Fatalf("重放不得重复执行 cancel: %d", fs.cancelApprovalCnt)
	}
	replayedAudit := fs.auditEvents[len(fs.auditEvents)-1]
	if replayedAudit.Action != "agent.idempotency.replay" || !replayedAudit.Replayed ||
		replayedAudit.TokenID == nil || *replayedAudit.TokenID != token.ID {
		t.Fatalf("重放审计错误: %+v", replayedAudit)
	}

	// 同 key 不同请求体：409 IDEMPOTENCY_CONFLICT。
	rec = doBearer(t, h, http.MethodPost, cancelPath, secret, map[string]any{"comment": "changed"}, map[string]string{"Idempotency-Key": "k-1"})
	if rec.Code != http.StatusConflict || decodeErr(t, rec).Code != CodeIdempotencyConflict {
		t.Fatalf("同 key 不同 body 应 409 IDEMPOTENCY_CONFLICT: %d %s", rec.Code, rec.Body.String())
	}

	// 非当前 Token 发起的审批：403，且不执行取消。
	otherPath := "/api/v1/spaces/" + spaceA.String() + "/projects/" + pid.String() + "/approvals/" + otherApprovalID.String() + "/cancel"
	rec = doBearer(t, h, http.MethodPost, otherPath, secret, map[string]any{}, map[string]string{"Idempotency-Key": "k-other"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("非自身发起审批应 403: %d %s", rec.Code, rec.Body.String())
	}
	if fs.cancelApprovalCnt != 1 {
		t.Fatalf("越权 cancel 不得执行: %d", fs.cancelApprovalCnt)
	}
	// 无权限环境（prod 不在约束内）：404，不泄露存在性。
	prodPath := "/api/v1/spaces/" + spaceA.String() + "/projects/" + pid.String() + "/approvals/" + prodApprovalID.String() + "/cancel"
	rec = doBearer(t, h, http.MethodPost, prodPath, secret, map[string]any{}, map[string]string{"Idempotency-Key": "k-prod"})
	if rec.Code != http.StatusNotFound || decodeErr(t, rec).Code != CodeNotFound {
		t.Fatalf("环境约束外审批应 404 NOT_FOUND: %d %s", rec.Code, rec.Body.String())
	}
}
