// SPDX-License-Identifier: Apache-2.0

// Package settings 管理平台运行期系统设置。
//
// 读取顺序固定为：数据库 > 环境变量/Helm 种子 > 默认值。
// 每次读取都访问数据库，保存后立即生效，不需要重启。
// secret（SMTP 密码、AI API Key）使用 AES-256-GCM 加密存储，AAD 绑定设置 key；
// 只写不读：快照只返回 configured 标记，绝不返回明文或密文。
package settings

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/ai"
	"github.com/fast-cicd/fast-cicd/internal/crypto"
	"github.com/fast-cicd/fast-cicd/internal/mail"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/netguard"
)

// 设置 key 白名单。新增 key 必须同时补文档与页面。
const (
	KeyPublicURL = "general.public_url"

	// 安全：出站白名单、可信代理与登录限流。均为非 secret，页面管理员可维护。
	KeyAllowedOutboundHosts = "security.allowed_outbound_hosts"
	KeyTrustedProxies       = "security.trusted_proxies"
	KeyLoginMaxFailures     = "security.login_max_failures"
	KeyLoginWindow          = "security.login_window"
	KeyLoginLockout         = "security.login_lockout"

	KeyMailEnabled  = "mail.enabled"
	KeyMailHost     = "mail.host"
	KeyMailPort     = "mail.port"
	KeyMailUsername = "mail.username"
	KeyMailPassword = "mail.password"
	KeyMailFrom     = "mail.from"
	KeyMailTLS      = "mail.tls"

	KeyAIEnabled  = "ai.enabled"
	KeyAIEndpoint = "ai.endpoint"
	KeyAIModel    = "ai.model"
	KeyAIAPIKey   = "ai.api_key"
	KeyAITimeout  = "ai.timeout"

	KeyPlanTTL       = "runtime.plan_ttl"
	KeyBuildTimeout  = "runtime.build_timeout"
	KeyDeployTimeout = "runtime.deploy_timeout"

	// 数据保留：非 secret；0 表示不清理。由 fast-cicd maintenance 读取并执行。
	KeyRetentionAuditDays      = "retention.audit_days"
	KeyRetentionBuildLogDays   = "retention.build_log_days"
	KeyRetentionApprovalDays   = "retention.approval_days"
	KeyRetentionAutoDeployDays = "retention.auto_deploy_days"
)

// 取值来源。
const (
	SourceDB      = "db"
	SourceEnv     = "env"
	SourceDefault = "default"
)

const secretAADPrefix = "system_setting:"

// Definition 描述一个可配置项的元数据与校验规则。
type Definition struct {
	Key         string
	Group       string
	Label       string
	Type        string // text / password / number / boolean / url / email / duration
	Secret      bool
	Default     string
	EnvVar      string
	Description string
	validate    func(string) (string, error)
}

// Store 是设置服务依赖的最小持久化接口（postgres.Postgres 实现）。
type Store interface {
	ListSystemSettings(ctx context.Context) ([]model.SystemSetting, error)
	UpsertSystemSetting(ctx context.Context, s model.SystemSetting) (model.SystemSetting, error)
}

func text(max int) func(string) (string, error) {
	return func(raw string) (string, error) {
		v := strings.TrimSpace(raw)
		if len(v) > max {
			return "", fmt.Errorf("长度不能超过 %d", max)
		}
		if strings.ContainsAny(v, "\r\n") {
			return "", errors.New("不能包含换行")
		}
		return v, nil
	}
}

func boolean(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1":
		return "true", nil
	case "false", "0":
		return "false", nil
	default:
		return "", errors.New("必须是 true 或 false")
	}
}

func urlValue(raw string) (string, error) {
	v := strings.TrimRight(strings.TrimSpace(raw), "/")
	if v == "" {
		return "", nil
	}
	if len(v) > 2048 {
		return "", errors.New("URL 不能超过 2048 个字符")
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("必须是 http(s) URL")
	}
	return v, nil
}

func hostValue(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if len(v) > 253 {
		return "", errors.New("host 不能超过 253 个字符")
	}
	if strings.ContainsAny(v, " \t\r\n/@") || strings.Contains(v, "://") {
		return "", errors.New("host 不能包含空格、斜杠或 scheme")
	}
	return v, nil
}

func emailValue(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	local, domain, ok := strings.Cut(v, "@")
	if !ok || local == "" || domain == "" || !strings.Contains(domain, ".") ||
		strings.ContainsAny(v, " \t\r\n") || len(v) > 254 {
		return "", errors.New("不是合法邮箱")
	}
	return v, nil
}

func portValue(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("端口必须是 1-65535 的整数")
	}
	return strconv.Itoa(n), nil
}

func intValue(min, max int) func(string) (string, error) {
	return func(raw string) (string, error) {
		v := strings.TrimSpace(raw)
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			return "", fmt.Errorf("必须是 %d-%d 的整数", min, max)
		}
		return strconv.Itoa(n), nil
	}
}

// outboundHostsValue 校验并归一化出站白名单（host:port 或 CIDR:port）。
func outboundHostsValue(raw string) (string, error) {
	rules, err := netguard.ParseRules(raw)
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(rules))
	for _, rule := range rules {
		parts = append(parts, rule.String())
	}
	return strings.Join(parts, ","), nil
}

// trustedProxiesValue 校验并归一化可信代理网段。
func trustedProxiesValue(raw string) (string, error) {
	prefixes, err := netguard.ParsePrefixes(raw)
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		parts = append(parts, prefix.String())
	}
	return strings.Join(parts, ","), nil
}

func secretValue(raw string) (string, error) {
	if len(raw) > 4096 {
		return "", errors.New("长度不能超过 4096")
	}
	if strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("不能包含换行")
	}
	return raw, nil
}

func durationValue(min, max time.Duration) func(string) (string, error) {
	return func(raw string) (string, error) {
		v := strings.TrimSpace(raw)
		d, err := time.ParseDuration(v)
		if err != nil || d < min || d > max {
			return "", fmt.Errorf("必须在 %s 到 %s 之间", min, max)
		}
		return d.String(), nil
	}
}

// Definitions 是白名单与页面分组顺序的唯一来源。
var Definitions = []Definition{
	{
		Key: KeyPublicURL, Group: "general", Label: "Public URL", Type: "url",
		EnvVar:      "FAST_CICD_PUBLIC_URL",
		Description: "用于生成邀请链接；留空时按请求 Host/协议推导。",
		validate:    urlValue,
	},
	{
		Key: KeyAllowedOutboundHosts, Group: "security", Label: "出站白名单", Type: "text",
		EnvVar:      "FAST_CICD_ALLOWED_OUTBOUND_HOSTS",
		Description: "逗号分隔的 host:port 或 CIDR:port；为空时只允许公网 HTTPS 默认端口。自建 GitLab/SSH 必须显式加入，例如 gitlab.internal.example.com:443。",
		validate:    outboundHostsValue,
	},
	{
		Key: KeyTrustedProxies, Group: "security", Label: "可信代理网段", Type: "text",
		EnvVar:      "FAST_CICD_TRUSTED_PROXIES",
		Description: "只有 RemoteAddr 命中这些 IP/CIDR 时才解析 X-Forwarded-For；留空表示不信任任何代理。不要配置 0.0.0.0/0。",
		validate:    trustedProxiesValue,
	},
	{
		Key: KeyLoginMaxFailures, Group: "security", Label: "登录失败次数", Type: "number",
		Default: "5", EnvVar: "FAST_CICD_LOGIN_MAX_FAILURES",
		Description: "同一 IP 或邮箱在窗口内失败达到该次数后锁定；范围 1-50。",
		validate:    intValue(1, 50),
	},
	{
		Key: KeyLoginWindow, Group: "security", Label: "登录失败窗口", Type: "duration",
		Default: "1m", EnvVar: "FAST_CICD_LOGIN_WINDOW",
		Description: "失败计数窗口，10s-1h；同一 IP 或邮箱分别计数。",
		validate:    durationValue(10*time.Second, time.Hour),
	},
	{
		Key: KeyLoginLockout, Group: "security", Label: "登录锁定时长", Type: "duration",
		Default: "15m", EnvVar: "FAST_CICD_LOGIN_LOCKOUT",
		Description: "触发锁定后返回 429 + Retry-After 的时长，1m-24h。",
		validate:    durationValue(time.Minute, 24*time.Hour),
	},
	{
		Key: KeyMailEnabled, Group: "mail", Label: "启用邮件", Type: "boolean",
		Default: "true", EnvVar: "FAST_CICD_SMTP_ENABLED",
		Description: "关闭后创建邀请仍返回链接，但不会发信。",
		validate:    boolean,
	},
	{
		Key: KeyMailHost, Group: "mail", Label: "SMTP Host", Type: "text",
		EnvVar: "FAST_CICD_SMTP_HOST", validate: hostValue,
	},
	{
		Key: KeyMailPort, Group: "mail", Label: "SMTP Port", Type: "number",
		Default: "587", EnvVar: "FAST_CICD_SMTP_PORT", validate: portValue,
	},
	{
		Key: KeyMailUsername, Group: "mail", Label: "用户名", Type: "text",
		EnvVar: "FAST_CICD_SMTP_USERNAME", validate: text(256),
	},
	{
		Key: KeyMailPassword, Group: "mail", Label: "密码", Type: "password", Secret: true,
		EnvVar: "FAST_CICD_SMTP_PASSWORD", validate: secretValue,
		Description: "只写不读；输入框留空表示保留已有值。",
	},
	{
		Key: KeyMailFrom, Group: "mail", Label: "发件人", Type: "email",
		EnvVar: "FAST_CICD_SMTP_FROM", validate: emailValue,
	},
	{
		Key: KeyMailTLS, Group: "mail", Label: "TLS", Type: "boolean",
		Default: "true", EnvVar: "FAST_CICD_SMTP_TLS", validate: boolean,
		Description: "465 端口使用隐式 TLS，其他端口使用 STARTTLS。",
	},
	{
		Key: KeyAIEnabled, Group: "ai", Label: "启用 AI 补全", Type: "boolean",
		Default: "true", EnvVar: "FAST_CICD_AI_ENABLED", validate: boolean,
		Description: "关闭后生成 AppSpec 只使用内置规则，不发起任何外部 AI 请求；开启但未配置 Endpoint/模型时同样回退规则模式。",
	},
	{
		Key: KeyAIEndpoint, Group: "ai", Label: "AI Endpoint", Type: "url",
		EnvVar: "FAST_CICD_AI_ENDPOINT", validate: urlValue,
		Description: "OpenAI 兼容接口地址（例如 https://api.openai.com/v1）；仅用于 AppSpec 生成阶段补全低置信度必填字段。",
	},
	{
		Key: KeyAIModel, Group: "ai", Label: "模型", Type: "text",
		EnvVar: "FAST_CICD_AI_MODEL", validate: text(200),
	},
	{
		Key: KeyAIAPIKey, Group: "ai", Label: "API Key", Type: "password", Secret: true,
		EnvVar: "FAST_CICD_AI_API_KEY", validate: secretValue,
		Description: "只写不读；输入框留空表示保留已有值。",
	},
	{
		Key: KeyAITimeout, Group: "ai", Label: "AI 超时", Type: "duration",
		Default: "60s", EnvVar: "FAST_CICD_AI_TIMEOUT", validate: durationValue(5*time.Second, 2*time.Minute),
	},
	{
		Key: KeyPlanTTL, Group: "runtime", Label: "DeployPlan 有效期", Type: "duration",
		Default: "30m", EnvVar: "FAST_CICD_PLAN_TTL", validate: durationValue(5*time.Minute, 24*time.Hour),
		Description: "每次生成计划时读取；范围 5m-24h。",
	},
	{
		Key: KeyBuildTimeout, Group: "runtime", Label: "构建超时（全局兜底）", Type: "duration",
		Default: "40m", EnvVar: "FAST_CICD_BUILD_TIMEOUT", validate: durationValue(time.Minute, 4*time.Hour),
		Description: "项目未设置 build_timeout_seconds 时生效；范围 1m-4h。",
	},
	{
		Key: KeyDeployTimeout, Group: "runtime", Label: "部署超时", Type: "duration",
		Default: "5m", EnvVar: "FAST_CICD_DEPLOY_TIMEOUT", validate: durationValue(30*time.Second, 15*time.Minute),
		Description: "每次部署/清单渲染时读取；范围 30s-15m。",
	},
	{
		Key: KeyRetentionAuditDays, Group: "retention", Label: "审计保留天数", Type: "number",
		Default: "365", EnvVar: "FAST_CICD_RETENTION_AUDIT_DAYS", validate: intValue(0, 3650),
		Description: "fast-cicd maintenance 清理早于该天数的审计事件；0 表示不清理。清理本身会留审计记录。",
	},
	{
		Key: KeyRetentionBuildLogDays, Group: "retention", Label: "构建日志保留天数", Type: "number",
		Default: "30", EnvVar: "FAST_CICD_RETENTION_BUILD_LOG_DAYS", validate: intValue(0, 3650),
		Description: "fast-cicd maintenance 清理早于该天数的 build_log；0 表示不清理。",
	},
	{
		Key: KeyRetentionApprovalDays, Group: "retention", Label: "已结束审批保留天数", Type: "number",
		Default: "0", EnvVar: "FAST_CICD_RETENTION_APPROVAL_DAYS", validate: intValue(0, 3650),
		Description: "fast-cicd maintenance 清理已结束（APPROVED/REJECTED/CANCELED/EXPIRED）且结束时间早于该天数的环境审批；0 表示不清理，PENDING 永不清理。",
	},
	{
		Key: KeyRetentionAutoDeployDays, Group: "retention", Label: "自动发布尝试保留天数", Type: "number",
		Default: "0", EnvVar: "FAST_CICD_RETENTION_AUTO_DEPLOY_DAYS", validate: intValue(0, 3650),
		Description: "fast-cicd maintenance 清理早于该天数的 auto_deploy_attempt 记录；0 表示不清理，不影响构建与部署历史。",
	},
}

var definitionIndex = func() map[string]Definition {
	out := make(map[string]Definition, len(Definitions))
	for _, def := range Definitions {
		out[def.Key] = def
	}
	return out
}()

// Service 读取与更新系统设置。
type Service struct {
	store Store
	enc   *crypto.Encryptor
	log   *slog.Logger

	// LookupEnv 便于测试注入；默认 os.Getenv。
	LookupEnv func(string) string
}

// New 构造设置服务。
func New(st Store, enc *crypto.Encryptor, log *slog.Logger) *Service {
	return &Service{store: st, enc: enc, log: log, LookupEnv: os.Getenv}
}

// Resolved 是一个 key 的最终取值。
type Resolved struct {
	Key     string
	Value   string
	Source  string
	Setting *model.SystemSetting
}

// Item 是 API 返回的单条设置（secret 不含 value）。
type Item struct {
	Key         string     `json:"key"`
	Label       string     `json:"label"`
	Type        string     `json:"type"`
	Secret      bool       `json:"secret"`
	Value       string     `json:"value,omitempty"`
	Configured  bool       `json:"configured"`
	Source      string     `json:"source"`
	Description string     `json:"description,omitempty"`
	UpdatedAt   *time.Time `json:"updated_at,omitempty"`
	Version     int        `json:"version,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// Group 是页面分区。
type Group struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Items []Item `json:"items"`
}

// View 是 GET /system/settings 的响应体。
type View struct {
	Groups    []Group `json:"groups"`
	MailReady bool    `json:"mail_ready"`
	AIReady   bool    `json:"ai_ready"`
}

var groupLabels = []struct {
	ID    string
	Label string
}{
	{"general", "通用"},
	{"security", "安全"},
	{"mail", "邮件"},
	{"ai", "AI"},
	{"runtime", "运行限制"},
	{"retention", "数据保留"},
}

func (s *Service) list(ctx context.Context) (map[string]model.SystemSetting, error) {
	rows, err := s.store.ListSystemSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]model.SystemSetting, len(rows))
	for _, row := range rows {
		out[row.Key] = row
	}
	return out, nil
}

func (s *Service) resolve(def Definition, rows map[string]model.SystemSetting) (Resolved, error) {
	if row, ok := rows[def.Key]; ok {
		value := row.Value
		if def.Secret {
			if s.enc == nil {
				return Resolved{Key: def.Key, Source: SourceDB, Setting: &row}, fmt.Errorf("设置 %s 需要加密器", def.Key)
			}
			plaintext, err := s.enc.Decrypt(row.Value, secretAADPrefix+def.Key)
			if err != nil {
				return Resolved{Key: def.Key, Source: SourceDB, Setting: &row}, fmt.Errorf("设置 %s 无法解密", def.Key)
			}
			value = string(plaintext)
		}
		return Resolved{Key: def.Key, Value: value, Source: SourceDB, Setting: &row}, nil
	}
	if def.EnvVar != "" && s.LookupEnv != nil {
		if raw := s.LookupEnv(def.EnvVar); strings.TrimSpace(raw) != "" {
			value := raw
			if !def.Secret && def.validate != nil {
				normalized, err := def.validate(raw)
				if err == nil {
					value = normalized
				}
			}
			return Resolved{Key: def.Key, Value: value, Source: SourceEnv}, nil
		}
	}
	return Resolved{Key: def.Key, Value: def.Default, Source: SourceDefault}, nil
}

func (s *Service) resolveKeys(ctx context.Context, keys ...string) (map[string]Resolved, error) {
	rows, err := s.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Resolved, len(keys))
	for _, key := range keys {
		def, ok := definitionIndex[key]
		if !ok {
			continue
		}
		resolved, err := s.resolve(def, rows)
		if err != nil {
			return nil, err
		}
		out[key] = resolved
	}
	return out, nil
}

// Snapshot 返回页面所需的非敏感视图；任何 secret 都不返回明文或密文。
func (s *Service) Snapshot(ctx context.Context) (View, error) {
	rows, err := s.list(ctx)
	if err != nil {
		return View{}, err
	}
	resolved := make(map[string]Resolved, len(Definitions))
	view := View{Groups: []Group{}}
	for _, group := range groupLabels {
		items := []Item{}
		for _, def := range Definitions {
			if def.Group != group.ID {
				continue
			}
			item := Item{
				Key: def.Key, Label: def.Label, Type: def.Type,
				Secret: def.Secret, Description: def.Description,
			}
			r, resolveErr := s.resolve(def, rows)
			if resolveErr != nil {
				if s.log != nil {
					s.log.Warn("system setting decrypt failed", "key", def.Key)
				}
				item.Source = SourceDB
				item.Error = "DECRYPT_FAILED"
				items = append(items, item)
				continue
			}
			resolved[def.Key] = r
			item.Configured = r.Value != ""
			item.Source = r.Source
			if !def.Secret {
				item.Value = r.Value
			}
			if r.Setting != nil {
				updated := r.Setting.UpdatedAt
				item.UpdatedAt = &updated
				item.Version = r.Setting.Version
			}
			items = append(items, item)
		}
		view.Groups = append(view.Groups, Group{ID: group.ID, Label: group.Label, Items: items})
	}
	if cfg, enabled, err := mailFromResolved(resolved); err == nil {
		view.MailReady = enabled && cfg.Host != "" && cfg.From != ""
	}
	if cfg, err := aiFromResolved(resolved); err == nil {
		view.AIReady = cfg.Enabled && cfg.Endpoint != "" && cfg.Model != ""
	}
	return view, nil
}

// PublicURL 返回当前 publicURL；空字符串表示按请求推导。
func (s *Service) PublicURL(ctx context.Context) (string, error) {
	resolved, err := s.resolveKeys(ctx, KeyPublicURL)
	if err != nil {
		return "", err
	}
	return resolved[KeyPublicURL].Value, nil
}

// MailConfig 返回当前 SMTP 设置；enabled=false 表示不发信（仍返回邀请链接）。
func (s *Service) MailConfig(ctx context.Context) (mail.Config, bool, error) {
	resolved, err := s.resolveKeys(ctx,
		KeyMailEnabled, KeyMailHost, KeyMailPort, KeyMailUsername,
		KeyMailPassword, KeyMailFrom, KeyMailTLS,
	)
	if err != nil {
		return mail.Config{}, false, err
	}
	return mailFromResolved(resolved)
}

func mailFromResolved(resolved map[string]Resolved) (mail.Config, bool, error) {
	enabled := resolved[KeyMailEnabled].Value == "true"
	cfg := mail.Config{
		Host:     resolved[KeyMailHost].Value,
		Username: resolved[KeyMailUsername].Value,
		Password: resolved[KeyMailPassword].Value,
		From:     resolved[KeyMailFrom].Value,
		TLS:      resolved[KeyMailTLS].Value == "true",
	}
	if port := resolved[KeyMailPort].Value; port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return cfg, false, errors.New("SMTP 端口设置非法")
		}
		cfg.Port = n
	}
	if !enabled || cfg.Host == "" || cfg.From == "" {
		return cfg, false, nil
	}
	return cfg, true, nil
}

// AIConfig 返回当前 AI 设置；Endpoint 为空表示使用内置规则 Provider。
func (s *Service) AIConfig(ctx context.Context) (ai.Config, error) {
	resolved, err := s.resolveKeys(ctx, KeyAIEnabled, KeyAIEndpoint, KeyAIModel, KeyAIAPIKey, KeyAITimeout)
	if err != nil {
		return ai.Config{}, err
	}
	return aiFromResolved(resolved)
}

func aiFromResolved(resolved map[string]Resolved) (ai.Config, error) {
	enabled := true
	if value, ok := resolved[KeyAIEnabled]; ok && value.Value != "" {
		enabled = value.Value == "true"
	}
	cfg := ai.Config{
		Enabled:  enabled,
		Endpoint: resolved[KeyAIEndpoint].Value,
		Model:    resolved[KeyAIModel].Value,
		APIKey:   resolved[KeyAIAPIKey].Value,
		Timeout:  20 * time.Second,
	}
	if raw := resolved[KeyAITimeout].Value; raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return cfg, errors.New("AI 超时设置非法")
		}
		cfg.Timeout = d
	}
	return cfg, nil
}

// Duration 返回运行限制设置；调用方应把错误视为回退到启动配置。
func (s *Service) Duration(ctx context.Context, key string) (time.Duration, error) {
	def, ok := definitionIndex[key]
	if !ok || def.Type != "duration" {
		return 0, fmt.Errorf("未知的时长设置 %s", key)
	}
	resolved, err := s.resolveKeys(ctx, key)
	if err != nil {
		return 0, err
	}
	d, err := time.ParseDuration(resolved[key].Value)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("设置 %s 不是合法时长", key)
	}
	return d, nil
}

// String 返回白名单 key 的当前字符串值；未知 key 返回错误。
func (s *Service) String(ctx context.Context, key string) (string, error) {
	if _, ok := definitionIndex[key]; !ok {
		return "", fmt.Errorf("未知的设置项 %s", key)
	}
	resolved, err := s.resolveKeys(ctx, key)
	if err != nil {
		return "", err
	}
	return resolved[key].Value, nil
}

// Int 返回整数设置；非数字或越界返回错误。
func (s *Service) Int(ctx context.Context, key string) (int, error) {
	raw, err := s.String(ctx, key)
	if err != nil {
		return 0, err
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(raw))
	if convErr != nil {
		return 0, fmt.Errorf("设置 %s 不是合法整数", key)
	}
	return n, nil
}

// ValidationError 表示用户输入不合法，API 映射为 400。
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// Update 应用部分更新。values 中 secret 的空字符串表示保留；clear 显式清除。
// 返回实际变更的 key 列表；调用方据此写审计（只记 key）。
func (s *Service) Update(ctx context.Context, values map[string]*string, clear []string, actor *uuid.UUID) ([]string, error) {
	changed := map[string]bool{}
	type pending struct {
		def  Definition
		item model.SystemSetting
	}
	updates := []pending{}

	for key, raw := range values {
		def, ok := definitionIndex[key]
		if !ok {
			return nil, &ValidationError{Message: "未知的设置项：" + key}
		}
		if raw == nil {
			continue
		}
		value := *raw
		if def.Secret {
			if value == "" {
				continue // 留空=保留已有 secret
			}
			normalized, err := def.validate(value)
			if err != nil {
				return nil, &ValidationError{Message: def.Label + " " + err.Error()}
			}
			encrypted, err := s.enc.Encrypt([]byte(normalized), secretAADPrefix+key)
			if err != nil {
				return nil, fmt.Errorf("加密设置 %s 失败", key)
			}
			updates = append(updates, pending{def: def, item: model.SystemSetting{Key: key, Value: encrypted, IsSecret: true, UpdatedBy: actor}})
			changed[key] = true
			continue
		}
		normalized, err := def.validate(value)
		if err != nil {
			return nil, &ValidationError{Message: def.Label + " " + err.Error()}
		}
		updates = append(updates, pending{def: def, item: model.SystemSetting{Key: key, Value: normalized, IsSecret: false, UpdatedBy: actor}})
		changed[key] = true
	}

	seenClear := map[string]bool{}
	for _, key := range clear {
		if seenClear[key] {
			continue
		}
		seenClear[key] = true
		if _, dup := values[key]; dup {
			return nil, &ValidationError{Message: "设置项不能同时修改和清除：" + key}
		}
		def, ok := definitionIndex[key]
		if !ok {
			return nil, &ValidationError{Message: "未知的设置项：" + key}
		}
		value := ""
		if def.Secret {
			encrypted, err := s.enc.Encrypt(nil, secretAADPrefix+key)
			if err != nil {
				return nil, fmt.Errorf("清除设置 %s 失败", key)
			}
			value = encrypted
		}
		updates = append(updates, pending{def: def, item: model.SystemSetting{Key: key, Value: value, IsSecret: def.Secret, UpdatedBy: actor}})
		changed[key] = true
	}

	for _, update := range updates {
		if _, err := s.store.UpsertSystemSetting(ctx, update.item); err != nil {
			return nil, fmt.Errorf("保存设置 %s 失败: %w", update.def.Key, err)
		}
	}
	out := make([]string, 0, len(changed))
	for key := range changed {
		out = append(out, key)
	}
	sort.Strings(out)
	return out, nil
}

// Keys 返回白名单 key（供文档或测试断言）。
func Keys() []string {
	out := make([]string, 0, len(Definitions))
	for _, def := range Definitions {
		out = append(out, def.Key)
	}
	return out
}
