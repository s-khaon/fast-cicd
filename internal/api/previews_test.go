// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestPRPreviewEnvironmentLifecycle(t *testing.T) {
	files := map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	}
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, files)
	h := srv.Handler()
	target := st.targets[seeded.target.ID]
	target.BaseDomain = "preview.example.com"
	st.targets[target.ID] = target

	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + seeded.project.ID.String()

	// 预览环境必须同时启用 Webhook，TTL 范围校验。
	rec := doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{
		"enabled": false, "refs": []string{}, "preview_enabled": true,
	}, token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PREVIEW_REQUIRES_WEBHOOK") {
		t.Fatalf("preview without webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{
		"enabled": true, "refs": []string{}, "preview_enabled": true, "preview_ttl_minutes": 5,
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid preview ttl = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{
		"enabled": true, "refs": []string{}, "preview_enabled": true, "preview_ttl_minutes": 60,
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable webhook preview = %d body=%s", rec.Code, rec.Body.String())
	}
	var configured struct {
		Webhook map[string]any `json:"webhook"`
		Secret  string         `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &configured); err != nil {
		t.Fatal(err)
	}
	if configured.Secret == "" || configured.Webhook["preview_enabled"] != true || configured.Webhook["preview_ttl_minutes"].(float64) != 60 {
		t.Fatalf("configured webhook = %+v", configured.Webhook)
	}
	secret := configured.Secret

	mrBody := func(action string, iid int, commit string) []byte {
		raw, _ := json.Marshal(map[string]any{
			"object_attributes": map[string]any{
				"action": action, "iid": iid, "title": "Add checkout flow",
				"source_branch": "feature/checkout", "target_branch": "main",
				"last_commit": map[string]string{"id": commit},
			},
			"project": map[string]string{"path_with_namespace": "group/web"},
		})
		return raw
	}
	pub := "/api/v1/webhooks/gitlab/" + seeded.project.ID.String()
	commit := "abcdef0123456789abcdef0123456789abcdef01"
	sendMR := func(action string, iid int, commit string) *responseCapture {
		rec := sendWebhook(t, h, pub, mrBody(action, iid, commit), map[string]string{
			"X-Gitlab-Event": "Merge Request Hook", "X-Gitlab-Token": secret,
		})
		return &responseCapture{Code: rec.Code, Body: rec.Body.Bytes()}
	}
	resp := sendMR("open", 42, commit)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("mr open = %d body=%s", resp.Code, resp.Body)
	}
	var triggered struct {
		Status  string               `json:"status"`
		BuildID uuid.UUID            `json:"build_id"`
		Preview model.ProjectPreview `json:"preview"`
	}
	if err := json.Unmarshal(resp.Body, &triggered); err != nil {
		t.Fatal(err)
	}
	if triggered.Status != "preview_triggered" || triggered.BuildID == uuid.Nil || triggered.Preview.AppName != "web-app-pr-42" ||
		triggered.Preview.Host != "web-app-pr-42.preview.example.com" || triggered.Preview.Status != model.PreviewPending {
		t.Fatalf("triggered preview = %+v", triggered)
	}
	build, ok := st.builds[triggered.BuildID]
	if !ok || build.ProjectID != seeded.project.ID || build.Status != model.BuildQueued {
		t.Fatalf("preview build = %+v", build)
	}
	foundAudit := false
	for _, event := range st.auditEvents {
		if event.Action == "webhook.preview" && event.ResourceID == triggered.Preview.ID.String() && event.Result == "SUCCESS" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing webhook.preview audit: %+v", st.auditEvents)
	}
	// 相同 commit 重放幂等，不创建新构建。
	resp = sendMR("update", 42, commit)
	if resp.Code != http.StatusOK || !strings.Contains(string(resp.Body), `"reason":"preview_unchanged"`) {
		t.Fatalf("duplicate mr event = %d body=%s", resp.Code, resp.Body)
	}
	if len(st.builds) != 2 { // 种子构建 + 预览构建
		t.Fatalf("builds after duplicate = %d", len(st.builds))
	}

	// 模拟构建成功产物并触发预览部署。
	build.Status = model.BuildSucceeded
	st.builds[build.ID] = build
	artifact := model.ImageArtifact{
		ID: uuid.New(), BuildID: build.ID, Registry: "harbor.example.com", Repository: seeded.artifact.Repository,
		Tag: "preview", Tags: []string{"preview"}, Digest: "sha256:" + strings.Repeat("b", 64),
	}
	st.artifacts[build.ID] = []model.ImageArtifact{artifact}
	srv.maybeDeployPreview(context.Background(), build, []model.ImageArtifact{artifact})

	rec = doRequest(t, h, http.MethodGet, base+"/previews", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list previews = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []model.ProjectPreview `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Status != model.PreviewActive || list.Items[0].DeploymentID == nil ||
		list.Items[0].URL != "https://web-app-pr-42.preview.example.com/" {
		t.Fatalf("previews = %+v", list.Items)
	}
	if fake.AppliedCount == 0 || !strings.Contains(fake.AppliedManifest, "web-app-pr-42") {
		t.Fatalf("preview manifest not applied: count=%d manifest=%s", fake.AppliedCount, fake.AppliedManifest)
	}

	// PR 关闭：清理集群资源并标记 CLOSED。
	resp = sendMR("close", 42, commit)
	if resp.Code != http.StatusOK || !strings.Contains(string(resp.Body), `"status":"preview_closed"`) {
		t.Fatalf("mr close = %d body=%s", resp.Code, resp.Body)
	}
	preview, err := st.GetProjectPreviewByNumber(context.Background(), seeded.project.ID, 42)
	if err != nil || preview.Status != model.PreviewClosed || preview.ClosedAt == nil {
		t.Fatalf("closed preview = %+v err=%v", preview, err)
	}
	if len(fake.DeletedManifests) == 0 || !strings.Contains(fake.DeletedManifests[0], "web-app-pr-42") {
		t.Fatalf("preview resources not deleted: %+v", fake.DeletedManifests)
	}
	foundCloseAudit := false
	for _, event := range st.auditEvents {
		if event.Action == "preview.close" && event.ResourceID == preview.ID.String() && event.Result == "SUCCESS" {
			foundCloseAudit = true
		}
	}
	if !foundCloseAudit {
		t.Fatalf("missing preview.close audit: %+v", st.auditEvents)
	}

	// 手动关闭 API 与 TTL 过期清理。
	resp = sendMR("open", 43, "1234567890abcdef1234567890abcdef12345678")
	if resp.Code != http.StatusAccepted {
		t.Fatalf("mr 43 open = %d body=%s", resp.Code, resp.Body)
	}
	if err := json.Unmarshal(resp.Body, &triggered); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, h, http.MethodPost, base+"/previews/"+triggered.Preview.ID.String()+"/close", map[string]any{}, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"CLOSED"`) {
		t.Fatalf("manual close = %d body=%s", rec.Code, rec.Body.String())
	}

	resp = sendMR("open", 44, "fedcba0987654321fedcba0987654321fedcba09")
	if resp.Code != http.StatusAccepted {
		t.Fatalf("mr 44 open = %d body=%s", resp.Code, resp.Body)
	}
	if err := json.Unmarshal(resp.Body, &triggered); err != nil {
		t.Fatal(err)
	}
	exp := st.previews[triggered.Preview.ID]
	exp.ExpiresAt = time.Unix(1000, 0).Add(-time.Minute)
	st.previews[exp.ID] = exp
	expired := srv.expirePreviews(context.Background())
	if len(expired) == 0 || expired[0].ID != exp.ID || expired[0].Status != model.PreviewExpired {
		t.Fatalf("expired previews = %+v", expired)
	}
}

type responseCapture struct {
	Code int
	Body []byte
}

func TestGitHubPullRequestPreviewEvent(t *testing.T) {
	provider := &stubProvider{
		refs: []string{"main"}, commit: "0123456789abcdef0123456789abcdef01234567",
		found: true, snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "git", "visibility": "private", "payload": map[string]string{"token": "ghp_test"},
	})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type": "registry", "visibility": "private", "payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "pw"},
	})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", map[string]any{
		"name": "GitHub Preview", "source_kind": "github", "repo_ref": "octo/app", "endpoint": "https://github.com",
		"dockerfile_path": "Dockerfile", "credential_id": gitCred.ID.String(), "registry_credential_id": regCred.ID.String(),
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Project model.Project `json:"project"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	targetID := uuid.New()
	st.targets = append(st.targets, model.Target{
		ID: targetID, SpaceID: spaceID, Name: "prod", Namespace: "app-preview", BaseDomain: "preview.example.com",
		CredentialID: uuid.New(), Status: model.TargetVerified,
	})
	project := st.projects[created.Project.ID]
	project.TargetID = &targetID
	project.Status = model.ProjectReady
	st.projects[project.ID] = project
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String()
	rec = doRequest(t, h, http.MethodPut, base+"/webhook", map[string]any{
		"enabled": true, "refs": []string{}, "preview_enabled": true, "preview_ttl_minutes": 120,
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("config preview = %d body=%s", rec.Code, rec.Body.String())
	}
	var cfg struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cfg)
	secret := cfg.Secret
	pub := "/api/v1/webhooks/github/" + project.ID.String()
	prBody := func(action, sha string, draft bool) []byte {
		raw, _ := json.Marshal(map[string]any{
			"action": action, "number": 9,
			"repository": map[string]string{"full_name": "octo/app"},
			"pull_request": map[string]any{
				"title": "Preview feature", "draft": draft,
				"head": map[string]string{"ref": "feature/preview", "sha": sha},
				"base": map[string]string{"ref": "main"},
			},
		})
		return raw
	}
	commit := "1111111111111111111111111111111111111111"
	draftResp := sendWebhook(t, h, pub, prBody("opened", commit, true), map[string]string{
		"X-GitHub-Event": "pull_request", "X-Hub-Signature-256": githubSignature(secret, prBody("opened", commit, true)),
	})
	if draftResp.Code != http.StatusOK || !strings.Contains(draftResp.Body.String(), `"reason":"preview_draft"`) {
		t.Fatalf("draft pr = %d body=%s", draftResp.Code, draftResp.Body.String())
	}
	body := prBody("opened", commit, false)
	rec = sendWebhook(t, h, pub, body, map[string]string{
		"X-GitHub-Event": "pull_request", "X-Hub-Signature-256": githubSignature(secret, body),
	})
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), "github-preview-pr-9") {
		t.Fatalf("github pr open = %d body=%s", rec.Code, rec.Body.String())
	}
	closeBody := prBody("closed", commit, false)
	rec = sendWebhook(t, h, pub, closeBody, map[string]string{
		"X-GitHub-Event": "pull_request", "X-Hub-Signature-256": githubSignature(secret, closeBody),
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"preview_closed"`) {
		t.Fatalf("github pr close = %d body=%s", rec.Code, rec.Body.String())
	}
}
