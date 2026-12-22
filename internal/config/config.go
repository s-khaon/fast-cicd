// SPDX-License-Identifier: Apache-2.0

// Package config 从环境变量加载平台运行配置。
// 平台不依赖任何配置文件路径，所有配置均可由 Helm values 注入。
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netproxy"
)

const (
	defaultAddr            = ":8080"
	defaultSessionTTL      = 12 * time.Hour
	defaultShutdownTimeout = 15 * time.Second
	defaultBuildTimeout    = 40 * time.Minute
	defaultSnapshotLimit   = 200 << 20
	defaultRunnerLease     = 10 * time.Minute
	defaultAITimeout       = 20 * time.Second
	defaultPlanTTL         = 30 * time.Minute
	defaultDeployTimeout   = 5 * time.Minute
	defaultDeployPoll      = 2 * time.Second

	defaultSelfLiteNamespace  = "fast-cicd"
	defaultSelfLiteDeployment = "fast-cicd"
	defaultSelfLiteTimeout    = 20 * time.Minute
	// 留空表示从当前 control-plane 镜像推导；不绑定任何私有仓库。
	defaultSelfLiteRepository = ""
)

// Config 是控制面进程的完整配置。
type Config struct {
	Addr            string
	DatabaseURL     string
	MasterKey       []byte
	SessionSecret   []byte
	CookieSecure    bool
	SessionTTL      time.Duration
	LogLevel        slog.Level
	BootstrapEmail  string
	BootstrapSecret string
	ShutdownTimeout time.Duration
	RunnerToken     string
	BuildTimeout    time.Duration
	MaxSnapshotSize int64
	RunnerLease     time.Duration

	// AI 网关：未配置 Endpoint 时使用内置规则 Provider，不会发起外网请求。
	AIEndpoint string
	AIModel    string
	AIAPIKey   string
	AITimeout  time.Duration
	PlanTTL    time.Duration

	// M3 部署执行。
	DeployTimeout time.Duration
	DeployPoll    time.Duration
	DeployDryRun  bool

	// P1-lite 平台镜像自升级（只换 image，不改其他字段）。
	SelfLiteEnabled    bool
	SelfLiteNamespace  string
	SelfLiteDeployment string
	SelfLiteTimeout    time.Duration
	SelfLiteRepository string
	SelfLiteReadyzURL  string

	// 控制面出网代理（GitHub/GitLab/AI/SMTP）；与 Runner 构建代理完全独立。
	HTTPProxy  string
	HTTPSProxy string
	NoProxy    string

	// 成员邀请：PublicURL 用于生成邀请链接；SMTP 未配置时只返回链接。
	PublicURL    string
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
	SMTPTLS      bool
}

// envFirst 读取第一个非空环境变量，用于同时兼容大小写代理变量。
func envFirst(getenv func(string) string, keys ...string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// Load 读取并校验环境变量。getenv 便于测试注入。
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Addr:               strings.TrimSpace(getenv("FAST_CICD_ADDR")),
		DatabaseURL:        strings.TrimSpace(getenv("FAST_CICD_DATABASE_URL")),
		CookieSecure:       true,
		SessionTTL:         defaultSessionTTL,
		LogLevel:           slog.LevelInfo,
		BootstrapEmail:     strings.ToLower(strings.TrimSpace(getenv("FAST_CICD_BOOTSTRAP_EMAIL"))),
		BootstrapSecret:    getenv("FAST_CICD_BOOTSTRAP_PASSWORD"),
		ShutdownTimeout:    defaultShutdownTimeout,
		RunnerToken:        getenv("FAST_CICD_RUNNER_TOKEN"),
		BuildTimeout:       defaultBuildTimeout,
		MaxSnapshotSize:    defaultSnapshotLimit,
		RunnerLease:        defaultRunnerLease,
		AIEndpoint:         strings.TrimSpace(getenv("FAST_CICD_AI_ENDPOINT")),
		AIModel:            strings.TrimSpace(getenv("FAST_CICD_AI_MODEL")),
		AIAPIKey:           strings.TrimSpace(getenv("FAST_CICD_AI_API_KEY")),
		AITimeout:          defaultAITimeout,
		PlanTTL:            defaultPlanTTL,
		DeployTimeout:      defaultDeployTimeout,
		DeployPoll:         defaultDeployPoll,
		SelfLiteNamespace:  defaultSelfLiteNamespace,
		SelfLiteDeployment: defaultSelfLiteDeployment,
		SelfLiteTimeout:    defaultSelfLiteTimeout,
		SelfLiteRepository: defaultSelfLiteRepository,
		HTTPProxy:          envFirst(getenv, "HTTP_PROXY", "http_proxy"),
		HTTPSProxy:         envFirst(getenv, "HTTPS_PROXY", "https_proxy"),
		NoProxy:            envFirst(getenv, "NO_PROXY", "no_proxy"),
		PublicURL:          strings.TrimRight(strings.TrimSpace(getenv("FAST_CICD_PUBLIC_URL")), "/"),
		SMTPHost:           strings.TrimSpace(getenv("FAST_CICD_SMTP_HOST")),
		SMTPPort:           587,
		SMTPUsername:       strings.TrimSpace(getenv("FAST_CICD_SMTP_USERNAME")),
		SMTPPassword:       getenv("FAST_CICD_SMTP_PASSWORD"),
		SMTPFrom:           strings.TrimSpace(getenv("FAST_CICD_SMTP_FROM")),
		SMTPTLS:            true,
	}
	if raw := strings.TrimSpace(getenv("FAST_CICD_SELF_LITE_NAMESPACE")); raw != "" {
		cfg.SelfLiteNamespace = raw
	}
	if raw := strings.TrimSpace(getenv("FAST_CICD_SELF_LITE_DEPLOYMENT")); raw != "" {
		cfg.SelfLiteDeployment = raw
	}
	if raw := strings.TrimSpace(getenv("FAST_CICD_SELF_LITE_REPOSITORY")); raw != "" {
		cfg.SelfLiteRepository = raw
	}
	if raw := strings.TrimSpace(getenv("FAST_CICD_SELF_LITE_READYZ_URL")); raw != "" {
		cfg.SelfLiteReadyzURL = raw
	}
	if cfg.Addr == "" {
		cfg.Addr = defaultAddr
	}

	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("FAST_CICD_DATABASE_URL 未配置")
	}

	rawKey := strings.TrimSpace(getenv("FAST_CICD_MASTER_KEY"))
	if rawKey == "" {
		return Config{}, errors.New("FAST_CICD_MASTER_KEY 未配置：需要 base64 编码的 32 字节密钥")
	}
	key, err := base64.StdEncoding.DecodeString(rawKey)
	if err != nil {
		return Config{}, fmt.Errorf("FAST_CICD_MASTER_KEY 不是合法 base64: %w", err)
	}
	if len(key) != 32 {
		return Config{}, fmt.Errorf("FAST_CICD_MASTER_KEY 长度必须为 32 字节，实际 %d", len(key))
	}
	cfg.MasterKey = key

	secret := getenv("FAST_CICD_SESSION_SECRET")
	if len(secret) < 32 {
		return Config{}, errors.New("FAST_CICD_SESSION_SECRET 至少需要 32 个字符")
	}
	cfg.SessionSecret = []byte(secret)

	if v := strings.TrimSpace(getenv("FAST_CICD_COOKIE_SECURE")); v != "" {
		cfg.CookieSecure = v == "true" || v == "1"
	}

	if v := strings.TrimSpace(getenv("FAST_CICD_SESSION_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("FAST_CICD_SESSION_TTL 非法: %w", err)
		}
		if d < 5*time.Minute || d > 30*24*time.Hour {
			return Config{}, errors.New("FAST_CICD_SESSION_TTL 必须在 5m 到 720h 之间")
		}
		cfg.SessionTTL = d
	}

	if v := strings.TrimSpace(getenv("FAST_CICD_LOG_LEVEL")); v != "" {
		var lvl slog.Level
		if err := lvl.UnmarshalText([]byte(v)); err != nil {
			return Config{}, fmt.Errorf("FAST_CICD_LOG_LEVEL 非法: %w", err)
		}
		cfg.LogLevel = lvl
	}

	if (cfg.BootstrapEmail == "") != (cfg.BootstrapSecret == "") {
		return Config{}, errors.New("FAST_CICD_BOOTSTRAP_EMAIL 与 FAST_CICD_BOOTSTRAP_PASSWORD 必须同时配置")
	}
	if cfg.BootstrapSecret != "" && len(cfg.BootstrapSecret) < 12 {
		return Config{}, errors.New("FAST_CICD_BOOTSTRAP_PASSWORD 至少需要 12 个字符")
	}
	if cfg.BootstrapEmail != "" && !strings.Contains(cfg.BootstrapEmail, "@") {
		return Config{}, errors.New("FAST_CICD_BOOTSTRAP_EMAIL 不是合法邮箱")
	}

	if cfg.RunnerToken != "" && len(cfg.RunnerToken) < 24 {
		return Config{}, errors.New("FAST_CICD_RUNNER_TOKEN 至少需要 24 个字符")
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_BUILD_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > 4*time.Hour {
			return Config{}, errors.New("FAST_CICD_BUILD_TIMEOUT 必须在 1m 到 4h 之间")
		}
		cfg.BuildTimeout = d
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_MAX_SNAPSHOT_BYTES")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1<<20 || n > 2<<30 {
			return Config{}, errors.New("FAST_CICD_MAX_SNAPSHOT_BYTES 必须在 1MiB 到 2GiB 之间")
		}
		cfg.MaxSnapshotSize = n
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_RUNNER_LEASE")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Minute || d > time.Hour {
			return Config{}, errors.New("FAST_CICD_RUNNER_LEASE 必须在 1m 到 1h 之间")
		}
		cfg.RunnerLease = d
	}

	if cfg.AIEndpoint != "" {
		if !strings.HasPrefix(cfg.AIEndpoint, "http://") && !strings.HasPrefix(cfg.AIEndpoint, "https://") {
			return Config{}, errors.New("FAST_CICD_AI_ENDPOINT 必须是 http(s) URL")
		}
		if cfg.AIModel == "" {
			return Config{}, errors.New("配置 FAST_CICD_AI_ENDPOINT 时必须同时配置 FAST_CICD_AI_MODEL")
		}
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_AI_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Second || d > 2*time.Minute {
			return Config{}, errors.New("FAST_CICD_AI_TIMEOUT 必须在 5s 到 2m 之间")
		}
		cfg.AITimeout = d
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_PLAN_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Minute || d > 24*time.Hour {
			return Config{}, errors.New("FAST_CICD_PLAN_TTL 必须在 5m 到 24h 之间")
		}
		cfg.PlanTTL = d
	}

	if v := strings.TrimSpace(getenv("FAST_CICD_DEPLOY_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 30*time.Second || d > 15*time.Minute {
			return Config{}, errors.New("FAST_CICD_DEPLOY_TIMEOUT 必须在 30s 到 15m 之间")
		}
		cfg.DeployTimeout = d
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_DEPLOY_POLL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 500*time.Millisecond || d > 30*time.Second {
			return Config{}, errors.New("FAST_CICD_DEPLOY_POLL 必须在 500ms 到 30s 之间")
		}
		cfg.DeployPoll = d
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_DEPLOY_DRY_RUN")); v != "" {
		cfg.DeployDryRun = v == "true" || v == "1"
	}

	if v := strings.TrimSpace(getenv("FAST_CICD_SELF_LITE_ENABLED")); v != "" {
		cfg.SelfLiteEnabled = v == "true" || v == "1"
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_SELF_LITE_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Minute || d > 45*time.Minute {
			return Config{}, errors.New("FAST_CICD_SELF_LITE_TIMEOUT 必须在 5m 到 45m 之间（Job activeDeadline = timeout + 5m，上限 60m）")
		}
		cfg.SelfLiteTimeout = d
	}
	if cfg.PublicURL != "" {
		u, err := url.Parse(cfg.PublicURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return Config{}, errors.New("FAST_CICD_PUBLIC_URL 必须是 http(s) URL")
		}
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_SMTP_PORT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 65535 {
			return Config{}, errors.New("FAST_CICD_SMTP_PORT 必须是 1-65535 的整数")
		}
		cfg.SMTPPort = n
	}
	if v := strings.TrimSpace(getenv("FAST_CICD_SMTP_TLS")); v != "" {
		cfg.SMTPTLS = v == "true" || v == "1"
	}
	if cfg.SMTPHost != "" && cfg.SMTPFrom == "" {
		return Config{}, errors.New("配置 FAST_CICD_SMTP_HOST 时必须同时配置 FAST_CICD_SMTP_FROM")
	}
	if cfg.SMTPFrom != "" && !strings.Contains(cfg.SMTPFrom, "@") {
		return Config{}, errors.New("FAST_CICD_SMTP_FROM 不是合法邮箱")
	}
	if (cfg.SMTPUsername == "") != (cfg.SMTPPassword == "") {
		return Config{}, errors.New("FAST_CICD_SMTP_USERNAME 与 FAST_CICD_SMTP_PASSWORD 必须同时配置")
	}

	proxyCfg := netproxy.Config{HTTPProxy: cfg.HTTPProxy, HTTPSProxy: cfg.HTTPSProxy, NoProxy: cfg.NoProxy}
	if err := proxyCfg.Validate(); err != nil {
		return Config{}, err
	}

	if cfg.SelfLiteEnabled {
		if err := validateSelfLiteRepository(cfg.SelfLiteRepository); err != nil {
			return Config{}, err
		}
		if !validDNSLabel(cfg.SelfLiteNamespace) {
			return Config{}, errors.New("FAST_CICD_SELF_LITE_NAMESPACE 不是合法 namespace")
		}
		if !validDNSLabel(cfg.SelfLiteDeployment) {
			return Config{}, errors.New("FAST_CICD_SELF_LITE_DEPLOYMENT 不是合法 Deployment 名")
		}
		if cfg.SelfLiteReadyzURL != "" {
			u, err := url.Parse(cfg.SelfLiteReadyzURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return Config{}, errors.New("FAST_CICD_SELF_LITE_READYZ_URL 必须是 http(s) URL")
			}
		}
	}

	return cfg, nil
}

// validateSelfLiteRepository 只接受不带 scheme、tag 的镜像仓库前缀。
func validateSelfLiteRepository(repo string) error {
	if repo == "" {
		// 空值合法：运行时从当前 control-plane 镜像推导。
		return nil
	}
	if strings.ContainsAny(repo, " \t\r\n") || strings.Contains(repo, "://") || strings.Contains(repo, "@") {
		return errors.New("FAST_CICD_SELF_LITE_REPOSITORY 必须是纯仓库前缀（不含 scheme/@）")
	}
	parts := strings.Split(repo, "/")
	last := parts[len(parts)-1]
	if strings.Contains(last, ":") {
		return errors.New("FAST_CICD_SELF_LITE_REPOSITORY 不能包含 tag")
	}
	return nil
}

func validDNSLabel(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
		if !ok {
			return false
		}
		if r == '-' && (i == 0 || i == len(s)-1) {
			return false
		}
	}
	return true
}

// LoadFromEnv 是 Load(os.Getenv) 的便捷封装。
func LoadFromEnv() (Config, error) {
	return Load(os.Getenv)
}
