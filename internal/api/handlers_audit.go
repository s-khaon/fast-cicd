// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func (s *Server) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || n > 500 {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "limit 需为 1-500 的整数")
			return
		}
		limit = n
	}
	actorType := strings.TrimSpace(r.URL.Query().Get("actor_type"))
	var tokenID *uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("token_id")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "token_id 必须为合法 UUID")
			return
		}
		tokenID = &parsed
	}
	fetch := limit
	if actorType != "" || tokenID != nil {
		fetch = 500
	}
	events, err := s.store.ListAuditEvents(r.Context(), sid, fetch)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if actorType != "" || tokenID != nil {
		filtered := make([]model.AuditEvent, 0, len(events))
		for _, e := range events {
			if actorType != "" && e.ActorType != actorType {
				continue
			}
			if tokenID != nil && (e.TokenID == nil || *e.TokenID != *tokenID) {
				continue
			}
			filtered = append(filtered, e)
			if len(filtered) >= limit {
				break
			}
		}
		events = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": events})
}
