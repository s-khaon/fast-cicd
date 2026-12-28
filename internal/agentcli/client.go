// SPDX-License-Identifier: Apache-2.0

package agentcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CodedError 表示带稳定错误码与退出码的 CLI 错误。
type CodedError struct {
	ExitCode            int
	Code                string
	Message             string
	Details             []string
	Action              string
	RequiredPermissions []string
	RequestID           string
	Status              int
}

func (e *CodedError) Error() string { return e.Message }

// apiResponse 是一次 HTTP 调用的原始响应。
type apiResponse struct {
	Status        int
	Header        http.Header
	Body          []byte
	RequestID     string
	ServerVersion string
}

// Client 封装 Agent API 调用、错误映射与重试。
type Client struct {
	baseURL        string
	serverLabel    string
	token          string
	httpClient     *http.Client
	requestTimeout time.Duration
	overallTimeout time.Duration
	stderr         io.Writer
	quiet          bool
}

func newClient(cfg Config, stderr io.Writer) *Client {
	return &Client{
		baseURL:        strings.TrimRight(cfg.Server, "/") + "/api/v1",
		serverLabel:    cfg.Server,
		token:          cfg.Token,
		httpClient:     &http.Client{},
		requestTimeout: cfg.RequestTimeout,
		overallTimeout: cfg.Timeout,
		stderr:         stderr,
		quiet:          cfg.Quiet,
	}
}

// do 发送请求；GET 与带幂等键的写请求在网络错误及 429/502/503/504 时会自动重试。
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, headers map[string]string, stream bool) (*apiResponse, error) {
	var payload []byte
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, &CodedError{ExitCode: 2, Code: "USAGE", Message: "无法序列化请求体: " + err.Error()}
		}
		payload = raw
	} else if method == http.MethodPost || method == http.MethodPatch || method == http.MethodPut {
		payload = []byte("{}")
	}
	rawURL := c.baseURL + path
	if len(query) > 0 {
		rawURL += "?" + query.Encode()
	}
	retryable := method == http.MethodGet
	if !retryable {
		for k := range headers {
			if strings.EqualFold(k, "Idempotency-Key") {
				retryable = true
			}
		}
	}
	const maxAttempts = 3
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		reqCtx := ctx
		var cancel context.CancelFunc
		if !stream && c.requestTimeout > 0 {
			reqCtx, cancel = context.WithTimeout(ctx, c.requestTimeout)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, rawURL, bytes.NewReader(payload))
		if err != nil {
			if cancel != nil {
				cancel()
			}
			return nil, &CodedError{ExitCode: 2, Code: "USAGE", Message: "无效的请求地址"}
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/json")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			if v != "" {
				req.Header.Set(k, v)
			}
		}
		resp, err := c.httpClient.Do(req)
		if err != nil {
			if cancel != nil {
				cancel()
			}
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			if attempt < maxAttempts && retryable {
				c.warnRetry(attempt, err)
				if !sleepCtx(ctx, time.Duration(attempt)*200*time.Millisecond) {
					break
				}
				continue
			}
			break
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if cancel != nil {
			cancel()
		}
		if readErr != nil {
			lastErr = readErr
			if attempt < maxAttempts && retryable {
				c.warnRetry(attempt, readErr)
				continue
			}
			break
		}
		ar := &apiResponse{
			Status:        resp.StatusCode,
			Header:        resp.Header,
			Body:          raw,
			RequestID:     resp.Header.Get("X-Request-Id"),
			ServerVersion: resp.Header.Get("X-Server-Version"),
		}
		if (resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504) && attempt < maxAttempts && retryable {
			lastErr = fmt.Errorf("服务端返回 %d", resp.StatusCode)
			c.warnRetry(attempt, lastErr)
			if !sleepCtx(ctx, time.Duration(attempt)*200*time.Millisecond) {
				break
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return ar, nil
		}
		return nil, apiErrorFromResponse(ar)
	}
	if ctx.Err() == context.DeadlineExceeded {
		return nil, &CodedError{ExitCode: 9, Code: "TIMEOUT", Message: "请求超时"}
	}
	if errors.Is(lastErr, context.DeadlineExceeded) {
		return nil, &CodedError{ExitCode: 9, Code: "TIMEOUT", Message: "请求超时"}
	}
	msg := "无法连接服务端"
	if lastErr != nil {
		msg = "无法连接服务端: " + sanitizeError(lastErr.Error(), c.token)
	}
	return nil, &CodedError{ExitCode: 9, Code: "NETWORK_ERROR", Message: msg}
}

func (c *Client) warnRetry(attempt int, err error) {
	if c.quiet {
		return
	}
	fmt.Fprintf(c.stderr, "请求失败，正在重试（%d/2）: %s\n", attempt, sanitizeError(err.Error(), c.token))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func sanitizeError(msg, token string) string {
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "[REDACTED]")
	}
	return msg
}

func apiErrorFromResponse(ar *apiResponse) *CodedError {
	ce := &CodedError{
		ExitCode:  exitCodeForStatus(ar.Status),
		Code:      "HTTP_" + http.StatusText(ar.Status),
		Message:   fmt.Sprintf("服务端返回 HTTP %d", ar.Status),
		RequestID: ar.RequestID,
		Status:    ar.Status,
	}
	var env struct {
		Error struct {
			Code                string   `json:"code"`
			Message             string   `json:"message"`
			Details             []string `json:"details"`
			Action              string   `json:"action"`
			RequiredPermissions []string `json:"required_permissions"`
			RequestID           string   `json:"request_id"`
		} `json:"error"`
	}
	if err := json.Unmarshal(ar.Body, &env); err == nil && env.Error.Code != "" {
		ce.Code = env.Error.Code
		ce.Message = env.Error.Message
		ce.Details = env.Error.Details
		ce.Action = env.Error.Action
		ce.RequiredPermissions = env.Error.RequiredPermissions
		if env.Error.RequestID != "" {
			ce.RequestID = env.Error.RequestID
		}
	} else if len(ar.Body) > 0 && len(ar.Body) < 300 {
		if msg := strings.TrimSpace(string(ar.Body)); msg != "" {
			ce.Message = fmt.Sprintf("服务端返回 HTTP %d: %s", ar.Status, msg)
		}
	}
	return ce
}

func exitCodeForStatus(status int) int {
	switch {
	case status == http.StatusUnauthorized:
		return 3
	case status == http.StatusForbidden:
		return 4
	case status == http.StatusNotFound:
		return 5
	case status == http.StatusConflict || status == http.StatusGone:
		return 6
	case status == http.StatusTooManyRequests:
		return 8
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity ||
		status == http.StatusMethodNotAllowed || status == http.StatusUnsupportedMediaType ||
		status == http.StatusRequestEntityTooLarge:
		return 7
	case status >= 500:
		return 9
	default:
		return 1
	}
}

// decodeJSON 将 2xx 响应体解析为 JSON 值。
func decodeJSONBody(body []byte) (any, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return map[string]any{}, nil
	}
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, err
	}
	return v, nil
}

// sseEvent 表示解析后的单个 SSE 事件。
type sseEvent struct {
	Event string
	Data  string
	ID    string
}

// readSSE 逐事件读取 SSE 流。
func readSSE(r io.Reader, fn func(sseEvent) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	var ev sseEvent
	has := false
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if has {
				if err := fn(ev); err != nil {
					return err
				}
				ev = sseEvent{}
				has = false
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			field, value = line, ""
		} else {
			value = strings.TrimPrefix(value, " ")
		}
		has = true
		switch field {
		case "event":
			ev.Event = value
		case "data":
			if ev.Data == "" {
				ev.Data = value
			} else {
				ev.Data += "\n" + value
			}
		case "id":
			ev.ID = value
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if has {
		return fn(ev)
	}
	return nil
}
