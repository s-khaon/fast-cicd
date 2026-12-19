// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// TestM2StoreIntegration 验证 AppSpec / DeployPlan 的真实 SQL 行为。
func TestM2StoreIntegration(t *testing.T) {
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
		Email:        "m2-" + uuid.NewString() + "@example.com",
		PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaA",
		DisplayName:  "M2 Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "M2 Team", "m2-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	cred, err := st.CreateCredential(ctx, model.Credential{
		ID:          uuid.New(),
		SpaceID:     space.ID,
		OwnerUserID: user.ID,
		Visibility:  "space",
		Type:        model.CredentialSAToken,
		AllowedUses: []string{"kube_deploy"},
		PayloadEnc:  "v1:ciphertext",
		Fingerprint: "sha256:m2",
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	target, err := st.CreateTarget(ctx, model.Target{
		SpaceID:      space.ID,
		Name:         "dev",
		APIServer:    "https://k3s.example.com:6443",
		CredentialID: cred.ID,
		Namespace:    "app-a",
		IngressClass: "traefik",
		BaseDomain:   "apps.example.com",
	})
	if err != nil {
		t.Fatalf("CreateTarget: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID:              uuid.New(),
		SpaceID:         space.ID,
		Name:            "m2-app",
		SourceKind:      model.SourceGitLab,
		RepoRef:         "group/app",
		DockerfilePath:  "Dockerfile",
		TargetID:        &target.ID,
		ImageRepository: "team/m2-app",
		Status:          model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	build, _, err := st.CreateBuild(ctx, model.Build{
		ID:             uuid.New(),
		SpaceID:        space.ID,
		ProjectID:      project.ID,
		CommitSHA:      "0123456789abcdef0123456789abcdef01234567",
		IdempotencyKey: "m2-" + uuid.NewString(),
		Status:         model.BuildQueued,
		ConfigJSON:     json.RawMessage(`{}`),
		BuildArgs:      json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("CreateBuild: %v", err)
	}
	if _, err := st.UpdateBuildStatus(ctx, build.ID, model.BuildQueued, model.BuildSucceeded, "", "", true); err != nil {
		t.Fatalf("UpdateBuildStatus: %v", err)
	}
	latestBuild, err := st.LatestSucceededBuild(ctx, project.ID)
	if err != nil || latestBuild.ID != build.ID {
		t.Fatalf("LatestSucceededBuild: %v id=%s", err, latestBuild.ID)
	}
	digest := "sha256:" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	artifact, err := st.InsertImageArtifact(ctx, model.ImageArtifact{
		BuildID: build.ID, Registry: "harbor.example.com", Repository: "team/m2-app",
		Tag: "main-0123456", Tags: []string{"main-0123456"}, Digest: digest, Size: 1024,
	})
	if err != nil {
		t.Fatalf("InsertImageArtifact: %v", err)
	}
	if got, err := st.GetImageArtifact(ctx, artifact.ID); err != nil || got.Digest != digest {
		t.Fatalf("GetImageArtifact: %v", err)
	}

	appSpec, _ := json.Marshal(appspec.AppSpec{SchemaVersion: appspec.SchemaVersion, App: appspec.AppInfo{Name: "m2-app"}})
	createdBy := user.ID
	spec, err := st.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID: space.ID, ProjectID: project.ID, ImageArtifactID: artifact.ID, Revision: 1,
		AppSpecJSON: appSpec, AppSpecHash: "h1", EvidenceJSON: json.RawMessage(`{"fields":{}}`),
		EvidenceHash: "e1", ValidationJSON: json.RawMessage(`{}`), Status: model.SpecPendingConfirm,
		AIProvider: "mock", AIModel: "rule-completion-v1", CreatedBy: &createdBy,
	})
	if err != nil {
		t.Fatalf("CreateDeploymentSpec: %v", err)
	}
	if got, err := st.GetDeploymentSpec(ctx, spec.ID); err != nil || got.Revision != 1 || got.SpaceID != space.ID {
		t.Fatalf("GetDeploymentSpec: %v %+v", err, got)
	}
	latestSpec, err := st.LatestDeploymentSpec(ctx, project.ID)
	if err != nil || latestSpec.ID != spec.ID {
		t.Fatalf("LatestDeploymentSpec: %v", err)
	}
	spec.Status = model.SpecConfirmed
	if _, err := st.UpdateDeploymentSpec(ctx, spec); err != nil {
		t.Fatalf("UpdateDeploymentSpec: %v", err)
	}
	spec2, err := st.CreateDeploymentSpec(ctx, model.DeploymentSpec{
		SpaceID: space.ID, ProjectID: project.ID, ImageArtifactID: artifact.ID, Revision: 2,
		AppSpecJSON: appSpec, AppSpecHash: "h2", EvidenceJSON: json.RawMessage(`{"fields":{}}`),
		EvidenceHash: "e2", ValidationJSON: json.RawMessage(`{}`), Status: model.SpecPendingConfirm,
		AIProvider: "mock",
	})
	if err != nil {
		t.Fatalf("CreateDeploymentSpec rev2: %v", err)
	}
	superseded, err := st.SupersedeOpenSpecs(ctx, project.ID, spec2.ID)
	if err != nil || len(superseded) != 1 || superseded[0] != spec.ID {
		t.Fatalf("SupersedeOpenSpecs: %v %v", err, superseded)
	}

	planHash := appspec.ComputePlanHash(appspec.PlanInput{
		SpecHash: spec2.AppSpecHash, TargetID: target.ID.String(), Namespace: target.Namespace,
		ImageDigest: digest, IssuedAt: "2026-01-01T00:00:00Z",
	})
	plan, err := st.CreateDeployPlan(ctx, model.DeployPlan{
		SpaceID: space.ID, SpecID: spec2.ID, PlanHash: planHash, AppSpecHash: spec2.AppSpecHash,
		ImageDigest: digest, TargetID: target.ID, Namespace: target.Namespace,
		IngressHost: "m2-app.apps.example.com", ManifestYAML: "kind: Deployment\n", ManifestHash: "mh",
		DiffYAML: "--- previous\n+++ next\n", ExpiresAt: time.Now().Add(30 * time.Minute), ConfirmedBy: user.ID,
	})
	if err != nil {
		t.Fatalf("CreateDeployPlan: %v", err)
	}
	if got, err := st.GetDeployPlanByHash(ctx, planHash); err != nil || got.ID != plan.ID || got.ManifestYAML == "" {
		t.Fatalf("GetDeployPlanByHash: %v", err)
	}
	if latest, err := st.GetLatestPlanForProject(ctx, project.ID, target.ID, target.Namespace); err != nil || latest.PlanHash != planHash {
		t.Fatalf("GetLatestPlanForProject: %v", err)
	}
	hosts, err := st.ListPlanHosts(ctx, space.ID, target.ID, target.Namespace, uuid.New())
	if err != nil || len(hosts) != 1 || hosts[0] != "m2-app.apps.example.com" {
		t.Fatalf("ListPlanHosts: %v %v", err, hosts)
	}
	if hosts, err := st.ListPlanHosts(ctx, space.ID, target.ID, target.Namespace, project.ID); err != nil || len(hosts) != 0 {
		t.Fatalf("ListPlanHosts(exclude): %v %v", err, hosts)
	}
	count, err := st.InvalidateOpenPlansForSpec(ctx, spec2.ID, "spec_updated")
	if err != nil || count != 1 {
		t.Fatalf("InvalidateOpenPlansForSpec: %v count=%d", err, count)
	}
	got, err := st.GetDeployPlanByHash(ctx, planHash)
	if err != nil || got.InvalidatedAt == nil || got.InvalidatedReason != "spec_updated" {
		t.Fatalf("invalidated plan = %+v err=%v", got, err)
	}

	// M3：部署、revision、状态机与事件。
	used, err := st.UseDeployPlan(ctx, plan.ID)
	if err != nil || !used {
		t.Fatalf("UseDeployPlan: %v used=%v", err, used)
	}
	if used, err := st.UseDeployPlan(ctx, plan.ID); err != nil || used {
		t.Fatalf("plan must be single use: %v used=%v", err, used)
	}
	revision, err := st.NextRevision(ctx, target.ID, target.Namespace, "m2-app")
	if err != nil || revision != 1 {
		t.Fatalf("NextRevision: %v revision=%d", err, revision)
	}
	deployment, err := st.CreateDeployment(ctx, model.Deployment{
		SpaceID: space.ID, ProjectID: project.ID, SpecID: spec2.ID, PlanID: plan.ID,
		PlanHash: planHash, TargetID: target.ID, Namespace: target.Namespace, AppName: "m2-app",
		Revision: revision, ImageDigest: digest, Status: model.DeployQueued,
		AppSpecJSON: appSpec, ManifestYAML: "kind: Deployment\n", HealthResult: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	if revision, err := st.NextRevision(ctx, target.ID, target.Namespace, "m2-app"); err != nil || revision != 2 {
		t.Fatalf("NextRevision after create: %v revision=%d", err, revision)
	}
	started, err := st.UpdateDeploymentStatus(ctx, deployment.ID, model.DeployQueued, model.DeployDeploying, "", "", nil, true, false)
	if err != nil || started.StartedAt == nil {
		t.Fatalf("start deployment: %v %+v", err, started)
	}
	health := json.RawMessage(`{"pods":[{"name":"m2-app-0","phase":"Running"}]}`)
	finished, err := st.UpdateDeploymentStatus(ctx, deployment.ID, model.DeployDeploying, model.DeploySucceeded, "", "", health, false, true)
	if err != nil || finished.FinishedAt == nil || !strings.Contains(string(finished.HealthResult), "Running") {
		t.Fatalf("finish deployment: %v %+v", err, finished)
	}
	if events, err := st.ListDeploymentsByProject(ctx, project.ID, 10); err != nil || len(events) != 1 {
		t.Fatalf("ListDeploymentsByProject: %v %d", err, len(events))
	}
	previous, err := st.LatestSuccessfulDeployment(ctx, target.ID, target.Namespace, "m2-app", 2)
	if err != nil || previous.ID != deployment.ID {
		t.Fatalf("LatestSuccessfulDeployment: %v %+v", err, previous)
	}
	event, err := st.AppendDeploymentEvent(ctx, model.DeploymentEvent{
		DeploymentID: deployment.ID, Phase: "APPLY", Message: "server-side apply",
	})
	if err != nil || event.ID == 0 {
		t.Fatalf("AppendDeploymentEvent: %v %+v", err, event)
	}
	list, err := st.ListDeploymentEvents(ctx, deployment.ID, 0, 10)
	if err != nil || len(list) != 1 || list[0].Phase != "APPLY" {
		t.Fatalf("ListDeploymentEvents: %v %+v", err, list)
	}
}
