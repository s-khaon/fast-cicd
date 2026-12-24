// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func sendWebhook(t *testing.T, h http.Handler, path string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func githubSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestNormalizeWebhookRefs(t *testing.T) {
	refs, err := normalizeWebhookRefs([]string{" main ", "refs/heads/release", "refs/tags/v1.0", "main", ""})
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(refs) != 3 || refs[0] != "main" || refs[1] != "release" || refs[2] != "v1.0" {
		t.Fatalf("refs = %v", refs)
	}
	for _, bad := range [][]string{{"release/*"}, {"a b"}, {"refs/pull/1/head"}} {
		if _, err := normalizeWebhookRefs(bad); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}
	many := make([]string, maxWebhookRefs+1)
	for i := range many {
		many[i] = "branch-" + strings.Repeat("x", i+1)
	}
	if _, err := normalizeWebhookRefs(many); err == nil {
		t.Fatal("expected error for too many refs")
	}
}

func TestWebhookConfigAndGitLabTrigger(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main", "release"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()

	// 项目绑定私有凭证：Webhook 系统触发也应能解密使用，不依赖登录用户。
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "gitlab", "visibility": "private", "payload": map[string]string{"token": "glpat-private-webhook"},
	})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "registry", "visibility": "private", "payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "pw"},
	})
	project := createTestProject(t, h, token, spaceID, gitCred.ID, regCred.ID, "Webhook App")
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String()

	var status struct {
		Webhook map[string]any `json:"webhook"`
	}
	rec := doRequest(t, h, http.MethodGet, base+"/webhook", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Webhook["enabled"] != false || status.Webhook["provider"] != "gitlab" || status.Webhook["secret_configured"] != false {
		t.Fatalf("default webhook = %+v", status.Webhook)
	}
	expectedPath := "/api/v1/webhooks/gitlab/" + project.ID.String()
	if status.Webhook["path"] != expectedPath {
		t.Fatalf("webhook path = %v", status.Webhook["path"])
	}
	if !strings.HasSuffix(status.Webhook["url"].(string), expectedPath) {
		t.Fatalf("webhook url = %v", status.Webhook["url"])
	}

	// 轮换密钥：只返回一次明文，库里保存密文，GET 不再回显。
	rec = doRequest(t, h, http.MethodPost, base+"/webhook/rotate", map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	var rotated struct {
		Webhook map[string]any `json:"webhook"`
		Secret  string         `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	secret := rotated.Secret
	if len(secret) < 40 || rotated.Webhook["enabled"] != true || rotated.Webhook["secret_configured"] != true {
		t.Fatalf("rotated = %+v secret_len=%d", rotated.Webhook, len(secret))
	}
	stored := st.projects[project.ID]
	if stored.WebhookSecretEnc == "" || strings.Contains(stored.WebhookSecretEnc, secret) {
		t.Fatalf("stored secret must be encrypted: %q", stored.WebhookSecretEnc)
	}
	if plain, err := srv.enc.Decrypt(stored.WebhookSecretEnc, webhookAAD(spaceID, project.ID)); err != nil || string(plain) != secret {
		t.Fatalf("decrypt stored secret: %v %q", err, plain)
	}
	rec = doRequest(t, h, http.MethodGet, base+"/webhook", nil, token)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("GET must not expose secret: %d %s", rec.Code, rec.Body.String())
	}

	after := "0123456789abcdef0123456789abcdef01234567"
	pushBody := func(ref string) []byte {
		raw, _ := json.Marshal(map[string]any{
			"ref":          ref,
			"before":       "0000000000000000000000000000000000000000",
			"after":        after,
			"checkout_sha": after,
			"project":      map[string]string{"path_with_namespace": "group/app"},
		})
		return raw
	}
	pub := expectedPath

	// 错误令牌 → 401；正确令牌 → 202 入队。
	rec = sendWebhook(t, h, pub, pushBody("refs/heads/main"), map[string]string{
		"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": "wrong-token",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = sendWebhook(t, h, pub, pushBody("refs/heads/main"), map[string]string{
		"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	var delivery struct {
		Status       string    `json:"status"`
		BuildID      uuid.UUID `json:"build_id"`
		Ref          string    `json:"ref"`
		Deduplicated bool      `json:"deduplicated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &delivery); err != nil {
		t.Fatal(err)
	}
	if delivery.Status != "queued" || delivery.Ref != "main" || delivery.Deduplicated {
		t.Fatalf("delivery = %+v", delivery)
	}
	created := st.builds[delivery.BuildID]
	if created.ProjectID != project.ID || created.Status != model.BuildQueued || created.Ref != "main" {
		t.Fatalf("build = %+v", created)
	}
	if st.projects[project.ID].WebhookLastBuildID == nil || *st.projects[project.ID].WebhookLastBuildID != created.ID ||
		st.projects[project.ID].WebhookLastTriggeredAt == nil {
		t.Fatalf("webhook trigger not recorded: %+v", st.projects[project.ID])
	}
	foundAudit := false
	for _, event := range st.auditEvents {
		if event.Action == "webhook.build" && event.ResourceID == created.ID.String() && event.Result == "SUCCESS" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing webhook.build audit: %+v", st.auditEvents)
	}

	// 相同事件重放按幂等键复用构建。
	rec = sendWebhook(t, h, pub, pushBody("refs/heads/main"), map[string]string{
		"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("replay = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &delivery); err != nil {
		t.Fatal(err)
	}
	if delivery.Status != "deduplicated" || !delivery.Deduplicated || delivery.BuildID != created.ID || len(st.builds) != 1 {
		t.Fatalf("replay delivery = %+v builds=%d", delivery, len(st.builds))
	}

	// 保存 ref 白名单：不轮换密钥；main 被过滤，release 触发新构建（不同 ref 幂等键不同）。
	rec = doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{
		"enabled": true, "refs": []string{"release"},
	}, token)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("update webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = sendWebhook(t, h, pub, pushBody("refs/heads/main"), map[string]string{
		"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reason":"ref_filtered"`) {
		t.Fatalf("filtered main = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = sendWebhook(t, h, pub, pushBody("refs/heads/release"), map[string]string{
		"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("release webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(st.builds) != 2 {
		t.Fatalf("builds = %d, want 2", len(st.builds))
	}

	// tag 事件支持与仓库不匹配拒绝。
	rec = doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{
		"enabled": true, "refs": []string{"v1.0"},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("update webhook tag = %d body=%s", rec.Code, rec.Body.String())
	}
	tagBody, _ := json.Marshal(map[string]any{
		"ref": "refs/tags/v1.0", "before": "0000000000000000000000000000000000000000", "after": after,
		"project": map[string]string{"path_with_namespace": "group/app"},
	})
	rec = sendWebhook(t, h, pub, tagBody, map[string]string{
		"X-Gitlab-Event": "Tag Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("tag webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(st.builds) != 3 {
		t.Fatalf("builds after tag = %d, want 3", len(st.builds))
	}
	mismatch, _ := json.Marshal(map[string]any{
		"ref": "refs/tags/v1.0", "after": after,
		"project": map[string]string{"path_with_namespace": "other/repo"},
	})
	rec = sendWebhook(t, h, pub, mismatch, map[string]string{
		"X-Gitlab-Event": "Tag Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "WEBHOOK_REPO_MISMATCH") {
		t.Fatalf("repo mismatch = %d body=%s", rec.Code, rec.Body.String())
	}

	// 删除分支事件不触发构建。
	deleted, _ := json.Marshal(map[string]any{
		"ref": "refs/heads/main", "after": "0000000000000000000000000000000000000000", "deleted": true,
		"project": map[string]string{"path_with_namespace": "group/app"},
	})
	rec = sendWebhook(t, h, pub, deleted, map[string]string{
		"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"reason":"ref_deleted"`) {
		t.Fatalf("deleted event = %d body=%s", rec.Code, rec.Body.String())
	}

	// viewer 无 project.update，不能修改或轮换 Webhook 配置。
	st.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleViewer}
	rec = doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{"enabled": false, "refs": []string{}}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer update = %d body=%s", rec.Code, rec.Body.String())
	}
	st.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleOwner}

	// 删除配置会停用并清除密钥，公开入口回到 404。
	rec = doRequest(t, h, http.MethodDelete, base+"/webhook", map[string]any{}, token)
	if rec.Code != http.StatusOK || st.projects[project.ID].WebhookEnabled || st.projects[project.ID].WebhookSecretEnc != "" {
		t.Fatalf("delete webhook = %d project=%+v", rec.Code, st.projects[project.ID])
	}
	rec = sendWebhook(t, h, pub, tagBody, map[string]string{
		"X-Gitlab-Event": "Tag Push Hook", "X-Gitlab-Token": secret,
	})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled webhook = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestGitHubWebhookSignatureAndPing(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main"},
		commit:   "abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()

	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "git", "visibility": "private", "payload": map[string]string{"token": "ghp_test_token"},
	})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "registry", "visibility": "private", "payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "pw"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name":                   "GitHub App",
		"source_kind":            "github",
		"repo_ref":               "octo/app",
		"endpoint":               "https://github.com",
		"dockerfile_path":        "Dockerfile",
		"credential_id":          gitCred.ID.String(),
		"registry_credential_id": regCred.ID.String(),
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create github project = %d body=%s", rec.Code, rec.Body.String())
	}
	var createdProject struct {
		Project      model.Project   `json:"project"`
		Capabilities map[string]bool `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdProject); err != nil {
		t.Fatal(err)
	}
	if !createdProject.Capabilities["webhook"] {
		t.Fatalf("capabilities = %+v", createdProject.Capabilities)
	}
	project := createdProject.Project
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String()

	rec = doRequest(t, h, http.MethodPost, base+"/webhook/rotate", map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate github = %d body=%s", rec.Code, rec.Body.String())
	}
	var rotated struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	secret := rotated.Secret
	pub := "/api/v1/webhooks/github/" + project.ID.String()
	push, _ := json.Marshal(map[string]any{
		"ref": "refs/heads/main", "before": "0000000000000000000000000000000000000000", "after": "abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		"deleted": false, "repository": map[string]string{"full_name": "octo/app"},
	})

	// 缺少 / 错误签名均拒绝。
	rec = sendWebhook(t, h, pub, push, map[string]string{"X-GitHub-Event": "push"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = sendWebhook(t, h, pub, push, map[string]string{
		"X-GitHub-Event": "push", "X-Hub-Signature-256": "sha256=" + strings.Repeat("0", 64),
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature = %d body=%s", rec.Code, rec.Body.String())
	}

	// ping 事件只验签不建构建。
	ping, _ := json.Marshal(map[string]any{"zen": "Keep it logically awesome."})
	rec = sendWebhook(t, h, pub, ping, map[string]string{
		"X-GitHub-Event": "ping", "X-Hub-Signature-256": githubSignature(secret, ping),
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pong"`) || len(st.builds) != 0 {
		t.Fatalf("ping = %d body=%s builds=%d", rec.Code, rec.Body.String(), len(st.builds))
	}

	// 正确签名 push → 202；非 push 事件忽略。
	rec = sendWebhook(t, h, pub, push, map[string]string{
		"X-GitHub-Event": "push", "X-Hub-Signature-256": githubSignature(secret, push),
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("github push = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(st.builds) != 1 {
		t.Fatalf("builds = %d, want 1", len(st.builds))
	}
	issues, _ := json.Marshal(map[string]any{"action": "opened"})
	rec = sendWebhook(t, h, pub, issues, map[string]string{
		"X-GitHub-Event": "issues", "X-Hub-Signature-256": githubSignature(secret, issues),
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"event_not_supported"`) {
		t.Fatalf("issues event = %d body=%s", rec.Code, rec.Body.String())
	}

	// 仓库不匹配 422。
	other, _ := json.Marshal(map[string]any{
		"ref": "refs/heads/main", "after": "abcdefabcdefabcdefabcdefabcdefabcdefabcd",
		"repository": map[string]string{"full_name": "other/repo"},
	})
	rec = sendWebhook(t, h, pub, other, map[string]string{
		"X-GitHub-Event": "push", "X-Hub-Signature-256": githubSignature(secret, other),
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("github repo mismatch = %d body=%s", rec.Code, rec.Body.String())
	}

	// SSH/demo 来源不支持 Webhook 配置。
	st.projects[project.ID] = func() model.Project {
		p := st.projects[project.ID]
		p.SourceKind = model.SourceSSH
		return p
	}()
	rec = doRequest(t, h, http.MethodPost, base+"/webhook/rotate", map[string]any{}, token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "WEBHOOK_UNSUPPORTED") {
		t.Fatalf("unsupported source = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestWebhookPublicRouteRejectsCrossProjectAndMissing(t *testing.T) {
	st := newM1Store()
	srv, _, _ := newM1Server(t, st, &stubProvider{})
	h := srv.Handler()
	for _, path := range []string{
		"/api/v1/webhooks/github/" + uuid.NewString(),
		"/api/v1/webhooks/gitlab/" + uuid.NewString(),
		"/api/v1/webhooks/github/not-a-uuid",
	} {
		body := []byte(`{"ref":"refs/heads/main","after":"` + strings.Repeat("a", 40) + `"}`)
		rec := sendWebhook(t, h, path, body, map[string]string{"X-Gitlab-Event": "Push Hook", "X-Gitlab-Token": "x"})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}
