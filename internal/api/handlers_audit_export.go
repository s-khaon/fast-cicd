// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	auditExportDefaultRange = 30 * 24 * time.Hour
	auditExportMaxRange     = 90 * 24 * time.Hour
	auditExportDefaultLimit = 10000
	auditExportMaxLimit     = 50000
)

var auditExportHeader = []string{
	"id", "created_at", "space_id", "actor_id",
	"action", "resource_type", "resource_id", "result", "request_id",
}

// handleExportAuditEvents 导出空间审计为 CSV。
// 只导出 audit_event 的元数据字段，不读取凭证/设置等 secret 表；字段顺序固定。
func (s *Server) handleExportAuditEvents(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	now := s.now().UTC()
	from, to, limit, err := parseAuditExportQuery(r, now)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	events, err := s.store.ListAuditEventsForExport(r.Context(), sid, from, to, limit)
	if err != nil {
		s.audit(r, &sid, "audit.export", "space", sid.String(), "FAILURE")
		s.writeStoreError(w, r, err)
		return
	}

	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	_ = writer.Write(auditExportHeader)
	for _, event := range events {
		row := make([]string, 0, len(auditExportHeader))
		for _, value := range []string{
			event.ID.String(),
			event.CreatedAt.UTC().Format(time.RFC3339Nano),
			sid.String(),
			uuidString(event.ActorID),
			event.Action,
			event.ResourceType,
			event.ResourceID,
			event.Result,
			event.RequestID,
		} {
			row = append(row, csvSafe(value))
		}
		if err := writer.Write(row); err != nil {
			s.audit(r, &sid, "audit.export", "space", sid.String(), "FAILURE")
			s.log.Error("write audit export csv failed", "error", err)
			writeError(w, r, http.StatusInternalServerError, CodeInternal, "导出审计失败")
			return
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		s.audit(r, &sid, "audit.export", "space", sid.String(), "FAILURE")
		s.log.Error("flush audit export csv failed", "error", err)
		writeError(w, r, http.StatusInternalServerError, CodeInternal, "导出审计失败")
		return
	}

	s.audit(r, &sid, "audit.export", "space", sid.String(), "SUCCESS")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q",
		fmt.Sprintf("audit-%s-%s.csv", sid, now.Format("20060102T150405Z"))))
	w.Header().Set("X-Export-Rows", strconv.Itoa(len(events)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func parseAuditExportQuery(r *http.Request, now time.Time) (time.Time, time.Time, int, error) {
	query := r.URL.Query()
	to := now
	if raw := strings.TrimSpace(query.Get("to")); raw != "" {
		parsed, err := parseAuditExportTime(raw)
		if err != nil {
			return time.Time{}, time.Time{}, 0, fmt.Errorf("to 必须是 RFC3339 或 YYYY-MM-DD 时间")
		}
		to = parsed
	}
	from := to.Add(-auditExportDefaultRange)
	if raw := strings.TrimSpace(query.Get("from")); raw != "" {
		parsed, err := parseAuditExportTime(raw)
		if err != nil {
			return time.Time{}, time.Time{}, 0, fmt.Errorf("from 必须是 RFC3339 或 YYYY-MM-DD 时间")
		}
		from = parsed
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("from 必须早于 to")
	}
	if to.Sub(from) > auditExportMaxRange {
		return time.Time{}, time.Time{}, 0, fmt.Errorf("导出时间范围不能超过 90 天")
	}

	limit := auditExportDefaultLimit
	if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > auditExportMaxLimit {
			return time.Time{}, time.Time{}, 0, fmt.Errorf("limit 需为 1-%d 的整数", auditExportMaxLimit)
		}
		limit = n
	}
	return from, to, limit, nil
}

func parseAuditExportTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func uuidString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

// csvSafe 做 RFC 4180 转义（由 encoding/csv 完成）之外的公式注入防护：
// 以 = + - @ 或制表/回车开头的单元格前置单引号，避免被表格软件执行为公式。
func csvSafe(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	default:
		return value
	}
}
