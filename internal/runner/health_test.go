// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHealthEndpoints(t *testing.T) {
	var state healthState
	handler := state.handler()

	check := func(path string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Fatalf("%s status = %d, want %d; body=%s", path, rec.Code, want, rec.Body.String())
		}
	}

	check("/healthz", http.StatusOK)
	check("/readyz", http.StatusServiceUnavailable)

	state.ready.Store(true)
	check("/readyz", http.StatusServiceUnavailable)
	state.touch()
	check("/readyz", http.StatusOK)

	// 超过 2 分钟没有成功接触控制面时转为 NotReady，提示网络/控制面异常。
	state.lastContact.Store(time.Now().Add(-3 * time.Minute).UnixNano())
	check("/readyz", http.StatusServiceUnavailable)
}
