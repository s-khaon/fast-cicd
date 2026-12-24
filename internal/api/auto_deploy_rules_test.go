// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestAutoDeployRuleMatching(t *testing.T) {
	rules := []model.AutoDeployRule{
		{ID: uuid.New(), Name: "release", RefKind: model.AutoDeployRefBranch, MatchMode: model.AutoDeployMatchGlob, Pattern: "release/*", Environment: "staging", Priority: 20, Enabled: true},
		{ID: uuid.New(), Name: "tag", RefKind: model.AutoDeployRefTag, MatchMode: model.AutoDeployMatchExact, Pattern: "v1.2.3", Environment: "prod", Priority: 10, Enabled: true},
		{ID: uuid.New(), Name: "hotfix", RefKind: model.AutoDeployRefBranch, MatchMode: model.AutoDeployMatchRegex, Pattern: `^hotfix/.*`, Environment: "hotfix", Priority: 30, Enabled: true},
		{ID: uuid.New(), Name: "disabled", RefKind: model.AutoDeployRefAny, MatchMode: model.AutoDeployMatchGlob, Pattern: "*", Environment: "never", Priority: 1, Enabled: false},
	}
	cases := []struct {
		ref     string
		kind    string
		wantEnv string
	}{
		{"refs/heads/release/1.0", "", "staging"},
		{"v1.2.3", model.BuildRefKindTag, "prod"},
		{"refs/tags/v1.2.3", "", "prod"},
		{"hotfix/urgent", model.BuildRefKindBranch, "hotfix"},
		{"v1.2.3", model.BuildRefKindBranch, ""},
		{"main", model.BuildRefKindBranch, ""},
	}
	for _, tc := range cases {
		matched := matchAutoDeployRule(rules, tc.ref, tc.kind)
		got := ""
		if matched != nil {
			got = matched.Environment
		}
		if got != tc.wantEnv {
			t.Errorf("match(%q,%q) env=%q, want %q", tc.ref, tc.kind, got, tc.wantEnv)
		}
	}

	glob := model.AutoDeployRule{RefKind: model.AutoDeployRefAny, MatchMode: model.AutoDeployMatchGlob, Pattern: "release/*", Enabled: true}
	if !autoDeployRuleMatches(glob, "release/2026.01", model.BuildRefKindBranch) {
		t.Fatal("glob should match branch with slash")
	}
	if autoDeployRuleMatches(glob, "feature/release/1", model.BuildRefKindBranch) {
		t.Fatal("glob should be anchored")
	}
}

func TestAutoDeployRulesAPIAndPreview(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	proj := seeded.project
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + proj.ID.String()

	devTarget := st.targets[seeded.target.ID]
	prodTarget := model.Target{
		ID: uuid.New(), SpaceID: spaceID, Name: "prod", Namespace: "app-prod", IngressClass: "traefik",
		BaseDomain: "prod.example.com", CredentialID: devTarget.CredentialID, Status: model.TargetVerified,
	}
	st.targets[prodTarget.ID] = prodTarget
	rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": devTarget.ID.String()},
			{"name": "prod", "target_id": prodTarget.ID.String()},
		},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("put envs = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPost, base+"/auto-deploy-rules", map[string]any{
		"name": "release", "ref_kind": "branch", "match_mode": "glob", "pattern": "release/*",
		"environment": "prod", "priority": 10, "enabled": true,
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rule = %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		Rule model.AutoDeployRule `json:"rule"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Rule.ID == uuid.Nil || created.Rule.Environment != "prod" || !created.Rule.Enabled {
		t.Fatalf("created rule = %+v", created.Rule)
	}

	rec = doRequest(t, h, http.MethodPost, base+"/auto-deploy-rules", map[string]any{
		"name": "bad", "ref_kind": "tag", "match_mode": "regex", "pattern": "[",
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid regex = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPost, base+"/auto-deploy-rules/preview", map[string]any{
		"ref": "release/1.0", "ref_kind": "branch",
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d body=%s", rec.Code, rec.Body.String())
	}
	var preview struct {
		Mode            string                `json:"mode"`
		WouldAutoDeploy bool                  `json:"would_auto_deploy"`
		Environment     string                `json:"environment"`
		MatchedRule     *model.AutoDeployRule `json:"matched_rule"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Mode != "rules" || !preview.WouldAutoDeploy || preview.Environment != "prod" ||
		preview.MatchedRule == nil || preview.MatchedRule.ID != created.Rule.ID {
		t.Fatalf("preview = %+v", preview)
	}

	rec = doRequest(t, h, http.MethodPut, base+"/auto-deploy-rules/"+created.Rule.ID.String(), map[string]any{
		"name": "release", "ref_kind": "branch", "match_mode": "glob", "pattern": "release/*",
		"environment": "dev", "priority": 5, "enabled": true,
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("update rule = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodGet, base+"/auto-deploy-rules", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list rules = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []model.AutoDeployRule `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Environment != "dev" || list.Items[0].Priority != 5 {
		t.Fatalf("list rules = %+v", list.Items)
	}

	ctx := context.Background()
	if !srv.autoDeployRuleAllowsRef(ctx, proj, "release/1.0", model.BuildRefKindBranch) {
		t.Fatal("enabled rule should allow webhook ref")
	}
	if srv.autoDeployRuleAllowsRef(ctx, proj, "main", model.BuildRefKindBranch) {
		t.Fatal("unmatched ref should not be allowed by rules")
	}

	rec = doRequest(t, h, http.MethodDelete, base+"/auto-deploy-rules/"+created.Rule.ID.String(), map[string]any{}, token)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete rule = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodGet, base+"/auto-deploy-rules", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list after delete = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("rules after delete = %+v", list.Items)
	}
}
