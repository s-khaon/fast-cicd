// SPDX-License-Identifier: Apache-2.0

// Package netproxy 解析控制面出网代理配置。
//
// 与 Runner 的构建/拉取代理完全独立：本包只服务控制面访问 GitHub/GitLab/AI/SMTP
// 等外部依赖，不读取容器外的构建网络设置。代理 URL 中的用户名/密码只用于连接，
// 不会写入日志或错误信息。
package netproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Config 是控制面出网代理配置，对应标准 HTTP_PROXY/HTTPS_PROXY/NO_PROXY。
type Config struct {
	HTTPProxy  string
	HTTPSProxy string
	NoProxy    string
}

// FromEnv 读取标准代理环境变量（大写优先，兼容小写）。
func FromEnv(getenv func(string) string) Config {
	pick := func(upper, lower string) string {
		if v := strings.TrimSpace(getenv(upper)); v != "" {
			return v
		}
		return strings.TrimSpace(getenv(lower))
	}
	return Config{
		HTTPProxy:  pick("HTTP_PROXY", "http_proxy"),
		HTTPSProxy: pick("HTTPS_PROXY", "https_proxy"),
		NoProxy:    pick("NO_PROXY", "no_proxy"),
	}
}

// Enabled 表示至少配置了一个代理。
func (c Config) Enabled() bool {
	return strings.TrimSpace(c.HTTPProxy) != "" || strings.TrimSpace(c.HTTPSProxy) != ""
}

// Validate 校验代理 URL；允许 http/https，禁止把代理指向元数据地址。
func (c Config) Validate() error {
	for name, raw := range map[string]string{"HTTP_PROXY": c.HTTPProxy, "HTTPS_PROXY": c.HTTPSProxy} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return fmt.Errorf("%s 不是合法代理 URL", name)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return fmt.Errorf("%s 只支持 http(s) 代理", name)
		}
		if u.Hostname() == "" {
			return fmt.Errorf("%s 缺少主机名", name)
		}
	}
	return nil
}

// ProxyFunc 返回 http.Transport.Proxy 兼容函数；未配置时返回 nil。
func (c Config) ProxyFunc() func(*http.Request) (*url.URL, error) {
	if !c.Enabled() {
		return nil
	}
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		target := req.URL.Host
		if target == "" {
			target = req.URL.Hostname()
		}
		if c.bypass(target) {
			return nil, nil
		}
		return c.proxyForScheme(req.URL.Scheme)
	}
}

// ForTarget 为任意 TCP 目标（例如 SMTP）选择代理；无代理时返回 nil。
func (c Config) ForTarget(addr string) (*url.URL, error) {
	if !c.Enabled() || c.bypass(addr) {
		return nil, nil
	}
	return c.proxyForScheme("https")
}

// ProxyEndpoints 返回已配置代理的 host:port，用于识别“拨号目标是代理本身”。
func (c Config) ProxyEndpoints() []string {
	out := []string{}
	for _, raw := range []string{c.HTTPProxy, c.HTTPSProxy} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		host := u.Hostname()
		port := u.Port()
		if port == "" {
			if u.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		out = append(out, net.JoinHostPort(host, port))
	}
	return out
}

// DialContext 通过 HTTP CONNECT 隧道连接 target；未配置代理时直接拨号。
// 仅支持 HTTP(S) 代理，不支持 SOCKS；调用方负责对目标地址做业务校验。
func (c Config) DialContext(ctx context.Context, network, target string) (net.Conn, error) {
	proxyURL, err := c.ForTarget(target)
	if err != nil || proxyURL == nil {
		if err != nil {
			return nil, err
		}
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, target)
	}
	return dialViaConnect(ctx, proxyURL, target)
}

func (c Config) proxyForScheme(scheme string) (*url.URL, error) {
	raw := c.HTTPSProxy
	if scheme == "http" && strings.TrimSpace(c.HTTPProxy) != "" {
		raw = c.HTTPProxy
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = strings.TrimSpace(c.HTTPProxy)
	}
	if raw == "" {
		return nil, nil
	}
	return url.Parse(raw)
}

func (c Config) bypass(target string) bool {
	host, port := splitTarget(target)
	if host == "" {
		return false
	}
	for _, entry := range strings.Split(c.NoProxy, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}
		if matched, _ := matchNoProxy(entry, host, port); matched {
			return true
		}
	}
	return false
}

func splitTarget(target string) (string, string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ""
	}
	if host, port, err := net.SplitHostPort(target); err == nil {
		return strings.ToLower(strings.Trim(host, "[]")), port
	}
	return strings.ToLower(strings.Trim(target, "[]")), ""
}

func matchNoProxy(entry, host, port string) (bool, error) {
	entryHost := entry
	entryPort := ""
	if strings.HasPrefix(entry, "[") {
		if h, p, err := net.SplitHostPort(entry); err == nil {
			entryHost, entryPort = strings.Trim(h, "[]"), p
		}
	} else if strings.Count(entry, ":") == 1 {
		if h, p, err := net.SplitHostPort(entry); err == nil {
			entryHost, entryPort = h, p
		}
	}
	if entryPort != "" && port != "" && entryPort != port {
		return false, nil
	}
	if strings.Contains(entryHost, "/") {
		if prefix, err := netip.ParsePrefix(entryHost); err == nil {
			if addr, err := netip.ParseAddr(host); err == nil {
				return prefix.Contains(addr.Unmap()), nil
			}
		}
		return false, nil
	}
	if addr, err := netip.ParseAddr(entryHost); err == nil {
		other, err := netip.ParseAddr(host)
		return err == nil && addr.Unmap() == other.Unmap(), nil
	}
	entryHost = strings.ToLower(strings.TrimSuffix(entryHost, "."))
	if entryHost == "" {
		return false, nil
	}
	if host == entryHost {
		return true, nil
	}
	if strings.HasPrefix(entryHost, ".") {
		return strings.HasSuffix(host, entryHost), nil
	}
	return strings.HasSuffix(host, "."+entryHost), nil
}

func dialViaConnect(ctx context.Context, proxyURL *url.URL, target string) (net.Conn, error) {
	proxyAddr := proxyURL.Host
	if proxyURL.Port() == "" {
		port := "80"
		if proxyURL.Scheme == "https" {
			port = "443"
		}
		proxyAddr = net.JoinHostPort(proxyURL.Hostname(), port)
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, errors.New("连接出网代理失败")
	}
	if proxyURL.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, errors.New("出网代理 TLS 握手失败")
		}
		conn = tlsConn
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if proxyURL.User != nil {
		password, _ := proxyURL.User.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.Username() + ":" + password))
		fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", cred)
	}
	b.WriteString("Proxy-Connection: keep-alive\r\n\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		_ = conn.Close()
		return nil, errors.New("出网代理隧道请求失败")
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, errors.New("出网代理响应非法")
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = conn.Close()
		return nil, fmt.Errorf("出网代理拒绝连接：HTTP %d", resp.StatusCode)
	}
	_ = conn.SetDeadline(time.Time{})
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
