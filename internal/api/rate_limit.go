// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/netguard"
	"github.com/fast-cicd/fast-cicd/internal/settings"
)

// ipRateLimiter 是进程内固定窗口限流，用于邀请创建/接受等低 QPS 写操作。
// 多副本部署时每副本独立计数；生产仍建议在 Ingress/网关层叠加限流。
type ipRateLimiter struct {
	mu      sync.Mutex
	windows map[string]rateWindow
}

type rateWindow struct {
	start time.Time
	count int
}

func newIPRateLimiter() *ipRateLimiter {
	return &ipRateLimiter{windows: map[string]rateWindow{}}
}

func (l *ipRateLimiter) allow(key string, limit int, window time.Duration, now time.Time) bool {
	if l == nil || limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.windows) > 4096 {
		for k, item := range l.windows {
			if now.Sub(item.start) > window {
				delete(l.windows, k)
			}
		}
	}
	w, ok := l.windows[key]
	if !ok || now.Sub(w.start) >= window {
		l.windows[key] = rateWindow{start: now, count: 1}
		return true
	}
	if w.count >= limit {
		return false
	}
	w.count++
	l.windows[key] = w
	return true
}

// allowAll 要求所有 key 都在限额内；任一超限即拒绝（已消耗的计数不回滚）。
func (l *ipRateLimiter) allowAll(keys []string, limit int, window time.Duration, now time.Time) bool {
	for _, key := range keys {
		if !l.allow(key, limit, window, now) {
			return false
		}
	}
	return true
}

// remoteIP 只读取 TCP 对端地址；解析失败时返回空字符串。
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return ""
	}
	return addr.Unmap().String()
}

func (s *Server) trustedProxyPrefixes(ctx context.Context) []netip.Prefix {
	if s.settings == nil {
		return nil
	}
	raw, err := s.settings.String(ctx, settings.KeyTrustedProxies)
	if err != nil {
		if s.log != nil {
			s.log.Warn("read trusted proxies failed, treating request as untrusted", "error", err)
		}
		return nil
	}
	prefixes, err := netguard.ParsePrefixes(raw)
	if err != nil {
		if s.log != nil {
			s.log.Warn("parse trusted proxies failed, treating request as untrusted", "error", err)
		}
		return nil
	}
	return prefixes
}

func addrTrusted(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// clientIP 返回用于限流的客户端地址。
// 默认忽略 X-Forwarded-For；只有 RemoteAddr 命中 security.trusted_proxies 时，
// 才从右往左跳过可信代理，取第一个非可信地址。链路中出现非法项时回退为远端地址。
func (s *Server) clientIP(ctx context.Context, r *http.Request) string {
	remote := remoteIP(r)
	if remote == "" {
		return r.RemoteAddr
	}
	prefixes := s.trustedProxyPrefixes(ctx)
	if len(prefixes) == 0 {
		return remote
	}
	remoteAddr, err := netip.ParseAddr(remote)
	if err != nil || !addrTrusted(remoteAddr, prefixes) {
		return remote
	}
	forwarded := r.Header.Get("X-Forwarded-For")
	if strings.TrimSpace(forwarded) == "" {
		return remote
	}
	parts := strings.Split(forwarded, ",")
	leftmost := ""
	for i := len(parts) - 1; i >= 0; i-- {
		token := strings.TrimSpace(parts[i])
		addr, parseErr := netip.ParseAddr(token)
		if parseErr != nil {
			return remote
		}
		addr = addr.Unmap()
		leftmost = addr.String()
		if !addrTrusted(addr, prefixes) {
			return leftmost
		}
	}
	if leftmost != "" {
		return leftmost
	}
	return remote
}

func (s *Server) rateLimit(scope string, limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := scope + "|ip:" + s.clientIP(r.Context(), r)
			if !s.limiter.allow(key, limit, window, s.now()) {
				writeRateLimited(w, r, window)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// rateLimitActor 同时按用户与 IP 限流，用于凭证连接测试等已登录的敏感操作。
func (s *Server) rateLimitActor(scope string, limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			keys := []string{scope + "|ip:" + s.clientIP(r.Context(), r)}
			if user := userFrom(r.Context()); user != nil {
				keys = append(keys, scope+"|user:"+user.ID.String())
			}
			if !s.limiter.allowAll(keys, limit, window, s.now()) {
				writeRateLimited(w, r, window)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimited(w http.ResponseWriter, r *http.Request, window time.Duration) {
	seconds := int(window.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	writeError(w, r, http.StatusTooManyRequests, CodeRateLimited, "请求过于频繁，请稍后再试")
}

// loginPolicy 是登录失败计数与锁定参数，运行期从系统设置读取。
type loginPolicy struct {
	maxFailures int
	window      time.Duration
	lockout     time.Duration
}

const (
	defaultLoginMaxFailures = 5
	defaultLoginWindow      = time.Minute
	defaultLoginLockout     = 15 * time.Minute
	loginLimiterMaxEntries  = 8192
)

func (s *Server) loginPolicy(ctx context.Context) loginPolicy {
	policy := loginPolicy{
		maxFailures: defaultLoginMaxFailures,
		window:      defaultLoginWindow,
		lockout:     defaultLoginLockout,
	}
	if s.settings == nil {
		return policy
	}
	if n, err := s.settings.Int(ctx, settings.KeyLoginMaxFailures); err == nil && n > 0 {
		policy.maxFailures = n
	}
	if d, err := s.settings.Duration(ctx, settings.KeyLoginWindow); err == nil && d > 0 {
		policy.window = d
	}
	if d, err := s.settings.Duration(ctx, settings.KeyLoginLockout); err == nil && d > 0 {
		policy.lockout = d
	}
	return policy
}

type loginAttempt struct {
	windowStart time.Time
	failures    int
	lockedUntil time.Time
}

// loginLimiter 是进程内失败计数 + 锁定，按 IP 与邮箱双维度独立计数。
// 多副本部署时每副本独立计数；需要跨副本一致时应在网关或共享存储实现。
type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]loginAttempt
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{entries: map[string]loginAttempt{}}
}

// lockRemaining 返回两个维度中更长的剩余锁定时间。
func (l *loginLimiter) lockRemaining(keys []string, now time.Time) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	var remaining time.Duration
	for _, key := range keys {
		entry := l.entries[key]
		if wait := entry.lockedUntil.Sub(now); wait > remaining {
			remaining = wait
		}
	}
	return remaining
}

// recordFailure 记录一次失败；返回本次是否触发锁定与锁定时长。
func (l *loginLimiter) recordFailure(keys []string, policy loginPolicy, now time.Time) (bool, time.Duration) {
	if l == nil {
		return false, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) > loginLimiterMaxEntries {
		for key, entry := range l.entries {
			if now.Sub(entry.windowStart) > policy.window && !now.Before(entry.lockedUntil) {
				delete(l.entries, key)
			}
		}
	}
	justLocked := false
	var lockFor time.Duration
	for _, key := range keys {
		entry := l.entries[key]
		if now.Before(entry.lockedUntil) {
			if wait := entry.lockedUntil.Sub(now); wait > lockFor {
				lockFor = wait
			}
			continue
		}
		if entry.windowStart.IsZero() || now.Sub(entry.windowStart) >= policy.window {
			entry.windowStart = now
			entry.failures = 0
		}
		entry.failures++
		if entry.failures >= policy.maxFailures {
			entry.lockedUntil = now.Add(policy.lockout)
			entry.failures = 0
			entry.windowStart = now
			justLocked = true
			lockFor = policy.lockout
		}
		l.entries[key] = entry
	}
	return justLocked, lockFor
}

// reset 在成功登录后清除两个维度的失败计数。
func (l *loginLimiter) reset(keys []string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, key := range keys {
		delete(l.entries, key)
	}
}
