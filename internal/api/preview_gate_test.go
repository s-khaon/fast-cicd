// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
)

type stage2PreviewEnv struct {
	st      *m2Store
	srv     *Server
	h       http.Handler
	token   string
	base    string
	seeded  seededProject
	fake    *deploy.FakeCluster
	secret  string
	project uuid.UUID
}

func setupStage2Preview(t *testing.T, provider *stubProvider) stage2PreviewEnv {
	t.Helper()
	files := map[string]string{"Dockerfile": "FROM node:20\nEXPOSE 3000\n"}
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, files)
	h := srv.Handler()
	target := st.targets[seeded.target.ID]
	target.BaseDomain = "preview.example.com"
	st.targets[target.ID] = target
	if provider == nil {
		provider = &stubProvider{
			refs: []string{"main", "feature/x"}, commit: "abcdef0123456789", found: true,
			snapshot: tarGzFiles(t, files),
		}
	}
	srv.sourceFactory = func(source.Config) (source.Provider, error) { return provider, nil }
	env := stage2PreviewEnv{
		st: st, srv: srv, h: h, token: token, seeded: seeded, fake: fake,
		base:    "/api/v1/spaces/" + spaceID.String() + "/projects/" + seeded.project.ID.String(),
		project: seeded.project.ID,
	}
	configurePreviewSettings(t, h, env.base, token, &env, map[string]any{"preview_ttl_minutes": 120})
	return env
}

func configurePreviewSettings(t *testing.T, h http.Handler, base, token string, env *stage2PreviewEnv, body map[string]any) {
	t.Helper()
	payload := map[string]any{"enabled": true, "refs": []string{}, "preview_enabled": true, "preview_ttl_minutes": 120}
	for k, v := range body {
		payload[k] = v
	}
	rec := doRequest(t, h, http.MethodPut, base+"/webhook", payload, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("put webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	var configured struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &configured); err != nil {
		t.Fatal(err)
	}
	if configured.Secret != "" && env != nil {
		env.secret = configured.Secret
	}
}

func (e stage2PreviewEnv) sendMR(t *testing.T, action string, iid int, commit string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"object_kind": "merge_request",
		"project":     map[string]any{"path_with_namespace": "group/web"},
		"object_attributes": map[string]any{
			"iid": iid, "action": action, "title": "Preview feature", "source_branch": "feature/x",
			"target_branch": "main", "last_commit": map[string]any{"id": commit},
		},
	})
	return sendWebhook(t, e.h, "/api/v1/webhooks/gitlab/"+e.project.String(), body, map[string]string{
		"X-Gitlab-Event": "Merge Request Hook", "X-Gitlab-Token": e.secret,
	})
}

func (e stage2PreviewEnv) finishPreviewBuild(t *testing.T, preview model.ProjectPreview) {
	t.Helper()
	if preview.BuildID == nil {
		t.Fatalf("preview has no build: %+v", preview)
	}
	build := e.st.builds[*preview.BuildID]
	build.Status = model.BuildSucceeded
	e.st.builds[build.ID] = build
	artifact := model.ImageArtifact{
		ID: uuid.New(), BuildID: build.ID, Registry: "harbor.example.com", Repository: e.seeded.artifact.Repository,
		Tag: "preview", Tags: []string{"preview"}, Digest: "sha256:" + strings.Repeat("b", 64),
	}
	e.st.artifacts[build.ID] = []model.ImageArtifact{artifact}
	e.srv.maybeDeployPreview(context.Background(), build, []model.ImageArtifact{artifact})
}

func (e stage2PreviewEnv) openPreview(t *testing.T, iid int, commit string) model.ProjectPreview {
	t.Helper()
	resp := e.sendMR(t, "open", iid, commit)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("mr open = %d body=%s", resp.Code, resp.Body.String())
	}
	var triggered struct {
		Preview model.ProjectPreview `json:"preview"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &triggered); err != nil {
		t.Fatal(err)
	}
	return triggered.Preview
}

func readBody(resp *httptest.ResponseRecorder) string {
	if resp == nil {
		return ""
	}
	return resp.Body.String()
}

func TestPreviewConfigValidationAndOverrides(t *testing.T) {
	env := setupStage2Preview(t, nil)
	for _, invalid := range []map[string]any{
		{"preview_env": "1BAD=x"},
		{"preview_env": "A=1\nA=2"},
		{"preview_replicas": 11},
		{"preview_cpu_request": "abc"},
		{"preview_memory_limit": "12XB"},
		{"pr_gate_required_approvals": 11},
	} {
		rec := doRequest(t, env.h, http.MethodPut, env.base+"/webhook", invalid, env.token)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "VALIDATION") {
			t.Fatalf("invalid preview config %v => %d body=%s", invalid, rec.Code, rec.Body.String())
		}
	}

	configurePreviewSettings(t, env.h, env.base, env.token, &env, map[string]any{
		"preview_env":                "FEATURE_X=on\n# comment\nAPI_BASE = https://preview.example.com",
		"preview_replicas":           2,
		"preview_cpu_request":        "100m",
		"preview_cpu_limit":          "500m",
		"preview_memory_request":     "128Mi",
		"preview_memory_limit":       "256Mi",
		"pr_gate_enabled":            true,
		"pr_gate_required_approvals": 2,
	})
	rec := doRequest(t, env.h, http.MethodGet, env.base+"/webhook", nil, env.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get webhook = %d body=%s", rec.Code, rec.Body.String())
	}
	var status struct {
		Webhook map[string]any `json:"webhook"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Webhook["preview_env"] != "FEATURE_X=on\nAPI_BASE=https://preview.example.com" ||
		status.Webhook["preview_replicas"] != float64(2) || status.Webhook["pr_gate_enabled"] != true ||
		status.Webhook["pr_gate_required_approvals"] != float64(2) {
		t.Fatalf("webhook status = %+v", status.Webhook)
	}

	preview := env.openPreview(t, 11, "abcdef0123456789abcdef0123456789abcdef01")
	env.finishPreviewBuild(t, preview)
	latest, err := env.st.GetProjectPreviewByNumber(context.Background(), env.project, 11)
	if err != nil || latest.Status != model.PreviewActive {
		t.Fatalf("preview after deploy = %+v err=%v", latest, err)
	}
	if env.fake.AppliedCount == 0 || !strings.Contains(env.fake.AppliedManifest, "FEATURE_X") ||
		!strings.Contains(env.fake.AppliedManifest, "preview.example.com") ||
		!strings.Contains(env.fake.AppliedManifest, "100m") || !strings.Contains(env.fake.AppliedManifest, "128Mi") ||
		!strings.Contains(env.fake.AppliedManifest, "web-app-pr-11") {
		t.Fatalf("preview manifest missing overrides: %s", env.fake.AppliedManifest)
	}
	// 门禁开启且审批数 0/2，预览成功后仍为 PENDING。
	if latest.GateStatus != model.PreviewGatePending || latest.GateRequired != 2 {
		t.Fatalf("gate with 0 approvals = %+v", latest)
	}
}

func TestPreviewGateRefreshAndReviewWebhook(t *testing.T) {
	provider := &stubProvider{
		refs: []string{"main", "feature/x"}, commit: "abcdef0123456789abcdef0123456789abcdef01", found: true,
		snapshot: tarGzFiles(t, map[string]string{"Dockerfile": "FROM node:20\nEXPOSE 3000\n"}), approvalCount: 1,
	}
	env := setupStage2Preview(t, provider)
	configurePreviewSettings(t, env.h, env.base, env.token, &env, map[string]any{
		"pr_gate_enabled": true, "pr_gate_required_approvals": 2,
	})
	commit := "abcdef0123456789abcdef0123456789abcdef01"
	preview := env.openPreview(t, 21, commit)
	if preview.GateStatus != model.PreviewGatePending || preview.GateRequired != 2 {
		t.Fatalf("initial gate = %+v", preview)
	}
	if len(provider.commitStatus) == 0 || provider.commitStatus[len(provider.commitStatus)-1].State != "pending" ||
		provider.commitStatus[len(provider.commitStatus)-1].Context != previewGateContext {
		t.Fatalf("initial commit status = %+v", provider.commitStatus)
	}
	env.finishPreviewBuild(t, preview)
	preview, err := env.st.GetProjectPreviewByNumber(context.Background(), env.project, 21)
	if err != nil || preview.Status != model.PreviewActive {
		t.Fatalf("preview after deploy = %+v err=%v", preview, err)
	}
	if preview.GateStatus != model.PreviewGatePending || preview.GateApprovals != 1 || preview.GateRequired != 2 {
		t.Fatalf("active gate with 1 approval = %+v", preview)
	}

	// 第二个审批通过后，review webhook 刷新门禁为 SUCCESS 并写 success 提交状态。
	provider.approvalCount = 2
	resp := env.sendMR(t, "approved", 21, commit)
	if resp.Code != http.StatusOK || !strings.Contains(readBody(resp), "gate_refreshed") {
		t.Fatalf("review webhook = %d body=%s", resp.Code, readBody(resp))
	}
	preview, _ = env.st.GetProjectPreviewByNumber(context.Background(), env.project, 21)
	if preview.GateStatus != model.PreviewGateSuccess || preview.GateApprovals != 2 {
		t.Fatalf("gate after approval = %+v", preview)
	}
	last := provider.commitStatus[len(provider.commitStatus)-1]
	if last.State != "success" || last.SHA != commit || !strings.Contains(last.Description, "2/2") {
		t.Fatalf("success commit status = %+v", last)
	}

	// 手动刷新门禁接口。
	provider.approvalCount = 1
	rec := doRequest(t, env.h, http.MethodPost, env.base+"/previews/"+preview.ID.String()+"/gate/refresh", map[string]any{}, env.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"gate_status":"PENDING"`) {
		t.Fatalf("gate refresh = %d body=%s", rec.Code, rec.Body.String())
	}

	// 关闭预览后门禁标记失败且不再写外部状态。
	before := len(provider.commitStatus)
	rec = doRequest(t, env.h, http.MethodPost, env.base+"/previews/"+preview.ID.String()+"/close", map[string]any{}, env.token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"gate_status":"FAILURE"`) {
		t.Fatalf("close preview = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(provider.commitStatus) != before {
		t.Fatalf("closed preview should not write commit status: %+v", provider.commitStatus[before:])
	}
}

func TestPreviewRenewAndExpiryReminder(t *testing.T) {
	env := setupStage2Preview(t, nil)
	configurePreviewSettings(t, env.h, env.base, env.token, &env, map[string]any{"preview_ttl_minutes": 60})
	preview := env.openPreview(t, 31, "abcdef0123456789abcdef0123456789abcdef01")
	oldExpiry := preview.ExpiresAt

	rec := doRequest(t, env.h, http.MethodPost, env.base+"/previews/"+preview.ID.String()+"/renew", map[string]any{
		"extend_minutes": 5,
	}, env.token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid renew = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, env.h, http.MethodPost, env.base+"/previews/"+preview.ID.String()+"/renew", map[string]any{
		"extend_minutes": 60,
	}, env.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("renew = %d body=%s", rec.Code, rec.Body.String())
	}
	preview, _ = env.st.GetProjectPreviewByNumber(context.Background(), env.project, 31)
	if preview.ExpiresAt.Sub(oldExpiry) < 59*time.Minute || preview.ExpiresRemindedAt != nil {
		t.Fatalf("renew result: old=%v new=%v reminded=%v", oldExpiry, preview.ExpiresAt, preview.ExpiresRemindedAt)
	}

	// 模拟 10 分钟后到期，提醒只发送一次。
	item := env.st.previews[preview.ID]
	item.ExpiresAt = env.srv.now().Add(10 * time.Minute)
	env.st.previews[preview.ID] = item
	reminded := env.srv.remindExpiringPreviews(context.Background())
	if len(reminded) != 1 || reminded[0].ID != preview.ID || reminded[0].ExpiresRemindedAt == nil {
		t.Fatalf("reminded = %+v", reminded)
	}
	if again := env.srv.remindExpiringPreviews(context.Background()); len(again) != 0 {
		t.Fatalf("reminder should be deduplicated: %+v", again)
	}
	foundAudit := false
	for _, event := range env.st.auditEvents {
		if event.Action == "preview.remind" && event.ResourceID == preview.ID.String() {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing preview.remind audit")
	}

	// 关闭后不能续期。
	rec = doRequest(t, env.h, http.MethodPost, env.base+"/previews/"+preview.ID.String()+"/close", map[string]any{}, env.token)
	if rec.Code != http.StatusOK {
		t.Fatalf("close = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, env.h, http.MethodPost, env.base+"/previews/"+preview.ID.String()+"/renew", map[string]any{}, env.token)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "PREVIEW_CLOSED") {
		t.Fatalf("renew closed = %d body=%s", rec.Code, rec.Body.String())
	}
}
