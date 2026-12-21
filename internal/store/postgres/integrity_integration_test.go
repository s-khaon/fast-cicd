// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func integrationURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	return url
}

func newIntegrationStore(t *testing.T, ctx context.Context, url string) *Postgres {
	t.Helper()
	if err := Migrate(ctx, url); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	st, err := New(ctx, url)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

func ownerRoleID(t *testing.T, ctx context.Context, conn interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := conn.QueryRow(ctx, `SELECT id FROM role WHERE space_id IS NULL AND name = 'owner'`).Scan(&id); err != nil {
		t.Fatalf("read owner role: %v", err)
	}
	return id
}

// TestOwnerTransferIntegration 覆盖真实 PG 下的 owner 转让：成功、降级、回滚与并发。
func TestOwnerTransferIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	newUser := func(prefix string) model.User {
		user, err := st.CreateUser(ctx, store.CreateUserParams{
			Email:        prefix + "-" + uuid.NewString() + "@example.com",
			PasswordHash: "x", DisplayName: prefix,
		})
		if err != nil {
			t.Fatalf("CreateUser(%s): %v", prefix, err)
		}
		return user
	}
	oldOwner := newUser("old-owner")
	newOwner := newUser("new-owner")
	third := newUser("third")
	outsider := newUser("outsider")

	space, err := st.CreateSpaceWithOwner(ctx, "Transfer", "transfer-"+uuid.NewString()[:8], model.SpaceTeam, oldOwner.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	for _, id := range []uuid.UUID{newOwner.ID, third.ID} {
		if _, err := st.AddMember(ctx, space.ID, id, model.RoleAdmin); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
	}
	ownerRole := ownerRoleID(t, ctx, st.pool)

	// 非成员转让失败且不留下任何部分变更。
	if _, err := st.TransferSpaceOwner(ctx, space.ID, outsider.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("transfer to non-member err = %v, want ErrNotFound", err)
	}
	assertSpaceOwner(t, ctx, st, space.ID, oldOwner.ID, ownerRole)

	// 成功转让：新 owner 提升、原 owner 降为 admin，role 文本与 role_id 双写一致。
	updated, err := st.TransferSpaceOwner(ctx, space.ID, newOwner.ID)
	if err != nil {
		t.Fatalf("TransferSpaceOwner: %v", err)
	}
	if updated.OwnerUserID != newOwner.ID {
		t.Fatalf("space.owner_user_id = %s, want %s", updated.OwnerUserID, newOwner.ID)
	}
	assertSpaceOwner(t, ctx, st, space.ID, newOwner.ID, ownerRole)
	oldMembership, err := st.GetMembership(ctx, space.ID, oldOwner.ID)
	if err != nil {
		t.Fatalf("GetMembership(old): %v", err)
	}
	if oldMembership.Role != model.RoleAdmin {
		t.Fatalf("old owner role = %s, want admin", oldMembership.Role)
	}

	// 旧写法（只写 role 文本）由触发器补齐 role_id，且不会再产生第二个 owner。
	var legacyUser = newUser("legacy")
	if _, err := st.pool.Exec(ctx, `INSERT INTO membership (space_id, user_id, role) VALUES ($1, $2, 'viewer')`, space.ID, legacyUser.ID); err != nil {
		t.Fatalf("legacy role-only insert: %v", err)
	}
	var legacyRole, legacyRoleID string
	if err := st.pool.QueryRow(ctx, `SELECT role, role_id::text FROM membership WHERE space_id=$1 AND user_id=$2`, space.ID, legacyUser.ID).
		Scan(&legacyRole, &legacyRoleID); err != nil {
		t.Fatalf("read legacy membership: %v", err)
	}
	if legacyRole != model.RoleViewer || legacyRoleID == "" || legacyRoleID == uuid.Nil.String() {
		t.Fatalf("legacy membership role=%s role_id=%s", legacyRole, legacyRoleID)
	}
	if _, err := st.pool.Exec(ctx, `INSERT INTO membership (space_id, user_id, role, role_id) VALUES ($1,$2,'owner',$3)`,
		space.ID, third.ID, ownerRole); err == nil {
		t.Fatal("second owner insert must violate membership_one_owner")
	}

	// 并发转让：多个请求串行化，最终仍只有一个 owner 且与 space.owner_user_id 一致。
	targets := []uuid.UUID{third.ID, oldOwner.ID, newOwner.ID}
	var wg sync.WaitGroup
	errs := make([]error, len(targets))
	start := make(chan struct{})
	for i, target := range targets {
		wg.Add(1)
		go func(i int, target uuid.UUID) {
			defer wg.Done()
			<-start
			_, errs[i] = st.TransferSpaceOwner(context.Background(), space.ID, target)
		}(i, target)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent transfer[%d] err = %v", i, err)
		}
	}
	var finalOwner uuid.UUID
	if err := st.pool.QueryRow(ctx, `SELECT owner_user_id FROM space WHERE id=$1`, space.ID).Scan(&finalOwner); err != nil {
		t.Fatal(err)
	}
	assertSpaceOwner(t, ctx, st, space.ID, finalOwner, ownerRole)
}

func assertSpaceOwner(t *testing.T, ctx context.Context, st *Postgres, spaceID, wantOwner, ownerRole uuid.UUID) {
	t.Helper()
	var owners int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM membership WHERE space_id=$1 AND role_id=$2`, spaceID, ownerRole).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 1 {
		t.Fatalf("owner memberships = %d, want 1", owners)
	}
	var ownerID uuid.UUID
	if err := st.pool.QueryRow(ctx, `
		SELECT m.user_id FROM membership m JOIN space s ON s.id=m.space_id
		WHERE m.space_id=$1 AND m.role_id=$2 AND m.user_id=s.owner_user_id`, spaceID, ownerRole).Scan(&ownerID); err != nil {
		t.Fatalf("owner membership does not match space.owner_user_id: %v", err)
	}
	if ownerID != wantOwner {
		t.Fatalf("owner = %s, want %s", ownerID, wantOwner)
	}
	var mismatched int
	if err := st.pool.QueryRow(ctx, `
		SELECT count(*) FROM membership m
		JOIN role r ON r.id = m.role_id
		WHERE m.space_id=$1 AND m.role <> CASE WHEN r.name IN ('owner','admin','viewer') THEN r.name ELSE 'member' END`,
		spaceID).Scan(&mismatched); err != nil {
		t.Fatal(err)
	}
	if mismatched != 0 {
		t.Fatalf("%d membership rows have role/role_id mismatch", mismatched)
	}
}

// TestProjectAppNameUniquenessIntegration 验证 app_name 在空间内唯一，跨空间互不影响。
func TestProjectAppNameUniquenessIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	user, err := st.CreateUser(ctx, store.CreateUserParams{Email: "appname-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "appname"})
	if err != nil {
		t.Fatal(err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "AppName", "appname-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	create := func(spaceID uuid.UUID, name, appName string) (model.Project, error) {
		return st.CreateProject(ctx, model.Project{
			ID: uuid.New(), SpaceID: spaceID, Name: name, AppName: appName,
			SourceKind: model.SourceGitLab, DockerfilePath: "Dockerfile", Status: model.ProjectReady,
		}, model.SourceConnection{Kind: model.SourceGitLab})
	}
	first, err := create(space.ID, "Alpha App", "alpha-app")
	if err != nil {
		t.Fatalf("CreateProject(first): %v", err)
	}
	if first.AppName != "alpha-app" {
		t.Fatalf("app_name = %s", first.AppName)
	}
	// 不同项目名但同一 app_name：拒绝，避免覆盖同一个 Deployment/Service/Ingress。
	if _, err := create(space.ID, "Alpha-App", "alpha-app"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate app_name err = %v, want ErrConflict", err)
	}
	otherSpace, err := st.CreateSpaceWithOwner(ctx, "AppName2", "appname2-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(otherSpace.ID, "Alpha App", "alpha-app"); err != nil {
		t.Fatalf("same app_name in another space should be allowed: %v", err)
	}
}

type deployFixture struct {
	Space    model.Space
	Project  model.Project
	Target   model.Target
	Artifact model.ImageArtifact
	Spec     model.DeploymentSpec
	User     model.User
}

func newDeployFixture(t *testing.T, ctx context.Context, st *Postgres, appName string) deployFixture {
	t.Helper()
	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "deploy-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "deploy",
	})
	if err != nil {
		t.Fatal(err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Deploy", "deploy-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	cred, err := st.CreateCredential(ctx, model.Credential{
		ID: uuid.New(), SpaceID: space.ID, OwnerUserID: user.ID, Visibility: "space",
		Type: model.CredentialSAToken, AllowedUses: []string{"kube_deploy"}, PayloadEnc: "v1:c", Fingerprint: "sha256:deploy",
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := st.CreateTarget(ctx, model.Target{
		SpaceID: space.ID, Name: "dev", APIServer: "https://k3s.example.com:6443",
		CredentialID: cred.ID, Namespace: "apps", IngressClass: "traefik",
	})
	if err != nil {
		t.Fatal(err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "Project " + appName, AppName: appName,
		SourceKind: model.SourceGitLab, RepoRef: "group/" + appName, DockerfilePath: "Dockerfile",
		TargetID: &target.ID, ImageRepository: "team/" + appName, Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	build, _, err := st.CreateBuild(ctx, model.Build{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, CommitSHA: strings.Repeat("a", 40),
		IdempotencyKey: "deploy-" + uuid.NewString(), Status: model.BuildQueued,
		ConfigJSON: json.RawMessage(`{}`), BuildArgs: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateBuildStatus(ctx, build.ID, model.BuildQueued, model.BuildSucceeded, "", "", true); err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("d", 64)
	artifact, err := st.InsertImageArtifact(ctx, model.ImageArtifact{
		BuildID: build.ID, Registry: "harbor.example.com", Repository: "team/" + appName,
		Tag: "main-" + appName, Tags: []string{"main-" + appName}, Digest: digest, Size: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	createdBy := user.ID
	appSpec := json.RawMessage(`{"app":{"name":"` + appName + `"}}`)
	spec, err := st.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID: space.ID, ProjectID: project.ID, ImageArtifactID: artifact.ID, Revision: 1,
		AppSpecJSON: appSpec, AppSpecHash: "hash-" + appName, EvidenceJSON: json.RawMessage(`{"fields":{}}`),
		EvidenceHash: "evidence", ValidationJSON: json.RawMessage(`{}`), Status: model.SpecPendingConfirm,
		AIProvider: "mock", CreatedBy: &createdBy,
	})
	if err != nil {
		t.Fatal(err)
	}
	return deployFixture{Space: space, Project: project, Target: target, Artifact: artifact, Spec: spec, User: user}
}

func (f deployFixture) newPlan(t *testing.T, ctx context.Context, st *Postgres) model.DeployPlan {
	t.Helper()
	planHash := strings.ReplaceAll(uuid.NewString(), "-", "") + strings.ReplaceAll(uuid.NewString(), "-", "")
	plan, err := st.CreateDeployPlan(ctx, model.DeployPlan{
		SpaceID: f.Space.ID, SpecID: f.Spec.ID, PlanHash: planHash, AppSpecHash: f.Spec.AppSpecHash,
		ImageDigest: f.Artifact.Digest, TargetID: f.Target.ID, Namespace: f.Target.Namespace,
		ManifestYAML: "kind: Deployment\n", ManifestHash: "manifest", ExpiresAt: time.Now().Add(time.Hour),
		ConfirmedBy: f.User.ID,
	})
	if err != nil {
		t.Fatalf("CreateDeployPlan: %v", err)
	}
	return plan
}

func (f deployFixture) deploymentFor(plan model.DeployPlan) model.Deployment {
	return model.Deployment{
		SpaceID: f.Space.ID, ProjectID: f.Project.ID, SpecID: f.Spec.ID, PlanID: plan.ID,
		PlanHash: plan.PlanHash, TargetID: f.Target.ID, Namespace: f.Target.Namespace,
		AppName: f.Project.AppName, ImageDigest: f.Artifact.Digest, Status: model.DeployQueued,
		AppSpecJSON: f.Spec.AppSpecJSON, ManifestYAML: "kind: Deployment\n", HealthResult: json.RawMessage(`{}`),
	}
}

func createConcurrently(t *testing.T, st *Postgres, deployments []model.Deployment) []error {
	t.Helper()
	errs := make([]error, len(deployments))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range deployments {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = st.CreateDeploymentFromPlan(context.Background(), deployments[i])
		}(i)
	}
	close(start)
	wg.Wait()
	return errs
}

// TestDeploymentConcurrencyIntegration 验证 (target, namespace) 锁下 revision 串行、并发冲突可识别、回滚归属正确。
func TestDeploymentConcurrencyIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	fixture := newDeployFixture(t, ctx, st, "alpha-app")

	// 第一波：8 个并发部署抢同一 app，只能有一个成功。
	const workers = 8
	batch := make([]model.Deployment, workers)
	for i := range batch {
		batch[i] = fixture.deploymentFor(fixture.newPlan(t, ctx, st))
	}
	errs := createConcurrently(t, st, batch)
	successes, conflicts := 0, 0
	for i, err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, store.ErrDeployInProgress), errors.Is(err, store.ErrDeployLocked):
			conflicts++
		default:
			t.Fatalf("concurrent deploy[%d] unexpected error: %v", i, err)
		}
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, workers-1)
	}

	deployments, err := st.ListDeploymentsByProject(ctx, fixture.Project.ID, 10)
	if err != nil || len(deployments) != 1 {
		t.Fatalf("ListDeploymentsByProject: %v count=%d", err, len(deployments))
	}
	first := deployments[0]
	if first.Revision != 1 {
		t.Fatalf("first revision = %d, want 1", first.Revision)
	}
	if _, err := st.UpdateDeploymentStatus(ctx, first.ID, model.DeployQueued, model.DeploySucceeded, "", "", nil, false, true); err != nil {
		t.Fatalf("finish first deployment: %v", err)
	}

	// 第二波：上一个已结束，新部署分配到 revision 2。
	secondPlan := fixture.newPlan(t, ctx, st)
	second, err := st.CreateDeploymentFromPlan(ctx, fixture.deploymentFor(secondPlan))
	if err != nil {
		t.Fatalf("second deployment: %v", err)
	}
	if second.Revision != 2 {
		t.Fatalf("second revision = %d, want 2", second.Revision)
	}
	// 同一个 plan 不能重复占用。
	if _, err := st.CreateDeploymentFromPlan(ctx, fixture.deploymentFor(secondPlan)); !errors.Is(err, store.ErrPlanAlreadyUsed) {
		t.Fatalf("reuse plan err = %v, want ErrPlanAlreadyUsed", err)
	}
	if _, err := st.UpdateDeploymentStatus(ctx, second.ID, model.DeployQueued, model.DeploySucceeded, "", "", nil, false, true); err != nil {
		t.Fatal(err)
	}

	// 回滚归属：同一 target/namespace 下另一个项目（不同 app_name）的部署不能串到本项目。
	other, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: fixture.Space.ID, Name: "Project beta-app", AppName: "beta-app",
		SourceKind: model.SourceGitLab, RepoRef: "group/beta-app", DockerfilePath: "Dockerfile",
		TargetID: &fixture.Target.ID, ImageRepository: "team/beta-app", Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	otherSpec, err := st.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID: fixture.Space.ID, ProjectID: other.ID, ImageArtifactID: fixture.Artifact.ID, Revision: 1,
		AppSpecJSON: json.RawMessage(`{"app":{"name":"beta-app"}}`), AppSpecHash: "hash-beta",
		EvidenceJSON: json.RawMessage(`{"fields":{}}`), EvidenceHash: "e", ValidationJSON: json.RawMessage(`{}`),
		Status: model.SpecPendingConfirm, AIProvider: "mock",
	})
	if err != nil {
		t.Fatal(err)
	}
	otherPlanHash := strings.ReplaceAll(uuid.NewString(), "-", "") + strings.ReplaceAll(uuid.NewString(), "-", "")
	otherPlan, err := st.CreateDeployPlan(ctx, model.DeployPlan{
		SpaceID: fixture.Space.ID, SpecID: otherSpec.ID, PlanHash: otherPlanHash, AppSpecHash: otherSpec.AppSpecHash,
		ImageDigest: "sha256:" + strings.Repeat("f", 64), TargetID: fixture.Target.ID,
		Namespace: fixture.Target.Namespace, ManifestYAML: "kind: Deployment\n", ManifestHash: "m",
		ExpiresAt: time.Now().Add(time.Hour), ConfirmedBy: fixture.User.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherDeployment, err := st.CreateDeploymentFromPlan(ctx, model.Deployment{
		SpaceID: fixture.Space.ID, ProjectID: other.ID, SpecID: otherSpec.ID, PlanID: otherPlan.ID,
		PlanHash: otherPlan.PlanHash, TargetID: fixture.Target.ID, Namespace: fixture.Target.Namespace,
		AppName: "beta-app", ImageDigest: otherPlan.ImageDigest, Status: model.DeployQueued,
		AppSpecJSON: otherSpec.AppSpecJSON, ManifestYAML: "kind: Deployment\n", HealthResult: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("other project deployment: %v", err)
	}
	if otherDeployment.Revision != 1 {
		t.Fatalf("other project revision = %d, want 1", otherDeployment.Revision)
	}
	if _, err := st.UpdateDeploymentStatus(ctx, otherDeployment.ID, model.DeployQueued, model.DeploySucceeded, "", "", nil, false, true); err != nil {
		t.Fatal(err)
	}

	previous, err := st.LatestSuccessfulDeployment(ctx, fixture.Target.ID, fixture.Target.Namespace, "alpha-app", 3)
	if err != nil || previous.ID != second.ID || previous.ProjectID != fixture.Project.ID {
		t.Fatalf("alpha rollback previous = %+v err=%v", previous, err)
	}
	otherPrevious, err := st.LatestSuccessfulDeployment(ctx, fixture.Target.ID, fixture.Target.Namespace, "beta-app", 2)
	if err != nil || otherPrevious.ID != otherDeployment.ID {
		t.Fatalf("beta rollback previous = %+v err=%v", otherPrevious, err)
	}
}

// TestBuildIdempotencyIntegration 验证幂等键覆盖 build_args/registry/repository，且真实 PG 上参数相同才复用。
func TestBuildIdempotencyIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	user, err := st.CreateUser(ctx, store.CreateUserParams{Email: "buildkey-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "buildkey"})
	if err != nil {
		t.Fatal(err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "BuildKey", "buildkey-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "Build Key App", AppName: "build-key-app",
		SourceKind: model.SourceGitLab, RepoRef: "group/app", DockerfilePath: "Dockerfile", Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab})
	if err != nil {
		t.Fatal(err)
	}

	base := model.BuildKeyInput{
		SpaceID: space.ID.String(), ProjectID: project.ID.String(), CommitSHA: strings.Repeat("b", 40),
		Ref: "main", DockerfilePath: "Dockerfile", ImageRegistry: "harbor.example.com",
		ImageRepository: "team/build-key-app", RegistryCredentialID: uuid.NewString(),
		BuildArgsHash: model.BuildArgsHash(map[string]string{"VERSION": "1"}),
	}
	create := func(in model.BuildKeyInput) (model.Build, bool) {
		t.Helper()
		build, reused, err := st.CreateBuild(ctx, model.Build{
			ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, CommitSHA: in.CommitSHA,
			Ref: in.Ref, IdempotencyKey: model.BuildIdempotencyKey(in), Status: model.BuildQueued,
			ConfigJSON: json.RawMessage(`{}`), BuildArgs: json.RawMessage(`{"VERSION":"1"}`),
		})
		if err != nil {
			t.Fatalf("CreateBuild: %v", err)
		}
		return build, reused
	}

	first, reused := create(base)
	if reused {
		t.Fatal("first build must not be reused")
	}
	same, reused := create(base)
	if !reused || same.ID != first.ID {
		t.Fatalf("same inputs must reuse build: reused=%v id=%s want=%s", reused, same.ID, first.ID)
	}

	argsChanged := base
	argsChanged.BuildArgsHash = model.BuildArgsHash(map[string]string{"VERSION": "2"})
	if build, reused := create(argsChanged); reused || build.ID == first.ID {
		t.Fatal("different build_args must create a new build")
	}
	registryChanged := base
	registryChanged.ImageRegistry = "registry.example.com"
	if build, reused := create(registryChanged); reused || build.ID == first.ID {
		t.Fatal("different registry must create a new build")
	}
	repoChanged := base
	repoChanged.ImageRepository = "team/other-app"
	if build, reused := create(repoChanged); reused || build.ID == first.ID {
		t.Fatal("different repository must create a new build")
	}
	credChanged := base
	credChanged.RegistryCredentialID = uuid.NewString()
	if build, reused := create(credChanged); reused || build.ID == first.ID {
		t.Fatal("different registry credential must create a new build")
	}
	if model.BuildArgsHash(map[string]string{"A": "1", "B": "2"}) != model.BuildArgsHash(map[string]string{"B": "2", "A": "1"}) {
		t.Fatal("build_args hash must be order independent")
	}
}

// TestAuditRetentionIntegration 验证删除空间/用户被拒绝，审计与状态迁移不会被静默抹掉。
func TestAuditRetentionIntegration(t *testing.T) {
	url := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st := newIntegrationStore(t, ctx, url)

	user, err := st.CreateUser(ctx, store.CreateUserParams{Email: "audit-" + uuid.NewString() + "@example.com", PasswordHash: "x", DisplayName: "audit"})
	if err != nil {
		t.Fatal(err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Audit", "audit-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InsertAuditEvent(ctx, model.AuditEvent{
		SpaceID: &space.ID, ActorID: &user.ID, Action: "test.retention", ResourceType: "space",
		ResourceID: space.ID.String(), Result: "SUCCESS",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertStateTransition(ctx, model.StateTransition{
		SpaceID: &space.ID, ResourceType: "space", ResourceID: space.ID, FromState: "", ToState: "ACTIVE", ActorID: &user.ID,
	}); err != nil {
		t.Fatal(err)
	}

	for _, fk := range []string{"audit_event_space_id_fkey", "audit_event_actor_id_fkey", "state_transition_space_id_fkey", "state_transition_actor_id_fkey"} {
		var action string
		if err := st.pool.QueryRow(ctx, `
			SELECT confdeltype::text FROM pg_constraint WHERE conname = $1`, fk).Scan(&action); err != nil {
			t.Fatalf("constraint %s: %v", fk, err)
		}
		if action != "a" {
			t.Fatalf("constraint %s confdeltype = %s, want a (NO ACTION)", fk, action)
		}
	}

	if _, err := st.pool.Exec(ctx, `DELETE FROM space WHERE id = $1`, space.ID); err == nil {
		t.Fatal("deleting a space with audit history must be rejected")
	}
	if _, err := st.pool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, user.ID); err == nil {
		t.Fatal("deleting a user with audit history must be rejected")
	}
	var audits, transitions int
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE space_id=$1`, space.ID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if err := st.pool.QueryRow(ctx, `SELECT count(*) FROM state_transition WHERE space_id=$1`, space.ID).Scan(&transitions); err != nil {
		t.Fatal(err)
	}
	if audits != 1 || transitions != 1 {
		t.Fatalf("audit=%d transitions=%d, want 1/1 (must be retained)", audits, transitions)
	}
}

// ---------------------------------------------------------------------------
// 0011 旧库升级测试：在独立 schema 中只应用 0001–0010，写入历史脏数据后执行 0011。
// ---------------------------------------------------------------------------

func isolatedSchema(t *testing.T, ctx context.Context, baseURL string) string {
	t.Helper()
	admin, err := pgx.Connect(ctx, baseURL)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer admin.Close(context.Background())
	schema := "ephemeral_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, `CREATE SCHEMA `+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Skipf("无法创建隔离 schema（需要建库权限）: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(cleanupCtx, baseURL)
		if err != nil {
			return
		}
		defer conn.Close(context.Background())
		_, _ = conn.Exec(cleanupCtx, `DROP SCHEMA IF EXISTS `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
	})
	parsed, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// applyMigrationsBefore 把 0001–0010 应用到隔离 schema，并写入 checksum 记录。
func applyMigrationsBefore(t *testing.T, ctx context.Context, schemaURL, upto string) {
	t.Helper()
	conn, err := pgx.Connect(ctx, schemaURL)
	if err != nil {
		t.Fatalf("connect schema: %v", err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY,
		checksum text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	files, err := migrationFiles()
	if err != nil {
		t.Fatalf("migrationFiles: %v", err)
	}
	sort.Strings(files)
	for _, name := range files {
		if name >= upto {
			break
		}
		body, err := migrationFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := conn.Exec(ctx, string(body)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		sum := sha256.Sum256(body)
		if _, err := conn.Exec(ctx, `INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)`,
			name, hex.EncodeToString(sum[:])); err != nil {
			t.Fatalf("record %s: %v", name, err)
		}
	}
}

func TestMigration0011RepairsLegacyOwners(t *testing.T) {
	baseURL := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schemaURL := isolatedSchema(t, ctx, baseURL)
	applyMigrationsBefore(t, ctx, schemaURL, "0011_data_integrity.sql")

	conn, err := pgx.Connect(ctx, schemaURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(context.Background())

	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}
	newUser := func(email string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := conn.QueryRow(ctx, `INSERT INTO "user" (email, password_hash, display_name)
			VALUES ($1, 'x', 'u') RETURNING id`, email).Scan(&id); err != nil {
			t.Fatalf("insert user: %v", err)
		}
		return id
	}
	var ownerRole, adminRole, memberRole uuid.UUID
	if err := conn.QueryRow(ctx, `SELECT id FROM role WHERE space_id IS NULL AND name='owner'`).Scan(&ownerRole); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT id FROM role WHERE space_id IS NULL AND name='admin'`).Scan(&adminRole); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT id FROM role WHERE space_id IS NULL AND name='member'`).Scan(&memberRole); err != nil {
		t.Fatal(err)
	}

	owner := newUser("legacy-owner@example.com")
	multiA := newUser("legacy-multi-a@example.com")
	multiB := newUser("legacy-multi-b@example.com")
	absent := newUser("legacy-absent@example.com")

	var spaceID uuid.UUID
	if err := conn.QueryRow(ctx, `INSERT INTO space (type, name, slug, owner_user_id)
		VALUES ('team', 'Legacy', 'legacy-space', $1) RETURNING id`, owner).Scan(&spaceID); err != nil {
		t.Fatalf("insert space: %v", err)
	}
	// 历史脏数据：owner_user_id 的角色是 member，另外两行 role_id 都是 owner（role 文本不同）。
	mustExec(`INSERT INTO membership (space_id, user_id, role, role_id) VALUES ($1,$2,'member',$3)`, spaceID, owner, memberRole)
	mustExec(`INSERT INTO membership (space_id, user_id, role, role_id) VALUES ($1,$2,'owner',$3)`, spaceID, multiA, ownerRole)
	mustExec(`INSERT INTO membership (space_id, user_id, role, role_id) VALUES ($1,$2,'admin',$3)`, spaceID, multiB, ownerRole)

	// 第二个空间：owner_user_id 完全不是成员。
	var orphanSpace uuid.UUID
	if err := conn.QueryRow(ctx, `INSERT INTO space (type, name, slug, owner_user_id)
		VALUES ('team', 'Orphan', 'orphan-space', $1) RETURNING id`, absent).Scan(&orphanSpace); err != nil {
		t.Fatalf("insert orphan space: %v", err)
	}
	// 项目 app_name 回填：无部署/spec 时使用项目名 slug。
	var projectID uuid.UUID
	if err := conn.QueryRow(ctx, `INSERT INTO project (space_id, name, source_kind, status)
		VALUES ($1, 'Legacy App', 'github', 'READY') RETURNING id`, spaceID).Scan(&projectID); err != nil {
		t.Fatalf("insert project: %v", err)
	}

	if err := Migrate(ctx, schemaURL); err != nil {
		t.Fatalf("Migrate 0011: %v", err)
	}

	var owners int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM membership WHERE space_id=$1 AND role_id=$2`, spaceID, ownerRole).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 1 {
		t.Fatalf("owner count = %d, want 1", owners)
	}
	var ownerOfSpace uuid.UUID
	if err := conn.QueryRow(ctx, `SELECT user_id FROM membership WHERE space_id=$1 AND role_id=$2`, spaceID, ownerRole).Scan(&ownerOfSpace); err != nil {
		t.Fatal(err)
	}
	if ownerOfSpace != owner {
		t.Fatalf("owner = %s, want space.owner_user_id %s", ownerOfSpace, owner)
	}
	var role string
	if err := conn.QueryRow(ctx, `SELECT role FROM membership WHERE space_id=$1 AND user_id=$2`, spaceID, multiB).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != model.RoleAdmin {
		t.Fatalf("demoted member role = %s, want admin", role)
	}
	var orphanOwner uuid.UUID
	if err := conn.QueryRow(ctx, `SELECT user_id FROM membership WHERE space_id=$1 AND role_id=$2`, orphanSpace, ownerRole).Scan(&orphanOwner); err != nil {
		t.Fatalf("orphan space owner membership missing: %v", err)
	}
	if orphanOwner != absent {
		t.Fatalf("orphan space owner = %s, want %s", orphanOwner, absent)
	}
	var appName string
	if err := conn.QueryRow(ctx, `SELECT app_name FROM project WHERE id=$1`, projectID).Scan(&appName); err != nil {
		t.Fatal(err)
	}
	if appName != "legacy-app" {
		t.Fatalf("app_name = %s, want legacy-app", appName)
	}

	// 0011 之后：role_id 维度唯一 + role 文本由 role_id 派生。
	if _, err := conn.Exec(ctx, `INSERT INTO membership (space_id, user_id, role, role_id) VALUES ($1,$2,'owner',$3)`,
		spaceID, multiA, ownerRole); err == nil {
		t.Fatal("second owner by role_id must violate membership_one_owner")
	}
	mustExec(`INSERT INTO membership (space_id, user_id, role) VALUES ($1,$2,'viewer')`, spaceID, newUser("legacy-viewer@example.com"))
	var derivedRole, derivedRoleID string
	if err := conn.QueryRow(ctx, `SELECT m.role, m.role_id::text FROM membership m
		JOIN "user" u ON u.id=m.user_id WHERE m.space_id=$1 AND u.email='legacy-viewer@example.com'`, spaceID).
		Scan(&derivedRole, &derivedRoleID); err != nil {
		t.Fatal(err)
	}
	if derivedRole != model.RoleViewer || derivedRoleID == "" {
		t.Fatalf("trigger did not derive role_id: role=%s role_id=%s", derivedRole, derivedRoleID)
	}
}

func TestMigration0011RejectsDuplicateAppName(t *testing.T) {
	baseURL := integrationURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schemaURL := isolatedSchema(t, ctx, baseURL)
	applyMigrationsBefore(t, ctx, schemaURL, "0011_data_integrity.sql")

	conn, err := pgx.Connect(ctx, schemaURL)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(context.Background())
	var userID, spaceID uuid.UUID
	if err := conn.QueryRow(ctx, `INSERT INTO "user" (email, password_hash, display_name)
		VALUES ('dup-' || gen_random_uuid() || '@example.com', 'x', 'u') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `INSERT INTO space (type, name, slug, owner_user_id)
		VALUES ('team', 'Dup', 'dup-space', $1) RETURNING id`, userID).Scan(&spaceID); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"A B", "A-B"} {
		if _, err := conn.Exec(ctx, `INSERT INTO project (space_id, name, source_kind, status)
			VALUES ($1, $2, 'github', 'READY')`, spaceID, name); err != nil {
			t.Fatalf("insert project %q: %v", name, err)
		}
	}

	err = Migrate(ctx, schemaURL)
	if err == nil {
		t.Fatal("0011 must fail on duplicate app_name instead of silently rewriting data")
	}
	if !strings.Contains(err.Error(), "app_name") || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("error must explain duplicate app_name: %v", err)
	}
}
