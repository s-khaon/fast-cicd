// SPDX-License-Identifier: Apache-2.0

package netproxy

import (
	"net/http"
	"net/url"
	"testing"
)

func TestNoProxyMatching(t *testing.T) {
	cfg := Config{
		HTTPProxy:  "http://proxy.example.com:8080",
		HTTPSProxy: "http://proxy.example.com:8080",
		NoProxy:    "localhost,127.0.0.1,.svc,.cluster.local,kubernetes.default.svc,pg.internal,198.51.100.0/24",
	}
	cases := []struct {
		target string
		bypass bool
	}{
		{"http://localhost:8080", true},
		{"https://127.0.0.1:443", true},
		{"http://fast-cicd.fast-cicd.svc:80", true},
		{"https://api.cluster.local", true},
		{"https://kubernetes.default.svc:443", true},
		{"https://pg.internal:5432", true},
		{"https://198.51.100.7", true},
		{"https://github.com", false},
		{"https://gitlab.example.com", false},
	}
	for _, tc := range cases {
		req, err := http.NewRequest(http.MethodGet, tc.target, nil)
		if err != nil {
			t.Fatalf("request %s: %v", tc.target, err)
		}
		proxy, err := cfg.ProxyFunc()(req)
		if err != nil {
			t.Fatalf("ProxyFunc(%s): %v", tc.target, err)
		}
		if got := proxy == nil; got != tc.bypass {
			t.Fatalf("%s bypass=%v, want %v (proxy=%v)", tc.target, got, tc.bypass, proxy)
		}
	}
}

func TestProxyForTargetDefaultsToHTTPSProxy(t *testing.T) {
	cfg := Config{HTTPProxy: "http://http-proxy:3128", HTTPSProxy: "http://https-proxy:3129"}
	proxy, err := cfg.ForTarget("smtp.example.com:587")
	if err != nil || proxy == nil || proxy.Host != "https-proxy:3129" {
		t.Fatalf("proxy=%v err=%v", proxy, err)
	}
	direct := Config{NoProxy: "*", HTTPSProxy: "http://https-proxy:3129"}
	proxy, err = direct.ForTarget("smtp.example.com:587")
	if err != nil || proxy != nil {
		t.Fatalf("NO_PROXY=* should bypass, got %v err=%v", proxy, err)
	}
}

func TestValidateProxy(t *testing.T) {
	if err := (Config{HTTPSProxy: "socks5://proxy:1080"}).Validate(); err == nil {
		t.Fatal("socks proxy should be rejected")
	}
	if err := (Config{HTTPSProxy: "http://proxy.example.com:3128"}).Validate(); err != nil {
		t.Fatalf("http proxy should pass: %v", err)
	}
	if err := (Config{HTTPProxy: "not a url"}).Validate(); err == nil {
		t.Fatal("invalid proxy URL should be rejected")
	}
}

func TestProxyEndpoints(t *testing.T) {
	cfg := Config{HTTPProxy: "http://proxy.example.com", HTTPSProxy: "https://secure-proxy.example.com:8443"}
	endpoints := cfg.ProxyEndpoints()
	want := map[string]bool{"proxy.example.com:80": true, "secure-proxy.example.com:8443": true}
	if len(endpoints) != 2 {
		t.Fatalf("endpoints = %v", endpoints)
	}
	for _, endpoint := range endpoints {
		if !want[endpoint] {
			t.Fatalf("unexpected endpoint %q", endpoint)
		}
	}
}

func TestFromEnvPrefersUppercase(t *testing.T) {
	env := map[string]string{
		"HTTP_PROXY":  "http://upper:3128",
		"http_proxy":  "http://lower:3128",
		"NO_PROXY":    ".svc",
		"HTTPS_PROXY": "http://secure:3129",
	}
	cfg := FromEnv(func(key string) string { return env[key] })
	if cfg.HTTPProxy != "http://upper:3128" || cfg.HTTPSProxy != "http://secure:3129" || cfg.NoProxy != ".svc" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

// 保证 url.URL 解析后的用户名密码不会被序列化进错误信息。
func TestProxyCredentialsNotInEndpointList(t *testing.T) {
	cfg := Config{HTTPSProxy: "http://user:pass@proxy.example.com:3128"}
	endpoints := cfg.ProxyEndpoints()
	if len(endpoints) != 1 || endpoints[0] != "proxy.example.com:3128" {
		t.Fatalf("endpoints = %v", endpoints)
	}
	if _, err := url.Parse(cfg.HTTPSProxy); err != nil {
		t.Fatal(err)
	}
}
