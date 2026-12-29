// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config 是 Agent CLI 的有效运行配置（flag > 环境变量 > 配置文件）。
type Config struct {
	Server         string
	Token          string
	ConfigPath     string
	JSON           bool
	Quiet          bool
	Timeout        time.Duration
	RequestTimeout time.Duration
}

// App 聚合一次 CLI 调用的配置、客户端与输出流。
type App struct {
	cfg    Config
	client *Client
	stdout io.Writer
	stderr io.Writer
}

type flagKind int

const (
	flagBool flagKind = iota
	flagString
	flagMulti
)

type Flags struct {
	values map[string][]string
	set    map[string]bool
}

func newFlags() *Flags {
	return &Flags{values: map[string][]string{}, set: map[string]bool{}}
}

func (f *Flags) String(name string) string {
	v := f.values[name]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

func (f *Flags) Multi(name string) []string { return f.values[name] }

func (f *Flags) Bool(name string) bool {
	v := f.String(name)
	if v == "" {
		return f.set[name]
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return f.set[name]
	}
	return b
}

func (f *Flags) Int(name string, def int) (int, error) {
	v := f.String(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("--%s 必须是整数", name)
	}
	return n, nil
}

func (f *Flags) IsSet(name string) bool { return f.set[name] }

var globalFlagDefs = map[string]flagKind{
	"server":          flagString,
	"token":           flagString,
	"token-file":      flagString,
	"config":          flagString,
	"json":            flagBool,
	"quiet":           flagBool,
	"timeout":         flagString,
	"request-timeout": flagString,
	"idempotency-key": flagString,
	"help":            flagBool,
}

// Run 执行 Agent CLI 子命令并返回进程退出码。
func Run(args []string, stdout, stderr io.Writer) int {
	// 提前探测 JSON 模式，确保即使在读取配置前失败也输出合法 JSON。
	earlyJSON := detectEarlyJSON(args)
	noun, verb, rest, helpRequested := extractCommand(args)
	if len(args) == 0 || helpRequested && noun == "" {
		printRootUsage(stdout)
		return 0
	}
	if noun == "" {
		return renderError(stdout, stderr, true, &CodedError{ExitCode: 2, Code: "USAGE", Message: "缺少命令"})
	}
	spec, ok := lookupCommand(noun, verb)
	if !ok {
		if verb == "" {
			// 允许 `fast-cicd <noun> --help`
			if _, nounKnown := commandTree[noun]; nounKnown && (helpRequested || containsHelp(args)) {
				printNounUsage(stdout, noun)
				return 0
			}
		}
		return renderError(stdout, stderr, earlyJSON, &CodedError{
			ExitCode: 2, Code: "USAGE", Message: fmt.Sprintf("未知命令: %s %s", noun, verb),
		})
	}
	defs := make(map[string]flagKind, len(globalFlagDefs)+len(spec.flags))
	for k, v := range globalFlagDefs {
		defs[k] = v
	}
	for k, v := range spec.flags {
		defs[k] = v
	}
	pos, flags, err := parseFlags(rest, defs)
	if err != nil {
		return renderError(stdout, stderr, earlyJSON, &CodedError{ExitCode: 2, Code: "USAGE", Message: err.Error()})
	}
	if flags.Bool("help") {
		printCommandUsage(stdout, noun, verb, spec)
		return 0
	}
	cfg, err := loadConfig(flags, !spec.noToken)
	if err != nil {
		var ce *CodedError
		if errors.As(err, &ce) {
			return renderError(stdout, stderr, earlyJSON || cfgJSONHint(flags), ce)
		}
		return renderError(stdout, stderr, earlyJSON || cfgJSONHint(flags), &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: err.Error()})
	}
	app := &App{
		cfg:    cfg,
		client: newClient(cfg, stderr),
		stdout: stdout,
		stderr: stderr,
	}
	applyIdempotencyKey := func(required bool) (string, error) {
		key := flags.String("idempotency-key")
		if key != "" {
			return key, nil
		}
		if required || spec.mutating {
			return newIdempotencyKey(), nil
		}
		return "", nil
	}
	return spec.run(app, flags, pos, applyIdempotencyKey)
}

func cfgJSONHint(f *Flags) bool {
	if f.set["json"] {
		return f.Bool("json")
	}
	return false
}

func detectEarlyJSON(args []string) bool {
	for i, a := range args {
		if a == "--json" {
			return true
		}
		if strings.HasPrefix(a, "--json=") {
			b, err := strconv.ParseBool(strings.TrimPrefix(a, "--json="))
			return err == nil && b
		}
		_ = i
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FAST_CICD_JSON"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func containsHelp(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

// extractCommand 找出前两个非 flag token 作为 noun/verb，并返回去掉它们后的参数。
func extractCommand(args []string) (noun, verb string, rest []string, help bool) {
	skipValueFlags := map[string]bool{
		"--server": true, "--token": true, "--token-file": true, "--config": true,
		"--timeout": true, "--request-timeout": true, "--idempotency-key": true,
		"--device-code": true, "--name": true,
	}
	indices := []int{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--help" || a == "-h" {
			help = true
			continue
		}
		if strings.HasPrefix(a, "--") {
			name, _, hasEq := strings.Cut(a, "=")
			if !hasEq && skipValueFlags[name] && i+1 < len(args) {
				i++
			}
			continue
		}
		if len(indices) < 2 {
			indices = append(indices, i)
		}
	}
	remove := map[int]bool{}
	if len(indices) > 0 {
		noun = args[indices[0]]
		remove[indices[0]] = true
	}
	if len(indices) > 1 {
		verb = args[indices[1]]
		remove[indices[1]] = true
	}
	for i, a := range args {
		if !remove[i] {
			rest = append(rest, a)
		}
	}
	return noun, verb, rest, help
}

func parseFlags(args []string, defs map[string]flagKind) ([]string, *Flags, error) {
	pos := []string{}
	f := newFlags()
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if a == "-h" {
			f.set["help"] = true
			f.values["help"] = []string{"true"}
			continue
		}
		if !strings.HasPrefix(a, "--") || a == "--" {
			if strings.HasPrefix(a, "-") && a != "-" {
				return nil, nil, fmt.Errorf("未知参数 %s", a)
			}
			pos = append(pos, a)
			continue
		}
		raw := strings.TrimPrefix(a, "--")
		name, val, hasEq := strings.Cut(raw, "=")
		kind, ok := defs[name]
		if !ok {
			return nil, nil, fmt.Errorf("未知参数 --%s", name)
		}
		f.set[name] = true
		switch kind {
		case flagBool:
			if !hasEq {
				f.values[name] = []string{"true"}
				continue
			}
			b, err := strconv.ParseBool(val)
			if err != nil {
				return nil, nil, fmt.Errorf("--%s 需要布尔值", name)
			}
			f.values[name] = []string{strconv.FormatBool(b)}
		case flagString, flagMulti:
			if !hasEq {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("--%s 缺少参数值", name)
				}
				i++
				val = args[i]
			}
			if kind == flagString {
				f.values[name] = []string{val}
			} else {
				f.values[name] = append(f.values[name], val)
			}
		}
	}
	return pos, f, nil
}

type fileConfig struct {
	Server         string `yaml:"server"`
	Token          string `yaml:"token"`
	TokenFile      string `yaml:"token_file"`
	Timeout        string `yaml:"timeout"`
	RequestTimeout string `yaml:"request_timeout"`
	JSON           *bool  `yaml:"json"`
	Quiet          *bool  `yaml:"quiet"`
}

func loadConfig(f *Flags, requireToken bool) (Config, error) {
	cfg := Config{Timeout: 600 * time.Second, RequestTimeout: 60 * time.Second}
	env := os.Getenv
	explicitPath := f.String("config")
	if explicitPath == "" {
		explicitPath = strings.TrimSpace(env("FAST_CICD_CONFIG"))
	}
	defaultPath := ""
	if home, err := os.UserHomeDir(); err == nil {
		defaultPath = filepath.Join(home, ".config", "fast-cicd", "config.yaml")
	}
	path := explicitPath
	if path == "" {
		path = defaultPath
	}
	cfg.ConfigPath = path
	var fc fileConfig
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "读取配置文件失败"}
			}
			if explicitPath != "" && requireToken {
				return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "配置文件不存在: " + path}
			}
		} else if err := yaml.Unmarshal(raw, &fc); err != nil {
			return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "配置文件不是合法 YAML"}
		}
	}
	server := firstNonEmpty(f.String("server"), env("FAST_CICD_URL"), fc.Server)
	if server == "" {
		return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "缺少服务端地址：请设置 --server、FAST_CICD_URL 或配置文件 server"}
	}
	server = strings.TrimRight(strings.TrimSpace(server), "/")
	if strings.HasSuffix(server, "/api/v1") {
		server = strings.TrimSuffix(server, "/api/v1")
	}
	if !strings.HasPrefix(server, "http://") && !strings.HasPrefix(server, "https://") {
		return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "服务端地址必须以 http:// 或 https:// 开头"}
	}
	if _, err := url.Parse(server); err != nil {
		return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "服务端地址不合法"}
	}
	cfg.Server = server

	directToken := firstNonEmpty(f.String("token"), env("FAST_CICD_TOKEN"), fc.Token)
	if directToken != "" {
		cfg.Token = strings.TrimSpace(directToken)
	} else if requireToken {
		tokenFile := firstNonEmpty(f.String("token-file"), env("FAST_CICD_TOKEN_FILE"), fc.TokenFile)
		if tokenFile == "" {
			return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "缺少 Agent Token：请设置 --token、FAST_CICD_TOKEN、--token-file 或配置文件"}
		}
		raw, err := os.ReadFile(tokenFile)
		if err != nil {
			return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "读取 token 文件失败: " + tokenFile}
		}
		cfg.Token = strings.TrimSpace(string(raw))
		if cfg.Token == "" {
			return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "token 文件为空"}
		}
	}

	timeoutRaw := firstNonEmpty(f.String("timeout"), env("FAST_CICD_TIMEOUT"), fc.Timeout)
	if timeoutRaw != "" {
		d, err := parseDurationValue(timeoutRaw)
		if err != nil || d <= 0 {
			return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "timeout 配置不合法"}
		}
		cfg.Timeout = d
	}
	reqTimeoutRaw := firstNonEmpty(f.String("request-timeout"), env("FAST_CICD_REQUEST_TIMEOUT"), fc.RequestTimeout)
	if reqTimeoutRaw != "" {
		d, err := parseDurationValue(reqTimeoutRaw)
		if err != nil || d <= 0 {
			return cfg, &CodedError{ExitCode: 2, Code: "CONFIG_ERROR", Message: "request-timeout 配置不合法"}
		}
		cfg.RequestTimeout = d
	}

	switch {
	case f.IsSet("json"):
		cfg.JSON = f.Bool("json")
	case env("FAST_CICD_JSON") != "":
		cfg.JSON = envBool(env("FAST_CICD_JSON"))
	case fc.JSON != nil:
		cfg.JSON = *fc.JSON
	}
	switch {
	case f.IsSet("quiet"):
		cfg.Quiet = f.Bool("quiet")
	case env("FAST_CICD_QUIET") != "":
		cfg.Quiet = envBool(env("FAST_CICD_QUIET"))
	case fc.Quiet != nil:
		cfg.Quiet = *fc.Quiet
	}
	return cfg, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func parseDurationValue(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errors.New("empty")
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d, nil
	}
	if n, err := strconv.Atoi(raw); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return 0, errors.New("invalid duration")
}

func envBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

type Meta struct {
	RequestID     string
	ServerVersion string
	Replayed      bool
}

func metaFrom(ar *apiResponse) Meta {
	if ar == nil {
		return Meta{}
	}
	return Meta{
		RequestID:     ar.RequestID,
		ServerVersion: ar.ServerVersion,
		Replayed:      strings.EqualFold(ar.Header.Get("Idempotency-Replayed"), "true"),
	}
}

func (a *App) metaMap(m Meta) map[string]any {
	return map[string]any{
		"request_id":     m.RequestID,
		"server":         a.cfg.Server,
		"server_version": m.ServerVersion,
	}
}

func (a *App) emitOK(data any, m Meta, human func(), quietText string) int {
	if a.cfg.JSON {
		env := map[string]any{
			"ok":   true,
			"data": data,
			"meta": a.metaMap(m),
		}
		a.writeJSON(env)
		return 0
	}
	if a.cfg.Quiet {
		if quietText != "" {
			fmt.Fprintln(a.stdout, quietText)
		}
		return 0
	}
	if human != nil {
		human()
	} else {
		a.prettyJSON(data)
	}
	return 0
}

func (a *App) emitPendingApproval(data any, m Meta) int {
	if a.cfg.JSON {
		a.writeJSON(map[string]any{"ok": true, "data": data, "meta": a.metaMap(m)})
	} else {
		a.prettyJSON(data)
		fmt.Fprintln(a.stderr, "请求已提交，等待人工审批（退出码 10）")
	}
	return 10
}

func (a *App) emitTaskFailure(code, message string, details []string, m Meta) int {
	ce := &CodedError{ExitCode: 11, Code: code, Message: message, Details: details, RequestID: m.RequestID}
	return renderError(a.stdout, a.stderr, a.cfg.JSON, ce)
}

func renderError(stdout, stderr io.Writer, jsonMode bool, err error) int {
	ce := &CodedError{ExitCode: 1, Code: "UNKNOWN", Message: err.Error()}
	var coded *CodedError
	if errors.As(err, &coded) {
		ce = coded
	}
	if ce.Message == "" {
		ce.Message = ce.Code
	}
	if jsonMode {
		e := map[string]any{
			"code":    ce.Code,
			"message": ce.Message,
		}
		if len(ce.Details) > 0 {
			e["details"] = ce.Details
		}
		if ce.Action != "" {
			e["action"] = ce.Action
		}
		if len(ce.RequiredPermissions) > 0 {
			e["required_permissions"] = ce.RequiredPermissions
		}
		if ce.RequestID != "" {
			e["request_id"] = ce.RequestID
		}
		body, _ := json.Marshal(map[string]any{"ok": false, "error": e})
		fmt.Fprintln(stdout, string(body))
	} else {
		fmt.Fprintf(stderr, "错误 [%s]: %s\n", ce.Code, ce.Message)
		if len(ce.Details) > 0 {
			for _, d := range ce.Details {
				fmt.Fprintln(stderr, "  - "+d)
			}
		}
		if ce.RequestID != "" {
			fmt.Fprintf(stderr, "request_id: %s\n", ce.RequestID)
		}
	}
	if ce.ExitCode == 0 {
		return 1
	}
	return ce.ExitCode
}

func (a *App) writeJSON(v any) {
	body, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(a.stdout, `{"ok":false,"error":{"code":"ENCODE_ERROR","message":"输出序列化失败"}}`)
		return
	}
	fmt.Fprintln(a.stdout, string(body))
}

func (a *App) prettyJSON(v any) {
	body, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(a.stderr, "输出序列化失败")
		return
	}
	fmt.Fprintln(a.stdout, string(body))
}

func newIdempotencyKey() string {
	if b, err := randomUUID(); err == nil {
		return b
	}
	return fmt.Sprintf("cli-%d", time.Now().UnixNano())
}
