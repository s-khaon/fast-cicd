// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runnerTokenRequest(t *testing.T, method, path, token, headerID, bodyRunnerID string) *http.Request {
	t.Helper()
	var body []byte
	if method == http.MethodPost && strings.HasSuffix(path, "/result") {
		body, _ = json.Marshal(map[string]string{"runner_id": bodyRunnerID, "status": "FAILED"})
	} else if method == http.MethodPost && strings.HasPrefix(path, "/internal/") {
		body, _ = json.Marshal(map[string]string{"runner_id": bodyRunnerID, "version": "0.1.36", "hostname": bodyRunnerID + ".host"})
	} else if method == http.MethodPost {
		body = []byte("{}")
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("X-Runner-Token", token)
	if headerID != "" {
		req.Header.Set("X-Runner-Id", headerID)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestRunnerTokenLifecycle(t *testing.T) {
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, nil)
	h := srv.Handler()
	runnerID := "runner-token-a"
	issueURL := "/api/v1/runners/" + runnerID + "/token"

	// 非平台管理员即使具备空间 owner 也不能签发/吊销 Runner Token。
	rec := doRequest(t, h, http.MethodPost, issueURL, map[string]any{}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-platform-admin issue = %d body=%s", rec.Code, rec.Body.String())
	}
	st.fakeStore.user.IsPlatformAdmin = true

	rec = doRequest(t, h, http.MethodPost, issueURL, map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("issue token = %d body=%s", rec.Code, rec.Body.String())
	}
	var issued struct {
		Runner  map[string]any `json:"runner"`
		Token   string         `json:"token"`
		Prefix  string         `json:"prefix"`
		Rotated bool           `json:"rotated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issued); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issued.Token, "fcr_") || len(issued.Token) < 40 || issued.Prefix == "" || issued.Rotated || issued.Runner["has_token"] != true {
		t.Fatalf("issued token response = %+v", issued)
	}
	if !strings.HasPrefix(issued.Token, issued.Prefix) {
		t.Fatalf("prefix %q does not match token", issued.Prefix)
	}

	// 错误 Token / 伪造 runner_id 被拒绝。
	wrongRec := newResponseRecorder()
	h.ServeHTTP(wrongRec, runnerTokenRequest(t, http.MethodPost, "/internal/v1/runner/claim", "wrong-token", runnerID, runnerID))
	if wrongRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d body=%s", wrongRec.Code, wrongRec.Body.String())
	}
	mismatchRec := newResponseRecorder()
	h.ServeHTTP(mismatchRec, runnerTokenRequest(t, http.MethodPost, "/internal/v1/runner/claim", issued.Token, "other-runner", "other-runner"))
	if mismatchRec.Code != http.StatusForbidden || !strings.Contains(mismatchRec.Body.String(), "RUNNER_IDENTITY_MISMATCH") {
		t.Fatalf("identity mismatch = %d body=%s", mismatchRec.Code, mismatchRec.Body.String())
	}

	// 正确 Token 可注册 Runner；列表只显示前缀/元数据，不泄露明文或哈希。
	claimRec := newResponseRecorder()
	h.ServeHTTP(claimRec, runnerTokenRequest(t, http.MethodPost, "/internal/v1/runner/claim", issued.Token, runnerID, runnerID))
	if claimRec.Code != http.StatusNoContent && claimRec.Code != http.StatusOK {
		t.Fatalf("claim with runner token = %d body=%s", claimRec.Code, claimRec.Body.String())
	}
	// 心跳与结果上报同样拒绝伪造 runner_id。
	for _, path := range []string{
		"/internal/v1/builds/00000000-0000-0000-0000-000000000001/heartbeat",
		"/internal/v1/builds/00000000-0000-0000-0000-000000000001/result",
	} {
		mismatch := newResponseRecorder()
		h.ServeHTTP(mismatch, runnerTokenRequest(t, http.MethodPost, path, issued.Token, "other-runner", "other-runner"))
		if mismatch.Code != http.StatusForbidden || !strings.Contains(mismatch.Body.String(), "RUNNER_IDENTITY_MISMATCH") {
			t.Fatalf("%s identity mismatch = %d body=%s", path, mismatch.Code, mismatch.Body.String())
		}
	}
	listURL := "/api/v1/spaces/" + spaceID.String() + "/runners"
	rec = doRequest(t, h, http.MethodGet, listURL, nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), runnerID) || !strings.Contains(rec.Body.String(), issued.Prefix) ||
		strings.Contains(rec.Body.String(), issued.Token) || strings.Contains(rec.Body.String(), `"token_hash"`) {
		t.Fatalf("runner list after token auth = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []struct {
			ID              string  `json:"id"`
			HasToken        bool    `json:"has_token"`
			TokenPrefix     string  `json:"token_prefix"`
			TokenLastUsedAt *string `json:"token_last_used_at"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != runnerID || !list.Items[0].HasToken || list.Items[0].TokenPrefix != issued.Prefix || list.Items[0].TokenLastUsedAt == nil {
		t.Fatalf("runner token metadata = %+v", list.Items)
	}

	// 轮换：新 Token 生效、旧 Token 立即失效。
	rec = doRequest(t, h, http.MethodPost, issueURL, map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate token = %d body=%s", rec.Code, rec.Body.String())
	}
	var rotated struct {
		Token   string `json:"token"`
		Prefix  string `json:"prefix"`
		Rotated bool   `json:"rotated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if !rotated.Rotated || rotated.Token == issued.Token || rotated.Prefix == issued.Prefix {
		t.Fatalf("rotated token = %+v", rotated)
	}
	oldRec := newResponseRecorder()
	h.ServeHTTP(oldRec, runnerTokenRequest(t, http.MethodPost, "/internal/v1/runner/claim", issued.Token, runnerID, runnerID))
	if oldRec.Code != http.StatusUnauthorized {
		t.Fatalf("old token after rotate = %d body=%s", oldRec.Code, oldRec.Body.String())
	}
	newRec := newResponseRecorder()
	h.ServeHTTP(newRec, runnerTokenRequest(t, http.MethodPost, "/internal/v1/runner/claim", rotated.Token, runnerID, runnerID))
	if newRec.Code != http.StatusNoContent && newRec.Code != http.StatusOK {
		t.Fatalf("new token after rotate = %d body=%s", newRec.Code, newRec.Body.String())
	}

	// 吊销：Token 立即失效，再次吊销返回 404；共享 Token 兼容路径仍可用。
	rec = doRequest(t, h, http.MethodDelete, issueURL, map[string]any{}, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_token":false`) || !strings.Contains(rec.Body.String(), `"token_revoked_at"`) {
		t.Fatalf("revoke token = %d body=%s", rec.Code, rec.Body.String())
	}
	revokedRec := newResponseRecorder()
	h.ServeHTTP(revokedRec, runnerTokenRequest(t, http.MethodPost, "/internal/v1/runner/claim", rotated.Token, runnerID, runnerID))
	if revokedRec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token = %d body=%s", revokedRec.Code, revokedRec.Body.String())
	}
	if rec = doRequest(t, h, http.MethodDelete, issueURL, map[string]any{}, token); rec.Code != http.StatusNotFound {
		t.Fatalf("second revoke = %d body=%s", rec.Code, rec.Body.String())
	}
	if rec = claimAs(t, h, "legacy-runner"); rec.Code != http.StatusNoContent {
		t.Fatalf("legacy shared token claim = %d body=%s", rec.Code, rec.Body.String())
	}

	// 审计覆盖签发/轮换/吊销。
	for _, action := range []string{"runner.token.issue", "runner.token.rotate", "runner.token.revoke"} {
		found := false
		for _, event := range st.auditEvents {
			if event.Action == action && event.ResourceType == "runner" && event.ResourceID == runnerID && event.Result == "SUCCESS" {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing audit %s: %+v", action, st.auditEvents)
		}
	}
}
