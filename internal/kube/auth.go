// SPDX-License-Identifier: Apache-2.0

// Package kube 负责 K3s 接入：解析 kubeconfig / SA token，并执行 namespace 级权限自检。
package kube

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// 认证方式。
const (
	AuthKubeconfig = "kubeconfig"
	AuthSAToken    = "sa_token"
)

// AuthPayload 是加密存储的集群凭证明文结构。
type AuthPayload struct {
	AuthType   string `json:"auth_type"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	APIServer  string `json:"api_server,omitempty"`
	Token      string `json:"token,omitempty"`
	CAPEM      string `json:"ca_cert_pem,omitempty"`
}

// Error 是带稳定错误码的自检错误。
type Error struct {
	Code    string
	Message string
	Details []string
}

func (e *Error) Error() string { return e.Message }

// NewError 构造自检错误。
func NewError(code, message string, details ...string) *Error {
	return &Error{Code: code, Message: message, Details: details}
}

// ParseAuthPayload 解析并校验凭证明文。
func ParseAuthPayload(raw []byte) (AuthPayload, error) {
	var p AuthPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return AuthPayload{}, NewError("INVALID_AUTH_PAYLOAD", "凭证内容不是合法 JSON")
	}
	p.AuthType = strings.TrimSpace(p.AuthType)
	switch p.AuthType {
	case AuthKubeconfig:
		if strings.TrimSpace(p.Kubeconfig) == "" {
			return AuthPayload{}, NewError("INVALID_AUTH_PAYLOAD", "kubeconfig 不能为空")
		}
	case AuthSAToken:
		if strings.TrimSpace(p.Token) == "" {
			return AuthPayload{}, NewError("INVALID_AUTH_PAYLOAD", "ServiceAccount token 不能为空")
		}
		if strings.TrimSpace(p.APIServer) == "" {
			return AuthPayload{}, NewError("INVALID_AUTH_PAYLOAD", "SA token 方式必须提供 api_server")
		}
	default:
		return AuthPayload{}, NewError("INVALID_AUTH_PAYLOAD", "auth_type 必须是 kubeconfig 或 sa_token")
	}
	return p, nil
}

// ServerURL 返回凭证指向的 API Server 地址。
func (p AuthPayload) ServerURL() (string, error) {
	if p.AuthType == AuthKubeconfig {
		cfg, err := parseKubeconfig([]byte(p.Kubeconfig))
		if err != nil {
			return "", err
		}
		return cfg.Host, nil
	}
	server := strings.TrimSpace(p.APIServer)
	if err := validateHTTPS(server); err != nil {
		return "", err
	}
	return server, nil
}

// RestConfig 构造用于权限自检的 rest.Config。
func (p AuthPayload) RestConfig() (*rest.Config, error) {
	var cfg *rest.Config
	if p.AuthType == AuthKubeconfig {
		c, err := parseKubeconfig([]byte(p.Kubeconfig))
		if err != nil {
			return nil, err
		}
		cfg = c
	} else {
		server := strings.TrimSpace(p.APIServer)
		if err := validateHTTPS(server); err != nil {
			return nil, err
		}
		cfg = &rest.Config{Host: server, BearerToken: strings.TrimSpace(p.Token)}
		if ca := strings.TrimSpace(p.CAPEM); ca != "" {
			if block, _ := pem.Decode([]byte(ca)); block == nil || block.Type != "CERTIFICATE" {
				return nil, NewError("INVALID_AUTH_PAYLOAD", "ca_cert_pem 不是合法 PEM 证书")
			}
			cfg.TLSClientConfig.CAData = []byte(ca)
		}
	}
	if err := applyServerOverrides(cfg, os.Getenv(envKubeServerOverrides)); err != nil {
		return nil, err
	}
	cfg.Timeout = 15 * time.Second
	cfg.UserAgent = "fast-cicd-permission-probe"
	// 自检需要连续发起约 35 次 SSAR，提高客户端限速避免探针被人为拖慢。
	cfg.QPS = 50
	cfg.Burst = 100
	// 固定 JSON 协商，避免依赖 protobuf 编解码，便于审计请求体。
	cfg.ContentType = "application/json"
	cfg.AcceptContentTypes = "application/json"
	return cfg, nil
}

// NewClientset 基于凭证构造 clientset。
func (p AuthPayload) NewClientset() (kubernetes.Interface, error) {
	cfg, err := p.RestConfig()
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, NewError("API_UNREACHABLE", "无法初始化 Kubernetes 客户端", err.Error())
	}
	return cs, nil
}

func parseKubeconfig(raw []byte) (*rest.Config, error) {
	apiCfg, err := clientcmd.Load(raw)
	if err != nil {
		return nil, NewError("KUBECONFIG_PARSE_ERROR", "kubeconfig 解析失败", err.Error())
	}
	if apiCfg.CurrentContext == "" {
		return nil, NewError("KUBECONFIG_PARSE_ERROR", "kubeconfig 缺少 current-context")
	}
	ctx, ok := apiCfg.Contexts[apiCfg.CurrentContext]
	if !ok {
		return nil, NewError("KUBECONFIG_PARSE_ERROR", "current-context 引用的上下文不存在")
	}
	cluster, ok := apiCfg.Clusters[ctx.Cluster]
	if !ok || cluster == nil {
		return nil, NewError("KUBECONFIG_PARSE_ERROR", "上下文引用的 cluster 不存在")
	}
	authInfo, ok := apiCfg.AuthInfos[ctx.AuthInfo]
	if !ok || authInfo == nil {
		return nil, NewError("KUBECONFIG_PARSE_ERROR", "上下文引用的 user 不存在")
	}

	if err := validateHTTPS(cluster.Server); err != nil {
		return nil, err
	}
	if cluster.InsecureSkipTLSVerify {
		return nil, NewError("TLS_INSECURE_REJECTED", "拒绝 insecure-skip-tls-verify，请提供集群 CA 证书")
	}
	if cluster.CertificateAuthority != "" && len(cluster.CertificateAuthorityData) == 0 {
		return nil, NewError("FILE_REFERENCE_REJECTED", "拒绝 kubeconfig 中的本地文件路径，请使用 certificate-authority-data")
	}
	if authInfo.Exec != nil {
		return nil, NewError("EXEC_AUTH_REJECTED", "拒绝 kubeconfig 的 exec 认证插件：平台不允许执行外部命令")
	}
	if authInfo.TokenFile != "" {
		return nil, NewError("FILE_REFERENCE_REJECTED", "拒绝 tokenFile：平台不允许读取容器内文件路径")
	}
	if authInfo.ClientCertificate != "" && len(authInfo.ClientCertificateData) == 0 {
		return nil, NewError("FILE_REFERENCE_REJECTED", "拒绝客户端证书文件路径，请使用 client-certificate-data")
	}
	if authInfo.ClientKey != "" && len(authInfo.ClientKeyData) == 0 {
		return nil, NewError("FILE_REFERENCE_REJECTED", "拒绝客户端私钥文件路径，请使用 client-key-data")
	}
	if authInfo.AuthProvider != nil {
		return nil, NewError("EXEC_AUTH_REJECTED", "拒绝 auth-provider 认证插件")
	}

	cfg, err := clientcmd.NewNonInteractiveClientConfig(*apiCfg, apiCfg.CurrentContext, &clientcmd.ConfigOverrides{}, nil).ClientConfig()
	if err != nil {
		return nil, NewError("KUBECONFIG_PARSE_ERROR", "kubeconfig 无法生成客户端配置", err.Error())
	}
	return cfg, nil
}

const envKubeServerOverrides = "FAST_CICD_KUBE_SERVER_OVERRIDES"

// ServerOverride 描述一条当前进程生效的 API Server 地址覆盖。
type ServerOverride struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// ConfiguredServerOverrides 解析并校验当前进程配置的 API Server 覆盖列表。
func ConfiguredServerOverrides() ([]ServerOverride, error) {
	return parseServerOverrides(os.Getenv(envKubeServerOverrides))
}

// EffectiveServerURL 返回当前进程实际连接使用的 API Server 地址。
func EffectiveServerURL(server string) (string, error) {
	cfg := &rest.Config{Host: server}
	if err := applyServerOverrides(cfg, os.Getenv(envKubeServerOverrides)); err != nil {
		return "", err
	}
	return cfg.Host, nil
}

// applyServerOverrides 仅在当前进程内替换连接使用的 API Server 主机名，不改写存储的凭证地址。
func applyServerOverrides(cfg *rest.Config, raw string) error {
	overrides, err := parseServerOverrides(raw)
	if err != nil {
		return err
	}
	if len(overrides) == 0 {
		return nil
	}
	current, err := url.Parse(cfg.Host)
	if err != nil || current.Host == "" {
		return NewError("INVALID_SERVER_OVERRIDE", "当前 API Server 地址无法解析，不能应用连接覆盖")
	}
	for _, override := range overrides {
		if !strings.EqualFold(current.Host, override.From) {
			continue
		}
		toURL, err := url.Parse(override.To)
		if err != nil {
			return NewError("INVALID_SERVER_OVERRIDE", "FAST_CICD_KUBE_SERVER_OVERRIDES 目标地址无法解析")
		}
		current.Scheme = toURL.Scheme
		current.Host = toURL.Host
		cfg.Host = current.String()
		return nil
	}
	return nil
}

func parseServerOverrides(raw string) ([]ServerOverride, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var overrides []ServerOverride
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		fromRaw, toRaw, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, NewError("INVALID_SERVER_OVERRIDE", "FAST_CICD_KUBE_SERVER_OVERRIDES 格式应为 from=to，例如 198.51.100.10:6443=k3s-api.example.com:6443")
		}
		fromURL, err := parseServerEndpoint(fromRaw)
		if err != nil {
			return nil, err
		}
		toURL, err := parseServerEndpoint(toRaw)
		if err != nil {
			return nil, err
		}
		overrides = append(overrides, ServerOverride{From: fromURL.Host, To: toURL.String()})
	}
	return overrides, nil
}

func parseServerEndpoint(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	if err := validateHTTPS(raw); err != nil {
		return nil, NewError("INVALID_SERVER_OVERRIDE", "FAST_CICD_KUBE_SERVER_OVERRIDES 只能配置合法的 HTTPS 地址")
	}
	return url.Parse(raw)
}

func validateHTTPS(server string) error {
	u, err := url.Parse(strings.TrimSpace(server))
	if err != nil || u.Host == "" {
		return NewError("INVALID_AUTH_PAYLOAD", "api_server 不是合法 URL")
	}
	if u.Scheme != "https" {
		return NewError("CLEARTEXT_REJECTED", "拒绝非 HTTPS 的 API Server 地址")
	}
	return nil
}

// AsError 将任意错误转换为 *Error。
func AsError(err error) *Error {
	var probeErr *Error
	if errors.As(err, &probeErr) {
		return probeErr
	}
	return NewError("KUBE_ERROR", fmt.Sprintf("集群访问失败: %v", err))
}
