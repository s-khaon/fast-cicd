// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func modelProjectForTest(id, spaceID uuid.UUID) model.Project {
	return model.Project{
		ID: id, SpaceID: spaceID, Name: "runner-app-" + id.String()[:8], SourceKind: model.SourceGitHub,
		RepoRef: "octo/app", DockerfilePath: "Dockerfile", Status: model.ProjectReady,
	}
}

func sourceConnForTest() model.SourceConnection {
	return model.SourceConnection{Kind: model.SourceGitHub, Endpoint: "https://github.com", DefaultBranch: "main"}
}

func modelBuildForTest(id, spaceID, projectID uuid.UUID) model.Build {
	return model.Build{
		ID: id, SpaceID: spaceID, ProjectID: projectID, CommitSHA: strings.Repeat("a", 40),
		SnapshotHash: "snapshot", Ref: "main", IdempotencyKey: "runner-test-" + id.String(), Status: model.BuildQueued,
	}
}

func TestRunnerAndPasswordStoreIntegration(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	st, err := New(ctx, url)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer st.Close()

	at := time.Now().UTC().Truncate(time.Second)
	runnerID := "runner-int-" + uuid.NewString()[:8]
	r, err := st.UpsertRunnerHeartbeat(ctx, runnerID, "0.1.26", "host-a", at)
	if err != nil {
		t.Fatalf("UpsertRunnerHeartbeat: %v", err)
	}
	if r.ID != runnerID || r.Version != "0.1.26" || r.Hostname != "host-a" || r.Draining {
		t.Fatalf("runner = %+v", r)
	}
	// 空版本/主机名不覆盖已有值，仅刷新心跳时间。
	at2 := at.Add(10 * time.Second)
	r, err = st.UpsertRunnerHeartbeat(ctx, runnerID, "", "", at2)
	if err != nil || r.Version != "0.1.26" || r.Hostname != "host-a" || !r.LastSeenAt.Equal(at2) {
		t.Fatalf("runner heartbeat = %+v err=%v", r, err)
	}
	// 关联一个进行中的构建以验证 ListRunners 的 active_build_id。
	email := "runner-pw-" + uuid.NewString() + "@example.com"
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: email, PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaA", DisplayName: "Runner Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Runner Team", "runner-"+uuid.NewString()[:8], "team", user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	projectID := uuid.New()
	if _, err := st.CreateProject(ctx, modelProjectForTest(projectID, space.ID), sourceConnForTest()); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	buildID := uuid.New()
	if _, _, err := st.CreateBuild(ctx, modelBuildForTest(buildID, space.ID, projectID)); err != nil {
		t.Fatalf("CreateBuild: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `UPDATE build SET status='BUILDING', runner_id=$2, lease_expires_at=now() WHERE id=$1`, buildID, runnerID); err != nil {
		t.Fatalf("mark build building: %v", err)
	}
	runners, err := st.ListRunners(ctx)
	if err != nil {
		t.Fatalf("ListRunners: %v", err)
	}
	found := false
	for _, item := range runners {
		if item.ID == runnerID {
			found = true
			if item.ActiveBuildID == nil || *item.ActiveBuildID != buildID {
				t.Fatalf("active build = %v", item.ActiveBuildID)
			}
		}
	}
	if !found {
		t.Fatalf("runner %s not in list", runnerID)
	}
	if r, err := st.SetRunnerDraining(ctx, runnerID, true); err != nil || !r.Draining {
		t.Fatalf("SetRunnerDraining = %+v err=%v", r, err)
	}
	if _, err := st.SetRunnerDraining(ctx, "missing-"+uuid.NewString()[:8], true); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing runner error = %v", err)
	}
	// 单 Runner 独立 Token：签发/校验/轮换/吊销，明文不入库，列表只暴露前缀与元数据。
	hash1 := "hash-one-" + uuid.NewString()
	hash2 := "hash-two-" + uuid.NewString()
	tokenAt := at.Add(time.Minute)
	tokenRunner, rotated, err := st.IssueRunnerToken(ctx, runnerID, hash1, "fcr_prefix1", tokenAt)
	if err != nil || rotated || !tokenRunner.HasToken || tokenRunner.TokenPrefix != "fcr_prefix1" || tokenRunner.TokenCreatedAt == nil {
		t.Fatalf("IssueRunnerToken = %+v rotated=%v err=%v", tokenRunner, rotated, err)
	}
	if verified, err := st.VerifyRunnerToken(ctx, hash1, tokenAt.Add(5*time.Second)); err != nil || verified.ID != runnerID || verified.TokenLastUsedAt == nil {
		t.Fatalf("VerifyRunnerToken = %+v err=%v", verified, err)
	}
	rotatedRunner, rotated, err := st.IssueRunnerToken(ctx, runnerID, hash2, "fcr_prefix2", tokenAt.Add(time.Minute))
	if err != nil || !rotated || rotatedRunner.TokenPrefix != "fcr_prefix2" || rotatedRunner.TokenLastUsedAt != nil {
		t.Fatalf("rotate runner token = %+v rotated=%v err=%v", rotatedRunner, rotated, err)
	}
	if _, err := st.VerifyRunnerToken(ctx, hash1, tokenAt.Add(2*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old token verify err = %v", err)
	}
	revoked, err := st.RevokeRunnerToken(ctx, runnerID, tokenAt.Add(2*time.Minute))
	if err != nil || revoked.HasToken || revoked.TokenRevokedAt == nil {
		t.Fatalf("RevokeRunnerToken = %+v err=%v", revoked, err)
	}
	if _, err := st.VerifyRunnerToken(ctx, hash2, tokenAt.Add(3*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("revoked token verify err = %v", err)
	}
	if _, err := st.RevokeRunnerToken(ctx, runnerID, tokenAt.Add(3*time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second revoke err = %v", err)
	}
	freshID := "runner-token-only-" + uuid.NewString()[:8]
	hash3 := "hash-three-" + uuid.NewString()
	fresh, rotated, err := st.IssueRunnerToken(ctx, freshID, hash3, "fcr_prefix3", tokenAt)
	if err != nil || rotated || !fresh.HasToken || fresh.ID != freshID {
		t.Fatalf("fresh token-only runner = %+v rotated=%v err=%v", fresh, rotated, err)
	}
	listed, err := st.ListRunners(ctx)
	if err != nil {
		t.Fatalf("ListRunners after tokens: %v", err)
	}
	foundFresh := false
	for _, item := range listed {
		if item.ID == freshID {
			foundFresh = item.HasToken && item.TokenPrefix == "fcr_prefix3"
		}
	}
	if !foundFresh {
		t.Fatalf("fresh token-only runner missing metadata: %+v", listed)
	}

	// 修改密码并回读 password_changed_at。
	changedAt := time.Now().UTC().Truncate(time.Second)
	updated, err := st.UpdateUserPassword(ctx, user.ID, "new-hash", changedAt)
	if err != nil || updated.PasswordChangedAt == nil || !updated.PasswordChangedAt.Equal(changedAt) {
		t.Fatalf("UpdateUserPassword = %+v err=%v", updated, err)
	}
	got, err := st.GetUser(ctx, user.ID)
	if err != nil || got.PasswordHash != "new-hash" || got.PasswordChangedAt == nil {
		t.Fatalf("GetUser = %+v err=%v", got, err)
	}
	gotByEmail, err := st.GetUserByEmail(ctx, strings.ToLower(email))
	if err != nil || gotByEmail.PasswordHash != "new-hash" || gotByEmail.PasswordChangedAt == nil {
		t.Fatalf("GetUserByEmail = %+v err=%v", gotByEmail, err)
	}
	// 管理员用户列表与状态切换（禁用推进 password_changed_at，启用保留）。
	users, err := st.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	foundUser := false
	for _, item := range users {
		if item.ID == user.ID {
			foundUser = true
		}
	}
	if !foundUser {
		t.Fatalf("ListUsers missing user %s", user.ID)
	}
	disabledAt := time.Now().UTC().Truncate(time.Second)
	disabled, err := st.UpdateUserStatus(ctx, user.ID, "DISABLED", disabledAt)
	if err != nil || disabled.Status != "DISABLED" || disabled.PasswordChangedAt == nil {
		t.Fatalf("disable user = %+v err=%v", disabled, err)
	}
	enabled, err := st.UpdateUserStatus(ctx, user.ID, "ACTIVE", disabledAt.Add(time.Second))
	if err != nil || enabled.Status != "ACTIVE" || enabled.PasswordChangedAt == nil {
		t.Fatalf("enable user = %+v err=%v", enabled, err)
	}
}
