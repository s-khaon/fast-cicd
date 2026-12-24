// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/auth"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

var resetLinkPattern = regexp.MustCompile(`#/reset-password/([A-Za-z0-9_-]+)`)

func TestPasswordResetFlow(t *testing.T) {
	srv, fs, _, _, _, sender := newSystemSettingsServer(t)
	h := srv.Handler()
	oldHash, err := auth.HashPassword("old-reset-password")
	if err != nil {
		t.Fatal(err)
	}
	fs.user.PasswordHash = oldHash
	fs.user.Status = "ACTIVE"
	now := time.Unix(1500, 0)
	srv.now = func() time.Time { return now }

	// SMTP 未启用：明确提示，不查询邮箱。
	rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": fs.user.Email}, "")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "SMTP_NOT_CONFIGURED") {
		t.Fatalf("forgot without smtp = %d body=%s", rec.Code, rec.Body.String())
	}
	configureMail(t, srv)

	// 未知/禁用邮箱同样 202，不发送邮件。
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": "nobody@example.com"}, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("unknown email = %d body=%s", rec.Code, rec.Body.String())
	}
	fs.users["disabled@example.com"] = model.User{ID: uuid.New(), Email: "disabled@example.com", DisplayName: "Disabled", Status: "DISABLED"}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": "disabled@example.com"}, ""); rec.Code != http.StatusAccepted {
		t.Fatalf("disabled email = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(sender.sent) != 0 {
		t.Fatalf("unknown/disabled should not send mail: %+v", sender.sent)
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": "bad"}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad email = %d body=%s", rec.Code, rec.Body.String())
	}

	// 第一次申请：发送邮件，链接带一次性 token。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": fs.user.Email}, "")
	if rec.Code != http.StatusAccepted || strings.Contains(rec.Body.String(), "reset-password/") {
		t.Fatalf("forgot = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(sender.sent) != 1 || sender.sent[0].To != fs.user.Email || !strings.Contains(sender.sent[0].Body, "#/reset-password/") {
		t.Fatalf("reset mail = %+v", sender.sent)
	}
	firstToken := resetLinkPattern.FindStringSubmatch(sender.sent[0].Body)
	if len(firstToken) != 2 {
		t.Fatalf("reset mail body missing token:\n%s", sender.sent[0].Body)
	}

	// 第二次申请会轮换令牌，旧链接立即失效。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": fs.user.Email}, "")
	if rec.Code != http.StatusAccepted || len(sender.sent) != 2 {
		t.Fatalf("second forgot = %d sent=%d", rec.Code, len(sender.sent))
	}
	secondToken := resetLinkPattern.FindStringSubmatch(sender.sent[1].Body)
	if len(secondToken) != 2 || secondToken[1] == firstToken[1] {
		t.Fatalf("second token not rotated: %v", secondToken)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/reset-password", map[string]string{
		"token": firstToken[1], "new_password": "new-reset-password",
	}, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PASSWORD_RESET_INVALID") {
		t.Fatalf("old token reset = %d body=%s", rec.Code, rec.Body.String())
	}

	// 短密码不消耗令牌；有效重置成功并推进密码修改时间。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/reset-password", map[string]string{
		"token": secondToken[1], "new_password": "short",
	}, "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short new password = %d body=%s", rec.Code, rec.Body.String())
	}
	oldSessionToken := srv.sessions.Issue(fs.user.ID.String(), 1000)
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/reset-password", map[string]string{
		"token": secondToken[1], "new_password": "new-reset-password",
	}, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"password_reset"`) || strings.Contains(rec.Body.String(), "new-reset-password") {
		t.Fatalf("reset password = %d body=%s", rec.Code, rec.Body.String())
	}
	// 旧会话失效；令牌不能复用；旧密码登录失败、新密码登录成功。
	if rec := doRequest(t, h, http.MethodGet, "/api/v1/me", nil, oldSessionToken); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session after reset = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/reset-password", map[string]string{
		"token": secondToken[1], "new_password": "another-reset-password",
	}, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("replay reset = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": fs.user.Email, "password": "old-reset-password"}, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old password login = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, h, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": fs.user.Email, "password": "new-reset-password"}, ""); rec.Code != http.StatusOK {
		t.Fatalf("new password login = %d body=%s", rec.Code, rec.Body.String())
	}

	// 第三次申请后超过 30 分钟有效期，令牌失效。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/forgot-password", map[string]string{"email": fs.user.Email}, "")
	if rec.Code != http.StatusAccepted || len(sender.sent) != 3 {
		t.Fatalf("third forgot = %d sent=%d", rec.Code, len(sender.sent))
	}
	thirdToken := resetLinkPattern.FindStringSubmatch(sender.sent[2].Body)
	now = now.Add(passwordResetTTL + time.Second)
	rec = doRequest(t, h, http.MethodPost, "/api/v1/auth/reset-password", map[string]string{
		"token": thirdToken[1], "new_password": "expired-reset-password",
	}, "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PASSWORD_RESET_INVALID") {
		t.Fatalf("expired token reset = %d body=%s", rec.Code, rec.Body.String())
	}

	foundRequest, foundReset := false, false
	for _, event := range fs.auditEvents {
		if event.Action == "auth.password_reset.request" && event.Result == "SUCCESS" {
			foundRequest = true
		}
		if event.Action == "auth.password_reset" && event.Result == "SUCCESS" && event.ResourceID == fs.user.ID.String() {
			foundReset = true
		}
	}
	if !foundRequest || !foundReset {
		t.Fatalf("missing reset audits request=%v reset=%v", foundRequest, foundReset)
	}
}
