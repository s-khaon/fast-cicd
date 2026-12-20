// SPDX-License-Identifier: Apache-2.0

package api

import (
	"testing"
	"time"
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
