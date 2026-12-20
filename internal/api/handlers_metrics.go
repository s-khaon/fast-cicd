// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/metrics"
)

// metricsCountsProvider 由 PostgreSQL 实现；内存 fake 未实现时只输出进程内指标。
type metricsCountsProvider interface {
	MetricsCounts(ctx context.Context) (map[string]int64, error)
}

const metricErrorPrefixes = "build.error.,deployment.error."

// handleMetrics 输出 Prometheus 文本格式；不引入 Prometheus Operator 依赖。
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	dbUp := s.store.Ping(ctx) == nil
	counts := s.loadMetricsCounts(ctx)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.metrics.Render(dbUp, counts)))
}

func (s *Server) loadMetricsCounts(ctx context.Context) map[string]int64 {
	provider, ok := s.store.(metricsCountsProvider)
	if !ok {
		return nil
	}
	raw, err := provider.MetricsCounts(ctx)
	if err != nil {
		if s.log != nil {
			s.log.Warn("read metrics counts failed", "error", err)
		}
		return nil
	}
	// 错误码来自数据库，仍做一次格式归一，避免历史脏数据造成标签爆炸。
	out := make(map[string]int64, len(raw))
	for key, value := range raw {
		prefix, code, found := splitErrorCodeKey(key)
		if found {
			if !metrics.ValidErrorCode(code) {
				code = "OTHER"
			}
			out[prefix+code] += value
			continue
		}
		out[key] = value
	}
	return out
}

func splitErrorCodeKey(key string) (string, string, bool) {
	for _, prefix := range strings.Split(metricErrorPrefixes, ",") {
		if strings.HasPrefix(key, prefix) {
			return prefix, strings.TrimPrefix(key, prefix), true
		}
	}
	return "", "", false
}
