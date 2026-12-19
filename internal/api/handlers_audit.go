// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strconv"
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
	events, err := s.store.ListAuditEvents(r.Context(), sid, limit)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": events})
}
