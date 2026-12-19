// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"errors"
	"strings"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

// Classify 将构建失败归类为 M1 稳定错误码，并返回日志尾部。
func Classify(err error, tail []string, timedOut, canceled bool) (string, string) {
	detail := lastLines(tail, 50)
	if canceled {
		return model.ErrCanceled, detail
	}
	if timedOut {
		return model.ErrBuildTimeout, detail
	}
	text := strings.ToLower(strings.Join(tail, "\n"))
	switch {
	case strings.Contains(text, "no space left on device"), strings.Contains(text, "disk quota exceeded"):
		return model.ErrDiskFull, detail
	case strings.Contains(text, "dockerfile parse error"),
		strings.Contains(text, "failed to parse dockerfile"),
		strings.Contains(text, "unknown instruction"),
		strings.Contains(text, "dockerfile syntax"):
		return model.ErrDockerfileSyntax, detail
	case strings.Contains(text, "401 unauthorized"),
		strings.Contains(text, "unauthorized: authentication required"),
		strings.Contains(text, "authentication required"),
		strings.Contains(text, "denied: requested access to the resource is denied"):
		return model.ErrRegistryAuth, detail
	case strings.Contains(text, "quota exceeded"), strings.Contains(text, "quota has been exceeded"):
		return model.ErrRegistryQuota, detail
	case strings.Contains(text, "proxyconnect"),
		strings.Contains(text, "proxy connect"),
		strings.Contains(text, "proxy: connection refused"),
		strings.Contains(text, "proxy authentication required"):
		return model.ErrProxyUnreachable, detail
	case strings.Contains(text, "failed to resolve source metadata"),
		strings.Contains(text, "pull access denied"),
		strings.Contains(text, "failed to pull"),
		strings.Contains(text, "manifest unknown"),
		strings.Contains(text, "no such image"):
		return model.ErrBaseImagePull, detail
	}
	if err != nil {
		var codeErr *Error
		if errors.As(err, &codeErr) && codeErr.Code != "" {
			return codeErr.Code, detail
		}
	}
	return model.ErrBuildFailed, detail
}

// Error 携带稳定的构建错误码。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func lastLines(lines []string, n int) string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > 16000 {
		out = out[len(out)-16000:]
	}
	return out
}

// Redactor 对构建日志中的敏感值做掩码。
type Redactor struct {
	values []string
}

// NewRedactor 注册需要脱敏的值（构建 secret、registry 密码等）。
func NewRedactor(values ...string) *Redactor {
	r := &Redactor{}
	for _, v := range values {
		if len(v) >= 4 {
			r.values = append(r.values, v)
		}
	}
	return r
}

// Redact 替换敏感值。
func (r *Redactor) Redact(line string) string {
	for _, v := range r.values {
		line = strings.ReplaceAll(line, v, "***")
	}
	return line
}
