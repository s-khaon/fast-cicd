// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func cleanEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	for _, k := range []string{
		"FAST_CICD_URL", "FAST_CICD_TOKEN", "FAST_CICD_TOKEN_FILE", "FAST_CICD_CONFIG",
		"FAST_CICD_JSON", "FAST_CICD_QUIET", "FAST_CICD_TIMEOUT", "FAST_CICD_REQUEST_TIMEOUT",
	} {
		t.Setenv(k, "")
	}
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func singleJSON(t *testing.T, stdout string) map[string]any {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout 必须只有一个 JSON 文档，得到 %d 行: %q", len(lines), stdout)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatalf("stdout 不是合法 JSON: %v (%q)", err, stdout)
	}
	return m
}

func TestExitCodeForStatus(t *testing.T) {
	cases := map[int]int{
		400: 7, 401: 3, 403: 4, 404: 5, 409: 6, 410: 6, 422: 7, 429: 8,
		500: 9, 502: 9, 503: 9, 201: 1,
	}
	for status, want := range cases {
		if got := exitCodeForStatus(status); got != want {
			t.Errorf("status %d: want exit %d, got %d", status, want, got)
		}
	}
}

func TestParseFlags(t *testing.T) {
	defs := map[string]flagKind{
		"json": flagBool, "apply": flagBool, "project": flagString, "tag": flagMulti,
	}
	pos, f, err := parseFlags([]string{"plan-1", "--apply=false", "--project=p1", "--tag", "a", "--tag=b", "--json"}, defs)
	if err != nil {
		t.Fatal(err)
	}
	if len(pos) != 1 || pos[0] != "plan-1" {
		t.Fatalf("pos = %v", pos)
	}
	if f.Bool("apply") || !f.Bool("json") || f.String("project") != "p1" {
		t.Fatalf("flags 解析错误: %+v", f.values)
	}
	if got := f.Multi("tag"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("multi = %v", got)
	}
	if _, _, err := parseFlags([]string{"--unknown"}, defs); err == nil {
		t.Fatal("未知参数应报错")
	}
	if _, _, err := parseFlags([]string{"--project"}, defs); err == nil {
		t.Fatal("缺少参数值应报错")
	}
}

func TestLoadConfigPrecedence(t *testing.T) {
	cleanEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("cfg-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("server: https://cfg.example\ntoken_file: "+tokenFile+"\ntimeout: 30s\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAST_CICD_URL", "https://env.example")
	t.Setenv("FAST_CICD_TOKEN", "env-token")
	t.Setenv("FAST_CICD_JSON", "1")

	pos, f, err := parseFlags([]string{"--config", cfgPath, "--server", "https://flag.example/", "--timeout=90s"}, globalFlagDefs)
	if err != nil || len(pos) != 0 {
		t.Fatalf("parse flags: %v", err)
	}
	cfg, err := loadConfig(f, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server != "https://flag.example" {
		t.Fatalf("flag server 应优先: %q", cfg.Server)
	}
	if cfg.Token != "env-token" {
		t.Fatalf("env token 应优先于 token_file: %q", cfg.Token)
	}
	if cfg.Timeout != 90*time.Second {
		t.Fatalf("flag timeout 应优先: %v", cfg.Timeout)
	}
	if !cfg.JSON {
		t.Fatal("env FAST_CICD_JSON=1 应启用 JSON")
	}

	// 清除 env token 与 flag token 后回落到 token_file。
	t.Setenv("FAST_CICD_TOKEN", "")
	_, f2, _ := parseFlags([]string{"--config", cfgPath}, globalFlagDefs)
	cfg2, err := loadConfig(f2, true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.Server != "https://env.example" || cfg2.Token != "cfg-token" {
		t.Fatalf("env server / token_file 回落失败: %+v", cfg2)
	}
}

func TestWhitespaceJSONAndStderrOnlyProgress(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/agent/me" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer fcag_test" {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("X-Request-Id", "req-1")
		w.Header().Set("X-Server-Version", "v0.1.47")
		fmt.Fprint(w, `{"principal":{"type":"agent_token","token_id":"t1","token_name":"ci","space_id":"s1","role_id":"r1","scopes":["project.read"],"project_ids":[],"environment_names":[]},"server":{"version":"v0.1.47"}}`)
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "--server", srv.URL, "--token", "fcag_test", "auth", "whoami", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d stderr=%q", code, errOut)
	}
	m := singleJSON(t, out)
	if m["ok"] != true {
		t.Fatalf("ok != true: %v", m)
	}
	meta := m["meta"].(map[string]any)
	if meta["request_id"] != "req-1" || meta["server_version"] != "v0.1.47" || meta["server"] != srv.URL {
		t.Fatalf("meta = %v", meta)
	}
	principal := m["data"].(map[string]any)["principal"].(map[string]any)
	if principal["token_name"] != "ci" {
		t.Fatalf("data = %v", m["data"])
	}
}

func TestUsageErrorJSONBeforeConfig(t *testing.T) {
	cleanEnv(t)
	code, out, _ := runCLI(t, "auth", "whoami", "--json")
	if code != 2 {
		t.Fatalf("缺少配置应退出 2，得到 %d", code)
	}
	m := singleJSON(t, out)
	if m["ok"] != false {
		t.Fatalf("ok = %v", m["ok"])
	}
	if m["error"].(map[string]any)["code"] != "CONFIG_ERROR" {
		t.Fatalf("error = %v", m["error"])
	}
}

func TestBuildTriggerWaitFailureExit11AndIdempotency(t *testing.T) {
	cleanEnv(t)
	oldPoll := waitPollInterval
	waitPollInterval = 5 * time.Millisecond
	defer func() { waitPollInterval = oldPoll }()

	var mu sync.Mutex
	var idemHeaders []string
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces":
			fmt.Fprint(w, `{"items":[{"id":"s1","name":"demo"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects":
			fmt.Fprint(w, `{"items":[{"id":"p1","name":"app"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/spaces/s1/projects/p1/builds":
			if r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
			}
			mu.Lock()
			idemHeaders = append(idemHeaders, r.Header.Get("Idempotency-Key"))
			mu.Unlock()
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["ref"] != "main" || body["image_repository"] != "reg/app" {
				t.Errorf("body = %v", body)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"build":{"id":"b1","status":"QUEUED"},"deduplicated":false}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/builds/b1":
			mu.Lock()
			polls++
			n := polls
			mu.Unlock()
			if n == 1 {
				fmt.Fprint(w, `{"build":{"id":"b1","status":"BUILDING"}}`)
				return
			}
			w.Header().Set("X-Request-Id", "req-build")
			fmt.Fprint(w, `{"build":{"id":"b1","status":"FAILED","error_code":"BUILD_FAILED"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, _ := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "build", "trigger",
		"--project", "p1", "--ref", "main", "--image-repo", "reg/app", "--wait", "--json")
	if code != 11 {
		t.Fatalf("构建失败应退出 11，得到 %d, out=%s", code, out)
	}
	m := singleJSON(t, out)
	if m["ok"] != false {
		t.Fatalf("ok = %v", m["ok"])
	}
	errObj := m["error"].(map[string]any)
	if errObj["code"] != "BUILD_FAILED" || errObj["request_id"] != "req-build" {
		t.Fatalf("error = %v", errObj)
	}
	if len(idemHeaders) != 1 || idemHeaders[0] == "" {
		t.Fatalf("写请求必须自动带 Idempotency-Key: %v", idemHeaders)
	}
	if _, err := json.Marshal(m); err != nil {
		t.Fatal(err)
	}
}

func TestMergeSpecPatchKeepsGeneratedFields(t *testing.T) {
	base := map[string]any{
		"name": "influencer-hub",
		"image": map[string]any{
			"repository": "ccr.example.com/app",
			"digest":     "sha256:new",
		},
		"env":  []any{map[string]any{"name": "DATABASE_URL", "value": "sqlite:///data/app.db"}},
		"logs": map[string]any{"dir": "/data/logs"},
	}
	patch := map[string]any{
		"env":      []any{},
		"env_from": []any{map[string]any{"secret_ref": "influencer-hub-secret"}},
		"logs":     map[string]any{"dir": "/var/log/app"},
		"replicas": nil,
		"secrets":  []any{map[string]any{"name": "influencer-hub-secret", "string_data": map[string]any{"DATABASE_URL": "mysql+pymysql://u:p@h:3306/db"}}},
	}
	merged := mergeSpecPatch(base, patch)
	image := mapOf(merged["image"])
	if image["digest"] != "sha256:new" {
		t.Fatalf("expected generated image digest kept, got %#v", merged["image"])
	}
	if envs, ok := merged["env"].([]any); !ok || len(envs) != 0 {
		t.Fatalf("expected env cleared, got %#v", merged["env"])
	}
	if _, ok := merged["replicas"]; ok {
		t.Fatalf("expected null field removed, got %#v", merged["replicas"])
	}
	// 原始 base 不应被修改
	if len(base["env"].([]any)) != 1 {
		t.Fatalf("base mutated: %#v", base["env"])
	}
}

func TestDeployApplyPreviewDoesNotPost(t *testing.T) {
	cleanEnv(t)
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		if r.URL.Path == "/api/v1/plans/pl_1" && r.Method == http.MethodGet {
			fmt.Fprint(w, `{"plan":{"plan_hash":"pl_1","environment":"prod"},"manifest":"kind: Deployment"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "apply", "pl_1", "--json")
	if code != 0 {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	if posts != 0 {
		t.Fatalf("未传 --apply 不得 POST，实际 %d 次", posts)
	}
	m := singleJSON(t, out)
	if m["ok"] != true {
		t.Fatalf("ok = %v", m["ok"])
	}
	if !strings.Contains(errOut, "--apply") {
		t.Fatalf("stderr 应提示未传 --apply: %q", errOut)
	}
}

func TestDeployApplyPendingApprovalExit10(t *testing.T) {
	cleanEnv(t)
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/plans/pl_1/deploy" {
			http.NotFound(w, r)
			return
		}
		gotKey = r.Header.Get("Idempotency-Key")
		w.WriteHeader(http.StatusAccepted)
		w.Header().Set("X-Request-Id", "req-approval")
		fmt.Fprint(w, `{"status":"pending_approval","approval":{"id":"a1","status":"PENDING","required_approvals":1},"plan":{"plan_hash":"pl_1"}}`)
	}))
	defer srv.Close()

	code, out, _ := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "apply", "pl_1", "--apply", "--idempotency-key", "stable-1", "--json")
	if code != 10 {
		t.Fatalf("pending_approval 应退出 10，得到 %d, out=%s", code, out)
	}
	m := singleJSON(t, out)
	if m["ok"] != true {
		t.Fatalf("pending_approval 应视为 ok=true: %v", m)
	}
	data := m["data"].(map[string]any)
	if data["status"] != "pending_approval" || data["approval"].(map[string]any)["id"] != "a1" {
		t.Fatalf("data = %v", data)
	}
	if gotKey != "stable-1" {
		t.Fatalf("Idempotency-Key = %q", gotKey)
	}
}

func TestBuildLogsSSEAndTailJSON(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/builds/b1/logs" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: ready\ndata: {}\n\n")
		fmt.Fprint(w, "id: 1\ndata: line one\\ncontinued\n\n")
		fmt.Fprint(w, "id: 2\ndata: line two\n\n")
		fmt.Fprint(w, "id: 3\ndata: line three\n\n")
		fmt.Fprint(w, "event: done\ndata: {}\n\n")
	}))
	defer srv.Close()

	code, out, _ := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "build", "logs", "b1", "--tail", "2", "--json")
	if code != 0 {
		t.Fatalf("code=%d out=%s", code, out)
	}
	m := singleJSON(t, out)
	logs := m["data"].(map[string]any)["logs"].(string)
	if logs != "line two\nline three\n" {
		t.Fatalf("logs = %q", logs)
	}

	code, out, _ = runCLI(t, "--server", srv.URL, "--token", "fcag_t", "build", "logs", "b1")
	if code != 0 || out != "line one\ncontinued\nline two\nline three\n" {
		t.Fatalf("文本日志输出错误: code=%d out=%q", code, out)
	}
}

func TestDeploymentLogsJSON(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/deployments/d1/logs" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: 1\nevent: APPLY\ndata: {\"id\":1,\"phase\":\"APPLY\",\"message\":\"applied\",\"created_at\":\"2026-12-28T00:00:00Z\"}\n\n")
		fmt.Fprint(w, "event: done\ndata: {\"status\":\"SUCCEEDED\"}\n\n")
	}))
	defer srv.Close()

	code, out, _ := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "logs", "d1", "--json")
	if code != 0 {
		t.Fatalf("code=%d out=%s", code, out)
	}
	m := singleJSON(t, out)
	logs := m["data"].(map[string]any)["logs"].(string)
	if !strings.Contains(logs, "apply") && !strings.Contains(logs, "APPLY") {
		t.Fatalf("logs = %q", logs)
	}
}

func TestScopeDeniedMapsToExit4(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"code":"AGENT_SCOPE_DENIED","message":"Agent Token 缺少所需 scope","details":["required: build.trigger"],"request_id":"req-scope"}}`)
	}))
	defer srv.Close()

	code, out, _ := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "auth", "whoami", "--json")
	if code != 4 {
		t.Fatalf("scope 拒绝应退出 4，得到 %d", code)
	}
	m := singleJSON(t, out)
	errObj := m["error"].(map[string]any)
	if errObj["code"] != "AGENT_SCOPE_DENIED" || errObj["request_id"] != "req-scope" {
		t.Fatalf("error = %v", errObj)
	}
}

func TestRetryReusesIdempotencyKey(t *testing.T) {
	cleanEnv(t)
	oldPoll := waitPollInterval
	waitPollInterval = 5 * time.Millisecond
	defer func() { waitPollInterval = oldPoll }()
	var mu sync.Mutex
	var keys []string
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/plans/pl_1/deploy" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		attempts++
		n := attempts
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"deployment":{"id":"d1","status":"BUILDING"}}`)
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "apply", "pl_1", "--apply", "--json")
	if code != 0 {
		t.Fatalf("code=%d out=%s err=%s", code, out, errOut)
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("重试必须复用同一 Idempotency-Key: %v", keys)
	}
	if !strings.Contains(errOut, "重试") {
		t.Fatalf("重试提示应写 stderr: %q", errOut)
	}
	singleJSON(t, out)
}

func TestQuietOutputUsesWrappedEntities(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces":
			fmt.Fprint(w, `{"items":[{"id":"s1","name":"demo"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects":
			fmt.Fprint(w, `{"items":[{"id":"p1","name":"app"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects/p1":
			fmt.Fprint(w, `{"project":{"id":"p1","name":"app"},"source_connection":null,"builds":[]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/builds/b1":
			fmt.Fprint(w, `{"build":{"id":"b1","status":"SUCCEEDED"},"project":{"id":"p1"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/deployments/d1":
			fmt.Fprint(w, `{"deployment":{"id":"d1","status":"SUCCEEDED"},"project":{"id":"p1"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/spaces/s1/projects/p1/approvals/a1/cancel":
			fmt.Fprint(w, `{"status":"CANCELED","approval":{"id":"a1"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cases := []struct {
		args []string
		want string
	}{
		{[]string{"project", "get", "p1", "--quiet"}, "p1"},
		{[]string{"build", "get", "b1", "--quiet"}, "b1"},
		{[]string{"deploy", "get", "d1", "--quiet"}, "d1"},
		{[]string{"approval", "cancel", "a1", "--project", "p1", "--quiet"}, "a1"},
	}
	for _, tc := range cases {
		args := append([]string{"--server", srv.URL, "--token", "fcag_t"}, tc.args...)
		code, out, errOut := runCLI(t, args...)
		if code != 0 || strings.TrimSpace(out) != tc.want {
			t.Fatalf("%v: code=%d out=%q err=%q, want %q", tc.args, code, out, errOut, tc.want)
		}
	}
}

func TestBuildAndDeployWaitWithEnvelopes(t *testing.T) {
	cleanEnv(t)
	oldPoll := waitPollInterval
	waitPollInterval = 5 * time.Millisecond
	defer func() { waitPollInterval = oldPoll }()

	var mu sync.Mutex
	buildPolls := 0
	deployPolls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/builds/b1":
			mu.Lock()
			buildPolls++
			n := buildPolls
			mu.Unlock()
			if n == 1 {
				fmt.Fprint(w, `{"build":{"id":"b1","status":"BUILDING"}}`)
				return
			}
			fmt.Fprint(w, `{"build":{"id":"b1","status":"SUCCEEDED"},"project":{"id":"p1"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/plans/pl_1/deploy":
			fmt.Fprint(w, `{"deployment":{"id":"d1","status":"BUILDING"},"plan":{"plan_hash":"pl_1"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/deployments/d1/status":
			// 观测接口异常不应阻塞 --wait，最终终态以部署详情为准。
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"error":{"code":"CLUSTER_ERROR","message":"temporary"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/deployments/d1":
			mu.Lock()
			deployPolls++
			n := deployPolls
			mu.Unlock()
			if n == 1 {
				fmt.Fprint(w, `{"deployment":{"id":"d1","status":"BUILDING"}}`)
				return
			}
			fmt.Fprint(w, `{"deployment":{"id":"d1","status":"SUCCEEDED"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "build", "wait", "b1", "--json")
	if code != 0 {
		t.Fatalf("build wait code=%d out=%s err=%s", code, out, errOut)
	}
	bm := singleJSON(t, out)
	if bm["data"].(map[string]any)["build"].(map[string]any)["status"] != "SUCCEEDED" {
		t.Fatalf("build wait data = %v", bm)
	}

	code, out, errOut = runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "apply", "pl_1", "--apply", "--wait", "--json")
	if code != 0 {
		t.Fatalf("deploy apply wait code=%d out=%s err=%s", code, out, errOut)
	}
	dm := singleJSON(t, out)
	dep := dm["data"].(map[string]any)["deployment"].(map[string]any)
	if dep["id"] != "d1" || dep["status"] != "SUCCEEDED" {
		t.Fatalf("deploy apply wait data = %v", dm)
	}

	code, out, errOut = runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "wait", "d1", "--quiet")
	if code != 0 || strings.TrimSpace(out) != "d1" {
		t.Fatalf("deploy wait code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestHumanOutputFormatsNumericAndBoolFields(t *testing.T) {
	cleanEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces":
			fmt.Fprint(w, `{"items":[{"id":"s1"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects":
			fmt.Fprint(w, `{"items":[{"id":"p1"}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/spaces/s1/projects/p1/deployments":
			fmt.Fprint(w, `{"items":[{"id":"d1","status":"SUCCEEDED","environment":"prod","revision":3}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/deployments/d1/status":
			fmt.Fprint(w, `{"status":{"pods":[{"name":"web-0","phase":"Running","ready":true}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "list", "p1")
	if code != 0 || !strings.Contains(out, "d1\tSUCCEEDED\tprod\t3\n") {
		t.Fatalf("deploy list code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCLI(t, "--server", srv.URL, "--token", "fcag_t", "deploy", "pods", "d1")
	if code != 0 || !strings.Contains(out, "web-0\tRunning\ttrue\n") {
		t.Fatalf("deploy pods code=%d out=%q err=%q", code, out, errOut)
	}
}
