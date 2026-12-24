// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/auth"
)

func TestIPRateLimiterWindow(t *testing.T) {
	l := newIPRateLimiter()
	now := time.Now()
	if !l.allow("k", 2, time.Minute, now) || !l.allow("k", 2, time.Minute, now) {
		t.Fatal("first two requests should pass")
	}
	if l.allow("k", 2, time.Minute, now) {
		t.Fatal("third request should be limited")
	}
	if !l.allow("k", 2, time.Minute, now.Add(time.Minute)) {
		t.Fatal("new window should pass")
	}
	if !l.allow("other", 2, time.Minute, now) {
		t.Fatal("different key should pass")
	}
}

func TestDistributedLoginLockoutAndRateLimit(t *testing.T) {
	st := newM1Store()
	hash, err := auth.HashPassword("distributed-correct-password")
	if err != nil {
		t.Fatal(err)
	}
	st.fakeStore.user.Email = "distributed@example.com"
	st.fakeStore.user.Status = "ACTIVE"
	st.fakeStore.user.PasswordHash = hash
	now := time.Unix(5000, 0)
	srv1, _, _ := newM1Server(t, st, nil)
	srv2, _, _ := newM1Server(t, st, nil)
	srv1.now = func() time.Time { return now }
	srv2.now = func() time.Time { return now }
	h1, h2 := srv1.Handler(), srv2.Handler()

	// 两个副本共享失败计数：3 次 + 2 次错误后第 5 次触发锁定。
	for i := 0; i < 3; i++ {
		rec := doRequest(t, h1, http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email": st.user.Email, "password": "wrong-password",
		}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d on replica1 = %d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	for i := 0; i < 2; i++ {
		rec := doRequest(t, h2, http.MethodPost, "/api/v1/auth/login", map[string]string{
			"email": st.user.Email, "password": "wrong-password",
		}, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d on replica2 = %d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	// 另一副本即使本地只记录了 2 次失败，也必须因为共享锁定拒绝正确密码。
	rec := doRequest(t, h2, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": st.user.Email, "password": "distributed-correct-password",
	}, "")
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "RATE_LIMITED") {
		t.Fatalf("locked login = %d body=%s", rec.Code, rec.Body.String())
	}
	if retry := rec.Header().Get("Retry-After"); retry == "" || retry == "0" {
		t.Fatalf("Retry-After = %q", retry)
	}
	// 推进超过锁定时长后可以登录；成功后清除本地与共享失败状态。
	now = now.Add(defaultLoginLockout + time.Second)
	rec = doRequest(t, h1, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": st.user.Email, "password": "distributed-correct-password",
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("login after lockout = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(st.loginAttempts) != 0 {
		t.Fatalf("login attempts not reset: %+v", st.loginAttempts)
	}

	// 共享固定窗口限流：两个副本合计最多 2 次/分钟。
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mw1 := srv1.rateLimit("shared-test", 2, time.Minute)(okHandler)
	mw2 := srv2.rateLimit("shared-test", 2, time.Minute)(okHandler)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/shared-test", nil)
		req.RemoteAddr = "198.51.100.10:1234"
		rec := httptest.NewRecorder()
		if i == 0 {
			mw1.ServeHTTP(rec, req)
		} else {
			mw2.ServeHTTP(rec, req)
		}
		if rec.Code != http.StatusNoContent {
			t.Fatalf("shared request %d = %d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/shared-test", nil)
	req.RemoteAddr = "198.51.100.10:1234"
	rec = httptest.NewRecorder()
	mw1.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != strconv.Itoa(int(time.Minute.Seconds())) {
		t.Fatalf("third shared request = %d retry=%q body=%s", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}

	// 清理早于 48h 的状态。
	st.rateBuckets["old|ip:1.1.1.1"] = testRateBucket{updatedAt: now.Add(-49 * time.Hour), windowStart: now.Add(-49 * time.Hour)}
	st.loginAttempts["old-key"] = testLoginAttempt{updatedAt: now.Add(-49 * time.Hour)}
	srv1.pruneRateLimitState(t.Context(), st)
	if _, ok := st.rateBuckets["old|ip:1.1.1.1"]; ok {
		t.Fatal("old rate bucket not pruned")
	}
	if _, ok := st.loginAttempts["old-key"]; ok {
		t.Fatal("old login attempt not pruned")
	}
}
