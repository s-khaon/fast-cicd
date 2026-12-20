// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// healthState 记录 Runner 与控制的最近一次成功接触。
// 仅用于探针，不参与任务状态机。
type healthState struct {
	ready       atomic.Bool
	lastContact atomic.Int64
}

func (h *healthState) touch() {
	h.lastContact.Store(time.Now().UnixNano())
}

func (h *healthState) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		// liveness 只看进程是否还能响应，避免长构建被误杀。
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !h.ready.Load() {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		last := h.lastContact.Load()
		if last == 0 || time.Since(time.Unix(0, last)) > 2*time.Minute {
			// 长时间无法与控制的接触说明网络/控制面异常，暂停接新任务。
			http.Error(w, "control plane unreachable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready\n"))
	})
	return mux
}

// startHealthServer 启动轻量探针端口；ctx 取消时优雅关闭。
func (a *Agent) startHealthServer(ctx context.Context) error {
	if a.cfg.HealthAddr == "" {
		return nil
	}
	listener, err := net.Listen("tcp", a.cfg.HealthAddr)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: a.health.handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.log.Warn("runner health server stopped", "error", err)
		}
	}()
	a.log.Info("runner health server started", "addr", a.cfg.HealthAddr)
	return nil
}
