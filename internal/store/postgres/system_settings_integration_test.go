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

// TestSystemSettingIntegration 需要真实 PostgreSQL：TEST_DATABASE_URL=postgres://...
func TestSystemSettingIntegration(t *testing.T) {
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
		t.Fatalf("New: %v", err)
	}
	defer st.Close()

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "settings-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "Admin",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	key := "general.public_url"
	first, err := st.UpsertSystemSetting(ctx, model.SystemSetting{
		Key: key, Value: "https://first.example.com", UpdatedBy: &user.ID,
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	second, err := st.UpsertSystemSetting(ctx, model.SystemSetting{
		Key: key, Value: "https://second.example.com", UpdatedBy: &user.ID,
	})
	if err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	if second.Version <= first.Version || second.Value != "https://second.example.com" {
		t.Fatalf("unexpected upsert result: %+v", second)
	}
	if second.UpdatedBy == nil || *second.UpdatedBy != user.ID {
		t.Fatalf("updated_by not persisted: %+v", second)
	}

	rows, err := st.ListSystemSettings(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.Key == key {
			found = row.Value == "https://second.example.com" && row.Version == second.Version
		}
	}
	if !found {
		t.Fatalf("setting not listed: %+v", rows)
	}
}
