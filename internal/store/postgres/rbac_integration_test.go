// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// TestRBACIntegration 需要真实 PostgreSQL：TEST_DATABASE_URL=postgres://...
func TestRBACIntegration(t *testing.T) {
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

	roles, err := st.ListRoles(ctx, uuid.New())
	if err != nil {
		t.Fatalf("ListRoles: %v", err)
	}
	system := 0
	for _, r := range roles {
		if r.IsSystem {
			system++
			if r.SpaceID != nil {
				t.Fatalf("system role %s has space_id", r.Name)
			}
		}
	}
	if system != 4 {
		t.Fatalf("system roles = %d, want 4", system)
	}

	owner, err := st.CreateUser(ctx, store.CreateUserParams{Email: "rbac-owner-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "Owner"})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := st.CreateUser(ctx, store.CreateUserParams{Email: "rbac-dev-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "Dev"})
	if err != nil {
		t.Fatal(err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "RBAC", "rbac-"+uuid.NewString()[:8], model.SpaceTeam, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.GetMembership(ctx, space.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.Role != model.RoleOwner || m.RoleID == uuid.Nil || len(m.Permissions) == 0 {
		t.Fatalf("owner membership not backfilled: %+v", m)
	}

	developer, err := st.CreateRole(ctx, model.Role{
		SpaceID: &space.ID, Name: "developer", Description: "dev",
		Permissions: []string{"project.read", "build.trigger"}, CreatedBy: &owner.ID,
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	member, err := st.AddMemberWithRole(ctx, space.ID, dev.ID, developer.ID)
	if err != nil {
		t.Fatalf("AddMemberWithRole: %v", err)
	}
	if member.RoleID != developer.ID {
		t.Fatalf("member role_id = %s", member.RoleID)
	}
	if err := st.DeleteRole(ctx, space.ID, developer.ID); !errors.Is(err, store.ErrRoleAssigned) {
		t.Fatalf("delete assigned role err = %v", err)
	}
	if err := st.RemoveMember(ctx, space.ID, dev.ID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	if err := st.DeleteRole(ctx, space.ID, developer.ID); err != nil {
		t.Fatalf("DeleteRole: %v", err)
	}

	// owner 唯一索引兜底（0011 起按 role_id 判定）。
	_, err = st.pool.Exec(ctx, `INSERT INTO membership (space_id, user_id, role, role_id)
		VALUES ($1, $2, 'owner', (SELECT id FROM role WHERE space_id IS NULL AND name = 'owner'))`, space.ID, dev.ID)
	if err == nil {
		t.Fatal("second owner insert should fail")
	}
}
