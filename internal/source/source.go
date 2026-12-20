// SPDX-License-Identifier: Apache-2.0

// Package source 提供 GitHub / 自建 GitLab / SSH 路径三种只读源码接入。
package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
)

// 错误码与 M1 验收保持一致。
const (
	CodeAuthFailed      = "SOURCE_AUTH_FAILED"
	CodeNoPermission    = "NO_PERMISSION"
	CodePathNotFound    = "PATH_NOT_FOUND"
	CodeUnreachable     = "SOURCE_UNREACHABLE"
	CodeHostKeyMismatch = "HOST_KEY_MISMATCH"
	CodeInvalidConfig   = "SOURCE_CONFIG_INVALID"
	CodeNotGitRepo      = "SOURCE_NOT_GIT"
)

// Error 是源码接入的可分类错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// NewError 构造源码接入错误。
func NewError(code, message string) *Error { return &Error{Code: code, Message: message} }

// AsError 将错误转换为 *Error。
func AsError(err error) *Error {
	if e, ok := err.(*Error); ok {
		return e
	}
	return NewError(CodeUnreachable, err.Error())
}

// Config 是一次源码访问所需的全部信息；Credential 为解密后的 JSON。
type Config struct {
	Kind       string
	Endpoint   string
	RepoRef    string
	Path       string
	Credential json.RawMessage
}

// Provider 是只读源码适配器。
type Provider interface {
	ListRefs(ctx context.Context) ([]string, error)
	ResolveRef(ctx context.Context, ref string) (string, error)
	DetectDockerfile(ctx context.Context, ref, dockerfilePath string) (bool, error)
	OpenSnapshot(ctx context.Context, commit string) (io.ReadCloser, error)
	Close() error
}

// FileReader 是可选能力：按 ref 读取单个小文件（用于探测 Dockerfile 的 EXPOSE）。
type FileReader interface {
	ReadFile(ctx context.Context, ref, filePath string) ([]byte, error)
}

// DefaultBranchProvider 是可选能力：读取仓库默认分支。
type DefaultBranchProvider interface {
	DefaultBranch(ctx context.Context) (string, error)
}

// New 根据来源类型构造适配器。
func New(cfg Config) (Provider, error) {
	switch cfg.Kind {
	case "github":
		return newGitHub(cfg)
	case "gitlab":
		return newGitLab(cfg)
	case "ssh_path":
		return newSSH(cfg)
	case "demo":
		return newDemo(cfg)
	default:
		return nil, NewError(CodeInvalidConfig, fmt.Sprintf("不支持的来源类型 %q", cfg.Kind))
	}
}

func trimEndpoint(endpoint, fallback string) string {
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		endpoint = fallback
	}
	return endpoint
}

// escapeRepoPath 转义仓库路径中的每一段，保留斜杠。
func escapeRepoPath(repo string) string {
	parts := strings.Split(strings.Trim(repo, "/"), "/")
	for i, part := range parts {
		parts[i] = escapeSegment(part)
	}
	return strings.Join(parts, "/")
}

func escapeSegment(s string) string {
	replacer := strings.NewReplacer(
		"%", "%25", "/", "%2F", " ", "%20", "?", "%3F", "#", "%23", "&", "%26",
	)
	return replacer.Replace(s)
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
