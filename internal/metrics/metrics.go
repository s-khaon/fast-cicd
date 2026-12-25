// SPDX-License-Identifier: Apache-2.0

// Package metrics 提供轻量 Prometheus 文本输出，不引入第三方指标框架。
//
// 基数控制：
//   - HTTP 指标只使用 chi 路由模板，未知路径统一记为 unmatched；
//   - 失败错误码只接受稳定错误码格式，其余归一为 OTHER；
//   - 不输出用户、空间、项目、凭证等业务标识。
package metrics

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// HTTPBuckets 是 HTTP 延迟直方图桶（秒）。
var HTTPBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

type httpKey struct {
	Route  string
	Method string
	Status string
}

type histogram struct {
	Buckets []uint64
	Count   uint64
	Sum     float64
}

// Registry 是并发安全的进程内指标注册表。
type Registry struct {
	mu          sync.Mutex
	requests    map[httpKey]uint64
	durations   map[httpKey]*histogram
	diagnostics map[string]uint64
}

// New 构造注册表。
func New() *Registry {
	return &Registry{
		requests:    map[httpKey]uint64{},
		durations:   map[httpKey]*histogram{},
		diagnostics: map[string]uint64{},
	}
}

// ObserveDiagnostic 记录一次故障诊断的总体结论；未知结论统一归一为 OTHER。
func (r *Registry) ObserveDiagnostic(overall string) {
	if r == nil {
		return
	}
	switch overall {
	case "HEALTHY", "WARNING", "CRITICAL", "UNKNOWN":
	default:
		overall = "OTHER"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.diagnostics == nil {
		r.diagnostics = map[string]uint64{}
	}
	r.diagnostics[overall]++
}

// ObserveHTTP 记录一次 HTTP 请求；route 必须是路由模板。
func (r *Registry) ObserveHTTP(route, method string, status int, elapsed time.Duration) {
	if r == nil {
		return
	}
	key := httpKey{Route: sanitizeLabel(route), Method: sanitizeLabel(method), Status: strconv.Itoa(status)}
	seconds := elapsed.Seconds()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests[key]++
	h := r.durations[key]
	if h == nil {
		h = &histogram{Buckets: make([]uint64, len(HTTPBuckets))}
		r.durations[key] = h
	}
	for i, bound := range HTTPBuckets {
		if seconds <= bound {
			h.Buckets[i]++
		}
	}
	h.Count++
	h.Sum += seconds
}

// Render 输出 Prometheus 文本格式。counts 来自数据库聚合，key 形如
// build.status.QUEUED / deployment.status.DEPLOYING / build.error.BUILD_FAILED。
func (r *Registry) Render(dbUp bool, counts map[string]int64) string {
	var b strings.Builder
	r.mu.Lock()
	diagCounts := make(map[string]uint64, len(r.diagnostics))
	for k, v := range r.diagnostics {
		diagCounts[k] = v
	}
	r.mu.Unlock()
	writeHeader(&b, "fast_cicd_build_queue_depth", "gauge", "当前排队等待 Runner 的构建数")
	fmt.Fprintf(&b, "fast_cicd_build_queue_depth %d\n", countOf(counts, "build.status.QUEUED"))

	writeHeader(&b, "fast_cicd_builds", "gauge", "当前各状态的构建数")
	for _, status := range []string{"QUEUED", "BUILDING", "PUSHING"} {
		fmt.Fprintf(&b, "fast_cicd_builds{status=%q} %d\n", status, countOf(counts, "build.status."+status))
	}

	writeHeader(&b, "fast_cicd_build_results_total", "counter", "已结束构建数（按终态）")
	for _, status := range []string{"SUCCEEDED", "FAILED", "TIMEOUT"} {
		fmt.Fprintf(&b, "fast_cicd_build_results_total{status=%q} %d\n", status, countOf(counts, "build.status."+status))
	}

	writeHeader(&b, "fast_cicd_build_failures_total", "counter", "最近 24 小时构建失败数（按错误码）")
	for _, code := range sortedSuffixes(counts, "build.error.") {
		fmt.Fprintf(&b, "fast_cicd_build_failures_total{error_code=%q} %d\n", code, counts["build.error."+code])
	}

	writeHeader(&b, "fast_cicd_deployments", "gauge", "当前各状态的部署数")
	for _, status := range []string{"QUEUED", "DEPLOYING"} {
		fmt.Fprintf(&b, "fast_cicd_deployments{status=%q} %d\n", status, countOf(counts, "deployment.status."+status))
	}

	writeHeader(&b, "fast_cicd_deployment_results_total", "counter", "已结束部署数（按终态）")
	for _, status := range []string{"SUCCEEDED", "FAILED", "ROLLED_BACK"} {
		fmt.Fprintf(&b, "fast_cicd_deployment_results_total{status=%q} %d\n", status, countOf(counts, "deployment.status."+status))
	}

	writeHeader(&b, "fast_cicd_deployment_failures_total", "counter", "最近 24 小时部署失败数（按错误码）")
	for _, code := range sortedSuffixes(counts, "deployment.error.") {
		fmt.Fprintf(&b, "fast_cicd_deployment_failures_total{error_code=%q} %d\n", code, counts["deployment.error."+code])
	}

	writeHeader(&b, "fast_cicd_deployment_diagnostics_total", "counter", "故障诊断次数（按总体结论）")
	for _, overall := range []string{"CRITICAL", "WARNING", "HEALTHY", "UNKNOWN", "OTHER"} {
		if n := diagCounts[overall]; n > 0 {
			fmt.Fprintf(&b, "fast_cicd_deployment_diagnostics_total{overall=%q} %d\n", overall, n)
		}
	}

	writeHeader(&b, "fast_cicd_db_up", "gauge", "控制面数据库可用性（1=可用，0=不可用）")
	value := 0
	if dbUp {
		value = 1
	}
	fmt.Fprintf(&b, "fast_cicd_db_up %d\n", value)

	writeHeader(&b, "fast_cicd_http_requests_total", "counter", "HTTP 请求数（按路由模板/方法/状态码）")
	writeHeader(&b, "fast_cicd_http_request_duration_seconds", "histogram", "HTTP 请求延迟（按路由模板/方法/状态码）")

	r.mu.Lock()
	keys := make([]httpKey, 0, len(r.requests))
	for key := range r.requests {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Route != keys[j].Route {
			return keys[i].Route < keys[j].Route
		}
		if keys[i].Method != keys[j].Method {
			return keys[i].Method < keys[j].Method
		}
		return keys[i].Status < keys[j].Status
	})
	for _, key := range keys {
		labels := fmt.Sprintf("route=%q,method=%q,status=%q", key.Route, key.Method, key.Status)
		fmt.Fprintf(&b, "fast_cicd_http_requests_total{%s} %d\n", labels, r.requests[key])
		h := r.durations[key]
		if h == nil {
			continue
		}
		for i, bound := range HTTPBuckets {
			fmt.Fprintf(&b, "fast_cicd_http_request_duration_seconds_bucket{%s,le=%q} %d\n",
				labels, strconv.FormatFloat(bound, 'g', -1, 64), h.Buckets[i])
		}
		fmt.Fprintf(&b, "fast_cicd_http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, h.Count)
		fmt.Fprintf(&b, "fast_cicd_http_request_duration_seconds_sum{%s} %g\n", labels, h.Sum)
		fmt.Fprintf(&b, "fast_cicd_http_request_duration_seconds_count{%s} %d\n", labels, h.Count)
	}
	r.mu.Unlock()

	// _created 系列可能让聚合器误判；这里显式不输出任何时间戳/版本信息。
	return b.String()
}

func writeHeader(b *strings.Builder, name, kind, help string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, kind)
}

func countOf(counts map[string]int64, key string) int64 {
	if counts == nil {
		return 0
	}
	return counts[key]
}

func sortedSuffixes(counts map[string]int64, prefix string) []string {
	out := []string{}
	for key := range counts {
		if strings.HasPrefix(key, prefix) {
			out = append(out, strings.TrimPrefix(key, prefix))
		}
	}
	sort.Strings(out)
	return out
}

// ValidErrorCode 判断错误码是否适合作为标签；防止把自由文本写进指标。
func ValidErrorCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	for _, r := range code {
		ok := (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !ok {
			return false
		}
	}
	return true
}

func sanitizeLabel(value string) string {
	if value == "" {
		return "unknown"
	}
	if len(value) > 96 {
		value = value[:96]
	}
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-' || r == '.' || r == '/' || r == '{' || r == '}' || r == ':':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}
