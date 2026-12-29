// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// cliAuthPollInterval 覆盖服务端建议的轮询间隔；测试可设为很短的 duration。
var cliAuthPollInterval time.Duration

type cliAuthConfigFile struct {
	Server         string `yaml:"server"`
	Token          string `yaml:"token"`
	Timeout        string `yaml:"timeout,omitempty"`
	RequestTimeout string `yaml:"request_timeout,omitempty"`
	JSON           *bool  `yaml:"json,omitempty"`
	Quiet          *bool  `yaml:"quiet,omitempty"`
}

func defaultCLIClientName() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return "fast-cicd CLI"
	}
	name := "fast-cicd CLI (" + strings.TrimSpace(host) + ")"
	if len(name) > 100 {
		name = name[:100]
	}
	return name
}

func runAuthLogin(a *App, flags *Flags, _ []string, _ func(bool) (string, error)) int {
	noWait := flags.Bool("no-wait")
	deviceCode := strings.TrimSpace(flags.String("device-code"))
	wait := flags.Bool("wait") || deviceCode != ""
	if noWait && wait {
		return a.failUsage("--no-wait 与 --wait/--device-code 不能同时使用")
	}
	if flags.Bool("wait") && deviceCode == "" {
		return a.failUsage("--wait 需要配合 --device-code 使用")
	}

	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.Timeout+30*time.Second)
	defer cancel()

	if !wait {
		clientName := strings.TrimSpace(flags.String("name"))
		if clientName == "" {
			clientName = defaultCLIClientName()
		}
		if len(clientName) > 100 {
			clientName = clientName[:100]
		}
		data, meta, ce := a.doJSON(ctx, http.MethodPost, "/auth/cli/start", nil, map[string]any{"client_name": clientName}, "")
		if ce != nil {
			return a.failCoded(ce)
		}
		m := mapOf(data)
		deviceCode = stringField(m, "device_code")
		if deviceCode == "" {
			return a.failCoded(&CodedError{ExitCode: 9, Code: "INVALID_RESPONSE", Message: "服务端未返回 device_code", RequestID: meta.RequestID})
		}
		if noWait {
			m["server"] = a.cfg.Server
			uri := stringField(m, "verification_uri_complete")
			if uri == "" {
				uri = stringField(m, "verification_uri")
			}
			code := stringField(m, "user_code")
			return a.emitOK(m, meta, func() {
				fmt.Fprintf(a.stdout, "请在浏览器打开以下地址完成授权（授权码 %s）:\n  %s\n", code, uri)
				fmt.Fprintf(a.stdout, "授权完成后运行:\n  fast-cicd auth login --server %s --wait --device-code %s --json\n", a.cfg.Server, deviceCode)
			}, uri)
		}
		if !a.cfg.JSON {
			uri := stringField(m, "verification_uri_complete")
			if uri == "" {
				uri = stringField(m, "verification_uri")
			}
			fmt.Fprintf(a.stdout, "请在浏览器打开以下地址完成授权（10 分钟内有效）:\n  %s\n", uri)
			if code := stringField(m, "user_code"); code != "" {
				fmt.Fprintf(a.stdout, "授权码: %s\n", code)
			}
			fmt.Fprintln(a.stdout, "等待浏览器确认...")
		}
	} else if !a.cfg.JSON {
		fmt.Fprintln(a.stdout, "等待浏览器授权...")
	}

	for {
		data, meta, ce := a.doJSON(ctx, http.MethodPost, "/auth/cli/token", nil, map[string]any{"device_code": deviceCode}, "")
		if ce != nil {
			return a.failCoded(ce)
		}
		m := mapOf(data)
		switch status := stringField(m, "status"); status {
		case "pending":
			sleep := cliAuthPollInterval
			if sleep <= 0 {
				secs := 2
				if v, ok := m["interval"].(float64); ok && v > 0 {
					secs = int(v)
				}
				sleep = time.Duration(secs) * time.Second
			}
			if !sleepCtx(ctx, sleep) {
				return a.failCoded(&CodedError{ExitCode: 9, Code: "TIMEOUT", Message: "等待浏览器授权超时，请重新运行 fast-cicd auth login", RequestID: meta.RequestID})
			}
		case "approved":
			secret := stringField(m, "secret")
			token := mapOf(m["token"])
			if secret == "" {
				return a.failCoded(&CodedError{ExitCode: 9, Code: "INVALID_RESPONSE", Message: "服务端未返回 Token", RequestID: meta.RequestID})
			}
			configPath, werr := writeCLIAuthConfig(a.cfg, secret)
			if werr != nil {
				return a.failCoded(&CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "保存 CLI 配置失败: " + werr.Error(), RequestID: meta.RequestID})
			}
			out := map[string]any{
				"status":       "approved",
				"server":       a.cfg.Server,
				"config_path":  configPath,
				"token":        token,
				"token_id":     stringField(token, "id"),
				"token_name":   stringField(token, "name"),
				"token_prefix": stringField(token, "token_prefix"),
				"space_id":     stringField(token, "space_id"),
				"role_id":      stringField(token, "role_id"),
				"scopes":       token["scopes"],
				"expires_at":   stringField(token, "expires_at"),
			}
			return a.emitOK(out, meta, func() {
				fmt.Fprintln(a.stdout, "登录成功")
				fmt.Fprintf(a.stdout, "server: %s\n", a.cfg.Server)
				fmt.Fprintf(a.stdout, "config: %s\n", configPath)
				fmt.Fprintf(a.stdout, "token: %s (%s)\n", stringField(token, "name"), stringField(token, "token_prefix"))
				fmt.Fprintf(a.stdout, "token_id: %s\n", stringField(token, "id"))
				fmt.Fprintf(a.stdout, "space_id: %s\n", stringField(token, "space_id"))
				fmt.Fprintf(a.stdout, "role_id: %s\n", stringField(token, "role_id"))
				fmt.Fprintf(a.stdout, "scopes: %s\n", strings.Join(toStrings(token["scopes"]), ","))
				if exp := stringField(token, "expires_at"); exp != "" {
					fmt.Fprintf(a.stdout, "expires_at: %s\n", exp)
				}
			}, stringField(token, "token_prefix"))
		case "denied":
			return a.failCoded(&CodedError{ExitCode: 4, Code: "CLI_AUTH_DENIED", Message: "浏览器拒绝了本次 CLI 授权", RequestID: meta.RequestID})
		case "expired":
			return a.failCoded(&CodedError{ExitCode: 6, Code: "CLI_AUTH_EXPIRED", Message: "授权请求已过期，请重新运行 fast-cicd auth login", RequestID: meta.RequestID})
		case "consumed":
			return a.failCoded(&CodedError{ExitCode: 6, Code: "CLI_AUTH_CONSUMED", Message: "该授权请求已被使用，请重新运行 fast-cicd auth login", RequestID: meta.RequestID})
		default:
			return a.failCoded(&CodedError{ExitCode: 9, Code: "INVALID_RESPONSE", Message: "未知的授权状态: " + status, RequestID: meta.RequestID})
		}
	}
}

func toStrings(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, 0, len(arr))
	for _, it := range arr {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// writeCLIAuthConfig 把 server 与 token 写入配置文件（0700 目录、0600 文件），保留其他已配置项。
func writeCLIAuthConfig(cfg Config, token string) (string, error) {
	path := cfg.ConfigPath
	if path == "" {
		return "", errors.New("无法确定配置文件路径")
	}
	var old fileConfig
	if raw, err := os.ReadFile(path); err == nil {
		if err := yaml.Unmarshal(raw, &old); err != nil {
			return "", errors.New("已有配置文件不是合法 YAML")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	next := cliAuthConfigFile{
		Server:         cfg.Server,
		Token:          token,
		Timeout:        old.Timeout,
		RequestTimeout: old.RequestTimeout,
		JSON:           old.JSON,
		Quiet:          old.Quiet,
	}
	raw, err := yaml.Marshal(&next)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return path, nil
}
