// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuthLoginTwoPhaseWritesConfig(t *testing.T) {
	cleanEnv(t)
	oldPoll := cliAuthPollInterval
	cliAuthPollInterval = time.Millisecond
	defer func() { cliAuthPollInterval = oldPoll }()

	var polls atomic.Int32
	var gotSecret atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		switch r.URL.Path {
		case "/api/v1/auth/cli/start":
			var body struct {
				ClientName string `json:"client_name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.ClientName == "" {
				t.Errorf("client_name 为空")
			}
			w.Header().Set("X-Request-Id", "req-start")
			fmt.Fprintf(w, `{"device_code":"device-1","user_code":"ABCD-EFGH","verification_uri":"%s/#/cli/authorize","verification_uri_complete":"%s/#/cli/authorize?code=ABCD-EFGH","expires_in":600,"interval":1}`, srvURL(r), srvURL(r))
		case "/api/v1/auth/cli/token":
			var body struct {
				DeviceCode string `json:"device_code"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.DeviceCode != "device-1" {
				t.Errorf("device_code = %q", body.DeviceCode)
			}
			if polls.Add(1) == 1 {
				fmt.Fprint(w, `{"status":"pending","interval":1}`)
				return
			}
			w.Header().Set("X-Request-Id", "req-token")
			fmt.Fprint(w, `{"status":"approved","secret":"fcag_fixture","token":{"id":"tok-1","name":"test CLI","token_prefix":"fcag_abc","space_id":"space-1","role_id":"role-1","scopes":["project.read","build.read"],"expires_at":"2027-01-01T00:00:00Z"}}`)
		case "/api/v1/agent/me":
			if r.Header.Get("Authorization") != "Bearer fcag_fixture" {
				t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			gotSecret.Store(true)
			fmt.Fprint(w, `{"principal":{"type":"agent_token","token_id":"tok-1","token_name":"test CLI","space_id":"space-1","role_id":"role-1","scopes":["project.read"],"project_ids":[],"environment_names":[]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "auth", "login", "--server", srv.URL, "--no-wait", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("no-wait code=%d stderr=%q out=%s", code, errOut, out)
	}
	m := singleJSON(t, out)
	if m["ok"] != true {
		t.Fatalf("no-wait ok = %v", m)
	}
	data := m["data"].(map[string]any)
	if data["device_code"] != "device-1" || data["user_code"] != "ABCD-EFGH" || data["verification_uri_complete"] == "" || data["server"] != srv.URL {
		t.Fatalf("start data = %v", data)
	}
	if polls.Load() != 0 {
		t.Fatalf("--no-wait 不应轮询 token")
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".config", "fast-cicd", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("--no-wait 不应提前写配置: %v", err)
	}

	code, out, errOut = runCLI(t, "auth", "login", "--server", srv.URL, "--wait", "--device-code", "device-1", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("wait code=%d stderr=%q out=%s", code, errOut, out)
	}
	m = singleJSON(t, out)
	if m["ok"] != true {
		t.Fatalf("wait ok = %v", m)
	}
	data = m["data"].(map[string]any)
	configPath := data["config_path"].(string)
	if data["token_prefix"] != "fcag_abc" || data["space_id"] != "space-1" {
		t.Fatalf("login data = %v", data)
	}
	if strings.Contains(out, "fcag_fixture") {
		t.Fatalf("stdout 不应输出完整 Token: %s", out)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config 权限 = %o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "server: "+srv.URL) || !strings.Contains(string(raw), "token: fcag_fixture") {
		t.Fatalf("config 内容不正确: %s", raw)
	}

	// 无需 --token，后续命令直接读取已保存配置。
	code, out, errOut = runCLI(t, "auth", "whoami", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("whoami code=%d stderr=%q out=%s", code, errOut, out)
	}
	if !gotSecret.Load() {
		t.Fatal("whoami 未携带保存的 Token")
	}
}

func TestAuthLoginDeniedDoesNotWriteConfig(t *testing.T) {
	cleanEnv(t)
	oldPoll := cliAuthPollInterval
	cliAuthPollInterval = time.Millisecond
	defer func() { cliAuthPollInterval = oldPoll }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/cli/start":
			fmt.Fprint(w, `{"device_code":"device-2","user_code":"WXYZ-2345","verification_uri":"https://example.test/#/cli/authorize","expires_in":600,"interval":1}`)
		case "/api/v1/auth/cli/token":
			fmt.Fprint(w, `{"status":"denied"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, _ := runCLI(t, "auth", "login", "--server", srv.URL, "--json")
	if code != 4 {
		t.Fatalf("code = %d, want 4; out=%s", code, out)
	}
	m := singleJSON(t, out)
	if m["ok"] != false || m["error"].(map[string]any)["code"] != "CLI_AUTH_DENIED" {
		t.Fatalf("out = %s", out)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".config", "fast-cicd", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("拒绝授权不应写配置: %v", err)
	}
}

func TestAuthLoginWaitRequiresDeviceCode(t *testing.T) {
	cleanEnv(t)
	code, out, _ := runCLI(t, "auth", "login", "--server", "https://example.test", "--wait", "--json")
	if code != 2 {
		t.Fatalf("code = %d, want 2; out=%s", code, out)
	}
	m := singleJSON(t, out)
	if m["error"].(map[string]any)["code"] != "USAGE" {
		t.Fatalf("out = %s", out)
	}
}

func TestAuthLoginSingleStepHumanOutput(t *testing.T) {
	cleanEnv(t)
	oldPoll := cliAuthPollInterval
	cliAuthPollInterval = time.Millisecond
	defer func() { cliAuthPollInterval = oldPoll }()

	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/cli/start":
			fmt.Fprint(w, `{"device_code":"device-3","user_code":"HUMAN-2345","verification_uri":"https://example.test/#/cli/authorize","verification_uri_complete":"https://example.test/#/cli/authorize?code=HUMAN-2345","expires_in":600,"interval":1}`)
		case "/api/v1/auth/cli/token":
			if polls.Add(1) == 1 {
				fmt.Fprint(w, `{"status":"pending","interval":1}`)
				return
			}
			fmt.Fprint(w, `{"status":"approved","secret":"fcag_human_secret","token":{"id":"tok-3","name":"human CLI","token_prefix":"fcag_hum","space_id":"space-1","role_id":"role-1","scopes":["project.read"]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	code, out, errOut := runCLI(t, "auth", "login", "--server", srv.URL, "--config", filepath.Join(t.TempDir(), "config.yaml"))
	if code != 0 {
		t.Fatalf("code = %d stderr=%q out=%s", code, errOut, out)
	}
	if !strings.Contains(out, "https://example.test/#/cli/authorize?code=HUMAN-2345") {
		t.Fatalf("应打印授权链接: %s", out)
	}
	if !strings.Contains(out, "授权码: HUMAN-2345") || !strings.Contains(out, "登录成功") {
		t.Fatalf("输出缺少授权码或成功提示: %s", out)
	}
	if strings.Contains(out, "fcag_human_secret") {
		t.Fatalf("不应输出完整 Token: %s", out)
	}
}

func srvURL(r *http.Request) string {
	if r.TLS != nil {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}
