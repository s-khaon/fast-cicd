// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// TestRetentionIntegration 需要真实 PostgreSQL：TEST_DATABASE_URL=postgres://...
// 覆盖审计导出范围、保留期清理幂等、审计留痕与 append-only 触发器恢复。
func TestRetentionIntegration(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	st, err := New(ctx, url)
	if err != nil {
		t.Fatalf("New store: %v", err)
	}
	defer st.Close()

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email:        "retention-" + uuid.NewString() + "@example.com",
		PasswordHash: "test",
		DisplayName:  "Retention",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Retention", "retention-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}

	projectID := uuid.New()
	if _, err := st.pool.Exec(ctx, `
		INSERT INTO project (id, space_id, name, source_kind)
		VALUES ($1, $2, $3, 'github')`, projectID, space.ID, "retention-"+uuid.NewString()[:8]); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	buildID := uuid.New()
	if _, err := st.pool.Exec(ctx, `
		INSERT INTO build (id, space_id, project_id, commit_sha, snapshot_hash, idempotency_key)
		VALUES ($1, $2, $3, 'sha', 'hash', $4)`,
		buildID, space.ID, projectID, "retention-"+uuid.NewString()); err != nil {
		t.Fatalf("insert build: %v", err)
	}

	now := time.Now().UTC()
	oldBase := now.Add(-40 * 24 * time.Hour)
	recent := now.Add(-time.Hour)
	action := "retention.test." + uuid.NewString()
	for i := 0; i < 3; i++ {
		if _, err := st.pool.Exec(ctx, `
			INSERT INTO audit_event (space_id, actor_id, action, resource_type, resource_id, result, created_at)
			VALUES ($1, $2, $3, 'retention', $4, 'SUCCESS', $5)`,
			space.ID, user.ID, action, "event-"+uuid.NewString(), oldBase.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatalf("insert old audit: %v", err)
		}
		if _, err := st.pool.Exec(ctx, `
			INSERT INTO build_log (build_id, line, created_at) VALUES ($1, $2, $3)`,
			buildID, "old-log", oldBase.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatalf("insert old build log: %v", err)
		}
	}
	if _, err := st.pool.Exec(ctx, `
		INSERT INTO audit_event (space_id, actor_id, action, resource_type, result, created_at)
		VALUES ($1, $2, $3, 'retention', 'SUCCESS', $4)`, space.ID, user.ID, action+".recent", recent); err != nil {
		t.Fatalf("insert recent audit: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `
		INSERT INTO build_log (build_id, line, created_at) VALUES ($1, 'recent-log', $2)`, buildID, recent); err != nil {
		t.Fatalf("insert recent build log: %v", err)
	}

	exported, err := st.ListAuditEventsForExport(ctx, space.ID, oldBase.Add(-time.Hour), oldBase.Add(4*time.Hour), 10)
	if err != nil {
		t.Fatalf("ListAuditEventsForExport: %v", err)
	}
	if len(exported) != 3 {
		t.Fatalf("exported = %d, want 3", len(exported))
	}
	if !exported[0].CreatedAt.Before(exported[2].CreatedAt) {
		t.Fatalf("export should be ascending: %v", exported)
	}

	cutoff := now.Add(-30 * 24 * time.Hour)
	matched, err := st.CountAuditEventsBefore(ctx, cutoff)
	if err != nil || matched < 3 {
		t.Fatalf("CountAuditEventsBefore = %d, %v", matched, err)
	}

	var marker string
	stats, err := st.PurgeAuditEventsBefore(ctx, cutoff, func(stats store.PurgeStats) model.AuditEvent {
		marker = "retention-marker-" + uuid.NewString()
		return model.AuditEvent{
			Action:       "audit.retention.purge",
			ResourceType: "audit_event",
			ResourceID:   marker,
			Result:       "SUCCESS",
		}
	})
	if err != nil {
		t.Fatalf("PurgeAuditEventsBefore: %v", err)
	}
	if stats.Deleted < 3 || stats.Oldest.IsZero() || stats.Newest.IsZero() {
		t.Fatalf("purge stats = %+v", stats)
	}

	// 旧事件被清理，最近事件保留，审计留痕可查询。
	var remainingOld, remainingRecent, trail int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE action = $1`, action).Scan(&remainingOld); err != nil {
		t.Fatal(err)
	}
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE action = $1`, action+".recent").Scan(&remainingRecent); err != nil {
		t.Fatal(err)
	}
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE action = 'audit.retention.purge' AND resource_id = $1`, marker).Scan(&trail); err != nil {
		t.Fatal(err)
	}
	if remainingOld != 0 || remainingRecent != 1 || trail != 1 {
		t.Fatalf("old=%d recent=%d trail=%d", remainingOld, remainingRecent, trail)
	}

	// 清理后 append-only 触发器必须仍然生效。
	var summaryID uuid.UUID
	if err := st.pool.QueryRow(ctx, `SELECT id FROM audit_event WHERE resource_id = $1`, marker).Scan(&summaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `UPDATE audit_event SET action = 'tampered' WHERE id = $1`, summaryID); err == nil {
		t.Fatal("audit_event update should still be rejected after retention purge")
	}

	// 幂等：第二次不再删除，也不重复写留痕。
	called := false
	second, err := st.PurgeAuditEventsBefore(ctx, cutoff, func(store.PurgeStats) model.AuditEvent {
		called = true
		return model.AuditEvent{}
	})
	if err != nil || second.Deleted != 0 || called {
		t.Fatalf("second purge = %+v, %v, called=%v", second, err, called)
	}

	buildStats, err := st.PurgeBuildLogsBefore(ctx, cutoff)
	if err != nil {
		t.Fatalf("PurgeBuildLogsBefore: %v", err)
	}
	if buildStats.Deleted < 3 {
		t.Fatalf("deleted build logs = %d, want >= 3", buildStats.Deleted)
	}
	secondBuild, err := st.PurgeBuildLogsBefore(ctx, cutoff)
	if err != nil || secondBuild.Deleted != 0 {
		t.Fatalf("second build purge = %+v, %v", secondBuild, err)
	}
	var remainingLogs int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM build_log WHERE build_id = $1`, buildID).Scan(&remainingLogs); err != nil {
		t.Fatal(err)
	}
	if remainingLogs != 1 {
		t.Fatalf("remaining build logs = %d, want 1 recent row", remainingLogs)
	}
}
