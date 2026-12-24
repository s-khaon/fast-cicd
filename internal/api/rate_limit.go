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

// ipRateLimiter 是进程内固定窗口限流，作为共享限流的第一层快速拦截。
// 支持共享存储时（PostgreSQL）同时执行跨副本计数，避免多副本阈值翻倍。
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

// sharedRateLimitStore 由 PostgreSQL 实现，供多副本共享限流与登录失败锁定。
// 测试 fake/m1Store 可按需实现；未实现时退回进程内计数，保持兼容。
type sharedRateLimitStore interface {
	IncrementRateLimitBucket(ctx context.Context, key string, window time.Duration, now time.Time) (int, error)
	LoginLockRemaining(ctx context.Context, keys []string, now time.Time) (time.Duration, error)
	RecordLoginFailures(ctx context.Context, keys []string, maxFailures int, window, lockout time.Duration, now time.Time) (bool, time.Duration, error)
	ResetLoginAttempts(ctx context.Context, keys []string) error
	PruneRateLimitState(ctx context.Context, before time.Time) error
}

// allowRateLimit 先经过本地固定窗口，再写入共享计数（若存储支持）；任一超限即拒绝。
func (s *Server) allowRateLimit(ctx context.Context, key string, limit int, window time.Duration, now time.Time) bool {
	if !s.limiter.allow(key, limit, window, now) {
		return false
	}
	shared, ok := s.store.(sharedRateLimitStore)
	if !ok {
		return true
	}
	count, err := shared.IncrementRateLimitBucket(ctx, key, window, now)
	if err != nil {
		if s.log != nil {
			s.log.Warn("distributed rate limit failed; fallback to local", "scope", key, "error", err)
		}
		return true
	}
	return count <= limit
}

// StartRateLimitCleanupScheduler 每小时清理一次过期的共享限流与登录失败状态。
func (s *Server) StartRateLimitCleanupScheduler(ctx context.Context) {
	shared, ok := s.store.(sharedRateLimitStore)
	if !ok {
		return
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.pruneRateLimitState(ctx, shared)
			}
		}
	}()
}

func (s *Server) pruneRateLimitState(ctx context.Context, shared sharedRateLimitStore) {
	// 限流窗口最长 15 分钟、锁定最长 24h；保留 48h 足够排障且避免 key 长期累积。
	if err := shared.PruneRateLimitState(ctx, s.now().Add(-48*time.Hour)); err != nil && s.log != nil {
		s.log.Warn("prune rate limit state failed", "error", err)
	}
}

func (s *Server) rateLimit(scope string, limit int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := scope + "|ip:" + s.clientIP(r.Context(), r)
			if !s.allowRateLimit(r.Context(), key, limit, window, s.now()) {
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
			allowed := true
			for _, key := range keys {
				if !s.allowRateLimit(r.Context(), key, limit, window, s.now()) {
					allowed = false
					break
				}
			}
			if !allowed {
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

// loginLockRemaining 合并本地与共享存储的最长锁定时间，返回需要等待的时长。
func (s *Server) loginLockRemaining(ctx context.Context, keys []string, now time.Time) time.Duration {
	wait := s.loginLimiter.lockRemaining(keys, now)
	shared, ok := s.store.(sharedRateLimitStore)
	if !ok {
		return wait
	}
	remoteWait, err := shared.LoginLockRemaining(ctx, keys, now)
	if err != nil {
		if s.log != nil {
			s.log.Warn("shared login lock check failed; fallback to local", "error", err)
		}
		return wait
	}
	if remoteWait > wait {
		wait = remoteWait
	}
	return wait
}

// recordLoginFailure 合并本地与共享失败计数；任一存储触发锁定即视为锁定。
func (s *Server) recordLoginFailure(ctx context.Context, keys []string, policy loginPolicy, now time.Time) (bool, time.Duration) {
	locked, lockFor := s.loginLimiter.recordFailure(keys, policy, now)
	shared, ok := s.store.(sharedRateLimitStore)
	if !ok {
		return locked, lockFor
	}
	sharedLocked, sharedFor, err := shared.RecordLoginFailures(ctx, keys, policy.maxFailures, policy.window, policy.lockout, now)
	if err != nil {
		if s.log != nil {
			s.log.Warn("shared login failure record failed; fallback to local", "error", err)
		}
		return locked, lockFor
	}
	if sharedFor > lockFor {
		lockFor = sharedFor
	}
	return locked || sharedLocked, lockFor
}

// resetLoginAttempts 登录成功后同时清除本地与共享失败计数。
func (s *Server) resetLoginAttempts(ctx context.Context, keys []string) {
	s.loginLimiter.reset(keys)
	shared, ok := s.store.(sharedRateLimitStore)
	if !ok {
		return
	}
	if err := shared.ResetLoginAttempts(ctx, keys); err != nil && s.log != nil {
		s.log.Warn("shared login reset failed", "error", err)
	}
}
