// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestAutoDeployRuleSelectsEnvironment(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + seeded.project.ID.String()

	prodTarget := seeded.target
	prodTarget.ID = uuid.New()
	prodTarget.Name = "prod"
	prodTarget.Namespace = "app-prod"
	prodTarget.Status = model.TargetVerified
	st.targets[prodTarget.ID] = prodTarget
	rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": seeded.target.ID.String()},
			{"name": "prod", "target_id": prodTarget.ID.String()},
		},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("put environments = %d body=%s", rec.Code, rec.Body.String())
	}

	ctx := context.Background()
	rule, err := st.CreateAutoDeployRule(ctx, model.AutoDeployRule{
		SpaceID: spaceID, ProjectID: seeded.project.ID, Name: "release-prod",
		RefKind: model.AutoDeployRefBranch, MatchMode: model.AutoDeployMatchGlob,
		Pattern: "release/*", Environment: "prod", Priority: 10, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 规则模式优先于旧版开关：即使 auto_deploy_enabled=false，命中规则也会部署到规则绑定的环境。
	digest := "sha256:" + strings.Repeat("a", 64)
	build := seedQueuedBuild(st, seeded, "release/1.0")
	build.RefKind = model.BuildRefKindBranch
	st.builds[build.ID] = build
	reportBuildResult(t, h, build, model.BuildSucceeded, digest)
	if len(st.autoDeploys) != 1 || len(st.deployments) != 1 {
		t.Fatalf("rule auto deploy attempts=%d deployments=%d", len(st.autoDeploys), len(st.deployments))
	}
	var attempt model.AutoDeployAttempt
	for _, item := range st.autoDeploys {
		attempt = item
	}
	if attempt.Status != model.AutoDeploySucceeded || attempt.DeploymentID == nil {
		t.Fatalf("attempt = %+v", attempt)
	}
	deployment := st.deployments[*attempt.DeploymentID]
	if deployment.Environment != "prod" || deployment.Namespace != "app-prod" {
		t.Fatalf("rule deployment env=%q namespace=%q", deployment.Environment, deployment.Namespace)
	}
	events, err := st.ListDeploymentEvents(ctx, deployment.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	eventText := ""
	for _, event := range events {
		eventText += event.Message + "\n"
	}
	if !strings.Contains(eventText, "release-prod") || !strings.Contains(eventText, "目标环境 prod") {
		t.Fatalf("deployment events should mention rule and env: %q", eventText)
	}

	// 未命中规则的 ref 不触发。
	other := seedQueuedBuild(st, seeded, "main")
	other.RefKind = model.BuildRefKindBranch
	st.builds[other.ID] = other
	reportBuildResult(t, h, other, model.BuildSucceeded, "sha256:"+strings.Repeat("b", 64))
	if len(st.autoDeploys) != 1 {
		t.Fatalf("unmatched ref must not auto deploy, attempts=%d", len(st.autoDeploys))
	}

	// 已配置规则但全部停用时不回退旧版开关，也不自动发布。
	rule.Enabled = false
	if _, err := st.UpdateAutoDeployRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	disabled := seedQueuedBuild(st, seeded, "release/2.0")
	disabled.RefKind = model.BuildRefKindBranch
	st.builds[disabled.ID] = disabled
	reportBuildResult(t, h, disabled, model.BuildSucceeded, "sha256:"+strings.Repeat("c", 64))
	if len(st.autoDeploys) != 1 {
		t.Fatalf("disabled rules must not auto deploy, attempts=%d", len(st.autoDeploys))
	}
}
