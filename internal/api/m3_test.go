// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (m *m2Store) UseDeployPlan(_ context.Context, planID uuid.UUID) (bool, error) {
	for hash, plan := range m.plans {
		if plan.ID != planID {
			continue
		}
		if plan.UsedAt != nil {
			return false, nil
		}
		now := time.Unix(1000, 0)
		plan.UsedAt = &now
		m.plans[hash] = plan
		return true, nil
	}
	return false, nil
}

func (m *m2Store) CreateDeployment(_ context.Context, d model.Deployment) (model.Deployment, error) {
	d.ID = uuid.New()
	d.CreatedAt = time.Unix(1000, 0)
	d.UpdatedAt = d.CreatedAt
	if len(d.HealthResult) == 0 {
		d.HealthResult = json.RawMessage(`{}`)
	}
	m.deployments[d.ID] = d
	return d, nil
}

// CreateDeploymentFromPlan 模拟真实存储的原子语义：占用 plan、拒绝并发部署、分配 revision。
func (m *m2Store) CreateDeploymentFromPlan(ctx context.Context, d model.Deployment) (model.Deployment, error) {
	if m.createDeployErr != nil {
		return model.Deployment{}, m.createDeployErr
	}
	plan, ok := m.plans[d.PlanHash]
	if !ok || plan.ID != d.PlanID || plan.UsedAt != nil {
		return model.Deployment{}, store.ErrPlanAlreadyUsed
	}
	for _, existing := range m.deployments {
		if existing.TargetID == d.TargetID && existing.Namespace == d.Namespace && existing.AppName == d.AppName &&
			(existing.Status == model.DeployQueued || existing.Status == model.DeployDeploying) {
			return model.Deployment{}, store.ErrDeployInProgress
		}
	}
	now := time.Unix(1000, 0)
	plan.UsedAt = &now
	m.plans[d.PlanHash] = plan
	revision := 1
	for _, existing := range m.deployments {
		if existing.TargetID == d.TargetID && existing.Namespace == d.Namespace &&
			existing.AppName == d.AppName && existing.Revision >= revision {
			revision = existing.Revision + 1
		}
	}
	d.Revision = revision
	return m.CreateDeployment(ctx, d)
}

func (m *m2Store) GetDeployment(_ context.Context, id uuid.UUID) (model.Deployment, error) {
	d, ok := m.deployments[id]
	if !ok {
		return model.Deployment{}, store.ErrNotFound
	}
	return d, nil
}

func (m *m2Store) ListDeploymentsByProject(_ context.Context, projectID uuid.UUID, limit int) ([]model.Deployment, error) {
	out := []model.Deployment{}
	for _, d := range m.deployments {
		if d.ProjectID == projectID {
			out = append(out, d)
		}
	}
	if len(out) > limit && limit > 0 {
		out = out[:limit]
	}
	return out, nil
}

func (m *m2Store) NextRevision(_ context.Context, targetID uuid.UUID, namespace, appName string) (int, error) {
	max := 0
	for _, d := range m.deployments {
		if d.TargetID == targetID && d.Namespace == namespace && d.AppName == appName && d.Revision > max {
			max = d.Revision
		}
	}
	return max + 1, nil
}

func (m *m2Store) UpdateDeploymentStatus(_ context.Context, id uuid.UUID, from, to, errorCode, errorDetail string, health json.RawMessage, started, finished bool) (model.Deployment, error) {
	d, ok := m.deployments[id]
	if !ok || d.Status != from {
		return model.Deployment{}, store.ErrNotFound
	}
	d.Status = to
	d.ErrorCode = errorCode
	d.ErrorDetail = errorDetail
	if len(health) > 0 {
		d.HealthResult = health
	}
	now := time.Unix(1000, 0)
	if started {
		d.StartedAt = &now
	}
	if finished {
		d.FinishedAt = &now
	}
	m.deployments[id] = d
	return d, nil
}

func (m *m2Store) LatestSuccessfulDeployment(_ context.Context, targetID uuid.UUID, namespace, appName string, beforeRevision int) (model.Deployment, error) {
	var best model.Deployment
	found := false
	for _, d := range m.deployments {
		if d.TargetID != targetID || d.Namespace != namespace || d.AppName != appName ||
			d.Status != model.DeploySucceeded || d.Revision >= beforeRevision {
			continue
		}
		if !found || d.Revision > best.Revision {
			best = d
			found = true
		}
	}
	if !found {
		return model.Deployment{}, store.ErrNotFound
	}
	return best, nil
}

func (m *m2Store) ListSuccessfulDeploymentsBefore(_ context.Context, targetID uuid.UUID, namespace, appName string, beforeRevision, limit int) ([]model.Deployment, error) {
	out := []model.Deployment{}
	for _, d := range m.deployments {
		if d.TargetID != targetID || d.Namespace != namespace || d.AppName != appName ||
			d.Status != model.DeploySucceeded || d.Revision >= beforeRevision {
			continue
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision > out[j].Revision })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *m2Store) LatestSuccessfulDeploymentByEnvironment(_ context.Context, projectID uuid.UUID, environment string, targetID uuid.UUID) (model.Deployment, error) {
	var best model.Deployment
	found := false
	for _, d := range m.deployments {
		if d.ProjectID != projectID || d.Status != model.DeploySucceeded {
			continue
		}
		match := d.Environment == environment || (d.Environment == "" && d.TargetID == targetID)
		if !match {
			continue
		}
		if !found || d.CreatedAt.After(best.CreatedAt) {
			best = d
			found = true
		}
	}
	if !found {
		return model.Deployment{}, store.ErrNotFound
	}
	return best, nil
}

func (m *m2Store) ClaimAutoPromotion(_ context.Context, deploymentID uuid.UUID) (bool, error) {
	d, ok := m.deployments[deploymentID]
	if !ok || d.Status != model.DeploySucceeded || m.autoPromoteClaimed[deploymentID] {
		return false, nil
	}
	m.autoPromoteClaimed[deploymentID] = true
	return true, nil
}

func (m *m2Store) AppendDeploymentEvent(_ context.Context, event model.DeploymentEvent) (model.DeploymentEvent, error) {
	m.eventSeq++
	event.ID = m.eventSeq
	event.CreatedAt = time.Unix(1000, 0)
	m.deploymentEvents[event.DeploymentID] = append(m.deploymentEvents[event.DeploymentID], event)
	return event, nil
}

func (m *m2Store) ListDeploymentEvents(_ context.Context, deploymentID uuid.UUID, afterID int64, limit int) ([]model.DeploymentEvent, error) {
	out := []model.DeploymentEvent{}
	for _, event := range m.deploymentEvents[deploymentID] {
		if event.ID > afterID {
			out = append(out, event)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *m2Store) CreateAutoDeployAttempt(_ context.Context, a model.AutoDeployAttempt) (model.AutoDeployAttempt, error) {
	for _, existing := range m.autoDeploys {
		if existing.BuildID == a.BuildID {
			return model.AutoDeployAttempt{}, store.ErrConflict
		}
	}
	a.CreatedAt = time.Unix(1000, 0)
	a.UpdatedAt = a.CreatedAt
	m.autoDeploys[a.ID] = a
	return a, nil
}

func (m *m2Store) UpdateAutoDeployAttempt(_ context.Context, id uuid.UUID, status, reasonCode, reason string, deploymentID *uuid.UUID) (model.AutoDeployAttempt, error) {
	a, ok := m.autoDeploys[id]
	if !ok {
		return model.AutoDeployAttempt{}, store.ErrNotFound
	}
	a.Status = status
	a.ReasonCode = reasonCode
	a.Reason = reason
	if deploymentID != nil {
		a.DeploymentID = deploymentID
	}
	a.UpdatedAt = time.Unix(1000, 0)
	m.autoDeploys[id] = a
	return a, nil
}

func (m *m2Store) GetAutoDeployAttemptByBuild(_ context.Context, buildID uuid.UUID) (model.AutoDeployAttempt, error) {
	for _, a := range m.autoDeploys {
		if a.BuildID == buildID {
			return a, nil
		}
	}
	return model.AutoDeployAttempt{}, store.ErrNotFound
}

func newM3Server(t *testing.T, st *m2Store, files map[string]string) (*Server, string, uuid.UUID, seededProject, *deploy.FakeCluster) {
	t.Helper()
	srv, token, spaceID, seeded := newM2Server(t, st, files)

	kubeCredID := uuid.New()
	kubePayload, err := srv.enc.Encrypt([]byte(`{"auth_type":"sa_token","api_server":"https://k3s.example.com:6443","token":"test-token"}`), credentialAAD(spaceID, kubeCredID))
	if err != nil {
		t.Fatal(err)
	}
	st.credentials = append(st.credentials, model.Credential{
		ID: kubeCredID, SpaceID: spaceID, OwnerUserID: st.user.ID, Visibility: "space",
		Type: model.CredentialSAToken, AllowedUses: []string{"kube_deploy"}, PayloadEnc: kubePayload, Fingerprint: "sha256:kube",
	})
	target := seeded.target
	target.CredentialID = kubeCredID
	st.targets[target.ID] = target
	seeded.target = target

	regCredID := uuid.New()
	regPayload, err := srv.enc.Encrypt([]byte(`{"registry":"harbor.example.com","username":"robot","password":"test-password"}`), credentialAAD(spaceID, regCredID))
	if err != nil {
		t.Fatal(err)
	}
	st.credentials = append(st.credentials, model.Credential{
		ID: regCredID, SpaceID: spaceID, OwnerUserID: st.user.ID, Visibility: "space",
		Type: model.CredentialRegistry, AllowedUses: []string{"registry_push"}, PayloadEnc: regPayload, Fingerprint: "sha256:reg",
	})
	project := seeded.project
	project.RegistryCredentialID = &regCredID
	st.projects[project.ID] = project
	seeded.project = project

	fake := deploy.NewFakeCluster()
	srv.deployFactory = func(kube.AuthPayload) (deploy.Cluster, error) { return fake, nil }
	srv.deployAsync = false
	srv.deployTimeout = time.Second
	srv.deployPoll = 10 * time.Millisecond
	return srv, token, spaceID, seeded, fake
}

func setArtifactDigest(st *m2Store, seeded seededProject, digest string) {
	list := st.artifacts[seeded.build.ID]
	list[0].Digest = digest
	st.artifacts[seeded.build.ID] = list
}

func preparePlan(t *testing.T, h http.Handler, token string, spaceID, projectID uuid.UUID) (generateResponse, model.DeployPlan) {
	t.Helper()
	generated := generateSpec(t, h, token, spaceID, projectID, map[string]any{})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	return generated, confirmed.Plan
}

func deployPlan(t *testing.T, h http.Handler, token, planHash string) model.Deployment {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/plans/"+planHash+"/deploy", map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("deploy = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Deployment model.Deployment `json:"deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Deployment
}

func TestM3DeployRevisionsAndManualRollback(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	digests := []string{
		"sha256:" + strings.Repeat("1", 64),
		"sha256:" + strings.Repeat("2", 64),
		"sha256:" + strings.Repeat("3", 64),
	}
	var deployments []model.Deployment
	for i, digest := range digests {
		setArtifactDigest(st, seeded, digest)
		_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
		deployment := deployPlan(t, h, token, plan.PlanHash)
		if deployment.Revision != i+1 {
			t.Fatalf("revision = %d, want %d", deployment.Revision, i+1)
		}
		if deployment.ImageDigest != digest || deployment.Status != model.DeploySucceeded {
			t.Fatalf("deployment = %+v", deployment)
		}
		deployments = append(deployments, deployment)
	}
	buildCount := len(st.builds)

	rec := doRequest(t, h, http.MethodPost, "/api/v1/deployments/"+deployments[2].ID.String()+"/rollback",
		map[string]any{"apply": true}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d body=%s", rec.Code, rec.Body.String())
	}
	var rollback struct {
		Deployment model.Deployment `json:"deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rollback); err != nil {
		t.Fatal(err)
	}
	if rollback.Deployment.Revision != 4 {
		t.Fatalf("rollback revision = %d", rollback.Deployment.Revision)
	}
	if rollback.Deployment.ImageDigest != digests[1] {
		t.Fatalf("rollback digest = %s, want %s", rollback.Deployment.ImageDigest, digests[1])
	}
	if rollback.Deployment.RollbackOf == nil || *rollback.Deployment.RollbackOf != deployments[2].ID {
		t.Fatalf("rollback_of = %v", rollback.Deployment.RollbackOf)
	}
	if rollback.Deployment.Status != model.DeploySucceeded {
		t.Fatalf("rollback status = %s", rollback.Deployment.Status)
	}
	if len(st.builds) != buildCount {
		t.Fatal("rollback must not trigger a rebuild")
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+rollback.Deployment.ID.String(), nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "kind: Deployment") {
		t.Fatalf("deployment detail = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String()+"/deployments", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list deployments = %d", rec.Code)
	}
}

func TestM3ReadinessFailureAutoRollback(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	digest1 := "sha256:" + strings.Repeat("a", 64)
	digest2 := "sha256:" + strings.Repeat("b", 64)
	setArtifactDigest(st, seeded, digest1)
	_, plan1 := preparePlan(t, h, token, spaceID, seeded.project.ID)
	dep1 := deployPlan(t, h, token, plan1.PlanHash)

	setArtifactDigest(st, seeded, digest2)
	_, plan2 := preparePlan(t, h, token, spaceID, seeded.project.ID)
	fake.RolloutQueue = []deploy.FakeRollout{{Err: deploy.NewError(deploy.ErrReadinessTimeout, "readiness 超时")}}
	dep2 := deployPlan(t, h, token, plan2.PlanHash)
	if dep2.Status != model.DeployRolledBack {
		t.Fatalf("failed deployment status = %s", dep2.Status)
	}
	if dep2.ErrorCode != deploy.ErrReadinessTimeout {
		t.Fatalf("error code = %s", dep2.ErrorCode)
	}

	items, _ := st.ListDeploymentsByProject(context.Background(), seeded.project.ID, 20)
	var rollback model.Deployment
	for _, item := range items {
		if item.RollbackOf != nil && *item.RollbackOf == dep2.ID {
			rollback = item
		}
		if item.ID == dep1.ID && item.Status != model.DeploySucceeded {
			t.Fatalf("previous deployment changed: %+v", item)
		}
	}
	if rollback.ID == uuid.Nil {
		t.Fatal("auto rollback deployment not found")
	}
	if rollback.Status != model.DeploySucceeded || rollback.ImageDigest != digest1 || rollback.Revision != 3 {
		t.Fatalf("rollback = %+v", rollback)
	}
	// 原始清单仍可在详情页查看。
	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+dep2.ID.String()+"/manifest", nil, token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), digest2) {
		t.Fatalf("original manifest = %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestAutoRollbackDetachesFromExpiredContext 回归：失败部署在等待 readiness 超时后，
// 原 runCtx 仅剩很短余量；自动回滚必须使用独立上下文，不能继承即将过期的 deadline。
func TestAutoRollbackDetachesFromExpiredContext(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	digest1 := "sha256:" + strings.Repeat("a", 64)
	digest2 := "sha256:" + strings.Repeat("b", 64)
	setArtifactDigest(st, seeded, digest1)
	_, plan1 := preparePlan(t, h, token, spaceID, seeded.project.ID)
	dep1 := deployPlan(t, h, token, plan1.PlanHash)
	if dep1.Status != model.DeploySucceeded {
		t.Fatalf("first deployment = %s", dep1.Status)
	}

	setArtifactDigest(st, seeded, digest2)
	_, plan2 := preparePlan(t, h, token, spaceID, seeded.project.ID)
	// ImagePullBackOff 不触发自动回滚，先制造一条可回滚的失败部署。
	fake.RolloutQueue = []deploy.FakeRollout{{Err: deploy.NewError(deploy.ErrImagePullBackOff, "镜像拉取失败")}}
	failed := deployPlan(t, h, token, plan2.PlanHash)
	if failed.Status != model.DeployFailed {
		t.Fatalf("failed deployment = %+v", failed)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv.autoRollback(ctx, failed, &st.user.ID)

	items, _ := st.ListDeploymentsByProject(context.Background(), seeded.project.ID, 20)
	rollbackFailed := false
	for _, item := range items {
		if item.Status == model.DeployRolledBack && item.ErrorCode == deploy.ErrImagePullBackOff {
			rollbackFailed = true
		}
	}
	if !rollbackFailed {
		t.Fatalf("auto rollback should succeed with independent context, deployments=%+v", items)
	}
}

func TestM3ImagePullBackOffHasActionableHint(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	fake.RolloutQueue = []deploy.FakeRollout{{Err: deploy.NewError(deploy.ErrImagePullBackOff, "镜像拉取失败，请检查 imagePullSecret 与镜像地址")}}
	dep := deployPlan(t, h, token, plan.PlanHash)
	if dep.Status != model.DeployFailed || dep.ErrorCode != deploy.ErrImagePullBackOff {
		t.Fatalf("deployment = %+v", dep)
	}
	if !strings.Contains(dep.ErrorDetail, "imagePullSecret") {
		t.Fatalf("error detail = %s", dep.ErrorDetail)
	}
	items, _ := st.ListDeploymentsByProject(context.Background(), seeded.project.ID, 10)
	if len(items) != 1 {
		t.Fatalf("ImagePullBackOff must not auto rollback, deployments=%d", len(items))
	}
}

func TestM3QuotaPreflightAbortsBeforeApply(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	fake.PreflightErr = deploy.NewError(deploy.ErrQuotaExceeded, "namespace 配额不足")
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	dep := deployPlan(t, h, token, plan.PlanHash)
	if dep.Status != model.DeployFailed || dep.ErrorCode != deploy.ErrQuotaExceeded {
		t.Fatalf("deployment = %+v", dep)
	}
	if fake.AppliedCount != 0 {
		t.Fatalf("apply must not be called, count=%d", fake.AppliedCount)
	}
	if fake.SecretEnsured {
		t.Fatal("imagePullSecret must not be written before preflight passes")
	}
}

func TestM3PlanExpiredAndUsedRejected(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	expired := st.plans[plan.PlanHash]
	past := time.Unix(1, 0)
	expired.ExpiresAt = past
	st.plans[plan.PlanHash] = expired
	rec := doRequest(t, h, http.MethodPost, "/api/v1/plans/"+plan.PlanHash+"/deploy", map[string]any{}, token)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), appspec.CodePlanExpired) {
		t.Fatalf("expired plan = %d body=%s", rec.Code, rec.Body.String())
	}

	_, plan2 := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployPlan(t, h, token, plan2.PlanHash)
	rec = doRequest(t, h, http.MethodPost, "/api/v1/plans/"+plan2.PlanHash+"/deploy", map[string]any{}, token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), appspec.CodePlanUsed) {
		t.Fatalf("used plan = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestM3DryRunSkipsCluster(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	srv.deployDryRun = true
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	dep := deployPlan(t, h, token, plan.PlanHash)
	if dep.Status != model.DeploySucceeded {
		t.Fatalf("dry-run status = %s", dep.Status)
	}
	if fake.PreflightCalls != 0 || fake.AppliedCount != 0 {
		t.Fatalf("dry-run must not access cluster: %+v", fake)
	}
	if !strings.Contains(string(dep.HealthResult), "dry_run") {
		t.Fatalf("health = %s", dep.HealthResult)
	}
}

func TestM3DeploymentEventsAndLogStream(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	dep := deployPlan(t, h, token, plan.PlanHash)

	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+dep.ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail = %d", rec.Code)
	}
	var detail struct {
		Events []model.DeploymentEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	phases := map[string]bool{}
	for _, event := range detail.Events {
		phases[event.Phase] = true
	}
	for _, want := range []string{"PREFLIGHT", "APPLY", "ROLLOUT", "READY", "DONE", "POD_LOG"} {
		if !phases[want] {
			t.Fatalf("missing phase %s in %+v", want, detail.Events)
		}
	}

	rec = doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+dep.ID.String()+"/logs", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("logs = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: PREFLIGHT") || !strings.Contains(body, "event: POD_LOG") || !strings.Contains(body, "event: done") {
		t.Fatalf("SSE body = %s", body)
	}
}

// patchSpecVolumes 给 spec 增加一个 PVC 引用并返回 PATCH 后的 spec。
func patchSpecVolumes(t *testing.T, h http.Handler, token string, generated generateResponse) (appspec.AppSpec, model.DeploymentSpec) {
	t.Helper()
	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	spec.Volumes = []appspec.Volume{{
		Name:                  "data",
		PersistentVolumeClaim: &appspec.PersistentVolumeClaim{ClaimName: "app-data"},
	}}
	spec.VolumeMounts = []appspec.VolumeMount{{Name: "data", MountPath: "/var/lib/app", SubPath: "tenant-a"}}
	rec := doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(),
		map[string]any{"app_spec": spec}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch volumes = %d body=%s", rec.Code, rec.Body.String())
	}
	var patched struct {
		Spec       model.DeploymentSpec     `json:"spec"`
		Validation appspec.ValidationResult `json:"validation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Spec.Status != model.SpecPendingConfirm {
		t.Fatalf("patched status = %s issues=%+v", patched.Spec.Status, patched.Validation.Issues)
	}
	var roundTrip appspec.AppSpec
	if err := json.Unmarshal(patched.Spec.AppSpecJSON, &roundTrip); err != nil {
		t.Fatal(err)
	}
	if len(roundTrip.Volumes) != 1 || roundTrip.Volumes[0].PersistentVolumeClaim == nil || roundTrip.Volumes[0].PersistentVolumeClaim.ClaimName != "app-data" {
		t.Fatalf("volumes round trip = %+v", roundTrip.Volumes)
	}
	if len(roundTrip.VolumeMounts) != 1 || roundTrip.VolumeMounts[0].MountPath != "/var/lib/app" || roundTrip.VolumeMounts[0].SubPath != "tenant-a" {
		t.Fatalf("volume_mounts round trip = %+v", roundTrip.VolumeMounts)
	}
	return roundTrip, patched.Spec
}

func confirmSpec(t *testing.T, h http.Handler, token string, specID uuid.UUID) confirmResponse {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, "/api/v1/specs/"+specID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	return confirmed
}

func TestM3PVCSpecRoundTripAndRender(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	fake.PVCs = map[string]string{"app-data": "Bound"}
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	patchSpecVolumes(t, h, token, generated)
	confirmed := confirmSpec(t, h, token, generated.Spec.ID)
	for _, want := range []string{
		"persistentVolumeClaim:",
		"claimName: app-data",
		"volumeMounts:",
		"mountPath: /var/lib/app",
		"subPath: tenant-a",
	} {
		if !strings.Contains(confirmed.Manifest, want) {
			t.Fatalf("manifest missing %q:\n%s", want, confirmed.Manifest)
		}
	}
	dep := deployPlan(t, h, token, confirmed.Plan.PlanHash)
	if dep.Status != model.DeploySucceeded {
		t.Fatalf("deployment = %+v", dep)
	}
	if fake.AppliedCount != 1 || !strings.Contains(fake.AppliedManifest, "claimName: app-data") {
		t.Fatalf("applied manifest = %s", fake.AppliedManifest)
	}
}

func TestM3PVCNotBoundAbortsBeforeApply(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	fake.PVCs = map[string]string{"app-data": "Pending"}
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	_, patched := patchSpecVolumes(t, h, token, generated)
	confirmed := confirmSpec(t, h, token, patched.ID)
	dep := deployPlan(t, h, token, confirmed.Plan.PlanHash)
	if dep.Status != model.DeployFailed || dep.ErrorCode != deploy.ErrPVCNotBound {
		t.Fatalf("deployment = %+v", dep)
	}
	if fake.AppliedCount != 0 {
		t.Fatalf("apply must not run when PVC is not bound, count=%d", fake.AppliedCount)
	}
	if fake.SecretEnsured {
		t.Fatal("imagePullSecret must not be written before PVC preflight passes")
	}
}

// TestM3RetryFailedDeployment 覆盖「失败后沿用同一 spec 重试」：
// 重试重新生成 plan，不新增 spec revision，也不会触发新构建。
func TestM3RetryFailedDeployment(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	digest := "sha256:" + strings.Repeat("7", 64)
	setArtifactDigest(st, seeded, digest)
	generated, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)

	fake.PreflightErr = deploy.NewError(deploy.ErrRBACDenied, "凭证在 namespace app-a 内权限不足")
	failed := deployPlan(t, h, token, plan.PlanHash)
	if failed.Status != model.DeployFailed || failed.ErrorCode != deploy.ErrRBACDenied {
		t.Fatalf("deployment = %+v", failed)
	}
	fake.PreflightErr = nil

	buildCount := len(st.builds)
	rec := doRequest(t, h, http.MethodPost, "/api/v1/deployments/"+failed.ID.String()+"/retry",
		map[string]any{"apply": false}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("retry plan = %d body=%s", rec.Code, rec.Body.String())
	}
	var preview struct {
		Plan       model.DeployPlan `json:"plan"`
		RequireOK  bool             `json:"require_confirm"`
		Deployment model.Deployment `json:"deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if !preview.RequireOK || preview.Plan.SpecID != generated.Spec.ID {
		t.Fatalf("preview = %+v", preview)
	}

	rec = doRequest(t, h, http.MethodPost, "/api/v1/deployments/"+failed.ID.String()+"/retry",
		map[string]any{"apply": true}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry = %d body=%s", rec.Code, rec.Body.String())
	}
	var retried struct {
		Deployment model.Deployment `json:"deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &retried); err != nil {
		t.Fatal(err)
	}
	if retried.Deployment.Status != model.DeploySucceeded || retried.Deployment.ImageDigest != digest {
		t.Fatalf("retried = %+v", retried.Deployment)
	}
	if retried.Deployment.SpecID != failed.SpecID || retried.Deployment.Revision != failed.Revision+1 {
		t.Fatalf("retried spec/revision = %s/%d", retried.Deployment.SpecID, retried.Deployment.Revision)
	}
	if len(st.builds) != buildCount {
		t.Fatalf("retry should not create builds")
	}
	// 已成功的部署不允许重试。
	rec = doRequest(t, h, http.MethodPost, "/api/v1/deployments/"+retried.Deployment.ID.String()+"/retry",
		map[string]any{"apply": true}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("retry succeeded deployment = %d body=%s", rec.Code, rec.Body.String())
	}
}

// seedQueuedBuild 造一个等待 Runner 回传结果的构建，用于触发自动发布。
func seedQueuedBuild(st *m2Store, seeded seededProject, ref string) model.Build {
	build := model.Build{
		ID:         uuid.New(),
		SpaceID:    seeded.project.SpaceID,
		ProjectID:  seeded.project.ID,
		CommitSHA:  "89abcdef0123456789abcdef0123456789abcdef",
		Ref:        ref,
		Status:     model.BuildQueued,
		ConfigJSON: json.RawMessage(`{}`),
		CreatedAt:  time.Unix(1100, 0),
		UpdatedAt:  time.Unix(1100, 0),
	}
	st.builds[build.ID] = build
	return build
}

// reportBuildResult 模拟 Runner 回传构建结果。
func reportBuildResult(t *testing.T, h http.Handler, build model.Build, status, digest string) {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{
		"status":     status,
		"error_code": "",
		"digest":     digest,
		"tags":       []string{"main-0123456"},
		"registry":   "harbor.example.com",
		"repository": "team/web",
	})
	req := newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/result", raw)
	rec := newResponseRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("build result = %d body=%s", rec.Code, rec.Body.String())
	}
}

// enableAutoDeploy 通过项目 PATCH 打开自动发布并设置 ref 白名单。
func enableAutoDeploy(t *testing.T, h http.Handler, token string, spaceID, projectID uuid.UUID, refs []string) {
	t.Helper()
	rec := doRequest(t, h, http.MethodPatch,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+projectID.String(),
		map[string]any{"auto_deploy_enabled": true, "auto_deploy_refs": refs}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable auto deploy = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestM3AutoDeployOnBuildSuccess(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()

	// 1. 默认关闭：构建成功也不触发自动发布。
	if seeded.project.AutoDeployEnabled || len(seeded.project.AutoDeployRefs) != 0 {
		t.Fatalf("auto deploy should default to off: %+v", seeded.project)
	}
	disabledBuild := seedQueuedBuild(st, seeded, "main")
	reportBuildResult(t, h, disabledBuild, model.BuildSucceeded, "sha256:"+strings.Repeat("b", 64))
	if len(st.autoDeploys) != 0 || len(st.deployments) != 0 {
		t.Fatalf("disabled auto deploy must not deploy: attempts=%d deployments=%d", len(st.autoDeploys), len(st.deployments))
	}

	// 2. 只允许 release 分支：main 上的成功构建不触发。
	enableAutoDeploy(t, h, token, spaceID, seeded.project.ID, []string{"release"})
	otherRefBuild := seedQueuedBuild(st, seeded, "main")
	reportBuildResult(t, h, otherRefBuild, model.BuildSucceeded, "sha256:"+strings.Repeat("c", 64))
	if len(st.autoDeploys) != 0 {
		t.Fatalf("ref mismatch must not trigger auto deploy")
	}

	// 3. 命中 ref 但构建失败：不触发。
	failedBuild := seedQueuedBuild(st, seeded, "release")
	reportBuildResult(t, h, failedBuild, model.BuildFailed, "")
	if len(st.autoDeploys) != 0 || len(st.deployments) != 0 {
		t.Fatalf("failed build must not trigger auto deploy")
	}

	// 4. 开关打开 + ref 命中 + 构建成功：自动生成 spec、部署，并留下站内记录。
	enableAutoDeploy(t, h, token, spaceID, seeded.project.ID, []string{"release"})
	digest := "sha256:" + strings.Repeat("d", 64)
	autoBuild := seedQueuedBuild(st, seeded, "release")
	reportBuildResult(t, h, autoBuild, model.BuildSucceeded, digest)
	if len(st.autoDeploys) != 1 || len(st.deployments) != 1 {
		t.Fatalf("auto deploy attempts=%d deployments=%d", len(st.autoDeploys), len(st.deployments))
	}
	var attempt model.AutoDeployAttempt
	for _, item := range st.autoDeploys {
		attempt = item
	}
	if attempt.Status != model.AutoDeploySucceeded || attempt.BuildID != autoBuild.ID || attempt.DeploymentID == nil {
		t.Fatalf("attempt = %+v", attempt)
	}
	deployment := st.deployments[*attempt.DeploymentID]
	if deployment.Status != model.DeploySucceeded || deployment.ImageDigest != digest {
		t.Fatalf("deployment = %+v", deployment)
	}
	if deployment.TriggerBuildID == nil || *deployment.TriggerBuildID != autoBuild.ID {
		t.Fatalf("deployment trigger build = %v", deployment.TriggerBuildID)
	}

	// 构建详情页据此渲染站内提醒。
	rec := doRequest(t, h, http.MethodGet, "/api/v1/builds/"+autoBuild.ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get build = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		AutoDeploy *model.AutoDeployAttempt `json:"auto_deploy"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.AutoDeploy == nil || detail.AutoDeploy.Status != model.AutoDeploySucceeded {
		t.Fatalf("build detail auto_deploy = %+v", detail.AutoDeploy)
	}

	// 关闭开关后不再触发。
	rec = doRequest(t, h, http.MethodPatch,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String(),
		map[string]any{"auto_deploy_enabled": false}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable auto deploy = %d body=%s", rec.Code, rec.Body.String())
	}
	afterOff := seedQueuedBuild(st, seeded, "release")
	reportBuildResult(t, h, afterOff, model.BuildSucceeded, "sha256:"+strings.Repeat("e", 64))
	if len(st.autoDeploys) != 1 {
		t.Fatalf("auto deploy off must not trigger again, attempts=%d", len(st.autoDeploys))
	}
}

func TestM3AutoDeploySkipsWithoutTarget(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	enableAutoDeploy(t, h, token, spaceID, seeded.project.ID, nil)

	// 未绑定 target 时自动发布必须跳过，并把原因留在站内记录里。
	project, err := st.GetProject(context.Background(), spaceID, seeded.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	project.TargetID = nil
	st.projects[project.ID] = project

	build := seedQueuedBuild(st, seeded, "main")
	reportBuildResult(t, h, build, model.BuildSucceeded, "sha256:"+strings.Repeat("f", 64))
	if len(st.autoDeploys) != 1 {
		t.Fatalf("auto deploy attempts = %d", len(st.autoDeploys))
	}
	var attempt model.AutoDeployAttempt
	for _, item := range st.autoDeploys {
		attempt = item
	}
	if attempt.Status != model.AutoDeploySkipped || attempt.ReasonCode != "NO_TARGET" {
		t.Fatalf("attempt = %+v", attempt)
	}
	if attempt.Reason == "" {
		t.Fatal("skipped attempt must explain why")
	}
	if len(st.deployments) != 0 {
		t.Fatalf("skipped auto deploy must not create deployments, got %d", len(st.deployments))
	}
}

func TestM3AutoDeploySkipReasonForNeedsInput(t *testing.T) {
	gen := specGeneration{
		Spec: model.DeploymentSpec{Status: model.SpecNeedsInput},
		Validation: appspec.ValidationResult{Issues: []appspec.Issue{
			{Field: "ports[0].container_port", Message: "置信度 0.50 低于阈值 0.60"},
		}},
	}
	reason := autoDeploySkipReason(gen)
	if !strings.Contains(reason, "人工补全") || !strings.Contains(reason, "ports[0].container_port") {
		t.Fatalf("skip reason = %q", reason)
	}
}

func TestM3ConfirmSpecIncludesPlanWarnings(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	fake.PlanWarningsOut = []deploy.PlanWarning{{Code: deploy.ErrHostConflict, Message: "Ingress host 已被旧 Ingress 占用"}}
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	rec := doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm = %d body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	warnings, _ := body["plan_warnings"].([]any)
	if len(warnings) != 1 || warnings[0].(map[string]any)["code"] != deploy.ErrHostConflict {
		t.Fatalf("plan_warnings = %#v", body["plan_warnings"])
	}
}
