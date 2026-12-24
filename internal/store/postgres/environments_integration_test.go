// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func TestProjectEnvironmentsStoreIntegration(t *testing.T) {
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
		Email: "env-" + uuid.NewString() + "@example.com", PasswordHash: "hash", DisplayName: "Env Tester",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	space, err := st.CreateSpaceWithOwner(ctx, "Env Team", "env-"+uuid.NewString()[:8], model.SpaceTeam, user.ID)
	if err != nil {
		t.Fatalf("CreateSpaceWithOwner: %v", err)
	}
	cred, err := st.CreateCredential(ctx, model.Credential{
		ID: uuid.New(), SpaceID: space.ID, OwnerUserID: user.ID, Visibility: "space",
		Type: model.CredentialSAToken, PayloadEnc: "v1:cipher", Fingerprint: "sha256:env",
	})
	if err != nil {
		t.Fatalf("CreateCredential: %v", err)
	}
	makeTarget := func(name, namespace string) model.Target {
		target, err := st.CreateTarget(ctx, model.Target{
			SpaceID: space.ID, Name: name, APIServer: "https://k3s.example.com:6443",
			CredentialID: cred.ID, Namespace: namespace, IngressClass: "traefik",
		})
		if err != nil {
			t.Fatalf("CreateTarget %s: %v", name, err)
		}
		return target
	}
	dev := makeTarget("dev", "app-dev")
	prod := makeTarget("prod", "app-prod")
	project, err := st.CreateProject(ctx, model.Project{
		ID: uuid.New(), SpaceID: space.ID, Name: "env-app", SourceKind: model.SourceGitHub,
		RepoRef: "octo/app", DockerfilePath: "Dockerfile", TargetID: &dev.ID, Status: model.ProjectReady,
	}, model.SourceConnection{Kind: model.SourceGitHub, Endpoint: "https://github.com", DefaultBranch: "main"})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// CreateProject 不自动写环境表，但迁移/旧数据路径下 Replace 会整体写入并同步主 target。
	updated, envs, err := st.ReplaceProjectEnvironments(ctx, space.ID, project.ID, []model.ProjectEnvironment{
		{Name: "dev", TargetID: dev.ID, AutoPromote: true},
		{Name: "staging", TargetID: prod.ID},
		{Name: "prod", TargetID: prod.ID},
	})
	if err != nil {
		t.Fatalf("ReplaceProjectEnvironments: %v", err)
	}
	if len(envs) != 3 || envs[0].Name != "dev" || envs[1].Position != 1 || envs[2].Name != "prod" || !envs[0].AutoPromote || envs[1].AutoPromote || envs[0].ApprovalTTLMinutes != 1440 {
		t.Fatalf("envs = %+v", envs)
	}
	if updated.TargetID == nil || *updated.TargetID != dev.ID {
		t.Fatalf("primary target = %v, want dev", updated.TargetID)
	}
	got, err := st.ListProjectEnvironments(ctx, space.ID, project.ID)
	if err != nil || len(got) != 3 || got[2].TargetID != prod.ID {
		t.Fatalf("ListProjectEnvironments = %+v err=%v", got, err)
	}
	// 没有成功部署时 SQL 返回 ErrNotFound；验证查询与 scan 列。
	if _, err := st.LatestSuccessfulDeploymentByEnvironment(ctx, project.ID, "dev", dev.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("latest environment deployment err = %v", err)
	}
	// 空列表清空主 target；再写入后恢复。
	updated, envs, err = st.ReplaceProjectEnvironments(ctx, space.ID, project.ID, nil)
	if err != nil || len(envs) != 0 || updated.TargetID != nil {
		t.Fatalf("clear envs = %+v envs=%+v err=%v", updated, envs, err)
	}
	if _, _, err := st.ReplaceProjectEnvironments(ctx, space.ID, uuid.New(), nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing project err = %v", err)
	}
}
