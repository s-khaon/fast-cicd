// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func TestPersonalSpaceUniqueIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "personal-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "personal",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := st.CreateSpaceWithOwner(ctx, "Personal", "personal-"+uuid.NewString()[:8], model.SpacePersonal, user.ID); err != nil {
		t.Fatalf("first personal space: %v", err)
	}
	// 0012 的唯一索引必须阻止同一用户创建第二个 personal 空间。
	_, err = st.CreateSpaceWithOwner(ctx, "Personal Again", "personal-"+uuid.NewString()[:8], model.SpacePersonal, user.ID)
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate personal space err = %v, want conflict", err)
	}
}

func createOpsBuild(t *testing.T, ctx context.Context, st *Postgres, spaceID, projectID uuid.UUID) model.Build {
	t.Helper()
	build, _, err := st.CreateBuild(ctx, model.Build{
		ID:             uuid.New(),
		SpaceID:        spaceID,
		ProjectID:      projectID,
		CommitSHA:      "0123456789abcdef0123456789abcdef01234567",
		Ref:            "main",
		IdempotencyKey: "ops-" + uuid.NewString(),
		Status:         model.BuildQueued,
		ConfigJSON:     json.RawMessage(`{}`),
		BuildArgs:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("CreateBuild: %v", err)
	}
	return build
}

func TestBuildLeaseReclaimIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "lease-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "lease",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Lease", "lease-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "lease-app", SourceKind: model.SourceGitLab,
		RepoRef: "group/app", DockerfilePath: "Dockerfile", Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// 其他集成测试可能在同一数据库留下未完成构建；先清空活动队列，确保断言针对本测试。
	if _, err := st.pool.Exec(ctx, `
		UPDATE build SET status='FAILED', error_code='BUILD_LEASE_EXPIRED', cancel_requested=true, finished_at=now()
		WHERE status IN ('QUEUED', 'BUILDING', 'PUSHING')`); err != nil {
		t.Fatal(err)
	}

	// 租约过期回收：runner-a 领取后不心跳，runner-b 可以在过期后重新领取同一构建。
	build := createOpsBuild(t, ctx, st, space.ID, project.ID)
	claimed, ok, err := st.ClaimBuild(ctx, "runner-a", 100*time.Millisecond)
	if err != nil || !ok || claimed.ID != build.ID || claimed.RunnerID != "runner-a" {
		t.Fatalf("first claim = %+v ok=%v err=%v", claimed, ok, err)
	}
	time.Sleep(150 * time.Millisecond)
	reclaimed, ok, err := st.ClaimBuild(ctx, "runner-b", time.Second)
	if err != nil || !ok || reclaimed.ID != build.ID || reclaimed.RunnerID != "runner-b" {
		t.Fatalf("reclaim = %+v ok=%v err=%v", reclaimed, ok, err)
	}
	var claimCount int
	if err := st.pool.QueryRow(ctx, `SELECT claim_count FROM build WHERE id=$1`, build.ID).Scan(&claimCount); err != nil {
		t.Fatal(err)
	}
	if claimCount != 2 {
		t.Fatalf("claim_count = %d, want 2", claimCount)
	}

	// 并发 claim 不得把同一构建发给两个 Runner。
	builds := make([]uuid.UUID, 0, 4)
	for i := 0; i < 4; i++ {
		builds = append(builds, createOpsBuild(t, ctx, st, space.ID, project.ID).ID)
	}
	claimedIDs := make([]uuid.UUID, 0, 4)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			item, ok, err := st.ClaimBuild(ctx, "runner-"+uuid.NewString(), time.Minute)
			if err != nil {
				t.Errorf("concurrent claim: %v", err)
				return
			}
			if ok {
				mu.Lock()
				claimedIDs = append(claimedIDs, item.ID)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(claimedIDs) != len(builds) {
		t.Fatalf("claimed %d builds, want %d", len(claimedIDs), len(builds))
	}
	seen := map[uuid.UUID]bool{}
	for _, id := range claimedIDs {
		if seen[id] {
			t.Fatalf("build %s claimed twice", id)
		}
		seen[id] = true
	}

	// 连续过期达到上限后收敛为失败，不再无限重领。
	stale := createOpsBuild(t, ctx, st, space.ID, project.ID)
	if _, err := st.pool.Exec(ctx, `
		UPDATE build SET status='BUILDING', claim_count=3, lease_expires_at=now() - interval '1 minute'
		WHERE id=$1`, stale.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.ClaimBuild(ctx, "runner-c", time.Minute); err != nil || ok {
		t.Fatalf("exhausted build must not be reclaimed: ok=%v err=%v", ok, err)
	}
	got, err := st.GetBuild(ctx, stale.ID)
	if err != nil || got.Status != model.BuildFailed || got.ErrorCode != "BUILD_LEASE_EXPIRED" {
		t.Fatalf("exhausted build = %+v err=%v", got, err)
	}
}

func createOpsDeployment(t *testing.T, ctx context.Context, st *Postgres) model.Deployment {
	t.Helper()
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "deploy-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "deploy",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Deploy", "deploy-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	cred, err := st.CreateCredential(ctx, model.Credential{
		ID: uuid.New(), SpaceID: space.ID, OwnerUserID: user.ID, Visibility: "space",
		Type: model.CredentialSAToken, AllowedUses: []string{"kube_deploy"},
		PayloadEnc: "v1:ciphertext", Fingerprint: "sha256:deploy",
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	target, err := st.CreateTarget(ctx, model.Target{
		SpaceID: space.ID, Name: "dev", APIServer: "https://k3s.example.com:6443",
		CredentialID: cred.ID, Namespace: "app-a", IngressClass: "traefik",
	})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "deploy-app", SourceKind: model.SourceGitLab,
		RepoRef: "group/app", DockerfilePath: "Dockerfile", TargetID: &target.ID, Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	build := createOpsBuild(t, ctx, st, space.ID, project.ID)
	if _, err := st.UpdateBuildStatus(ctx, build.ID, model.BuildQueued, model.BuildSucceeded, "", "", true); err != nil {
		t.Fatalf("finish build: %v", err)
	}
	digest := "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	artifact, err := st.InsertImageArtifact(ctx, model.ImageArtifact{
		BuildID: build.ID, Registry: "harbor.example.com", Repository: "team/deploy-app",
		Tag: "main-0123456", Tags: []string{"main-0123456"}, Digest: digest,
	})
	if err != nil {
		t.Fatalf("InsertImageArtifact: %v", err)
	}
	appSpec, _ := json.Marshal(appspec.AppSpec{SchemaVersion: appspec.SchemaVersion, App: appspec.AppInfo{Name: "deploy-app"}})
	createdBy := user.ID
	spec, err := st.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID: space.ID, ProjectID: project.ID, ImageArtifactID: artifact.ID, Revision: 1,
		AppSpecJSON: appSpec, AppSpecHash: "h1", EvidenceJSON: json.RawMessage(`{"fields":{}}`),
		EvidenceHash: "e1", ValidationJSON: json.RawMessage(`{}`), Status: model.SpecConfirmed,
		AIProvider: "mock", CreatedBy: &createdBy,
	})
	if err != nil {
		t.Fatalf("CreateDeploymentSpec: %v", err)
	}
	planHash := appspec.ComputePlanHash(appspec.PlanInput{
		SpecHash: spec.AppSpecHash, TargetID: target.ID.String(), Namespace: target.Namespace,
		ImageDigest: digest, IssuedAt: "2026-01-01T00:00:00Z",
	})
	plan, err := st.CreateDeployPlan(ctx, model.DeployPlan{
		SpaceID: space.ID, SpecID: spec.ID, PlanHash: planHash, AppSpecHash: spec.AppSpecHash,
		ImageDigest: digest, TargetID: target.ID, Namespace: target.Namespace,
		ManifestYAML: "kind: Deployment\n", ManifestHash: "mh", DiffYAML: "---\n",
		ExpiresAt: time.Now().Add(30 * time.Minute), ConfirmedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("CreateDeployPlan: %v", err)
	}
	deployment, err := st.CreateDeployment(ctx, model.Deployment{
		SpaceID: space.ID, ProjectID: project.ID, SpecID: spec.ID, PlanID: plan.ID, PlanHash: planHash,
		TargetID: target.ID, Namespace: target.Namespace, AppName: "deploy-app", Revision: 1,
		ImageDigest: digest, Status: model.DeployQueued, AppSpecJSON: appSpec,
		ManifestYAML: plan.ManifestYAML, HealthResult: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	return deployment
}

func TestDeploymentLeaseRecoveryIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	deployment := createOpsDeployment(t, ctx, st)
	if _, err := st.UpdateDeploymentStatus(ctx, deployment.ID, model.DeployQueued, model.DeployDeploying, "", "", nil, true, false); err != nil {
		t.Fatalf("start deployment: %v", err)
	}
	if err := st.StartDeploymentLease(ctx, deployment.ID, "pod-a", time.Minute); err != nil {
		t.Fatalf("start lease: %v", err)
	}
	if ok, err := st.RenewDeploymentLease(ctx, deployment.ID, "pod-b", time.Minute); err != nil || ok {
		t.Fatalf("wrong owner must not renew: ok=%v err=%v", ok, err)
	}
	if ok, err := st.RenewDeploymentLease(ctx, deployment.ID, "pod-a", time.Minute); err != nil || !ok {
		t.Fatalf("owner renew: ok=%v err=%v", ok, err)
	}

	// 租约过期：模拟控制面进程崩溃后，启动 reconciliation 必须把残留 DEPLOYING 收敛为可重试失败。
	if _, err := st.pool.Exec(ctx, `UPDATE deployment SET lease_expires_at=now() - interval '1 minute' WHERE id=$1`, deployment.ID); err != nil {
		t.Fatal(err)
	}
	n, err := st.RecoverExpiredDeployments(ctx)
	if err != nil || n < 1 {
		t.Fatalf("RecoverExpiredDeployments: n=%d err=%v", n, err)
	}
	got, err := st.GetDeployment(ctx, deployment.ID)
	if err != nil || got.Status != model.DeployFailed || got.ErrorCode != "DEPLOY_INTERRUPTED" {
		t.Fatalf("recovered deployment = %+v err=%v", got, err)
	}
	if ok, _ := st.RenewDeploymentLease(ctx, deployment.ID, "pod-a", time.Minute); ok {
		t.Fatal("recovered deployment must not be renewable")
	}

	// 旧数据没有 lease_expires_at：等同于无人持有，立即回收。
	if _, err := st.pool.Exec(ctx, `
		UPDATE deployment SET status='DEPLOYING', error_code='', finished_at=NULL,
			lease_expires_at=NULL
		WHERE id=$1`, deployment.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.RecoverExpiredDeployments(ctx); err != nil || n < 1 {
		t.Fatalf("recover legacy deployment: n=%d err=%v", n, err)
	}
	got, err = st.GetDeployment(ctx, deployment.ID)
	if err != nil || got.Status != model.DeployFailed || got.ErrorCode != "DEPLOY_INTERRUPTED" {
		t.Fatalf("legacy recovered deployment = %+v err=%v", got, err)
	}
}
