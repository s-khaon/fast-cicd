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

// TestInvitationIntegration 需要真实 PostgreSQL：TEST_DATABASE_URL=postgres://...
func TestInvitationIntegration(t *testing.T) {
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

	owner, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "owner-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "Owner",
	})
	if err != nil {
		t.Fatalf("CreateUser owner: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Team", "team-"+uuid.NewString()[:8], model.SpaceTeam, owner.ID)
	if err != nil {
		t.Fatalf("CreateSpace: %v", err)
	}

	email := "invitee-" + uuid.NewString() + "@example.com"
	hashA := "hash-a-" + uuid.NewString()
	inv, err := st.CreateInvitation(ctx, model.Invitation{
		SpaceID: space.ID, Email: email, Role: model.RoleMember, TokenHash: hashA,
		InvitedBy: owner.ID, ExpiresAt: time.Now().Add(72 * time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	if inv.Status != model.InvitationPending || inv.InvitedByName != "Owner" {
		t.Fatalf("unexpected invitation: %+v", inv)
	}
	if _, err := st.CreateInvitation(ctx, model.Invitation{
		SpaceID: space.ID, Email: email, Role: model.RoleViewer, TokenHash: "hash-b-" + uuid.NewString(),
		InvitedBy: owner.ID, ExpiresAt: time.Now().Add(time.Hour),
	}); !errors.Is(err, store.ErrInvitationAlreadyExists) {
		t.Fatalf("duplicate pending err = %v", err)
	}

	// 重发轮换 token，旧哈希立即失效。
	hashC := "hash-c-" + uuid.NewString()
	resent, err := st.ResendInvitation(ctx, space.ID, inv.ID, hashC, time.Now().Add(72*time.Hour))
	if err != nil {
		t.Fatalf("ResendInvitation: %v", err)
	}
	if resent.TokenHash != hashC {
		t.Fatalf("token hash not rotated: %+v", resent)
	}
	if _, err := st.GetInvitationByTokenHash(ctx, hashA); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old token err = %v", err)
	}

	invitee, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: email, PasswordHash: "x", DisplayName: "Invitee",
	})
	if err != nil {
		t.Fatalf("CreateUser invitee: %v", err)
	}
	accepted, member, err := st.AcceptInvitation(ctx, store.AcceptInvitationParams{
		TokenHash: hashC, UserID: invitee.ID, Email: email, RequestID: "test-req",
	})
	if err != nil {
		t.Fatalf("AcceptInvitation: %v", err)
	}
	if accepted.Status != model.InvitationAccepted || member.Role != model.RoleMember {
		t.Fatalf("unexpected accept result: %+v %+v", accepted, member)
	}
	if _, err := st.GetMembership(ctx, space.ID, invitee.ID); err != nil {
		t.Fatalf("membership missing: %v", err)
	}
	if _, _, err := st.AcceptInvitation(ctx, store.AcceptInvitationParams{
		TokenHash: hashC, UserID: invitee.ID, Email: email, RequestID: "test-req-2",
	}); !errors.Is(err, store.ErrInvitationAccepted) {
		t.Fatalf("duplicate accept err = %v", err)
	}
	events, err := st.ListAuditEvents(ctx, space.ID, 20)
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event.Action] = true
	}
	if !seen["invitation.accepted"] || !seen["member.added"] {
		t.Fatalf("audit actions = %v", seen)
	}

	// 撤销后不能接受；过期状态可由撤销接口处理。
	email2 := "revoked-" + uuid.NewString() + "@example.com"
	hashD := "hash-d-" + uuid.NewString()
	inv2, err := st.CreateInvitation(ctx, model.Invitation{
		SpaceID: space.ID, Email: email2, Role: model.RoleViewer, TokenHash: hashD,
		InvitedBy: owner.ID, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("CreateInvitation 2: %v", err)
	}
	if _, err := st.RevokeInvitation(ctx, space.ID, inv2.ID); err != nil {
		t.Fatalf("RevokeInvitation: %v", err)
	}
	user2, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: email2, PasswordHash: "x", DisplayName: "Revoked",
	})
	if err != nil {
		t.Fatalf("CreateUser 2: %v", err)
	}
	if _, _, err := st.AcceptInvitation(ctx, store.AcceptInvitationParams{
		TokenHash: hashD, UserID: user2.ID, Email: email2, RequestID: "test-req-3",
	}); !errors.Is(err, store.ErrInvitationRevoked) {
		t.Fatalf("revoked accept err = %v", err)
	}
}

// TestRegisterWithInvitationIntegration 需要真实 PostgreSQL。
func TestRegisterWithInvitationIntegration(t *testing.T) {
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

	owner, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "owner2-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "Owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Team", "team-"+uuid.NewString()[:8], model.SpaceTeam, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	email := "register-" + uuid.NewString() + "@example.com"
	hash := "hash-" + uuid.NewString()
	if _, err := st.CreateInvitation(ctx, model.Invitation{
		SpaceID: space.ID, Email: email, Role: model.RoleViewer, TokenHash: hash,
		InvitedBy: owner.ID, ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	user, inv, member, err := st.RegisterWithInvitation(ctx, store.RegisterWithInvitationParams{
		TokenHash: hash, Email: email, PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdA$aGFzaA",
		DisplayName: "New", RequestID: "register-req",
	})
	if err != nil {
		t.Fatalf("RegisterWithInvitation: %v", err)
	}
	if user.Email != email || inv.Status != model.InvitationAccepted || member.UserID != user.ID {
		t.Fatalf("unexpected result: %+v %+v %+v", user, inv, member)
	}
	if _, _, _, err := st.RegisterWithInvitation(ctx, store.RegisterWithInvitationParams{
		TokenHash: hash, Email: email, PasswordHash: "x", DisplayName: "Again", RequestID: "register-req-2",
	}); !errors.Is(err, store.ErrInvitationAccepted) {
		t.Fatalf("duplicate register err = %v", err)
	}
}
