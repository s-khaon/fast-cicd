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
	"github.com/jackc/pgx/v5"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// TestSchemaIntegration 需要真实 PostgreSQL：TEST_DATABASE_URL=postgres://...
func TestSchemaIntegration(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	// 幂等：重复执行不应报错。
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)

	var tableCount int
	if err := conn.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name <> 'schema_migrations'`).Scan(&tableCount); err != nil {
		t.Fatal(err)
	}
	if tableCount < 15 {
		t.Fatalf("table count = %d, want >= 15", tableCount)
	}

	// audit_event 必须 append-only。
	var auditID uuid.UUID
	if err := conn.QueryRow(ctx, `
		INSERT INTO audit_event (action, resource_type, result) VALUES ('test', 'test', 'SUCCESS') RETURNING id`).
		Scan(&auditID); err != nil {
		t.Fatalf("insert audit: %v", err)
	}
	if _, err := conn.Exec(ctx, `UPDATE audit_event SET action = 'tampered' WHERE id = $1`, auditID); err == nil {
		t.Fatal("audit_event update should be rejected")
	}

	// Store 基本读写链路。
	st, err := New(ctx, url)
	if err != nil {
		t.Fatalf("New store: %v", err)
	}
	defer st.Close()

	email := "user-" + uuid.NewString() + "@example.com"
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email:        email,
		PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaA",
		DisplayName:  "Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Team", "team-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	got, err := st.GetMembership(ctx, space.ID, user.ID)
	if err != nil || got.Role != model.RoleOwner {
		t.Fatalf("GetMembership: %v role=%s", err, got.Role)
	}

	credID := uuid.New()
	cred, err := st.CreateCredential(ctx, model.Credential{
		ID:          credID,
		SpaceID:     space.ID,
		OwnerUserID: user.ID,
		Visibility:  "space",
		Type:        model.CredentialSAToken,
		PayloadEnc:  "v1:ciphertext",
		Fingerprint: "sha256:abcdef",
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	if cred.ID != credID {
		t.Fatalf("credential id mismatch")
	}

	target, err := st.CreateTarget(ctx, model.Target{
		SpaceID:      space.ID,
		Name:         "dev",
		APIServer:    "https://k3s.example.com:6443",
		CredentialID: credID,
		Namespace:    "app-a",
		IngressClass: "traefik",
	})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}
	if target.Status != model.TargetUnverified {
		t.Errorf("target status = %s", target.Status)
	}
	updated, err := st.UpdateTargetProbe(ctx, space.ID, target.ID, model.TargetVerified, []byte(`{"items":[]}`), time.Now())
	if err != nil || updated.Status != model.TargetVerified {
		t.Fatalf("UpdateTargetProbe: %v", err)
	}
	if err := st.InsertStateTransition(ctx, model.StateTransition{
		SpaceID:      &space.ID,
		ResourceType: "k3s_target",
		ResourceID:   target.ID,
		FromState:    model.TargetUnverified,
		ToState:      model.TargetVerified,
		ActorID:      &user.ID,
	}); err != nil {
		t.Fatalf("InsertStateTransition: %v", err)
	}

	if err := st.InsertAuditEvent(ctx, model.AuditEvent{
		SpaceID:      &space.ID,
		ActorID:      &user.ID,
		Action:       "test",
		ResourceType: "space",
		ResourceID:   space.ID.String(),
		Result:       "SUCCESS",
	}); err != nil {
		t.Fatalf("InsertAuditEvent: %v", err)
	}
	events, err := st.ListAuditEvents(ctx, space.ID, 10)
	if err != nil || len(events) == 0 {
		t.Fatalf("ListAuditEvents: %v count=%d", err, len(events))
	}

	// 唯一冲突应映射为 ErrConflict。
	_, err = st.CreateUser(ctx, store.CreateUserParams{Email: email, PasswordHash: "x", DisplayName: "dup"})
	if err == nil || !strings.Contains(err.Error(), "冲突") {
		t.Fatalf("expected conflict error, got %v", err)
	}
}

// TestM1StoreIntegration 验证 M1 项目/构建/日志/artifact 的 SQL 行为。
func TestM1StoreIntegration(t *testing.T) {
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
		Email:        "m1-" + uuid.NewString() + "@example.com",
		PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaA",
		DisplayName:  "M1 Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "M1 Team", "m1-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}

	srcCred, err := st.CreateCredential(ctx, model.Credential{
		ID:          uuid.New(),
		SpaceID:     space.ID,
		OwnerUserID: user.ID,
		Visibility:  "space",
		Type:        model.CredentialGitLab,
		AllowedUses: []string{"git_read"},
		PayloadEnc:  "v1:ciphertext",
		Fingerprint: "sha256:src",
	})
	if err != nil {
		t.Fatalf("CreateCredential(source): %v", err)
	}
	regCred, err := st.CreateCredential(ctx, model.Credential{
		ID:          uuid.New(),
		SpaceID:     space.ID,
		OwnerUserID: user.ID,
		Visibility:  "space",
		Type:        model.CredentialRegistry,
		AllowedUses: []string{"registry_push"},
		PayloadEnc:  "v1:ciphertext2",
		Fingerprint: "sha256:reg",
	})
	if err != nil {
		t.Fatalf("CreateCredential(registry): %v", err)
	}
	got, err := st.GetCredential(ctx, space.ID, regCred.ID)
	if err != nil {
		t.Fatalf("GetCredential: %v", err)
	}
	if len(got.AllowedUses) != 1 || got.AllowedUses[0] != "registry_push" {
		t.Fatalf("allowed_uses = %v", got.AllowedUses)
	}

	projectID := uuid.New()
	project, err := st.CreateProject(ctx, model.Project{
		ID:                   projectID,
		SpaceID:              space.ID,
		Name:                 "m1-app",
		SourceKind:           model.SourceGitLab,
		RepoRef:              "group/app",
		DockerfilePath:       "Dockerfile",
		SourceCredentialID:   &srcCred.ID,
		RegistryCredentialID: &regCred.ID,
		ImageRepository:      "team/m1-app",
		Status:               model.ProjectReady,
	}, model.SourceConnection{
		Kind:          model.SourceGitLab,
		Endpoint:      "https://gitlab.example.com",
		DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if project.ImageRepository != "team/m1-app" {
		t.Fatalf("project = %+v", project)
	}
	if _, err := st.GetProject(ctx, space.ID, projectID); err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	// 同空间重名项目必须冲突。
	if _, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "m1-app", SourceKind: model.SourceGitLab,
		RepoRef: "group/app2", DockerfilePath: "Dockerfile", Status: model.ProjectDraft,
	}, model.SourceConnection{Kind: model.SourceGitLab}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate project err = %v, want conflict", err)
	}

	sc, err := st.GetSourceConnection(ctx, projectID)
	if err != nil || sc.DefaultBranch != "main" {
		t.Fatalf("GetSourceConnection: %v %+v", err, sc)
	}
	validated, err := st.UpdateProjectValidated(ctx, projectID, model.ProjectDraft, time.Now())
	if err != nil || validated.Status != model.ProjectDraft {
		t.Fatalf("UpdateProjectValidated: %v %+v", err, validated)
	}
	sc, _ = st.GetSourceConnection(ctx, projectID)
	if sc.LastValidatedAt == nil {
		t.Fatal("last_validated_at should be set")
	}

	buildID := uuid.New()
	projectIDCopy := projectID
	configJSON := []byte(`{"source_kind":"gitlab","commit_sha":"abc123"}`)
	argsJSON := []byte(`{"VERSION":"1"}`)
	created, reused, err := st.CreateBuild(ctx, model.Build{
		ID:             buildID,
		SpaceID:        space.ID,
		ProjectID:      projectIDCopy,
		CommitSHA:      "abc123",
		Ref:            "main",
		IdempotencyKey: "m1-key-" + uuid.NewString(),
		Status:         model.BuildQueued,
		ConfigJSON:     configJSON,
		BuildArgs:      argsJSON,
	})
	if err != nil || reused {
		t.Fatalf("CreateBuild: %v reused=%v", err, reused)
	}
	if created.ID != buildID || len(created.ConfigJSON) == 0 {
		t.Fatalf("created build = %+v", created)
	}
	// 幂等：同一 key 返回已有 build。
	dup, reused, err := st.CreateBuild(ctx, model.Build{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: projectIDCopy, CommitSHA: "abc123",
		IdempotencyKey: created.IdempotencyKey, Status: model.BuildQueued,
	})
	if err != nil || !reused || dup.ID != buildID {
		t.Fatalf("idempotent CreateBuild: %v reused=%v id=%s", err, reused, dup.ID)
	}

	// 库中可能存在历史 QUEUED 构建，循环领取直到拿到本测试的构建。
	claimedSelf := false
	for i := 0; i < 30; i++ {
		claimed, ok, err := st.ClaimBuild(ctx, "runner-1", 10*time.Minute)
		if err != nil {
			t.Fatalf("ClaimBuild: %v", err)
		}
		if !ok {
			break
		}
		if claimed.Status != model.BuildBuilding {
			t.Fatalf("claimed status = %s", claimed.Status)
		}
		if claimed.ID == buildID {
			claimedSelf = true
			break
		}
	}
	if !claimedSelf {
		t.Fatal("build was not claimed")
	}
	if current, err := st.GetBuild(ctx, buildID); err != nil || current.Status != model.BuildBuilding || current.RunnerID == "" {
		t.Fatalf("claimed build = %+v err=%v", current, err)
	}

	if err := st.UpdateBuildSnapshot(ctx, buildID, "sha256:snapshot", 2048); err != nil {
		t.Fatalf("UpdateBuildSnapshot: %v", err)
	}

	cancelRequested, err := st.HeartbeatBuild(ctx, buildID, "runner-1", 10*time.Minute)
	if err != nil || cancelRequested {
		t.Fatalf("HeartbeatBuild: %v cancel=%v", err, cancelRequested)
	}

	if err := st.AppendBuildLogs(ctx, buildID, []string{"#1 start", "#2 compile"}); err != nil {
		t.Fatalf("AppendBuildLogs: %v", err)
	}
	logs, err := st.ListBuildLogs(ctx, buildID, 0, 100)
	if err != nil || len(logs) != 2 || logs[0].Line != "#1 start" {
		t.Fatalf("ListBuildLogs: %v %+v", err, logs)
	}
	after, err := st.ListBuildLogs(ctx, buildID, logs[0].ID, 100)
	if err != nil || len(after) != 1 || after[0].Line != "#2 compile" {
		t.Fatalf("ListBuildLogs after: %v %+v", err, after)
	}

	pushing, err := st.UpdateBuildStage(ctx, buildID, model.BuildBuilding, model.BuildPushing)
	if err != nil || pushing.Status != model.BuildPushing {
		t.Fatalf("UpdateBuildStage: %v %+v", err, pushing)
	}
	// 非法状态迁移返回冲突。
	if _, err := st.UpdateBuildStage(ctx, buildID, model.BuildBuilding, model.BuildPushing); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("stale UpdateBuildStage err = %v, want conflict", err)
	}

	artifact, err := st.InsertImageArtifact(ctx, model.ImageArtifact{
		BuildID:    buildID,
		Registry:   "harbor.example.com",
		Repository: "team/m1-app",
		Tag:        "main-abc1234",
		Tags:       []string{"main-abc1234", "abc1234"},
		Digest:     "sha256:" + strings.Repeat("a", 64),
		Size:       12345,
	})
	if err != nil || artifact.ID == uuid.Nil {
		t.Fatalf("InsertImageArtifact: %v %+v", err, artifact)
	}
	artifacts, err := st.ListArtifactsByBuild(ctx, buildID)
	if err != nil || len(artifacts) != 1 || len(artifacts[0].Tags) != 2 {
		t.Fatalf("ListArtifactsByBuild: %v %+v", err, artifacts)
	}

	if err := st.InsertStateTransition(ctx, model.StateTransition{
		SpaceID: &space.ID, ResourceType: "build", ResourceID: buildID,
		FromState: model.BuildBuilding, ToState: model.BuildPushing,
	}); err != nil {
		t.Fatalf("InsertStateTransition: %v", err)
	}
	transitions, err := st.ListStateTransitions(ctx, "build", buildID)
	if err != nil || len(transitions) == 0 {
		t.Fatalf("ListStateTransitions: %v %d", err, len(transitions))
	}

	finished, err := st.UpdateBuildStatus(ctx, buildID, model.BuildPushing, model.BuildSucceeded, "", "", true)
	if err != nil || finished.Status != model.BuildSucceeded || finished.FinishedAt == nil {
		t.Fatalf("UpdateBuildStatus: %v %+v", err, finished)
	}

	// 取消：QUEUED 构建直接失败并标记 CANCELED。
	cancelID := uuid.New()
	if _, _, err := st.CreateBuild(ctx, model.Build{
		ID: cancelID, SpaceID: space.ID, ProjectID: projectIDCopy, CommitSHA: "def456",
		IdempotencyKey: "m1-cancel-" + uuid.NewString(), Status: model.BuildQueued,
	}); err != nil {
		t.Fatalf("CreateBuild(cancel): %v", err)
	}
	canceled, err := st.SetBuildCanceled(ctx, cancelID)
	if err != nil || canceled.Status != model.BuildFailed || canceled.ErrorCode != model.ErrCanceled || !canceled.CancelRequested {
		t.Fatalf("SetBuildCanceled: %v %+v", err, canceled)
	}

	builds, err := st.ListBuildsByProject(ctx, projectIDCopy, 10)
	if err != nil || len(builds) == 0 {
		t.Fatalf("ListBuildsByProject: %v %d", err, len(builds))
	}
}
