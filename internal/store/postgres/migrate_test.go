// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"strings"
	"testing"
)

func TestMigrationsEmbedAllTables(t *testing.T) {
	files, err := migrationFiles()
	if err != nil {
		t.Fatalf("migrationFiles: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no migrations embedded")
	}
	var all strings.Builder
	for _, name := range files {
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(body)
	}
	sql := all.String()

	tables := []string{
		`"user"`, "space", "membership", "credential", "k3s_target", "project",
		"source_connection", "build", "image_artifact", "deployment_spec",
		"deploy_plan", "deployment", "audit_event", "proxy_config", "state_transition",
		"invitation",
		"system_setting", "runner", "project_environment", "environment_approval", "environment_approval_vote",
		"project_data_task", "data_task_run", "agent_tokens", "agent_idempotency",
	}
	for _, table := range tables {
		if !strings.Contains(sql, "CREATE TABLE IF NOT EXISTS "+table) {
			t.Errorf("migration missing table %s", table)
		}
	}
	for _, guard := range []string{
		"audit_event_immutable",
		"payload_enc",
		"plan_hash     text NOT NULL UNIQUE",
		"idempotency_key text NOT NULL UNIQUE",
		"token_hash   text NOT NULL UNIQUE",
		"invitation_pending_uniq",
		"system_setting",
		"is_secret  boolean NOT NULL DEFAULT false",
		"data_task_run_active_uniq",
	} {
		if !strings.Contains(sql, guard) {
			t.Errorf("migration missing guard: %s", guard)
		}
	}
}
