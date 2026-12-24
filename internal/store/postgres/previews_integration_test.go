// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func TestProjectPreviewStoreIntegration(t *testing.T) {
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

	user, err := st.CreateUser(ctx, store.CreateUserParams{
		Email: "preview-" + uuid.NewString() + "@example.com", PasswordHash: "hash", DisplayName: "Preview",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Preview Team", "preview-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "preview-app", SourceKind: model.SourceGitLab,
		RepoRef: "group/app", DockerfilePath: "Dockerfile", Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitLab, Endpoint: "https://gitlab.example.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	updatedProject, err := st.UpdateProjectPreview(ctx, space.ID, project.ID, true, 60, model.PreviewSettings{
		Env: "API_BASE=https://preview.example.com\nFEATURE_X=1", Replicas: 2,
		CPURequest: "100m", CPULimit: "500m", MemoryRequest: "128Mi", MemoryLimit: "256Mi",
		GateEnabled: true, GateRequiredApprovals: 2,
	})
	if err != nil || !updatedProject.PreviewEnabled || updatedProject.PreviewTTLMinutes != 60 ||
		updatedProject.PreviewEnv != "API_BASE=https://preview.example.com\nFEATURE_X=1" ||
		updatedProject.PreviewReplicas != 2 || updatedProject.PreviewCPURequest != "100m" ||
		updatedProject.PreviewCPULimit != "500m" || updatedProject.PreviewMemoryRequest != "128Mi" ||
		updatedProject.PreviewMemoryLimit != "256Mi" || !updatedProject.PRGateEnabled ||
		updatedProject.PRGateRequiredApprovals != 2 {
		t.Fatalf("UpdateProjectPreview = %+v err=%v", updatedProject, err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	preview, err := st.UpsertProjectPreview(ctx, model.ProjectPreview{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, Provider: "gitlab", PRNumber: 42,
		Title: "first", SourceBranch: "feature", TargetBranch: "main", Ref: "abc1234", CommitSHA: "abc1234",
		Status: model.PreviewPending, AppName: "preview-app-pr-42", Host: "preview-app-pr-42.example.com",
		LastEventAt: now, ExpiresAt: now.Add(time.Hour),
	})
	if err != nil || preview.ID == uuid.Nil || preview.Status != model.PreviewPending {
		t.Fatalf("UpsertProjectPreview = %+v err=%v", preview, err)
	}
	reattached, err := st.UpsertProjectPreview(ctx, model.ProjectPreview{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, Provider: "gitlab", PRNumber: 42,
		Title: "second", SourceBranch: "feature", TargetBranch: "main", Ref: "def5678", CommitSHA: "def5678",
		Status: model.PreviewPending, AppName: "preview-app-pr-42", Host: "preview-app-pr-42.example.com",
		LastEventAt: now.Add(time.Minute), ExpiresAt: now.Add(2 * time.Hour),
	})
	if err != nil || reattached.ID != preview.ID || reattached.Title != "second" {
		t.Fatalf("reattach preview = %+v err=%v", reattached, err)
	}
	got, err := st.GetProjectPreviewByNumber(ctx, project.ID, 42)
	if err != nil || got.ID != preview.ID || got.CommitSHA != "def5678" {
		t.Fatalf("GetProjectPreviewByNumber = %+v err=%v", got, err)
	}
	listed, err := st.ListProjectPreviews(ctx, space.ID, project.ID, 10)
	if err != nil || len(listed) != 1 || listed[0].ID != preview.ID {
		t.Fatalf("ListProjectPreviews = %+v err=%v", listed, err)
	}
	gated, err := st.UpdateProjectPreviewGate(ctx, preview.ID, model.PreviewGatePending, 1, 2, "等待审批 1/2", "def5678", now)
	if err != nil || gated.GateStatus != model.PreviewGatePending || gated.GateApprovals != 1 || gated.GateRequired != 2 || gated.GateSHA != "def5678" {
		t.Fatalf("UpdateProjectPreviewGate = %+v err=%v", gated, err)
	}
	remindClaimed, err := st.ClaimExpiringProjectPreviews(ctx, now, now.Add(3*time.Hour), 10)
	if err != nil {
		t.Fatalf("ClaimExpiringProjectPreviews: %v", err)
	}
	foundReminder := false
	for _, item := range remindClaimed {
		if item.ID == preview.ID && item.ExpiresRemindedAt != nil {
			foundReminder = true
		}
	}
	if !foundReminder {
		t.Fatalf("claimed expiring previews = %+v", remindClaimed)
	}
	remindAgain, err := st.ClaimExpiringProjectPreviews(ctx, now, now.Add(3*time.Hour), 10)
	if err != nil {
		t.Fatalf("second ClaimExpiringProjectPreviews: %v", err)
	}
	for _, item := range remindAgain {
		if item.ID == preview.ID {
			t.Fatalf("expiring preview reminded twice: %+v", item)
		}
	}
	renewed, err := st.RenewProjectPreview(ctx, preview.ID, now.Add(4*time.Hour), now.Add(time.Second))
	if err != nil || renewed.ExpiresRemindedAt != nil || !renewed.ExpiresAt.Equal(now.Add(4*time.Hour)) {
		t.Fatalf("RenewProjectPreview = %+v err=%v", renewed, err)
	}
	closed, err := st.CloseProjectPreview(ctx, preview.ID, model.PreviewClosed, "", now.Add(2*time.Minute))
	if err != nil || closed.Status != model.PreviewClosed || closed.ClosedAt == nil {
		t.Fatalf("CloseProjectPreview = %+v err=%v", closed, err)
	}

	expiredPreview, err := st.UpsertProjectPreview(ctx, model.ProjectPreview{
		ID: uuid.New(), SpaceID: space.ID, ProjectID: project.ID, Provider: "github", PRNumber: 7,
		Title: "expired", Status: model.PreviewActive, AppName: "preview-app-pr-7",
		LastEventAt: now, ExpiresAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("create expired preview: %v", err)
	}
	claimed, err := st.ClaimExpiredProjectPreviews(ctx, now, 10)
	if err != nil {
		t.Fatalf("ClaimExpiredProjectPreviews: %v", err)
	}
	found := false
	for _, item := range claimed {
		if item.ID == expiredPreview.ID && item.Status == model.PreviewExpired && item.ClosedAt != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("claimed expired previews = %+v", claimed)
	}
	again, err := st.ClaimExpiredProjectPreviews(ctx, now, 10)
	if err != nil {
		t.Fatalf("second ClaimExpiredProjectPreviews: %v", err)
	}
	for _, item := range again {
		if item.ID == expiredPreview.ID {
			t.Fatalf("expired preview claimed twice: %+v", item)
		}
	}
}
