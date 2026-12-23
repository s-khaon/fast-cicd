// SPDX-License-Identifier: Apache-2.0

// Package notify 负责把构建/发布结果推送到飞书群与钉钉群的 webhook。
// 邮件走 mail 包，本包只处理 webhook 渠道。
//
// 设计约束：只使用渠道配置里的完整 URL 发一次 POST，不跟随任意用户输入做重定向；
// 加签密钥只在内存中使用，不写入日志。
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 渠道类型（与 model.NotifyKind* 保持一致）。
const (
	KindFeishu   = "feishu"
	KindDingTalk = "dingtalk"
)

// 错误码。
const (
	CodeInvalidChannel = "NOTIFY_CHANNEL_INVALID"
	CodeSendFailed     = "NOTIFY_SEND_FAILED"
)

// Error 是可分类的发送错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func sendError(message string) *Error {
	return &Error{Code: CodeSendFailed, Message: message}
}

// Message 是一条通知内容。
type Message struct {
	Title string
	Lines []string
	URL   string
}

// Text 生成渠道的纯文本正文。
func (m Message) Text() string {
	parts := []string{}
	if strings.TrimSpace(m.Title) != "" {
		parts = append(parts, m.Title)
	}
	for _, line := range m.Lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts = append(parts, line)
	}
	if strings.TrimSpace(m.URL) != "" {
		parts = append(parts, "查看详情："+m.URL)
	}
	return strings.Join(parts, "\n")
}

// Sender 发送一条 webhook 通知。
type Sender interface {
	Send(ctx context.Context, kind, target, secret string, msg Message) error
}

// WebhookSender 是飞书/钉钉 webhook 实现。
type WebhookSender struct {
	client *http.Client
}

// NewWebhookSender 用给定 HTTP 客户端构造发送器；client 为空时使用 10 秒超时的默认客户端。
func NewWebhookSender(client *http.Client) *WebhookSender {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &WebhookSender{client: client}
}

// Send 按渠道类型发送。
func (s *WebhookSender) Send(ctx context.Context, kind, target, secret string, msg Message) error {
	endpoint, err := validateWebhookURL(target)
	if err != nil {
		return err
	}
	switch kind {
	case KindFeishu:
		return s.sendFeishu(ctx, endpoint, secret, msg)
	case KindDingTalk:
		return s.sendDingTalk(ctx, endpoint, secret, msg)
	default:
		return &Error{Code: CodeInvalidChannel, Message: "不支持的通知渠道：" + kind}
	}
}

// validateWebhookURL 只接受 http/https 且必须带主机名。
func validateWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "", &Error{Code: CodeInvalidChannel, Message: "webhook 地址不是合法 URL"}
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return "", &Error{Code: CodeInvalidChannel, Message: "webhook 地址必须是 http 或 https"}
	}
	return parsed.String(), nil
}

// sign 计算 HMAC-SHA256 并 base64 编码（飞书与钉钉的加签算法一致）。
func sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

type feishuBody struct {
	Timestamp string         `json:"timestamp,omitempty"`
	Sign      string         `json:"sign,omitempty"`
	MsgType   string         `json:"msg_type"`
	Content   map[string]any `json:"content"`
}

func (s *WebhookSender) sendFeishu(ctx context.Context, endpoint, secret string, msg Message) error {
	body := feishuBody{
		MsgType: "text",
		Content: map[string]any{"text": msg.Text()},
	}
	if secret != "" {
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		body.Timestamp = ts
		body.Sign = sign(secret, ts+"\n"+secret)
	}
	return s.post(ctx, endpoint, body, func(raw []byte) error {
		var resp struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return sendError("飞书返回内容无法解析")
		}
		if resp.Code != 0 {
			return sendError(fmt.Sprintf("飞书返回错误 code=%d %s", resp.Code, resp.Msg))
		}
		return nil
	})
}

type dingTalkBody struct {
	MsgType  string            `json:"msgtype"`
	Markdown map[string]string `json:"markdown"`
}

func (s *WebhookSender) sendDingTalk(ctx context.Context, endpoint, secret string, msg Message) error {
	if secret != "" {
		ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
		// 钉钉要求 sign 先 URL 编码再拼到查询参数上。
		value := url.QueryEscape(sign(secret, ts+"\n"+secret))
		sep := "&"
		if !strings.Contains(endpoint, "?") {
			sep = "?"
		}
		endpoint = endpoint + sep + "timestamp=" + ts + "&sign=" + value
	}
	body := dingTalkBody{
		MsgType:  "markdown",
		Markdown: map[string]string{"title": nonEmpty(msg.Title, "fast-cicd 通知"), "text": msg.Text()},
	}
	return s.post(ctx, endpoint, body, func(raw []byte) error {
		var resp struct {
			ErrCode int    `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
		}
		if err := json.Unmarshal(raw, &resp); err != nil {
			return sendError("钉钉返回内容无法解析")
		}
		if resp.ErrCode != 0 {
			return sendError(fmt.Sprintf("钉钉返回错误 errcode=%d %s", resp.ErrCode, resp.ErrMsg))
		}
		return nil
	})
}

// post 发送 JSON 并交给 check 判定业务结果；响应体读取上限 8KiB，避免异常大响应拖垮进程。
func (s *WebhookSender) post(ctx context.Context, endpoint string, body any, check func([]byte) error) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return sendError("通知内容序列化失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return sendError("构造通知请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return sendError("请求 webhook 失败：" + err.Error())
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return sendError(fmt.Sprintf("webhook 返回 HTTP %d", resp.StatusCode))
	}
	return check(raw)
}

func nonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
