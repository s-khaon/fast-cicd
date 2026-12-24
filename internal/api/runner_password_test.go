// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

func claimAs(t *testing.T, h http.Handler, runnerID string) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"runner_id": runnerID, "version": "0.1.26", "hostname": runnerID + ".host"})
	req := newRunnerRequest(t, http.MethodPost, "/internal/v1/runner/claim", raw)
	rec := newResponseRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRunnerManagementAPIAndDraining(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{"type": "gitlab", "payload": map[string]string{"token": "pat"}})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "registry", "payload": map[string]string{"registry": "harbor.example.com", "username": "r", "password": "p"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name": "runner-app", "source_kind": "gitlab", "repo_ref": "group/app", "endpoint": "https://gitlab.example.com",
		"credential_id": gitCred.ID.String(), "registry_credential_id": regCred.ID.String(),
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	buildURL := "/api/v1/spaces/" + spaceID.String() + "/projects/" + created.Project.ID.String() + "/builds"
	rec = doRequest(t, h, http.MethodPost, buildURL, map[string]any{"ref": "main"}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create build = %d body=%s", rec.Code, rec.Body.String())
	}

	// 尚未有 Runner：列表为空但接口可用。
	listURL := "/api/v1/spaces/" + spaceID.String() + "/runners"
	rec = doRequest(t, h, http.MethodGet, listURL, nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("empty runners = %d body=%s", rec.Code, rec.Body.String())
	}

	// 首次领取任务即注册，记录版本/主机名与当前构建。
	rec = claimAs(t, h, "runner-a")
	if rec.Code != http.StatusOK {
		t.Fatalf("claim runner-a = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, listURL, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list runners = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items  []model.Runner `json:"items"`
		Online int            `json:"online"`
		Total  int            `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Online != 1 || list.Total != 1 {
		t.Fatalf("runner list = %+v", list)
	}
	runner := list.Items[0]
	if runner.ID != "runner-a" || runner.Version != "0.1.26" || runner.Hostname != "runner-a.host" || runner.Status != "ONLINE" || runner.ActiveBuildID == nil {
		t.Fatalf("runner = %+v", runner)
	}

	// 创建第二个构建，然后排空 runner-a：不应再领取新任务。
	rec = doRequest(t, h, http.MethodPost, buildURL, map[string]any{"ref": "main", "build_args": map[string]string{"V": "2"}}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create second build = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPatch, listURL+"/runner-a", map[string]any{"draining": true}, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"draining":true`) {
		t.Fatalf("drain = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = claimAs(t, h, "runner-a")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("drained claim = %d body=%s", rec.Code, rec.Body.String())
	}
	// 另一个 Runner 仍可领取。
	rec = claimAs(t, h, "runner-b")
	if rec.Code != http.StatusOK {
		t.Fatalf("claim runner-b = %d body=%s", rec.Code, rec.Body.String())
	}

	// 排空审计存在；恢复领取 + viewer 不能管理但可查看。
	foundDrainAudit := false
	for _, event := range st.auditEvents {
		if event.Action == "runner.drain" && event.ResourceID == "runner-a" && event.Result == "SUCCESS" {
			foundDrainAudit = true
		}
	}
	if !foundDrainAudit {
		t.Fatalf("missing runner.drain audit: %+v", st.auditEvents)
	}
	rec = doRequest(t, h, http.MethodPatch, listURL+"/runner-a", map[string]any{"draining": false}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("undrain = %d body=%s", rec.Code, rec.Body.String())
	}
	// 不存在的 Runner 返回 404；非法请求返回 400。
	if rec = doRequest(t, h, http.MethodPatch, listURL+"/missing", map[string]any{"draining": true}, token); rec.Code != http.StatusNotFound {
		t.Fatalf("missing runner = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec = doRequest(t, h, http.MethodPatch, listURL+"/runner-a", map[string]any{}, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing draining field = %d body=%s", rec.Code, rec.Body.String())
	}
	st.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleViewer}
	if rec = doRequest(t, h, http.MethodGet, listURL, nil, token); rec.Code != http.StatusOK {
		t.Fatalf("viewer list = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec = doRequest(t, h, http.MethodPatch, listURL+"/runner-a", map[string]any{"draining": true}, token); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer patch = %d body=%s", rec.Code, rec.Body.String())
	}

	// 超过 30 秒无心跳显示离线。
	st.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleOwner}
	srv.now = func() time.Time { return time.Unix(1000, 0).Add(runnerOnlineWindow + time.Second) }
	rec = doRequest(t, h, http.MethodGet, listURL, nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"OFFLINE"`) || !strings.Contains(rec.Body.String(), `"online":0`) {
		t.Fatalf("offline list = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestChangePasswordInvalidatesOldSessions(t *testing.T) {
	fs := newFakeStore()
	oldHash, err := auth.HashPassword("old-password-123")
	if err != nil {
		t.Fatal(err)
	}
	fs.user.PasswordHash = oldHash
	srv, oldToken, _, _ := newTestServer(t, fs)
	now := time.Unix(2000, 0)
	srv.now = func() time.Time { return now }
	h := srv.Handler()

	// 当前密码错误 → 400 且不修改哈希。
	rec := doRequest(t, h, http.MethodPost, "/api/v1/me/password", map[string]string{
		"current_password": "wrong-password", "new_password": "new-password-456",
	}, oldToken)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_CURRENT_PASSWORD") {
		t.Fatalf("wrong current = %d body=%s", rec.Code, rec.Body.String())
	}
	if fs.user.PasswordHash != oldHash {
		t.Fatal("password mutated on wrong current")
	}

	// 新密码过短 / 与当前相同 → 400。
	for _, body := range []map[string]string{
		{"current_password": "old-password-123", "new_password": "short"},
		{"current_password": "old-password-123", "new_password": "old-password-123"},
		{"current_password": "", "new_password": "new-password-456"},
	} {
		rec = doRequest(t, h, http.MethodPost, "/api/v1/me/password", body, oldToken)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid change %v = %d body=%s", body, rec.Code, rec.Body.String())
		}
	}

	// 修改成功：返回新 Cookie，旧会话（签发时间早于修改时间）失效。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/me/password", map[string]string{
		"current_password": "old-password-123", "new_password": "new-password-456",
	}, oldToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("change password = %d body=%s", rec.Code, rec.Body.String())
	}
	if ok, err := auth.VerifyPassword(fs.user.PasswordHash, "new-password-456"); err != nil || !ok {
		t.Fatalf("new hash verify: ok=%v err=%v", ok, err)
	}
	if ok, _ := auth.VerifyPassword(fs.user.PasswordHash, "old-password-123"); ok {
		t.Fatal("old password still valid")
	}
	if fs.user.PasswordChangedAt == nil || !fs.user.PasswordChangedAt.Equal(now) {
		t.Fatalf("password_changed_at = %v", fs.user.PasswordChangedAt)
	}
	var newCookie *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == sessionCookie && cookie.Value != "" {
			newCookie = cookie
		}
	}
	if newCookie == nil {
		t.Fatal("change password did not issue new session cookie")
	}
	// 旧令牌被拒绝；新 Cookie 保持登录。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/me", nil, oldToken)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old token = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/me", nil, newCookie.Value)
	if rec.Code != http.StatusOK {
		t.Fatalf("new token = %d body=%s", rec.Code, rec.Body.String())
	}
	// 旧密码无法再次登录，新密码可以。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": fs.user.Email, "password": "old-password-123",
	}, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password login = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": fs.user.Email, "password": "new-password-456",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("new password login = %d body=%s", rec.Code, rec.Body.String())
	}
	foundAudit := false
	for _, event := range fs.auditEvents {
		if event.Action == "auth.password_change" && event.Result == "SUCCESS" && event.ResourceID == fs.user.ID.String() {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing password change audit: %+v", fs.auditEvents)
	}
}
