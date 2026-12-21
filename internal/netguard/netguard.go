// SPDX-License-Identifier: Apache-2.0

// Package netguard 统一校验控制面发起的出站连接，避免凭证探测被当作 SSRF 代理。
//
// 规则：
//   - 默认只允许 HTTPS；HTTP、私网/共享地址必须命中显式白名单（host 或 CIDR + port）。
//   - 环回、链路本地、云元数据、组播、未指定地址始终拒绝，白名单也不能放行。
//   - 域名解析后逐项校验，并在真正建立连接时重新解析与校验，防止 DNS rebinding。
//   - 不跟随重定向、不读取环境代理、不转发调用方的自定义请求头。
//   - 端口默认只允许 HTTPS 443/8443、HTTP 80/8080、SSH 22/2222，白名单可放宽。
package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netproxy"
)

// 错误码：稳定契约，API 层映射为可操作的提示，不包含内部地址细节。
const (
	CodeInvalidTarget  = "OUTBOUND_INVALID_TARGET"
	CodeSchemeDenied   = "OUTBOUND_SCHEME_DENIED"
	CodePortDenied     = "OUTBOUND_PORT_DENIED"
	CodeAddressDenied  = "OUTBOUND_ADDRESS_DENIED"
	CodeResolveFailed  = "OUTBOUND_DNS_FAILED"
	CodeDialFailed     = "OUTBOUND_DIAL_FAILED"
	CodeRedirectDenied = "OUTBOUND_REDIRECT_DENIED"
)

// Error 是可分类的出站校验错误；Message 面向用户且不含 IP/内部网络细节。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// AsError 提取 *Error。
func AsError(err error) (*Error, bool) {
	var target *Error
	ok := errors.As(err, &target)
	return target, ok
}

func newError(code, message string) *Error { return &Error{Code: code, Message: message} }

const (
	defaultHTTPTimeout = 10 * time.Second
	defaultDialTimeout = 5 * time.Second

	messageScheme = "出站地址必须使用 HTTPS；如需 HTTP，请由平台管理员在「系统配置 → 安全」把 host:port 加入出站白名单"
	messageAddr   = "目标地址属于环回、私网、链路本地或云元数据等受限范围；如为自建 GitLab/SSH，请由平台管理员把 host:port 加入出站白名单"
	messagePort   = "目标端口不在默认允许范围（HTTPS 443/8443、HTTP 80/8080、SSH 22/2222）；如需其他端口请加入出站白名单"
)

// Rule 是一条白名单：Host 与 Prefix 二选一，Port 必填。
type Rule struct {
	Host   string
	Prefix netip.Prefix
	Port   int
}

// ParseRules 解析逗号/空白分隔的白名单条目，格式 host:port 或 CIDR:port。
// 空字符串返回空规则（只允许公网 HTTPS 默认端口）。
func ParseRules(raw string) ([]Rule, error) {
	entries := splitEntries(raw)
	rules := make([]Rule, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		rule, err := parseRule(entry)
		if err != nil {
			return nil, fmt.Errorf("白名单条目 %q 非法: %w", entry, err)
		}
		key := rule.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		rules = append(rules, rule)
	}
	return rules, nil
}

// ParsePrefixes 解析逗号/空白分隔的 IP 或 CIDR，用于可信代理。
func ParsePrefixes(raw string) ([]netip.Prefix, error) {
	entries := splitEntries(raw)
	out := make([]netip.Prefix, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		prefix, err := parsePrefix(entry)
		if err != nil {
			return nil, fmt.Errorf("可信代理条目 %q 非法: %w", entry, err)
		}
		key := prefix.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, prefix)
	}
	return out, nil
}

func splitEntries(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parsePrefix(entry string) (netip.Prefix, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return netip.Prefix{}, errors.New("不能为空")
	}
	if addr, err := netip.ParseAddr(entry); err == nil {
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	prefix, err := netip.ParsePrefix(entry)
	if err != nil {
		return netip.Prefix{}, errors.New("不是合法 IP 或 CIDR")
	}
	prefix = prefix.Masked()
	if prefix.Bits() == 0 {
		return netip.Prefix{}, errors.New("不允许 0 位前缀（例如 0.0.0.0/0、::/0）")
	}
	if addr := prefix.Addr().Unmap(); addr != prefix.Addr() {
		prefix = netip.PrefixFrom(addr, addr.BitLen()).Masked()
	}
	return prefix, nil
}

func parseRule(entry string) (Rule, error) {
	host, portValue, err := splitHostPort(entry)
	if err != nil {
		return Rule{}, err
	}
	port, err := strconv.Atoi(portValue)
	if err != nil || port < 1 || port > 65535 {
		return Rule{}, errors.New("端口必须是 1-65535 的整数，且不可省略")
	}
	if strings.Contains(host, "/") {
		prefix, err := parsePrefix(host)
		if err != nil {
			return Rule{}, err
		}
		return Rule{Prefix: prefix, Port: port}, nil
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return Rule{Prefix: netip.PrefixFrom(addr, addr.BitLen()), Port: port}, nil
	}
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == "" || strings.ContainsAny(name, " \t\r\n/\\@") || strings.Contains(name, "://") {
		return Rule{}, errors.New("host 非法")
	}
	return Rule{Host: name, Port: port}, nil
}

// splitHostPort 支持 host:port、[v6]:port、CIDR:port 与裸 IPv6 CIDR（不带端口时报错）。
func splitHostPort(entry string) (string, string, error) {
	entry = strings.TrimSpace(entry)
	if entry == "" {
		return "", "", errors.New("不能为空")
	}
	if strings.HasPrefix(entry, "[") {
		end := strings.Index(entry, "]")
		if end <= 1 {
			return "", "", errors.New("方括号内的 IPv6 地址非法")
		}
		host := entry[1:end]
		rest := entry[end+1:]
		if !strings.HasPrefix(rest, ":") {
			return "", "", errors.New("必须写成 host:port 或 [ipv6]:port")
		}
		return host, rest[1:], nil
	}
	if strings.Contains(entry, "://") {
		return "", "", errors.New("白名单条目不能包含 scheme")
	}
	slash := strings.Index(entry, "/")
	if slash >= 0 {
		lastColon := strings.LastIndex(entry, ":")
		if lastColon > slash {
			return entry[:lastColon], entry[lastColon+1:], nil
		}
		return "", "", errors.New("CIDR 必须带端口，格式 cidr:port")
	}
	if strings.Count(entry, ":") == 1 {
		host, port, _ := strings.Cut(entry, ":")
		return host, port, nil
	}
	if strings.Count(entry, ":") > 1 {
		return "", "", errors.New("IPv6 地址需要方括号，例如 [2001:db8::1]:443")
	}
	return "", "", errors.New("必须写成 host:port")
}

// String 返回归一化后的条目，用于去重与文档展示。
func (r Rule) String() string {
	base := r.Host
	if r.Prefix.IsValid() {
		base = r.Prefix.String()
	}
	return net.JoinHostPort(base, strconv.Itoa(r.Port))
}

// Validator 是并发安全的出站校验器。
type Validator struct {
	rules     []Rule
	resolver  func(context.Context, string) ([]netip.Addr, error)
	dial      func(context.Context, string, string) (net.Conn, error)
	proxy     netproxy.Config
	tlsConfig *tls.Config
}

// Option 覆盖默认解析器/拨号器，便于测试与定制。
type Option func(*Validator)

// WithResolver 注入 DNS 解析函数（测试 DNS rebinding 时使用）。
func WithResolver(fn func(context.Context, string) ([]netip.Addr, error)) Option {
	return func(v *Validator) {
		if fn != nil {
			v.resolver = fn
		}
	}
}

// WithDial 注入 TCP 拨号函数（测试拨号地址与失败分支时使用）。
func WithDial(fn func(context.Context, string, string) (net.Conn, error)) Option {
	return func(v *Validator) {
		if fn != nil {
			v.dial = fn
		}
	}
}

// WithTLSConfig 覆盖 TLS 配置，便于测试自签证书仓库或定制 CA。
func WithTLSConfig(cfg *tls.Config) Option {
	return func(v *Validator) {
		if cfg != nil {
			v.tlsConfig = cfg
		}
	}
}

// WithProxy 注入控制面出网代理；目标地址仍会先经过白名单与地址校验，
// 只有代理自身端点不做目标白名单匹配（代理由平台管理员显式配置）。
func WithProxy(cfg netproxy.Config) Option {
	return func(v *Validator) {
		v.proxy = cfg
	}
}

// New 构造校验器；rules 为空时只允许公网 HTTPS/HTTP 默认端口。
func New(rules []Rule, opts ...Option) *Validator {
	v := &Validator{
		rules: append([]Rule(nil), rules...),
		resolver: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialer := net.Dialer{Timeout: defaultDialTimeout}
			return dialer.DialContext(ctx, network, address)
		},
	}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

// NewFromString 解析白名单字符串并构造校验器。
func NewFromString(raw string, opts ...Option) (*Validator, error) {
	rules, err := ParseRules(raw)
	if err != nil {
		return nil, err
	}
	return New(rules, opts...), nil
}

// Rules 返回当前规则副本。
func (v *Validator) Rules() []Rule {
	if v == nil {
		return nil
	}
	return append([]Rule(nil), v.rules...)
}

// Target 是校验通过的 HTTP 目标。
type Target struct {
	URL   *url.URL
	Host  string
	Port  int
	Addrs []netip.Addr
}

// CheckURL 校验并归一化 HTTP(S) 目标。
func (v *Validator) CheckURL(ctx context.Context, raw string) (Target, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Target{}, newError(CodeInvalidTarget, "地址不能为空")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return Target{}, newError(CodeInvalidTarget, "地址不是合法 URL（需要包含 https:// 与主机）")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return Target{}, newError(CodeSchemeDenied, "只支持 http(s) 地址；默认必须使用 HTTPS")
	}
	if parsed.User != nil {
		return Target{}, newError(CodeInvalidTarget, "地址不能包含用户名或密码")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return Target{}, newError(CodeInvalidTarget, "地址不能包含查询串或片段")
	}
	host := parsed.Hostname()
	if host == "" {
		return Target{}, newError(CodeInvalidTarget, "地址缺少主机名")
	}
	port, err := portOf(parsed)
	if err != nil {
		return Target{}, err
	}
	addrs, err := v.check(ctx, host, port, scheme)
	if err != nil {
		return Target{}, err
	}
	return Target{URL: parsed, Host: host, Port: port, Addrs: addrs}, nil
}

// CheckHostPort 校验 SSH 目标，返回原 host/port 与解析后的地址。
// host 可以写成 host、host:port 或 [v6]:port；缺省端口为 22。
func (v *Validator) CheckHostPort(ctx context.Context, raw string) (string, int, []netip.Addr, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0, nil, newError(CodeInvalidTarget, "SSH 主机不能为空")
	}
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, " \t\r\n/@") {
		return "", 0, nil, newError(CodeInvalidTarget, "SSH 主机只能是 host 或 host:port，不能包含 scheme 或路径")
	}
	host := raw
	port := 22
	if h, p, err := net.SplitHostPort(raw); err == nil {
		host = h
		parsed, convErr := strconv.Atoi(p)
		if convErr != nil || parsed < 1 || parsed > 65535 {
			return "", 0, nil, newError(CodeInvalidTarget, "SSH 端口必须是 1-65535 的整数")
		}
		port = parsed
	}
	if host == "" {
		return "", 0, nil, newError(CodeInvalidTarget, "SSH 主机不能为空")
	}
	addrs, err := v.check(ctx, host, port, "ssh")
	if err != nil {
		return "", 0, nil, err
	}
	return host, port, addrs, nil
}

// DialContext 实现 http.Transport 的拨号：每次连接都重新解析并校验，防 DNS rebinding。
func (v *Validator) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, portValue, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return nil, newError(CodeDialFailed, "目标地址不合法")
	}
	port, convErr := strconv.Atoi(portValue)
	if convErr != nil {
		return nil, newError(CodeDialFailed, "目标端口不合法")
	}
	addrs, err := v.check(ctx, host, port, "")
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		conn, dialErr := v.dial(ctx, network, net.JoinHostPort(addr.String(), portValue))
		if dialErr == nil {
			return conn, nil
		}
	}
	return nil, newError(CodeDialFailed, "无法连接到目标地址，请检查端口、网络与白名单")
}

// NewHTTPClient 返回拒绝重定向、使用统一拨号的客户端。
// 未配置控制面代理时不读取环境代理；配置代理时目标仍需先通过 CheckURL，
// 拨号阶段对代理端点放行、对其他地址重新解析并校验。
func (v *Validator) NewHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}
	proxyFunc := v.proxy.ProxyFunc()
	transport := &http.Transport{
		Proxy:                  proxyFunc,
		DialContext:            v.dialForTransport,
		TLSHandshakeTimeout:    5 * time.Second,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 1 << 20,
		DisableKeepAlives:      true,
		ForceAttemptHTTP2:      true,
		TLSClientConfig:        v.tlsConfig,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		// 拒绝跟随重定向，避免 302 到内网地址绕过首次校验。
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// dialForTransport 区分“直连目标”与“连接管理员配置的代理端点”。
func (v *Validator) dialForTransport(ctx context.Context, network, address string) (net.Conn, error) {
	if v.isProxyEndpoint(address) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, address)
	}
	return v.DialContext(ctx, network, address)
}

func (v *Validator) isProxyEndpoint(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	candidate := net.JoinHostPort(strings.ToLower(host), port)
	for _, endpoint := range v.proxy.ProxyEndpoints() {
		if strings.EqualFold(endpoint, candidate) {
			return true
		}
	}
	return false
}

func portOf(u *url.URL) (int, error) {
	if raw := u.Port(); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return 0, newError(CodeInvalidTarget, "地址端口不合法")
		}
		return port, nil
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return 443, nil
	case "http":
		return 80, nil
	default:
		return 0, newError(CodeSchemeDenied, "只支持 http(s) 地址")
	}
}

func defaultPorts(scheme string) map[int]bool {
	switch scheme {
	case "https":
		return map[int]bool{443: true, 8443: true}
	case "http":
		return map[int]bool{80: true, 8080: true}
	case "ssh":
		return map[int]bool{22: true, 2222: true}
	default:
		return map[int]bool{}
	}
}

// check 解析 host 并逐项校验地址；scheme 为空表示只做地址与端口校验（拨号阶段）。
func (v *Validator) check(ctx context.Context, host string, port int, scheme string) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	addrs, err := v.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, newError(CodeResolveFailed, "无法解析目标主机；请检查地址或 DNS")
	}
	explicitHost := v.matchHost(host, port)
	allowedPorts := defaultPorts(scheme)
	for _, addr := range addrs {
		addr = addr.Unmap()
		if blockedAddress(addr) {
			return nil, newError(CodeAddressDenied, messageAddr)
		}
		explicit := explicitHost || v.matchIP(addr, port)
		if scheme == "http" && !explicit {
			return nil, newError(CodeSchemeDenied, messageScheme)
		}
		if sensitiveAddress(addr) && !explicit {
			return nil, newError(CodeAddressDenied, messageAddr)
		}
		if scheme != "" && !explicit && !allowedPorts[port] {
			return nil, newError(CodePortDenied, messagePort)
		}
	}
	return addrs, nil
}

func (v *Validator) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	return v.resolver(ctx, host)
}

func (v *Validator) matchHost(host string, port int) bool {
	for _, rule := range v.rules {
		if rule.Host != "" && rule.Port == port && strings.EqualFold(rule.Host, host) {
			return true
		}
	}
	return false
}

func (v *Validator) matchIP(addr netip.Addr, port int) bool {
	for _, rule := range v.rules {
		if rule.Prefix.IsValid() && rule.Port == port && rule.Prefix.Contains(addr) {
			return true
		}
	}
	return false
}

var (
	// 云厂商元数据地址：即使命中白名单也必须拒绝。
	metadataAddrs = []netip.Addr{
		netip.MustParseAddr("169.254.169.254"),
		netip.MustParseAddr("168.63.129.16"),
		netip.MustParseAddr("100.100.100.200"),
		netip.MustParseAddr("fd00:ec2::254"),
	}
	sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")
	thisNetwork        = netip.MustParsePrefix("0.0.0.0/8")
	reservedNetwork    = netip.MustParsePrefix("240.0.0.0/4")
)

func blockedAddress(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsInterfaceLocalMulticast() {
		return true
	}
	if addr.Is4() {
		if thisNetwork.Contains(addr) || reservedNetwork.Contains(addr) {
			return true
		}
	}
	for _, metadata := range metadataAddrs {
		if addr == metadata {
			return true
		}
	}
	return false
}

func sensitiveAddress(addr netip.Addr) bool {
	if addr.IsPrivate() {
		return true
	}
	return addr.Is4() && sharedAddressSpace.Contains(addr)
}
