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

func TestEnvironmentAutoPromotion(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	proj := seeded.project
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + proj.ID.String()

	devTarget := st.targets[seeded.target.ID]
	devTarget.BaseDomain = "dev.example.com"
	st.targets[devTarget.ID] = devTarget
	seeded.target = devTarget
	prodTarget := model.Target{
		ID: uuid.New(), SpaceID: spaceID, Name: "prod", Namespace: "app-prod", IngressClass: "traefik",
		BaseDomain: "prod.example.com", CredentialID: devTarget.CredentialID, Status: model.TargetVerified,
	}
	st.targets[prodTarget.ID] = prodTarget
	rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": devTarget.ID.String(), "auto_promote": true},
			{"name": "prod", "target_id": prodTarget.ID.String(), "auto_promote": false},
		},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("put envs = %d body=%s", rec.Code, rec.Body.String())
	}
	var envResp struct {
		Items []model.ProjectEnvironment `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envResp); err != nil {
		t.Fatal(err)
	}
	if len(envResp.Items) != 2 || !envResp.Items[0].AutoPromote || envResp.Items[1].AutoPromote {
		t.Fatalf("env auto_promote = %+v", envResp.Items)
	}

	generated := generateSpec(t, h, token, spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	// deployAsync=false：dev 部署成功后同步自动晋级到 prod。
	devDep := deployPlan(t, h, token, confirmed.Plan.PlanHash)
	if devDep.Status != model.DeploySucceeded || devDep.Environment != "dev" {
		t.Fatalf("dev deployment = %+v", devDep)
	}
	items, err := st.ListDeploymentsByProject(context.Background(), proj.ID, 20)
	if err != nil {
		t.Fatal(err)
	}
	var prodDep model.Deployment
	for _, item := range items {
		if item.Environment == "prod" {
			prodDep = item
		}
	}
	if prodDep.ID == uuid.Nil {
		t.Fatalf("auto promoted deployment not created: %+v", items)
	}
	if prodDep.Status != model.DeploySucceeded || prodDep.TargetID != prodTarget.ID || prodDep.Namespace != "app-prod" ||
		prodDep.ImageDigest != seeded.artifact.Digest || prodDep.Revision != 1 ||
		prodDep.PromotedFrom == nil || *prodDep.PromotedFrom != devDep.ID {
		t.Fatalf("prod deployment = %+v", prodDep)
	}
	foundAutoEvent := false
	for _, event := range st.deploymentEvents[devDep.ID] {
		if event.Phase == "AUTO_PROMOTE" && strings.Contains(event.Message, "自动晋级已触发") {
			foundAutoEvent = true
		}
	}
	if !foundAutoEvent {
		t.Fatalf("missing AUTO_PROMOTE event: %+v", st.deploymentEvents[devDep.ID])
	}
	foundAudit := false
	for _, event := range st.auditEvents {
		if event.Action == "deployment.auto_promote" && event.ResourceID == devDep.ID.String() && event.Result == "SUCCESS" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing deployment.auto_promote audit: %+v", st.auditEvents)
	}
	// 同一成功部署只自动晋级一次。
	if claimed, err := st.ClaimAutoPromotion(context.Background(), devDep.ID); err != nil || claimed {
		t.Fatalf("second auto promotion claim = %v err=%v", claimed, err)
	}
	srv.maybeAutoPromote(context.Background(), devDep)
	count := 0
	for _, item := range st.deployments {
		if item.ProjectID == proj.ID {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("deployment count after duplicate trigger = %d, want 2", count)
	}

	// 部署详情可追溯到晋级来源。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+prodDep.ID.String(), nil, token)
	var detail struct {
		Deployment model.Deployment `json:"deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || detail.Deployment.PromotedFrom == nil || *detail.Deployment.PromotedFrom != devDep.ID {
		t.Fatalf("promoted detail = %d %+v", rec.Code, detail.Deployment)
	}
}

func TestProjectEnvironmentsAndPromotionChain(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	proj := seeded.project
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + proj.ID.String()

	// 配置两个环境前：旧项目返回合成的 default 环境。
	rec := doRequest(t, h, http.MethodGet, base+"/environments", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get default env = %d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		Items []model.ProjectEnvironment `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Name != "default" || !list.Items[0].Virtual {
		t.Fatalf("virtual default env = %+v", list.Items)
	}

	// 为 dev / prod 分别绑定 target，并给不同 base domain。
	devTarget := st.targets[seeded.target.ID]
	devTarget.BaseDomain = "dev.example.com"
	st.targets[devTarget.ID] = devTarget
	seeded.target = devTarget
	prodTarget := model.Target{
		ID: uuid.New(), SpaceID: spaceID, Name: "prod", Namespace: "app-prod", IngressClass: "traefik",
		BaseDomain: "prod.example.com", CredentialID: devTarget.CredentialID, Status: model.TargetVerified,
	}
	st.targets[prodTarget.ID] = prodTarget

	envBody := map[string]any{
		"environments": []map[string]string{
			{"name": "dev", "target_id": devTarget.ID.String()},
			{"name": "prod", "target_id": prodTarget.ID.String()},
		},
	}
	rec = doRequest(t, h, http.MethodPut, base+"/environments", envBody, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("put environments = %d body=%s", rec.Code, rec.Body.String())
	}
	var replaced struct {
		Items   []model.ProjectEnvironment `json:"items"`
		Project model.Project              `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &replaced); err != nil {
		t.Fatal(err)
	}
	if len(replaced.Items) != 2 || replaced.Items[0].Name != "dev" || replaced.Items[1].Name != "prod" ||
		replaced.Items[0].Position != 0 || replaced.Items[1].Position != 1 {
		t.Fatalf("saved envs = %+v", replaced.Items)
	}
	if replaced.Project.TargetID == nil || *replaced.Project.TargetID != devTarget.ID {
		t.Fatalf("primary target = %v, want dev", replaced.Project.TargetID)
	}
	proj = replaced.Project
	st.projects[proj.ID] = proj

	// 最后一个环境不能开启自动晋级。
	lastAuto := map[string]any{
		"environments": []map[string]any{
			{"name": "dev", "target_id": devTarget.ID.String(), "auto_promote": false},
			{"name": "prod", "target_id": prodTarget.ID.String(), "auto_promote": true},
		},
	}
	if rec := doRequest(t, h, http.MethodPut, base+"/environments", lastAuto, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("last env auto promote = %d body=%s", rec.Code, rec.Body.String())
	}

	// 校验失败场景：重复名称、未知 target、过长列表、非第一个环境没有上一环境。
	badBodies := []map[string]any{
		{"environments": []map[string]string{{"name": "dev", "target_id": devTarget.ID.String()}, {"name": "dev", "target_id": prodTarget.ID.String()}}},
		{"environments": []map[string]string{{"name": "Bad Name", "target_id": devTarget.ID.String()}}},
		{"environments": []map[string]string{{"name": "prod", "target_id": uuid.NewString()}}},
	}
	for _, body := range badBodies {
		if rec := doRequest(t, h, http.MethodPut, base+"/environments", body, token); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad envs %v = %d body=%s", body, rec.Code, rec.Body.String())
		}
	}
	tooMany := make([]map[string]string, maxProjectEnvironments+1)
	for i := range tooMany {
		tooMany[i] = map[string]string{"name": "env-" + strings.Repeat("x", i+1), "target_id": devTarget.ID.String()}
	}
	if rec := doRequest(t, h, http.MethodPut, base+"/environments", map[string]any{"environments": tooMany}, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("too many envs = %d", rec.Code)
	}
	if rec := doRequest(t, h, http.MethodPost, base+"/environments/dev/promote", map[string]any{"apply": false}, token); rec.Code != http.StatusBadRequest {
		t.Fatalf("promote first env = %d body=%s", rec.Code, rec.Body.String())
	}

	// 上一环境尚无成功部署时拒绝晋级。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": false}, token)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "PREVIOUS_ENV_NOT_READY") {
		t.Fatalf("promote before deploy = %d body=%s", rec.Code, rec.Body.String())
	}

	// 生成 dev 环境 spec → 确认 → 部署（非默认环境也要通过 plan 校验）。
	generated := generateSpec(t, h, token, spaceID, proj.ID, map[string]any{
		"environment": "dev", "ingress_host": projectAppName(proj) + ".dev.example.com",
	})
	if generated.Spec.Environment != "dev" {
		t.Fatalf("generated env = %q", generated.Spec.Environment)
	}
	rec = doRequest(t, h, http.MethodPost, "/api/v1/specs/"+generated.Spec.ID.String()+"/confirm", map[string]any{}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("confirm dev = %d body=%s", rec.Code, rec.Body.String())
	}
	var confirmed confirmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	if confirmed.Plan.Environment != "dev" || confirmed.Plan.TargetID != devTarget.ID {
		t.Fatalf("dev plan = %+v", confirmed.Plan)
	}
	devDep := deployPlan(t, h, token, confirmed.Plan.PlanHash)
	if devDep.Environment != "dev" || devDep.TargetID != devTarget.ID || devDep.Namespace != devTarget.Namespace || devDep.Status != model.DeploySucceeded {
		t.Fatalf("dev deployment = %+v", devDep)
	}
	// 部署详情返回下一环境，供控制台显示“晋级到 prod”。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+devDep.ID.String(), nil, token)
	var depDetail struct {
		NextEnvironment string                     `json:"next_environment"`
		Environments    []model.ProjectEnvironment `json:"environments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &depDetail); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || depDetail.NextEnvironment != "prod" || len(depDetail.Environments) != 2 {
		t.Fatalf("dev deployment detail = %d next=%q envs=%+v", rec.Code, depDetail.NextEnvironment, depDetail.Environments)
	}
	buildCount := len(st.builds)

	// 指定不存在的环境时生成 spec 返回 404，不落到默认 target。
	rec = doRequest(t, h, http.MethodPost, base+"/specs/generate", map[string]any{"environment": "nope"}, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown env generate = %d body=%s", rec.Code, rec.Body.String())
	}

	// 晋级预览：复用来源构建 digest，针对 prod 目标生成新的 spec/plan，不触发构建。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": false}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("promote preview = %d body=%s", rec.Code, rec.Body.String())
	}
	var promo struct {
		Plan             model.DeployPlan     `json:"plan"`
		Spec             model.DeploymentSpec `json:"spec"`
		Manifest         string               `json:"manifest"`
		Diff             string               `json:"diff"`
		Environment      string               `json:"environment"`
		FromEnvironment  string               `json:"from_environment"`
		SourceDeployment model.Deployment     `json:"source_deployment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &promo); err != nil {
		t.Fatal(err)
	}
	if promo.Environment != "prod" || promo.FromEnvironment != "dev" || promo.Spec.Environment != "prod" ||
		promo.Plan.Environment != "prod" || promo.Plan.TargetID != prodTarget.ID || promo.Plan.Namespace != "app-prod" {
		t.Fatalf("promo = env=%s from=%s specEnv=%s plan=%+v", promo.Environment, promo.FromEnvironment, promo.Spec.Environment, promo.Plan)
	}
	if promo.SourceDeployment.ID != devDep.ID || promo.SourceDeployment.Environment != "dev" {
		t.Fatalf("promo source = %+v", promo.SourceDeployment)
	}
	if !strings.Contains(promo.Manifest, "namespace: app-prod") || !strings.Contains(promo.Manifest, "web-app.prod.example.com") {
		t.Fatalf("prod manifest unexpected:\n%s", promo.Manifest)
	}
	if len(st.builds) != buildCount {
		t.Fatal("promotion preview must not create a new build")
	}

	// 预览返回的 plan 可直接通过 /plans/{hash}/deploy 执行到非默认环境。
	prodDep := deployPlan(t, h, token, promo.Plan.PlanHash)
	if prodDep.Environment != "prod" || prodDep.TargetID != prodTarget.ID || prodDep.Namespace != "app-prod" ||
		prodDep.ImageDigest != seeded.artifact.Digest || prodDep.Status != model.DeploySucceeded || prodDep.Revision != 1 {
		t.Fatalf("prod deployment = %+v", prodDep)
	}

	// apply=true 一键晋级（再次复用 dev 成功部署，prod revision 递增，无新构建）。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": true}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("promote apply = %d body=%s", rec.Code, rec.Body.String())
	}
	var applied struct {
		Deployment       model.Deployment `json:"deployment"`
		SourceDeployment model.Deployment `json:"source_deployment"`
		Environment      string           `json:"environment"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &applied); err != nil {
		t.Fatal(err)
	}
	if applied.Environment != "prod" || applied.Deployment.Environment != "prod" || applied.Deployment.Revision != 2 ||
		applied.Deployment.ImageDigest != seeded.artifact.Digest || applied.SourceDeployment.ID != devDep.ID {
		t.Fatalf("applied promotion = %+v source=%+v", applied.Deployment, applied.SourceDeployment)
	}
	if len(st.builds) != buildCount {
		t.Fatal("promotion apply must not create a new build")
	}

	// 来源部署必须属于上一环境：把 prod 部署当来源晋级 prod → 409。
	rec = doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{
		"apply": false, "from_deployment_id": applied.Deployment.ID.String(),
	}, token)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "SOURCE_DEPLOYMENT_ENV_MISMATCH") {
		t.Fatalf("wrong source env = %d body=%s", rec.Code, rec.Body.String())
	}

	// 权限：viewer 可查看环境但不能修改或晋级。
	st.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleViewer}
	if rec := doRequest(t, h, http.MethodGet, base+"/environments", nil, token); rec.Code != http.StatusOK {
		t.Fatalf("viewer list envs = %d", rec.Code)
	}
	if rec := doRequest(t, h, http.MethodPut, base+"/environments", envBody, token); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer put envs = %d", rec.Code)
	}
	if rec := doRequest(t, h, http.MethodPost, base+"/environments/prod/promote", map[string]any{"apply": false}, token); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer promote = %d", rec.Code)
	}
}
