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

func TestProjectWebhookIntegration(t *testing.T) {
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
		Email:        "webhook-" + uuid.NewString() + "@example.com",
		PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHQ$aGFzaA",
		DisplayName:  "Webhook Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Webhook Team", "webhook-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	project, err := st.CreateProject(ctx, model.Project{
		ID:             uuid.New(),
		SpaceID:        space.ID,
		Name:           "webhook-app",
		SourceKind:     model.SourceGitHub,
		RepoRef:        "octo/app",
		DockerfilePath: "Dockerfile",
		Status:         model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitHub, Endpoint: "https://github.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if project.WebhookEnabled || len(project.WebhookRefs) != 0 || project.WebhookSecretEnc != "" {
		t.Fatalf("default webhook fields = %+v", project)
	}

	secretEnc := "v1:ciphertext"
	updated, err := st.UpdateProjectWebhook(ctx, space.ID, project.ID, true, []string{"main", "v1.0"}, &secretEnc)
	if err != nil {
		t.Fatalf("UpdateProjectWebhook: %v", err)
	}
	if !updated.WebhookEnabled || len(updated.WebhookRefs) != 2 || updated.WebhookSecretEnc != secretEnc {
		t.Fatalf("updated webhook = %+v", updated)
	}
	// nil secret 保留已有密钥；GetProjectByID 能跨空间按项目 ID 读取。
	updated, err = st.UpdateProjectWebhook(ctx, space.ID, project.ID, true, []string{"release"}, nil)
	if err != nil || updated.WebhookSecretEnc != secretEnc || len(updated.WebhookRefs) != 1 || updated.WebhookRefs[0] != "release" {
		t.Fatalf("keep secret update = %+v err=%v", updated, err)
	}
	byID, err := st.GetProjectByID(ctx, project.ID)
	if err != nil || byID.WebhookSecretEnc != secretEnc || !byID.WebhookEnabled {
		t.Fatalf("GetProjectByID = %+v err=%v", byID, err)
	}

	buildID := uuid.New()
	at := time.Now().UTC().Truncate(time.Second)
	if err := st.MarkProjectWebhookTriggered(ctx, project.ID, buildID, at); err != nil {
		t.Fatalf("MarkProjectWebhookTriggered: %v", err)
	}
	byID, err = st.GetProjectByID(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if byID.WebhookLastBuildID == nil || *byID.WebhookLastBuildID != buildID || byID.WebhookLastTriggeredAt == nil {
		t.Fatalf("last triggered = %+v", byID)
	}

	cleared := ""
	updated, err = st.UpdateProjectWebhook(ctx, space.ID, project.ID, false, nil, &cleared)
	if err != nil || updated.WebhookEnabled || updated.WebhookSecretEnc != "" || len(updated.WebhookRefs) != 0 {
		t.Fatalf("clear webhook = %+v err=%v", updated, err)
	}
}
