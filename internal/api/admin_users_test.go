// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestAdminUserManagement(t *testing.T) {
	fs := newFakeStore()
	fs.user.IsPlatformAdmin = true
	oldHash, err := auth.HashPassword("target-old-password")
	if err != nil {
		t.Fatal(err)
	}
	target := model.User{
		ID: uuid.New(), Email: "target@example.com", DisplayName: "Target",
		PasswordHash: oldHash, Status: "ACTIVE", CreatedAt: time.Unix(900, 0), UpdatedAt: time.Unix(900, 0),
	}
	fs.users[target.Email] = target
	srv, adminToken, _, _ := newTestServer(t, fs)
	now := time.Unix(2000, 0)
	srv.now = func() time.Time { return now }
	h := srv.Handler()
	targetToken := srv.sessions.Issue(target.ID.String(), 1000)

	// 列表返回用户元数据，不包含密码哈希。
	rec := doRequest(t, h, http.MethodGet, "/api/v1/users", nil, adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), target.Email) || strings.Contains(rec.Body.String(), "target-old-password") || strings.Contains(rec.Body.String(), "password_hash") {
		t.Fatalf("list users = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []model.User `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("users = %+v", list.Items)
	}

	// 非平台管理员被拒绝。
	fs.user.IsPlatformAdmin = false
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/users", nil, adminToken); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin list = %d body=%s", rec.Code, rec.Body.String())
	}
	fs.user.IsPlatformAdmin = true

	targetURL := "/api/v1/users/" + target.ID.String()
	// 参数与越权校验。
	if rec := doRequest(t, h, http.MethodPost, targetURL+"/reset-password", map[string]any{"new_password": "short"}, adminToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("short password = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/users/"+uuid.NewString()+"/reset-password", map[string]any{"new_password": "new-password-456"}, adminToken); rec.Code != http.StatusNotFound {
		t.Fatalf("missing user = %d body=%s", rec.Code, rec.Body.String())
	}
	// 不能通过管理员接口重置自己的密码（需用修改密码）。
	selfURL := "/api/v1/users/" + fs.user.ID.String()
	if rec := doRequest(t, h, http.MethodPost, selfURL+"/reset-password", map[string]any{"new_password": "new-password-456"}, adminToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("self reset = %d body=%s", rec.Code, rec.Body.String())
	}

	// 重置密码：更新哈希，旧会话失效，旧密码登录失败，新密码登录成功。
	rec = doRequest(t, h, http.MethodPost, targetURL+"/reset-password", map[string]any{"new_password": "new-password-456"}, adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"sessions_invalidated":true`) {
		t.Fatalf("reset password = %d body=%s", rec.Code, rec.Body.String())
	}
	if ok, err := auth.VerifyPassword(fs.users[target.Email].PasswordHash, "new-password-456"); err != nil || !ok {
		t.Fatalf("new target hash verify: ok=%v err=%v", ok, err)
	}
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/me", nil, targetToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old target session = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": target.Email, "password": "target-old-password"}, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password login = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": target.Email, "password": "new-password-456"}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("new password login = %d body=%s", rec.Code, rec.Body.String())
	}
	var targetLogin *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == sessionCookie {
			targetLogin = cookie
		}
	}
	if targetLogin == nil {
		t.Fatal("target login missing session cookie")
	}
	// 推进时间，确保禁用写入的 password_changed_at 晚于用户当前会话签发时间。
	now = now.Add(time.Minute)

	// 不能禁用自己；非法状态 400。
	if rec := doRequest(t, h, http.MethodPatch, selfURL+"/status", map[string]any{"status": "DISABLED"}, adminToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("self disable = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPatch, targetURL+"/status", map[string]any{"status": "BROKEN"}, adminToken); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status = %d body=%s", rec.Code, rec.Body.String())
	}

	// 禁用：会话访问被拒绝，登录返回 ACCOUNT_DISABLED。
	rec = doRequest(t, h, http.MethodPatch, targetURL+"/status", map[string]any{"status": "DISABLED"}, adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"DISABLED"`) {
		t.Fatalf("disable = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/me", nil, targetLogin.Value); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ACCOUNT_DISABLED") {
		t.Fatalf("disabled session = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": target.Email, "password": "new-password-456"}, ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "ACCOUNT_DISABLED") {
		t.Fatalf("disabled login = %d body=%s", rec.Code, rec.Body.String())
	}

	// 启用：可以重新登录，但禁用前旧会话仍保持失效（密码修改时间已推进）。
	rec = doRequest(t, h, http.MethodPatch, targetURL+"/status", map[string]any{"status": "ACTIVE"}, adminToken)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("enable = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/me", nil, targetLogin.Value); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session after re-enable = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": target.Email, "password": "new-password-456"}, ""); rec.Code != http.StatusOK {
		t.Fatalf("re-enabled login = %d body=%s", rec.Code, rec.Body.String())
	}

	// 审计记录重置/禁用/启用。
	for _, action := range []string{"admin.user.reset_password", "admin.user.disable", "admin.user.enable"} {
		found := false
		for _, event := range fs.auditEvents {
			if event.Action == action && event.ResourceID == target.ID.String() && event.Result == "SUCCESS" && event.SpaceID == nil {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing audit %s: %+v", action, fs.auditEvents)
		}
	}
}
