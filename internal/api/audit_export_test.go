// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/csv"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestAuditExportCSVEscapesAndFiltersRange(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, spaceB := newTestServer(t, fs)
	actorID := uuid.New()
	fs.auditEvents = []model.AuditEvent{
		{
			ID:           uuid.New(),
			SpaceID:      &spaceA,
			ActorID:      &actorID,
			Action:       "deploy, \"quoted\"",
			ResourceType: "deployment",
			ResourceID:   "=cmd|' /C calc'!A0",
			Result:       "SUCCESS",
			RequestID:    "req\nline",
			CreatedAt:    time.Unix(950, 0).UTC(),
		},
		{
			// 其他空间不能出现在导出中。
			ID: uuid.New(), SpaceID: &spaceB, Action: "space.other",
			ResourceType: "space", Result: "SUCCESS", CreatedAt: time.Unix(950, 0).UTC(),
		},
		{
			// 时间范围之外。
			ID: uuid.New(), SpaceID: &spaceA, Action: "space.old",
			ResourceType: "space", Result: "SUCCESS", CreatedAt: time.Unix(100, 0).UTC(),
		},
	}

	rec := doRequest(t, srv.Handler(), http.MethodGet,
		"/api/v1/spaces/"+spaceA.String()+"/audit/export?from=1970-01-01T00:10:00Z&to=1970-01-01T00:20:00Z",
		nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/csv") {
		t.Fatalf("content-type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.Contains(got, "attachment") {
		t.Fatalf("content-disposition = %q", got)
	}

	records, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v\n%s", err, rec.Body.String())
	}
	if len(records) != 2 {
		t.Fatalf("rows = %d, want header + 1: %#v", len(records), records)
	}
	if strings.Join(records[0], ",") != strings.Join(auditExportHeader, ",") {
		t.Fatalf("header = %#v", records[0])
	}
	row := records[1]
	if row[1] != "1970-01-01T00:15:50Z" {
		t.Fatalf("created_at = %q", row[1])
	}
	if row[2] != spaceA.String() {
		t.Fatalf("space_id = %q", row[2])
	}
	if row[3] != actorID.String() {
		t.Fatalf("actor_id = %q", row[3])
	}
	if row[4] != "deploy, \"quoted\"" {
		t.Fatalf("action = %q", row[4])
	}
	if row[6] != "'=cmd|' /C calc'!A0" {
		t.Fatalf("resource_id should be formula-escaped, got %q", row[6])
	}
	if row[8] != "req\nline" {
		t.Fatalf("request_id = %q", row[8])
	}

	// 导出动作本身要留审计，且不包含其他空间数据。
	found := false
	for _, event := range fs.auditEvents {
		if event.Action == "audit.export" && event.SpaceID != nil && *event.SpaceID == spaceA && event.Result == "SUCCESS" {
			found = true
		}
	}
	if !found {
		t.Fatal("audit.export event not recorded")
	}
}

func TestAuditExportQueryValidation(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceA, _ := newTestServer(t, fs)
	base := "/api/v1/spaces/" + spaceA.String() + "/audit/export"
	cases := []string{
		base + "?from=2025-01-02T00:00:00Z&to=2025-01-01T00:00:00Z",
		base + "?from=2025-01-01T00:00:00Z&to=2025-06-01T00:00:00Z",
		base + "?from=not-a-time",
		base + "?limit=0",
		base + "?limit=50001",
	}
	for _, path := range cases {
		rec := doRequest(t, srv.Handler(), http.MethodGet, path, nil, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400; body=%s", path, rec.Code, rec.Body.String())
		}
		if body := errorPayload(t, rec.Body.Bytes()); body.Code != CodeValidation {
			t.Fatalf("%s code = %q", path, body.Code)
		}
	}
}

func TestAuditExportPermission(t *testing.T) {
	for _, tc := range []struct {
		role string
		want int
	}{
		{model.RoleViewer, http.StatusOK},
		{model.RoleMember, http.StatusForbidden},
	} {
		t.Run(tc.role, func(t *testing.T) {
			fs := newFakeStore()
			srv, token, spaceA, _ := newTestServer(t, fs)
			fs.memberships[spaceA] = model.Membership{SpaceID: spaceA, UserID: fs.user.ID, Role: tc.role}
			rec := doRequest(t, srv.Handler(), http.MethodGet,
				"/api/v1/spaces/"+spaceA.String()+"/audit/export", nil, token)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusForbidden {
				body := errorPayload(t, rec.Body.Bytes())
				if body.Code != "FORBIDDEN_PERMISSION" || len(body.RequiredPermissions) != 1 || body.RequiredPermissions[0] != "audit.read" {
					t.Fatalf("forbidden body = %+v", body)
				}
			}
		})
	}
}
