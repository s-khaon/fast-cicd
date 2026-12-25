// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestM3RollbackToArbitraryHistoricalRevision(t *testing.T) {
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
		deployments = append(deployments, deployment)
	}
	ctx := context.Background()

	// 详情接口返回早于当前 revision 的成功历史版本（降序）。
	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployments[2].ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("deployment detail = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		RollbackCandidates []model.Deployment `json:"rollback_candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.RollbackCandidates) != 2 || detail.RollbackCandidates[0].Revision != 2 || detail.RollbackCandidates[1].Revision != 1 {
		t.Fatalf("rollback_candidates = %+v", detail.RollbackCandidates)
	}

	rollbackPath := "/api/v1/deployments/" + deployments[2].ID.String() + "/rollback"

	// 非法或非历史 revision 直接拒绝。
	for _, invalid := range []int{-1, 3, 99} {
		rec = doRequest(t, h, http.MethodPost, rollbackPath, map[string]any{"apply": false, "target_revision": invalid}, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("target_revision=%d status=%d body=%s", invalid, rec.Code, rec.Body.String())
		}
	}

	// 目标 revision 未成功（历史记录存在但状态不是 SUCCEEDED）时拒绝。
	if _, err := st.UpdateDeploymentStatus(ctx, deployments[1].ID, model.DeploySucceeded, model.DeployFailed, "TEST_FAILED", "forced", nil, false, false); err != nil {
		t.Fatalf("mark rev2 failed: %v", err)
	}
	rec = doRequest(t, h, http.MethodPost, rollbackPath, map[string]any{"apply": false, "target_revision": 2}, token)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "NO_PREVIOUS_REVISION") {
		t.Fatalf("unsuccessful target revision status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := st.UpdateDeploymentStatus(ctx, deployments[1].ID, model.DeployFailed, model.DeploySucceeded, "", "", nil, false, false); err != nil {
		t.Fatalf("restore rev2: %v", err)
	}

	// 预览回滚到 revision 1：返回目标 revision、digest 与 AppSpec diff。
	rec = doRequest(t, h, http.MethodPost, rollbackPath, map[string]any{"apply": false, "target_revision": 1}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("preview rollback = %d body=%s", rec.Code, rec.Body.String())
	}
	var preview struct {
		PreviousRevision   int              `json:"previous_revision"`
		TargetRevision     int              `json:"target_revision"`
		TargetDeploymentID uuid.UUID        `json:"target_deployment_id"`
		PreviousDigest     string           `json:"previous_digest"`
		Diff               rollbackSpecDiff `json:"diff"`
		RequireConfirm     bool             `json:"require_confirm"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.TargetRevision != 1 || preview.PreviousRevision != 1 || preview.TargetDeploymentID != deployments[0].ID {
		t.Fatalf("preview target = %+v", preview)
	}
	if preview.PreviousDigest != digests[0] || !preview.Diff.DigestChanged || preview.Diff.TargetImageDigest != digests[0] {
		t.Fatalf("preview digest = %+v digests=%v", preview, digests)
	}
	if !preview.Diff.AppSpecChanged || !strings.Contains(preview.Diff.AppSpecDiff, "@@") || !preview.RequireConfirm {
		t.Fatalf("preview diff = %+v", preview)
	}
	if !strings.Contains(preview.Diff.AppSpecDiff, digests[0]) || !strings.Contains(preview.Diff.AppSpecDiff, digests[2]) {
		t.Fatalf("preview diff should contain old/new digest:\n%s", preview.Diff.AppSpecDiff)
	}

	// 应用回滚到 revision 1：新 revision 使用 revision 1 的 digest，rollback_of 指向操作入口 revision 3。
	rec = doRequest(t, h, http.MethodPost, rollbackPath, map[string]any{"apply": true, "target_revision": 1}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("apply rollback = %d body=%s", rec.Code, rec.Body.String())
	}
	var applied struct {
		Deployment model.Deployment `json:"deployment"`
		TargetRev  int              `json:"target_revision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.TargetRev != 1 || applied.Deployment.Revision != 4 || applied.Deployment.ImageDigest != digests[0] {
		t.Fatalf("applied rollback = %+v (digests=%v)", applied, digests)
	}
	if applied.Deployment.RollbackOf == nil || *applied.Deployment.RollbackOf != deployments[2].ID {
		t.Fatalf("rollback_of = %v, want %s", applied.Deployment.RollbackOf, deployments[2].ID)
	}
	if applied.Deployment.Status != model.DeploySucceeded {
		t.Fatalf("rollback status = %s", applied.Deployment.Status)
	}
}
