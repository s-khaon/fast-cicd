// SPDX-License-Identifier: Apache-2.0

// Package ai 是 AppSpec 补全用的可插拔 AI 网关。
//
// 安全边界：
//   - 默认使用无外网的规则 Provider（Mock），不配置 endpoint 时绝不会发起网络请求；
//   - 真实云端 Provider 只能通过配置注入 endpoint / model / API key；
//   - 发送给模型的内容只有事实与 AppSpec 骨架，绝不包含 kubeconfig、凭证或集群凭证；
//   - 模型只返回 JSON AppSpec，平台不执行模型生成的任何命令/YAML。
package ai

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

// 错误码。
const (
	CodeNotConfigured = "AI_NOT_CONFIGURED"
	CodeTimeout       = "AI_TIMEOUT"
	CodeInvalidOutput = "AI_INVALID_OUTPUT"
	CodeUnavailable   = "AI_UNAVAILABLE"
)

// Error 是可分类的 AI 网关错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// NewError 构造 AI 网关错误。
func NewError(code, message string) *Error { return &Error{Code: code, Message: message} }

// AsError 归一化错误。
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return NewError(CodeUnavailable, err.Error())
}

// Request 是发送给 AI 的最小上下文（不含任何凭证）。
type Request struct {
	Facts    appspec.Facts   `json:"facts"`
	Skeleton appspec.AppSpec `json:"skeleton"`
	Missing  []string        `json:"missing"`
}

// Response 是 AI 补全结果。
type Response struct {
	AppSpec  appspec.AppSpec `json:"app_spec"`
	Provider string          `json:"provider"`
	Model    string          `json:"model,omitempty"`
}

// Provider 是可插拔的 AI 补全实现。
type Provider interface {
	Name() string
	Model() string
	Complete(ctx context.Context, req Request) (Response, error)
}

// Config 是网关配置；APIKey 只来自环境/Secret 注入。
type Config struct {
	// Enabled 为 false 时明确关闭 AI 补全，即使配置了 endpoint/model 也不发起外部请求。
	Enabled  bool
	Endpoint string
	Model    string
	APIKey   string
	Timeout  time.Duration
	// HTTPClient 由控制面注入，用于统一应用出网代理；为空时使用直连客户端。
	HTTPClient *http.Client
}

// New 根据配置返回 Provider：未配置 endpoint 时使用确定性 Mock。
func New(cfg Config) Provider {
	if cfg.Endpoint == "" {
		return &MockProvider{}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 20 * time.Second
	}
	client := cfg.HTTPClient
	if client == nil {
		client = newHTTPClient(cfg.Timeout)
	}
	return &HTTPProvider{cfg: cfg, client: client}
}

// MissingFields 返回规则阶段置信度不足的必填字段。
func MissingFields(spec appspec.AppSpec, ev appspec.Evidence) []string {
	out := []string{}
	for _, path := range appspec.RequiredFields() {
		value, ok := valueAt(spec, path)
		meta, hasMeta := ev.Get(path)
		if !ok || value == "" || !hasMeta || meta.Confidence < appspec.MinConfidence {
			out = append(out, path)
		}
	}
	if spec.Ingress.Enabled && spec.Ingress.Host == "" {
		out = append(out, "ingress.host")
	}
	return out
}

func valueAt(spec appspec.AppSpec, path string) (string, bool) {
	v, ok := appspec.FlattenSpec(spec)[path]
	return v, ok
}
