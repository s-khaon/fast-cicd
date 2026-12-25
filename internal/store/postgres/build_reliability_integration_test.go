// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func TestBuildRecoveryAndProjectConcurrencyIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "recover-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "recover",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Recover", "recover-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "recover-app", SourceKind: model.SourceGitLab,
		RepoRef: "group/app", DockerfilePath: "Dockerfile", Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// 清空活动队列，保证断言只针对本测试创建的构建。
	if _, err := st.pool.Exec(ctx, `
		UPDATE build SET status='FAILED', error_code='BUILD_LEASE_EXPIRED', cancel_requested=true, finished_at=now()
		WHERE status IN ('QUEUED', 'BUILDING', 'PUSHING')`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.pool.Exec(ctx, `UPDATE project SET max_concurrent_builds=1 WHERE id=$1`, project.ID); err != nil {
		t.Fatal(err)
	}

	// 项目级构建并发上限：已有活动构建时，其他 Runner 不能再领取同项目的排队构建。
	b1 := createOpsBuild(t, ctx, st, space.ID, project.ID)
	if _, err := st.pool.Exec(ctx, `UPDATE build SET created_at=now() - interval '2 seconds' WHERE id=$1`, b1.ID); err != nil {
		t.Fatal(err)
	}
	b2 := createOpsBuild(t, ctx, st, space.ID, project.ID)
	claimed, ok, err := st.ClaimBuild(ctx, "runner-a", time.Minute)
	if err != nil || !ok || claimed.ID != b1.ID {
		t.Fatalf("first claim = %+v ok=%v err=%v", claimed, ok, err)
	}
	if _, ok, err := st.ClaimBuild(ctx, "runner-b", time.Minute); err != nil || ok {
		t.Fatalf("claim must be blocked by project concurrency limit: ok=%v err=%v", ok, err)
	}
	gotB2, err := st.GetBuild(ctx, b2.ID)
	if err != nil || gotB2.Status != model.BuildQueued {
		t.Fatalf("b2 should stay QUEUED: %+v err=%v", gotB2, err)
	}
	if _, err := st.UpdateBuildStatus(ctx, b1.ID, model.BuildBuilding, model.BuildSucceeded, "", "", true); err != nil {
		t.Fatalf("complete b1: %v", err)
	}
	claimed2, ok, err := st.ClaimBuild(ctx, "runner-b", time.Minute)
	if err != nil || !ok || claimed2.ID != b2.ID {
		t.Fatalf("second claim after slot freed = %+v ok=%v err=%v", claimed2, ok, err)
	}
	if _, err := st.pool.Exec(ctx, `UPDATE project SET max_concurrent_builds=0 WHERE id=$1`, project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateBuildStatus(ctx, b2.ID, model.BuildBuilding, model.BuildSucceeded, "", "", true); err != nil {
		t.Fatalf("complete b2: %v", err)
	}

	// 租约过期但未耗尽重试：后台回收应放回 QUEUED，清除 Runner 绑定，可被重新领取。
	b3 := createOpsBuild(t, ctx, st, space.ID, project.ID)
	if _, ok, err := st.ClaimBuild(ctx, "runner-c", 10*time.Millisecond); err != nil || !ok {
		t.Fatalf("claim b3: ok=%v err=%v", ok, err)
	}
	time.Sleep(20 * time.Millisecond)
	failed, requeued, err := st.RecoverExpiredBuilds(ctx)
	if err != nil || failed != 0 || requeued != 1 {
		t.Fatalf("recover requeue = failed:%d requeued:%d err=%v", failed, requeued, err)
	}
	gotB3, err := st.GetBuild(ctx, b3.ID)
	if err != nil || gotB3.Status != model.BuildQueued || gotB3.RunnerID != "" || gotB3.StartedAt != nil {
		t.Fatalf("requeued b3 = %+v err=%v", gotB3, err)
	}
	claimed3, ok, err := st.ClaimBuild(ctx, "runner-d", time.Minute)
	if err != nil || !ok || claimed3.ID != b3.ID || claimed3.RunnerID != "runner-d" {
		t.Fatalf("reclaim b3 = %+v ok=%v err=%v", claimed3, ok, err)
	}

	// 连续过期达到上限：后台回收直接收敛为 BUILD_LEASE_EXPIRED。
	if _, err := st.pool.Exec(ctx, `
		UPDATE build SET lease_expires_at=now() - interval '1 minute', claim_count=3 WHERE id=$1`, b3.ID); err != nil {
		t.Fatal(err)
	}
	failed, requeued, err = st.RecoverExpiredBuilds(ctx)
	if err != nil || failed != 1 || requeued != 0 {
		t.Fatalf("recover exhausted = failed:%d requeued:%d err=%v", failed, requeued, err)
	}
	gotB3, err = st.GetBuild(ctx, b3.ID)
	if err != nil || gotB3.Status != model.BuildFailed || gotB3.ErrorCode != "BUILD_LEASE_EXPIRED" || gotB3.FinishedAt == nil {
		t.Fatalf("exhausted b3 = %+v err=%v", gotB3, err)
	}

	// 已请求取消且租约过期：后台回收收敛为 CANCELED，不得重新排队。
	b4 := createOpsBuild(t, ctx, st, space.ID, project.ID)
	if _, ok, err := st.ClaimBuild(ctx, "runner-e", time.Minute); err != nil || !ok {
		t.Fatalf("claim b4: ok=%v err=%v", ok, err)
	}
	if _, err := st.SetBuildCanceled(ctx, b4.ID); err != nil {
		t.Fatalf("SetBuildCanceled: %v", err)
	}
	if _, err := st.pool.Exec(ctx, `UPDATE build SET lease_expires_at=now() - interval '1 minute' WHERE id=$1`, b4.ID); err != nil {
		t.Fatal(err)
	}
	failed, requeued, err = st.RecoverExpiredBuilds(ctx)
	if err != nil || failed != 1 || requeued != 0 {
		t.Fatalf("recover canceled = failed:%d requeued:%d err=%v", failed, requeued, err)
	}
	gotB4, err := st.GetBuild(ctx, b4.ID)
	if err != nil || gotB4.Status != model.BuildFailed || gotB4.ErrorCode != "CANCELED" {
		t.Fatalf("canceled b4 = %+v err=%v", gotB4, err)
	}
}
