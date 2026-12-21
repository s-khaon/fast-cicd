// SPDX-License-Identifier: Apache-2.0

package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netproxy"
)

func ipv4(a, b, c, d byte) netip.Addr {
	return netip.AddrFrom4([4]byte{a, b, c, d})
}

func resolverFor(addrs ...netip.Addr) func(context.Context, string) ([]netip.Addr, error) {
	return func(context.Context, string) ([]netip.Addr, error) {
		return addrs, nil
	}
}

func mustRules(t *testing.T, raw string) []Rule {
	t.Helper()
	rules, err := ParseRules(raw)
	if err != nil {
		t.Fatalf("ParseRules(%q): %v", raw, err)
	}
	return rules
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %s, got nil", code)
	}
	ng, ok := AsError(err)
	if !ok {
		t.Fatalf("expected *netguard.Error, got %T: %v", err, err)
	}
	if ng.Code != code {
		t.Fatalf("code = %s, want %s (%v)", ng.Code, code, err)
	}
	if strings.Contains(ng.Message, "127.0.0.1") || strings.Contains(ng.Message, "169.254") {
		t.Fatalf("error message must not leak internal addresses: %q", ng.Message)
	}
}

func TestParseRules(t *testing.T) {
	rules := mustRules(t, "gitlab.example.com:443, 198.51.100.0/24:8443\n[2001:db8::1]:22 2001:db8::/32:443")
	if len(rules) != 4 {
		t.Fatalf("rules = %d, want 4: %+v", len(rules), rules)
	}
	if rules[0].Host != "gitlab.example.com" || rules[0].Port != 443 {
		t.Fatalf("unexpected host rule: %+v", rules[0])
	}
	if !rules[1].Prefix.IsValid() || rules[1].Port != 8443 {
		t.Fatalf("unexpected cidr rule: %+v", rules[1])
	}

	invalid := []string{
		"gitlab.example.com",             // 缺少端口
		"0.0.0.0/0:443",                  // 禁止 0 位前缀
		"::/0:443",                       // 禁止 0 位前缀
		"https://gitlab.example.com:443", // 不允许 scheme
		"gitlab.example.com:0",           // 端口越界
		"gitlab.example.com:abc",         // 端口非数字
		"gitlab.example.com:443:80",      // 非法格式
	}
	for _, raw := range invalid {
		if _, err := ParseRules(raw); err == nil {
			t.Fatalf("ParseRules(%q) should fail", raw)
		}
	}
}

func TestParsePrefixes(t *testing.T) {
	prefixes, err := ParsePrefixes("198.51.100.7, 192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if len(prefixes) != 2 || prefixes[0].Bits() != 32 || prefixes[1].Bits() != 24 {
		t.Fatalf("prefixes = %v", prefixes)
	}
	for _, raw := range []string{"0.0.0.0/0", "::/0", "proxy.example.com"} {
		if _, err := ParsePrefixes(raw); err == nil {
			t.Fatalf("ParsePrefixes(%q) should fail", raw)
		}
	}
}

func TestCheckURLAllowsPublicHTTPSByDefault(t *testing.T) {
	v := New(nil, WithResolver(resolverFor(ipv4(198, 51, 100, 10))))
	target, err := v.CheckURL(context.Background(), "https://gitlab.example.com/")
	if err != nil {
		t.Fatalf("CheckURL: %v", err)
	}
	if target.Port != 443 || target.Host != "gitlab.example.com" {
		t.Fatalf("target = %+v", target)
	}
}

func TestCheckURLRejectsHTTPWithoutWhitelist(t *testing.T) {
	v := New(nil, WithResolver(resolverFor(ipv4(198, 51, 100, 10))))
	_, err := v.CheckURL(context.Background(), "http://gitlab.example.com/")
	requireCode(t, err, CodeSchemeDenied)
}

func TestCheckURLAllowsWhitelistedHTTP(t *testing.T) {
	v := New(mustRules(t, "gitlab.example.com:80"), WithResolver(resolverFor(ipv4(198, 51, 100, 10))))
	if _, err := v.CheckURL(context.Background(), "http://gitlab.example.com/"); err != nil {
		t.Fatalf("whitelisted http should pass: %v", err)
	}
}

func TestCheckURLRejectsPrivateAndMetadata(t *testing.T) {
	cases := []struct {
		name string
		addr netip.Addr
	}{
		{"private-10", ipv4(10, 1, 2, 3)},
		{"private-172", ipv4(172, 18, 0, 9)},
		{"private-192", ipv4(192, 168, 1, 5)},
		{"loopback", netip.MustParseAddr("127.0.0.1")},
		{"link-local", netip.MustParseAddr("169.254.1.1")},
		{"metadata", netip.MustParseAddr("169.254.169.254")},
		{"metadata-cgnat", netip.MustParseAddr("100.100.100.200")},
		{"multicast", netip.MustParseAddr("224.0.0.1")},
		{"unspecified", netip.IPv4Unspecified()},
		{"ipv6-loopback", netip.MustParseAddr("::1")},
		{"ipv6-ula", netip.MustParseAddr("fd00::1")},
		{"ipv6-link-local", netip.MustParseAddr("fe80::1")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := New(nil, WithResolver(resolverFor(tc.addr)))
			_, err := v.CheckURL(context.Background(), "https://internal.example.com/")
			requireCode(t, err, CodeAddressDenied)
		})
	}
}

func TestWhitelistAllowsPrivateHostButNeverLoopback(t *testing.T) {
	private := ipv4(10, 1, 2, 3)
	v := New(mustRules(t, "gitlab.internal.example.com:443"), WithResolver(resolverFor(private)))
	if _, err := v.CheckURL(context.Background(), "https://gitlab.internal.example.com/"); err != nil {
		t.Fatalf("whitelisted private host should pass: %v", err)
	}

	loop := New(mustRules(t, "loop.example.com:443"), WithResolver(resolverFor(netip.MustParseAddr("127.0.0.1"))))
	_, err := loop.CheckURL(context.Background(), "https://loop.example.com/")
	requireCode(t, err, CodeAddressDenied)
}

func TestWhitelistCIDRMatchesResolvedAddress(t *testing.T) {
	v := New(mustRules(t, "198.51.100.0/28:443"), WithResolver(resolverFor(ipv4(198, 51, 100, 3))))
	if _, err := v.CheckURL(context.Background(), "https://198.51.100.3/"); err != nil {
		t.Fatalf("cidr whitelist should pass: %v", err)
	}
	outside := New(mustRules(t, "198.51.100.0/28:443"), WithResolver(resolverFor(ipv4(203, 0, 113, 9))))
	if _, err := outside.CheckURL(context.Background(), "https://203.0.113.9/"); err != nil {
		// 公网地址本身允许，但只能使用 HTTPS 默认端口，这里应成功。
		t.Fatalf("public address should pass: %v", err)
	}
}

func TestPortRestrictions(t *testing.T) {
	v := New(nil, WithResolver(resolverFor(ipv4(198, 51, 100, 10))))
	_, err := v.CheckURL(context.Background(), "https://gitlab.example.com:22/")
	requireCode(t, err, CodePortDenied)

	allowed := New(mustRules(t, "gitlab.example.com:9443"),
		WithResolver(resolverFor(ipv4(198, 51, 100, 10))))
	if _, err := allowed.CheckURL(context.Background(), "https://gitlab.example.com:9443/"); err != nil {
		t.Fatalf("whitelisted port should pass: %v", err)
	}
	if _, err := allowed.CheckURL(context.Background(), "https://gitlab.example.com:443/"); err != nil {
		t.Fatalf("default https port should still pass: %v", err)
	}
}

func TestCheckURLRejectsUserinfoAndQuery(t *testing.T) {
	v := New(nil, WithResolver(resolverFor(ipv4(198, 51, 100, 10))))
	for _, raw := range []string{
		"https://user:pass@gitlab.example.com/",
		"https://gitlab.example.com/?x=1",
		"https://gitlab.example.com/#frag",
		"gitlab.example.com",
	} {
		if _, err := v.CheckURL(context.Background(), raw); err == nil {
			t.Fatalf("CheckURL(%q) should fail", raw)
		}
	}
}

func TestCheckURLResolveFailure(t *testing.T) {
	v := New(nil, WithResolver(func(context.Context, string) ([]netip.Addr, error) {
		return nil, fmt.Errorf("no such host")
	}))
	_, err := v.CheckURL(context.Background(), "https://missing.example.com/")
	requireCode(t, err, CodeResolveFailed)
}

func TestDialRevalidatesToBlockDNSRebinding(t *testing.T) {
	addr := ipv4(198, 51, 100, 10)
	calls := 0
	resolver := func(context.Context, string) ([]netip.Addr, error) {
		calls++
		if calls == 1 {
			return []netip.Addr{addr}, nil
		}
		// 第二次解析返回内网地址（模拟 DNS rebinding）。
		return []netip.Addr{ipv4(10, 0, 0, 7)}, nil
	}
	dialed := ""
	v := New(nil, WithResolver(resolver), WithDial(func(_ context.Context, _, address string) (net.Conn, error) {
		dialed = address
		return nil, fmt.Errorf("dial refused")
	}))
	if _, err := v.CheckURL(context.Background(), "https://gitlab.example.com/"); err != nil {
		t.Fatalf("first check should pass: %v", err)
	}
	_, err := v.DialContext(context.Background(), "tcp", "gitlab.example.com:443")
	requireCode(t, err, CodeAddressDenied)
	if dialed != "" {
		t.Fatalf("dial must not run after rebinding is detected: %q", dialed)
	}
}

func TestDialPinsValidatedAddress(t *testing.T) {
	dialed := ""
	v := New(nil,
		WithResolver(resolverFor(ipv4(198, 51, 100, 10))),
		WithDial(func(_ context.Context, _, address string) (net.Conn, error) {
			dialed = address
			return nil, fmt.Errorf("dial refused")
		}))
	_, err := v.DialContext(context.Background(), "tcp", "gitlab.example.com:443")
	requireCode(t, err, CodeDialFailed)
	if dialed != "198.51.100.10:443" {
		t.Fatalf("dialed = %q, want pinned 198.51.100.10:443", dialed)
	}
}

func TestHTTPClientDoesNotFollowRedirects(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()
	target := backend.Listener.Addr().String()

	v := New(mustRules(t, "app.test:80"),
		WithResolver(resolverFor(ipv4(198, 51, 100, 20))),
		WithDial(func(ctx context.Context, network, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, target)
		}))
	client := v.NewHTTPClient(2 * time.Second)
	resp, err := client.Get("http://app.test/redirect")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302 without following redirect", resp.StatusCode)
	}
	if resp.Header.Get("Location") == "" {
		t.Fatal("redirect response should be returned as-is")
	}
}

func TestHTTPClientUsesConfiguredProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "blocked.example" {
			t.Errorf("proxy got host %q, want blocked.example", r.Host)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("proxied"))
	}))
	defer proxy.Close()

	v := New(nil, WithProxy(netproxy.Config{HTTPProxy: proxy.URL}))
	resp, err := v.NewHTTPClient(2 * time.Second).Get("http://blocked.example/")
	if err != nil {
		t.Fatalf("request through proxy: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestHTTPClientHonorsNoProxy(t *testing.T) {
	proxyCalled := false
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer proxy.Close()

	v := New(nil,
		WithProxy(netproxy.Config{HTTPProxy: proxy.URL, NoProxy: "blocked.example"}),
		WithResolver(resolverFor(ipv4(198, 51, 100, 40))),
		WithDial(func(context.Context, string, string) (net.Conn, error) {
			return nil, fmt.Errorf("direct dial refused")
		}))
	if _, err := v.NewHTTPClient(2 * time.Second).Get("http://blocked.example/"); err == nil {
		t.Fatal("direct connection should fail in this test")
	}
	if proxyCalled {
		t.Fatal("NO_PROXY host must bypass proxy")
	}
}

func TestCheckHostPortSSH(t *testing.T) {
	v := New(nil, WithResolver(resolverFor(ipv4(198, 51, 100, 30))))
	host, port, _, err := v.CheckHostPort(context.Background(), "git.example.com")
	if err != nil || host != "git.example.com" || port != 22 {
		t.Fatalf("host=%q port=%d err=%v", host, port, err)
	}
	if _, _, _, err := v.CheckHostPort(context.Background(), "git.example.com:2222"); err != nil {
		t.Fatalf("2222 should be allowed by default: %v", err)
	}
	_, _, _, err = v.CheckHostPort(context.Background(), "git.example.com:2200")
	requireCode(t, err, CodePortDenied)

	allowed := New(mustRules(t, "git.example.com:2200"), WithResolver(resolverFor(ipv4(198, 51, 100, 30))))
	if _, _, _, err := allowed.CheckHostPort(context.Background(), "git.example.com:2200"); err != nil {
		t.Fatalf("whitelisted ssh port should pass: %v", err)
	}

	loop := New(nil, WithResolver(resolverFor(netip.MustParseAddr("127.0.0.1"))))
	_, _, _, err = loop.CheckHostPort(context.Background(), "127.0.0.1:22")
	requireCode(t, err, CodeAddressDenied)
}

func TestCheckHostPortRejectsScheme(t *testing.T) {
	v := New(nil, WithResolver(resolverFor(ipv4(198, 51, 100, 30))))
	for _, raw := range []string{"ssh://git.example.com", "git.example.com/repo", "user@git.example.com"} {
		if _, _, _, err := v.CheckHostPort(context.Background(), raw); err == nil {
			t.Fatalf("CheckHostPort(%q) should fail", raw)
		}
	}
}
