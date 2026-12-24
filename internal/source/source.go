// SPDX-License-Identifier: Apache-2.0

// Package source 提供 GitHub / 自建 GitLab / SSH 路径三种只读源码接入。
package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"

	"github.com/fast-cicd/fast-cicd/internal/netguard"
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
	// CodeOutboundDenied 表示源码地址被出站白名单/地址策略拒绝（SSRF 防护）。
	CodeOutboundDenied = "OUTBOUND_DENIED"
)

// Error 是源码接入的可分类错误。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

// NewError 构造源码接入错误。
func NewError(code, message string) *Error { return &Error{Code: code, Message: message} }

// guardError 把 netguard 的可分类错误转换为源码错误码，保留面向用户的提示。
func guardError(err error) error {
	if e, ok := netguard.AsError(err); ok {
		return NewError(CodeOutboundDenied, e.Message)
	}
	return NewError(CodeOutboundDenied, "源码地址未通过出站校验")
}

// transportError 保留 netguard 的分类错误，其余按调用方给出的网络错误返回。
func transportError(err error, code, message string) error {
	if _, ok := netguard.AsError(err); ok {
		return guardError(err)
	}
	return NewError(code, message)
}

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
	// Validator 是控制面统一出站校验器；为空时按默认策略（仅公网 HTTPS 默认端口）。
	// 项目创建、校验、分支读取与构建快照都必须经过它，Runner 不直接访问源码地址。
	Validator *netguard.Validator
}

// guard 返回可用的出站校验器，避免调用方忘记注入时静默放开。
func (c Config) guard() *netguard.Validator {
	if c.Validator != nil {
		return c.Validator
	}
	return netguard.New(nil)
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

// DockerfileLister 是可选能力：列出仓库内全部 Dockerfile 相对路径（已排序）。
type DockerfileLister interface {
	ListDockerfiles(ctx context.Context, ref string) ([]string, error)
}

// TagLister 是可选能力：列出仓库标签，用于构建版本候选。
type TagLister interface {
	ListTags(ctx context.Context) ([]string, error)
}

// PullRequestGateProvider 是可选能力：读取 PR/MR 审批数并写入提交状态，用于 PR 审批门禁。
type PullRequestGateProvider interface {
	PullRequestApprovalCount(ctx context.Context, number int) (int, error)
	SetCommitStatus(ctx context.Context, sha, state, context, description, targetURL string) error
}

func isDockerfileName(name string) bool {
	return name == "Dockerfile" || strings.HasPrefix(name, "Dockerfile.") || strings.HasSuffix(name, ".Dockerfile")
}

// filterDockerfiles 过滤并去重仓库路径中的 Dockerfile，结果按路径排序。
func filterDockerfiles(paths []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, raw := range paths {
		p := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
		p = strings.TrimLeft(p, "/")
		p = strings.TrimPrefix(p, "./")
		if p == "" || strings.Contains(p, "..") {
			continue
		}
		parts := strings.Split(p, "/")
		skip := false
		for _, seg := range parts[:len(parts)-1] {
			if seg == ".git" || seg == "node_modules" || seg == "vendor" {
				skip = true
				break
			}
		}
		if skip || !isDockerfileName(parts[len(parts)-1]) {
			continue
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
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
