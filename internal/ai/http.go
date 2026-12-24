// SPDX-License-Identifier: Apache-2.0

package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
)

const (
	maxAIResponseBytes = 1 << 20
	systemPrompt       = `你是 fast-cicd 的部署规格补全器。你只输出一个 JSON 对象，必须严格符合下面的 AppSpec v1 结构，字段名使用 snake_case：
{
  "schema_version": "v1",
  "app": {"name": "app-name"},
  "image": {"repository": "registry/app", "digest": "sha256:..."},
  "replicas": 1,
  "ports": [{"name": "http", "container_port": 8080, "service_port": 8080, "protocol": "TCP"}],
  "env": [{"name": "KEY", "value": "VALUE"}],
  "resources": {"requests": {"cpu": "100m", "memory": "128Mi"}, "limits": {"cpu": "500m", "memory": "512Mi"}},
  "probes": {
    "readiness": {"path": "/healthz", "port": 8080, "initial_delay_seconds": 5, "period_seconds": 10, "timeout_seconds": 2, "failure_threshold": 3},
    "liveness": {"path": "/healthz", "port": 8080, "initial_delay_seconds": 15, "period_seconds": 20, "timeout_seconds": 2, "failure_threshold": 3}
  },
  "ingress": {"enabled": false, "tls": false},
  "strategy": {"type": "RollingUpdate"}
}
规则：
1. 只允许输出 AppSpec 字段：schema_version, app, image, replicas, ports, env, resources, probes, ingress, strategy。
2. 禁止输出 securityContext、privileged、hostPath、hostNetwork、hostPort、volumes、runAsUser 等任何字段。
3. probes.readiness 与 probes.liveness 是扁平对象，直接写 path、port 与超时参数；不要使用 Kubernetes 的 httpGet、http_get、initialDelaySeconds 等命名。
4. 不要输出 YAML、kubectl 命令、解释文字或 Markdown 代码块。
5. 端口必须来自 Dockerfile EXPOSE 或仓库已有清单；镜像 digest 不得修改。
6. 无法确定的字段保持缺省，不要猜测敏感值（密码、token、密钥）。
7. 只做补全，不覆盖调用方已给出的高置信度字段。`
)

// HTTPProvider 调用 OpenAI 兼容的 /chat/completions 接口。
type HTTPProvider struct {
	cfg    Config
	client *http.Client
}

// Name 返回提供者名称（不包含任何密钥）。
func (p *HTTPProvider) Name() string { return "openai-compatible" }

// Model 返回配置的模型名。
func (p *HTTPProvider) Model() string { return p.cfg.Model }

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model          string        `json:"model"`
	Messages       []chatMessage `json:"messages"`
	Temperature    float64       `json:"temperature"`
	ResponseFormat struct {
		Type string `json:"type"`
	} `json:"response_format"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

// Complete 发起一次补全请求。请求体只包含事实与骨架，不含任何凭证。
func (p *HTTPProvider) Complete(ctx context.Context, req Request) (Response, error) {
	if p.cfg.Endpoint == "" || p.cfg.Model == "" {
		return Response{}, NewError(CodeNotConfigured, "AI 网关未配置 endpoint 或 model")
	}
	endpoint := strings.TrimRight(strings.TrimSpace(p.cfg.Endpoint), "/")
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		return Response{}, NewError(CodeNotConfigured, "AI endpoint 必须是 http(s) URL")
	}
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	userBody, err := json.Marshal(req)
	if err != nil {
		return Response{}, NewError(CodeInvalidOutput, "序列化 AI 请求失败")
	}
	payload := chatRequest{
		Model:       p.cfg.Model,
		Temperature: 0,
		Messages: []chatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: string(userBody)},
		},
	}
	payload.ResponseFormat.Type = "json_object"
	body, err := json.Marshal(payload)
	if err != nil {
		return Response{}, NewError(CodeInvalidOutput, "序列化 AI 请求失败")
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Response{}, NewError(CodeNotConfigured, "AI endpoint 非法")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if p.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.cfg.APIKey)
	}
	// OpenCode Go 网关要求每个对话携带 x-opencode-session，否则返回 400 MissingSessionID。
	if isOpenCodeGateway(endpoint) {
		httpReq.Header.Set("x-opencode-session", uuid.NewString())
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		if isTimeout(err) {
			return Response{}, NewError(CodeTimeout, "AI 服务超时")
		}
		return Response{}, NewError(CodeUnavailable, "AI 服务不可达")
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAIResponseBytes+1))
	if err != nil {
		return Response{}, NewError(CodeUnavailable, "读取 AI 响应失败")
	}
	if int64(len(raw)) > maxAIResponseBytes {
		return Response{}, NewError(CodeInvalidOutput, "AI 响应过大")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Response{}, NewError(CodeUnavailable, fmt.Sprintf("AI 服务返回 HTTP %d", resp.StatusCode))
	}

	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Response{}, NewError(CodeInvalidOutput, "AI 响应不是合法 JSON")
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return Response{}, NewError(CodeUnavailable, "AI 服务返回错误")
	}
	if len(parsed.Choices) == 0 {
		return Response{}, NewError(CodeInvalidOutput, "AI 响应缺少 choices")
	}
	content := normalizeAIAppSpecJSON(stripCodeFence(parsed.Choices[0].Message.Content))

	dec := json.NewDecoder(strings.NewReader(content))
	dec.DisallowUnknownFields()
	var spec appspec.AppSpec
	if err := dec.Decode(&spec); err != nil {
		return Response{}, NewError(CodeInvalidOutput, "AI 输出不是合法 AppSpec: "+err.Error())
	}
	if spec.SchemaVersion == "" {
		spec.SchemaVersion = appspec.SchemaVersion
	}
	return Response{AppSpec: spec, Provider: p.Name(), Model: p.cfg.Model}, nil
}

func isOpenCodeGateway(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

func stripCodeFence(content string) string {
	trimmed := strings.TrimSpace(content)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) >= 2 {
		lines = lines[1:]
	}
	if n := len(lines); n > 0 && strings.HasPrefix(strings.TrimSpace(lines[n-1]), "```") {
		lines = lines[:n-1]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
