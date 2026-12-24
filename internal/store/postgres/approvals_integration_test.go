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

func TestEnvironmentApprovalStoreIntegration(t *testing.T) {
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

	// 系统角色迁移补齐 deployment.approve（owner/admin）。
	adminRole, err := st.GetSystemRole(ctx, model.RoleAdmin)
	if err != nil {
		t.Fatalf("GetSystemRole admin: %v", err)
	}
	foundApprove := false
	for _, perm := range adminRole.Permissions {
		if perm == "deployment.approve" {
			foundApprove = true
		}
	}
	if !foundApprove {
		t.Fatalf("admin role missing deployment.approve: %v", adminRole.Permissions)
	}

	makeUser := func(prefix string) model.User {
		u, err := st.CreateUser(ctx, store.CreateUserParams{
			Email: prefix + "-" + uuid.NewString()[:8] + "@example.com", PasswordHash: "hash", DisplayName: prefix,
		})
		if err != nil {
			t.Fatalf("CreateUser %s: %v", prefix, err)
		}
		return u
	}
	requester := makeUser("requester")
	approver1 := makeUser("approver1")
	approver2 := makeUser("approver2")
	space, err := st.CreateSpaceWithOwner(ctx, "Approval Team", "approval-"+uuid.NewString()[:8], model.SpaceTeam, requester.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	cred, err := st.CreateCredential(ctx, model.Credential{
		ID: uuid.New(), SpaceID: space.ID, OwnerUserID: requester.ID, Visibility: "space",
		Type: model.CredentialSAToken, PayloadEnc: "v1:cipher", Fingerprint: "sha256:approval",
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	target, err := st.CreateTarget(ctx, model.Target{
		SpaceID: space.ID, Name: "prod", APIServer: "https://k3s.example.com:6443",
		CredentialID: cred.ID, Namespace: "app-prod", IngressClass: "traefik",
	})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "approval-app", SourceKind: model.SourceGitHub,
		RepoRef: "octo/app", DockerfilePath: "Dockerfile", TargetID: &target.ID, Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitHub, Endpoint: "https://github.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	buildID := uuid.New()
	if _, _, err := st.CreateBuild(ctx, modelBuildForTest(buildID, space.ID, project.ID)); err != nil {
		t.Fatalf("CreateBuild: %v", err)
	}
	artifact, err := st.InsertImageArtifact(ctx, model.ImageArtifact{
		BuildID: buildID, Registry: "harbor.example.com", Repository: "team/app",
		Tag: "main", Digest: "sha256:" + strings.Repeat("a", 64),
	})
	if err != nil {
		t.Fatalf("InsertImageArtifact: %v", err)
	}
	spec, err := st.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID: space.ID, ProjectID: project.ID, ImageArtifactID: artifact.ID, Revision: 1,
		Status: model.SpecConfirmed, Environment: "prod",
	})
	if err != nil {
		t.Fatalf("CreateDeploymentSpec: %v", err)
	}

	requesterID := requester.ID
	approval, err := st.CreatePromotionApproval(ctx, model.PromotionApproval{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, TargetEnvironment: "prod",
		TargetID: target.ID, SpecID: spec.ID, ImageDigest: artifact.Digest, RequiredApprovals: 2,
		RequestedBy: &requesterID,
	})
	if err != nil {
		t.Fatalf("CreatePromotionApproval: %v", err)
	}
	if approval.Status != model.ApprovalPending || approval.RequiredApprovals != 2 || len(approval.Votes) != 0 {
		t.Fatalf("created approval = %+v", approval)
	}
	// 同 spec + 目标环境复用 PENDING 请求。
	duplicate, err := st.CreatePromotionApproval(ctx, model.PromotionApproval{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, TargetEnvironment: "prod",
		TargetID: target.ID, SpecID: spec.ID, ImageDigest: artifact.Digest, RequiredApprovals: 2,
	})
	if err != nil || duplicate.ID != approval.ID {
		t.Fatalf("duplicate pending approval = %+v err=%v", duplicate, err)
	}

	at := time.Now().UTC().Truncate(time.Second)
	if _, err := st.VotePromotionApproval(ctx, approval.ID, requester.ID, requester.Email, requester.DisplayName,
		model.ApprovalVoteApprove, "self", at); !errors.Is(err, store.ErrApprovalSelfVote) {
		t.Fatalf("self vote err = %v", err)
	}
	afterOne, err := st.VotePromotionApproval(ctx, approval.ID, approver1.ID, approver1.Email, approver1.DisplayName,
		model.ApprovalVoteApprove, "ok1", at.Add(time.Second))
	if err != nil || afterOne.Status != model.ApprovalPending || len(afterOne.Votes) != 1 {
		t.Fatalf("after one vote = %+v err=%v", afterOne, err)
	}
	if _, err := st.VotePromotionApproval(ctx, approval.ID, approver1.ID, approver1.Email, approver1.DisplayName,
		model.ApprovalVoteApprove, "again", at); !errors.Is(err, store.ErrApprovalAlreadyVoted) {
		t.Fatalf("duplicate vote err = %v", err)
	}
	afterTwo, err := st.VotePromotionApproval(ctx, approval.ID, approver2.ID, approver2.Email, approver2.DisplayName,
		model.ApprovalVoteApprove, "ok2", at.Add(2*time.Second))
	if err != nil || afterTwo.Status != model.ApprovalApproved || afterTwo.DecidedAt == nil || len(afterTwo.Votes) != 2 {
		t.Fatalf("after final vote = %+v err=%v", afterTwo, err)
	}
	if _, err := st.VotePromotionApproval(ctx, approval.ID, approver2.ID, approver2.Email, approver2.DisplayName,
		model.ApprovalVoteApprove, "late", at); !errors.Is(err, store.ErrApprovalNotPending) {
		t.Fatalf("vote closed err = %v", err)
	}
	updated, err := st.SetPromotionApprovalExecution(ctx, approval.ID, nil, "exec fail for test", at.Add(3*time.Second))
	if err != nil || updated.ExecutionError != "exec fail for test" || updated.DeploymentID != nil {
		t.Fatalf("SetExecution = %+v err=%v", updated, err)
	}
	listed, err := st.ListPromotionApprovals(ctx, space.ID, project.ID, model.ApprovalApproved, 10)
	if err != nil || len(listed) != 1 || listed[0].ID != approval.ID || len(listed[0].Votes) != 2 {
		t.Fatalf("ListPromotionApprovals = %+v err=%v", listed, err)
	}
	if _, err := st.CancelPromotionApproval(ctx, space.ID, project.ID, approval.ID, "too late", at); !errors.Is(err, store.ErrApprovalNotPending) {
		t.Fatalf("cancel closed err = %v", err)
	}
	if _, err := st.GetPromotionApproval(ctx, space.ID, uuid.New(), approval.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross project approval err = %v", err)
	}
	// 已通过后同 spec 可再创建新的 PENDING；过期扫描只处理到期请求。
	requesterID = requester.ID
	expiring, err := st.CreatePromotionApproval(ctx, model.PromotionApproval{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, TargetEnvironment: "prod",
		TargetID: target.ID, SpecID: spec.ID, ImageDigest: artifact.Digest, RequiredApprovals: 1,
		RequestedBy: &requesterID, ExpiresAt: at.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("create expiring approval: %v", err)
	}
	if expiring.Status != model.ApprovalPending || expiring.ExpiresAt.IsZero() {
		t.Fatalf("expiring approval = %+v", expiring)
	}
	if _, err := st.VotePromotionApproval(ctx, expiring.ID, approver1.ID, approver1.Email, approver1.DisplayName,
		model.ApprovalVoteApprove, "late", at.Add(2*time.Hour)); !errors.Is(err, store.ErrApprovalNotPending) {
		t.Fatalf("vote expired approval err = %v", err)
	}
	expired, err := st.ExpirePromotionApprovals(ctx, at.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("ExpirePromotionApprovals: %v", err)
	}
	foundExpired := false
	for _, item := range expired {
		if item.ID == expiring.ID && item.Status == model.ApprovalExpired && item.DecidedAt != nil {
			foundExpired = true
		}
	}
	if !foundExpired {
		t.Fatalf("expired approvals = %+v", expired)
	}
	gotExpired, err := st.GetPromotionApproval(ctx, space.ID, project.ID, expiring.ID)
	if err != nil || gotExpired.Status != model.ApprovalExpired {
		t.Fatalf("expired approval = %+v err=%v", gotExpired, err)
	}

	// 催办与过期前自动提醒。
	base := time.Now().UTC().Truncate(time.Second)
	remindable, err := st.CreatePromotionApproval(ctx, model.PromotionApproval{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, TargetEnvironment: "prod",
		TargetID: target.ID, SpecID: spec.ID, ImageDigest: artifact.Digest, RequiredApprovals: 1,
		RequestedBy: &requesterID, ExpiresAt: base.Add(2 * time.Hour),
	})
	if err != nil {
		t.Fatalf("create remindable approval: %v", err)
	}
	firstRemind := base.Add(time.Minute)
	reminded, err := st.RemindPromotionApproval(ctx, space.ID, project.ID, remindable.ID, firstRemind, 5*time.Minute)
	if err != nil || reminded.ReminderCount != 1 || reminded.LastRemindedAt == nil {
		t.Fatalf("remind approval = %+v err=%v", reminded, err)
	}
	if _, err := st.RemindPromotionApproval(ctx, space.ID, project.ID, remindable.ID, firstRemind.Add(time.Minute), 5*time.Minute); !errors.Is(err, store.ErrApprovalRemindCool) {
		t.Fatalf("remind cooldown err = %v", err)
	}
	reminded, err = st.RemindPromotionApproval(ctx, space.ID, project.ID, remindable.ID, firstRemind.Add(6*time.Minute), 5*time.Minute)
	if err != nil || reminded.ReminderCount != 2 {
		t.Fatalf("second remind approval = %+v err=%v", reminded, err)
	}
	// 2h TTL：剩余 20 分钟时触发一次自动提醒，再次领取为空。
	due, err := st.ClaimPromotionApprovalReminders(ctx, base.Add(2*time.Hour-20*time.Minute))
	if err != nil {
		t.Fatalf("ClaimPromotionApprovalReminders: %v", err)
	}
	foundDue := false
	for _, item := range due {
		if item.ID == remindable.ID && item.ExpiryRemindedAt != nil {
			foundDue = true
		}
	}
	if !foundDue {
		t.Fatalf("due reminders = %+v", due)
	}
	again, err := st.ClaimPromotionApprovalReminders(ctx, base.Add(2*time.Hour-15*time.Minute))
	if err != nil {
		t.Fatalf("second ClaimPromotionApprovalReminders: %v", err)
	}
	for _, item := range again {
		if item.ID == remindable.ID {
			t.Fatalf("approval reminded twice: %+v", item)
		}
	}
	// 过期后人工催办返回 APPROVAL_NOT_PENDING。
	if _, err := st.RemindPromotionApproval(ctx, space.ID, project.ID, remindable.ID, base.Add(3*time.Hour), 5*time.Minute); !errors.Is(err, store.ErrApprovalNotPending) {
		t.Fatalf("remind expired approval err = %v", err)
	}
}
