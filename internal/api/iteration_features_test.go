// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

func TestCredentialRotate(t *testing.T) {
	fs := newFakeStore()
	srv, token, spaceID, _ := newTestServer(t, fs)
	h := srv.Handler()
	base := "/api/v1/spaces/" + spaceID.String() + "/credentials"

	cred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-old-token"},
	})
	before, err := fs.GetCredential(context.Background(), spaceID, cred.ID)
	if err != nil {
		t.Fatal(err)
	}

	rec := doRequest(t, h, http.MethodPatch, base+"/"+cred.ID.String(), map[string]any{
		"payload": map[string]string{"token": "glpat-new-token"},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate status = %d body=%s", rec.Code, rec.Body.String())
	}
	var rotated struct {
		Credential model.Credential `json:"credential"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Credential.Fingerprint == "" || rotated.Credential.Fingerprint == before.Fingerprint {
		t.Fatalf("fingerprint = %q, old = %q", rotated.Credential.Fingerprint, before.Fingerprint)
	}
	stored, err := fs.GetCredential(context.Background(), spaceID, cred.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.PayloadEnc == before.PayloadEnc || stored.Fingerprint != rotated.Credential.Fingerprint {
		t.Fatalf("stored credential not rotated: %+v", stored)
	}
	plain, err := srv.enc.Decrypt(stored.PayloadEnc, credentialAAD(spaceID, cred.ID))
	if err != nil {
		t.Fatalf("decrypt rotated payload: %v", err)
	}
	if !strings.Contains(string(plain), "glpat-new-token") || strings.Contains(string(plain), "glpat-old-token") {
		t.Fatalf("rotated payload = %s", plain)
	}
	foundAudit := false
	for _, e := range fs.auditEvents {
		if e.Action == "credential.rotate" && e.ResourceID == cred.ID.String() {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatalf("missing credential.rotate audit: %+v", fs.auditEvents)
	}

	// 非法 payload 不改变现有凭证。
	rec = doRequest(t, h, http.MethodPatch, base+"/"+cred.ID.String(), map[string]any{
		"payload": map[string]string{"token": "   "},
	}, token)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid rotate = %d body=%s", rec.Code, rec.Body.String())
	}
	afterInvalid, err := fs.GetCredential(context.Background(), spaceID, cred.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterInvalid.PayloadEnc != stored.PayloadEnc || afterInvalid.Fingerprint != stored.Fingerprint {
		t.Fatalf("credential mutated on invalid payload: %+v", afterInvalid)
	}

	// member 只能轮换自己的 private 凭证，shared 凭证轮换返回 403。
	fs.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: fs.user.ID, Role: model.RoleMember}
	rec = doRequest(t, h, http.MethodPatch, base+"/"+cred.ID.String(), map[string]any{
		"payload": map[string]string{"token": "glpat-member-token"},
	}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member rotate shared = %d body=%s", rec.Code, rec.Body.String())
	}

	// viewer 无凭证更新权限。
	fs.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: fs.user.ID, Role: model.RoleViewer}
	rec = doRequest(t, h, http.MethodPatch, base+"/"+cred.ID.String(), map[string]any{
		"payload": map[string]string{"token": "glpat-viewer-token"},
	}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer rotate = %d body=%s", rec.Code, rec.Body.String())
	}

	// private 凭证非所有者轮换返回 404，不泄露资源存在性。
	fs.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: fs.user.ID, Role: model.RoleOwner}
	privateCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "private",
		"payload":    map[string]string{"token": "glpat-private-old"},
	})
	for i := range fs.credentials {
		if fs.credentials[i].ID == privateCred.ID {
			fs.credentials[i].OwnerUserID = uuid.New()
		}
	}
	rec = doRequest(t, h, http.MethodPatch, base+"/"+privateCred.ID.String(), map[string]any{
		"payload": map[string]string{"token": "glpat-private-new"},
	}, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-owner private rotate = %d body=%s", rec.Code, rec.Body.String())
	}
}

func createTestProject(t *testing.T, h http.Handler, token string, spaceID, gitCredID, regCredID uuid.UUID, name string) model.Project {
	t.Helper()
	body := map[string]any{
		"name":            name,
		"source_kind":     "gitlab",
		"repo_ref":        "group/app",
		"endpoint":        "https://gitlab.example.com",
		"dockerfile_path": "Dockerfile",
		"credential_id":   gitCredID.String(),
	}
	if regCredID != uuid.Nil {
		body["registry_credential_id"] = regCredID.String()
	}
	rec := doRequest(t, h, http.MethodPost, "/api/v1/spaces/"+spaceID.String()+"/projects", body, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Project
}

func TestProjectUpdateConfig(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main", "develop"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test-token"},
	})
	project := createTestProject(t, h, token, spaceID, gitCred.ID, uuid.Nil, "Demo App")
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String()

	// Dockerfile 变更校验失败：422 且不写入任何字段。
	provider.found = false
	rec := doRequest(t, h, http.MethodPatch, base, map[string]any{
		"name":            "Should Not Apply",
		"dockerfile_path": "Dockerfile.api",
	}, token)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing dockerfile update = %d body=%s", rec.Code, rec.Body.String())
	}
	if got := st.projects[project.ID]; got.DockerfilePath != "Dockerfile" || got.Name != project.Name {
		t.Fatalf("project mutated on failed validation: %+v", got)
	}
	provider.found = true

	// 基础字段 + 默认分支 + Dockerfile 更新，触发重新校验并刷新时间。
	rec = doRequest(t, h, http.MethodPatch, base, map[string]any{
		"name":             "Demo App 2",
		"default_branch":   "develop",
		"dockerfile_path":  "Dockerfile.api",
		"image_repository": "team/demo-app-2",
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("update project = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Project          model.Project          `json:"project"`
		SourceConnection model.SourceConnection `json:"source_connection"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Project.Name != "Demo App 2" || resp.Project.DockerfilePath != "Dockerfile.api" ||
		resp.Project.ImageRepository != "team/demo-app-2" || resp.Project.Status != model.ProjectReady {
		t.Fatalf("project = %+v", resp.Project)
	}
	if resp.SourceConnection.DefaultBranch != "develop" || resp.SourceConnection.LastValidatedAt == nil {
		t.Fatalf("source connection = %+v", resp.SourceConnection)
	}

	// viewer 无权编辑项目。
	st.memberships[spaceID] = model.Membership{SpaceID: spaceID, UserID: st.user.ID, Role: model.RoleViewer}
	rec = doRequest(t, h, http.MethodPatch, base, map[string]any{"name": "Nope"}, token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer update = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestProjectUpdateTargetAndRegistry(t *testing.T) {
	st := newM2Store()
	files := map[string]string{"Dockerfile": "FROM node:20\nEXPOSE 3000\n"}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	h := srv.Handler()
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "registry",
		"visibility": "space",
		"payload":    map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "secret"},
	})
	newTarget := model.Target{
		ID:           uuid.New(),
		SpaceID:      spaceID,
		Name:         "prod",
		Namespace:    "app-b",
		IngressClass: "traefik",
		BaseDomain:   "prod.example.com",
		Status:       model.TargetVerified,
	}
	st.targets[newTarget.ID] = newTarget
	base := "/api/v1/spaces/" + spaceID.String() + "/projects/" + seeded.project.ID.String()

	rec := doRequest(t, h, http.MethodPatch, base, map[string]any{
		"target_id":              newTarget.ID.String(),
		"registry_credential_id": regCred.ID.String(),
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("update target/registry = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Project.TargetID == nil || *resp.Project.TargetID != newTarget.ID {
		t.Fatalf("target_id = %v", resp.Project.TargetID)
	}
	if resp.Project.RegistryCredentialID == nil || *resp.Project.RegistryCredentialID != regCred.ID {
		t.Fatalf("registry_credential_id = %v", resp.Project.RegistryCredentialID)
	}

	// 空字符串清除 target 与 registry 凭证。
	rec = doRequest(t, h, http.MethodPatch, base, map[string]any{
		"target_id":              "",
		"registry_credential_id": "",
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear target/registry = %d body=%s", rec.Code, rec.Body.String())
	}
	var cleared struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatal(err)
	}
	if cleared.Project.TargetID != nil || cleared.Project.RegistryCredentialID != nil {
		t.Fatalf("expected cleared pointers: %+v", cleared.Project)
	}
}

func TestDockerfilesScan(t *testing.T) {
	provider := &stubProvider{
		refs:        []string{"main", "dev"},
		tags:        []string{"v1.2.4", "v1.2.3"},
		commit:      "0123456789abcdef0123456789abcdef01234567",
		found:       true,
		snapshot:    []byte("fake-tar-stream"),
		dockerfiles: []string{"Dockerfile", "services/api/Dockerfile"},
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test-token"},
	})
	project := createTestProject(t, h, token, spaceID, gitCred.ID, uuid.Nil, "Scan App")
	url := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String() + "/dockerfiles"

	rec := doRequest(t, h, http.MethodGet, url+"?ref=dev", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("scan dockerfiles = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items   []string `json:"items"`
		Ref     string   `json:"ref"`
		Current string   `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Ref != "dev" || resp.Current != "Dockerfile" || len(resp.Items) != 2 ||
		resp.Items[0] != "Dockerfile" || resp.Items[1] != "services/api/Dockerfile" {
		t.Fatalf("scan response = %+v", resp)
	}

	// 未指定 ref 时使用默认分支。
	rec = doRequest(t, h, http.MethodGet, url, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("scan default ref = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Ref != "main" {
		t.Fatalf("default ref = %q", resp.Ref)
	}

	// refs 接口同时返回分支与标签，供构建页选择分支与版本候选。
	refsURL := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String() + "/refs"
	rec = doRequest(t, h, http.MethodGet, refsURL, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list refs = %d body=%s", rec.Code, rec.Body.String())
	}
	var refsResp struct {
		Items         []string `json:"items"`
		DefaultBranch string   `json:"default_branch"`
		Tags          []string `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &refsResp); err != nil {
		t.Fatal(err)
	}
	if len(refsResp.Items) != 2 || refsResp.Items[0] != "main" || refsResp.DefaultBranch != "main" ||
		len(refsResp.Tags) != 2 || refsResp.Tags[0] != "v1.2.4" {
		t.Fatalf("refs response = %+v", refsResp)
	}
}

func TestMultiDockerfileBuild(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test-token"},
	})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "registry",
		"payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "robot-pw"},
	})
	project := createTestProject(t, h, token, spaceID, gitCred.ID, regCred.ID, "Demo App")
	buildsURL := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String() + "/builds"

	// 多选构建：首个用基础镜像仓库，其余按 Dockerfile 路径派生后缀。
	rec := doRequest(t, h, http.MethodPost, buildsURL, map[string]any{
		"ref":              "main",
		"dockerfile_paths": []string{"Dockerfile", "services/api/Dockerfile"},
	}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create multi build = %d body=%s", rec.Code, rec.Body.String())
	}
	var buildResp struct {
		Build model.Build `json:"build"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &buildResp); err != nil {
		t.Fatal(err)
	}
	build := buildResp.Build
	storedBuild, err := st.GetBuild(context.Background(), build.ID)
	if err != nil {
		t.Fatal(err)
	}
	var cfg model.BuildConfig
	if err := json.Unmarshal(storedBuild.ConfigJSON, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Targets) != 2 {
		t.Fatalf("build targets = %+v", cfg.Targets)
	}
	if cfg.Targets[0].DockerfilePath != "Dockerfile" || cfg.Targets[0].ImageRepository != "team/demo-app" {
		t.Fatalf("target[0] = %+v", cfg.Targets[0])
	}
	if cfg.Targets[1].DockerfilePath != "services/api/Dockerfile" || cfg.Targets[1].ImageRepository != "team/demo-app-services-api" {
		t.Fatalf("target[1] = %+v", cfg.Targets[1])
	}

	// 相同请求幂等复用。
	rec = doRequest(t, h, http.MethodPost, buildsURL, map[string]any{
		"ref":              "main",
		"dockerfile_paths": []string{"Dockerfile", "services/api/Dockerfile"},
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("dedupe multi build = %d body=%s", rec.Code, rec.Body.String())
	}

	// Runner 领取任务时携带全部构建目标。
	raw, _ := json.Marshal(map[string]string{"runner_id": "r1"})
	req := newRunnerRequest(t, http.MethodPost, "/internal/v1/runner/claim", raw)
	recClaim := newResponseRecorder()
	h.ServeHTTP(recClaim, req)
	if recClaim.Code != http.StatusOK {
		t.Fatalf("claim = %d body=%s", recClaim.Code, recClaim.Body.String())
	}
	var task runnerTask
	if err := json.Unmarshal(recClaim.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if len(task.Targets) != 2 {
		t.Fatalf("task targets = %+v", task.Targets)
	}
	if task.Targets[0].Repository != "team/demo-app" || task.Targets[1].Repository != "team/demo-app-services-api" {
		t.Fatalf("task target repositories = %+v", task.Targets)
	}
	if task.Targets[1].DockerfilePath != "services/api/Dockerfile" || len(task.Targets[1].Tags) == 0 {
		t.Fatalf("task target[1] = %+v", task.Targets[1])
	}

	// 结果回传多个 artifact，分别落库各自 dockerfile_path 与 repository。
	const digestA = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	const digestB = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	resultBody, _ := json.Marshal(map[string]any{
		"status": model.BuildSucceeded,
		"artifacts": []map[string]any{
			{"digest": digestA, "tags": []string{"main-0123456"}, "registry": "harbor.example.com", "repository": "team/demo-app"},
			{"digest": digestB, "tags": []string{"main-0123456"}, "registry": "harbor.example.com", "repository": "harbor.example.com/team/demo-app-services-api"},
		},
	})
	req = newRunnerRequest(t, http.MethodPost, "/internal/v1/builds/"+build.ID.String()+"/result", resultBody)
	recResult := newResponseRecorder()
	h.ServeHTTP(recResult, req)
	if recResult.Code != http.StatusOK {
		t.Fatalf("multi result = %d body=%s", recResult.Code, recResult.Body.String())
	}
	var resultResp struct {
		Artifacts []model.ImageArtifact `json:"artifacts"`
	}
	if err := json.Unmarshal(recResult.Body.Bytes(), &resultResp); err != nil {
		t.Fatal(err)
	}
	if len(resultResp.Artifacts) != 2 {
		t.Fatalf("result artifacts = %+v", resultResp.Artifacts)
	}
	if resultResp.Artifacts[0].DockerfilePath != "Dockerfile" || resultResp.Artifacts[0].Repository != "team/demo-app" {
		t.Fatalf("artifact[0] = %+v", resultResp.Artifacts[0])
	}
	if resultResp.Artifacts[1].DockerfilePath != "services/api/Dockerfile" || resultResp.Artifacts[1].Repository != "team/demo-app-services-api" {
		t.Fatalf("artifact[1] = %+v", resultResp.Artifacts[1])
	}
	if got := st.artifacts[build.ID]; len(got) != 2 {
		t.Fatalf("stored artifacts = %+v", got)
	}

	// 项目镜像列表：每个 repository + dockerfile_path 取最近成功构建。
	rec = doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceID.String()+"/projects/"+project.ID.String()+"/images", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list project images = %d body=%s", rec.Code, rec.Body.String())
	}
	var imagesResp struct {
		Items []model.ProjectImage `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &imagesResp); err != nil {
		t.Fatal(err)
	}
	if len(imagesResp.Items) != 2 {
		t.Fatalf("project images = %+v", imagesResp.Items)
	}
	byDockerfile := map[string]model.ProjectImage{}
	for _, img := range imagesResp.Items {
		byDockerfile[img.DockerfilePath] = img
	}
	if img, ok := byDockerfile["Dockerfile"]; !ok || img.Digest != digestA || img.Repository != "team/demo-app" || img.CommitSHA != provider.commit {
		t.Fatalf("Dockerfile image = %+v", byDockerfile["Dockerfile"])
	}
	if img, ok := byDockerfile["services/api/Dockerfile"]; !ok || img.Digest != digestB || img.Repository != "team/demo-app-services-api" {
		t.Fatalf("services/api/Dockerfile image = %+v", byDockerfile["services/api/Dockerfile"])
	}

	// 单目标构建保持独立幂等键，不与多目标构建冲突。
	rec = doRequest(t, h, http.MethodPost, buildsURL, map[string]any{"ref": "main"}, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("single target build = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestBuildCustomTags(t *testing.T) {
	provider := &stubProvider{
		refs:     []string{"main"},
		commit:   "0123456789abcdef0123456789abcdef01234567",
		found:    true,
		snapshot: []byte("fake-tar-stream"),
	}
	st := newM1Store()
	srv, token, spaceID := newM1Server(t, st, provider)
	h := srv.Handler()
	gitCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":       "gitlab",
		"visibility": "space",
		"payload":    map[string]string{"token": "glpat-test-token"},
	})
	regCred := createCredential(t, h, token, spaceID, map[string]any{
		"type":    "registry",
		"payload": map[string]string{"registry": "harbor.example.com", "username": "robot", "password": "robot-pw"},
	})
	project := createTestProject(t, h, token, spaceID, gitCred.ID, regCred.ID, "Self Build")
	buildsURL := "/api/v1/spaces/" + spaceID.String() + "/projects/" + project.ID.String() + "/builds"

	// 非法 tag 直接 400。
	for _, bad := range []string{"v1:2", "bad tag", ".hidden", "a/b"} {
		rec := doRequest(t, h, http.MethodPost, buildsURL, map[string]any{
			"ref":  "main",
			"tags": []string{bad},
		}, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad tag %q status = %d body=%s", bad, rec.Code, rec.Body.String())
		}
	}

	body := map[string]any{
		"ref":              "main",
		"dockerfile_paths": []string{"Dockerfile", "Dockerfile.runner"},
		"tags":             []string{"v0.1.44", "v0.1.44"},
	}
	rec := doRequest(t, h, http.MethodPost, buildsURL, body, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tags build = %d body=%s", rec.Code, rec.Body.String())
	}
	var buildResp struct {
		Build model.Build `json:"build"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &buildResp); err != nil {
		t.Fatal(err)
	}
	build := buildResp.Build
	storedBuild, err := st.GetBuild(context.Background(), build.ID)
	if err != nil {
		t.Fatal(err)
	}
	var cfg model.BuildConfig
	if err := json.Unmarshal(storedBuild.ConfigJSON, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tags) != 1 || cfg.Tags[0] != "v0.1.44" {
		t.Fatalf("config tags = %v", cfg.Tags)
	}

	// 相同自定义 tag 幂等复用。
	rec = doRequest(t, h, http.MethodPost, buildsURL, body, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("dedupe tags build = %d body=%s", rec.Code, rec.Body.String())
	}

	// Runner 领取任务时使用自定义 tag，且两个目标共享同一组 tag。
	raw, _ := json.Marshal(map[string]string{"runner_id": "r1"})
	req := newRunnerRequest(t, http.MethodPost, "/internal/v1/runner/claim", raw)
	recClaim := newResponseRecorder()
	h.ServeHTTP(recClaim, req)
	if recClaim.Code != http.StatusOK {
		t.Fatalf("claim = %d body=%s", recClaim.Code, recClaim.Body.String())
	}
	var task runnerTask
	if err := json.Unmarshal(recClaim.Body.Bytes(), &task); err != nil {
		t.Fatal(err)
	}
	if len(task.Targets) != 2 {
		t.Fatalf("task targets = %+v", task.Targets)
	}
	for i, target := range task.Targets {
		if len(target.Tags) != 1 || target.Tags[0] != "v0.1.44" {
			t.Fatalf("task target[%d] tags = %v", i, target.Tags)
		}
	}

	// 不同 tag 即使 commit/参数相同也必须新建构建，否则会复用旧构建且不推送新 tag。
	body["tags"] = []string{"v0.1.45"}
	rec = doRequest(t, h, http.MethodPost, buildsURL, body, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("different tags build = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestProjectImagesAndSpecByArtifact(t *testing.T) {
	st := newM2Store()
	files := map[string]string{
		"Dockerfile":     "FROM node:20\nEXPOSE 3000\n",
		"Dockerfile.api": "FROM node:20\nEXPOSE 4000\n",
		"package.json":   `{"name":"web"}`,
		".env.example":   "LOG_LEVEL=info\n",
	}
	srv, token, spaceID, seeded := newM2Server(t, st, files)
	h := srv.Handler()

	second := model.ImageArtifact{
		ID:             uuid.New(),
		BuildID:        seeded.build.ID,
		Registry:       "harbor.example.com",
		Repository:     "team/web-api",
		Tag:            "main-0123456",
		Tags:           []string{"main-0123456"},
		Digest:         "sha256:" + strings.Repeat("b", 64),
		DockerfilePath: "Dockerfile.api",
	}
	st.artifacts[seeded.build.ID] = append(st.artifacts[seeded.build.ID], second)

	// 项目镜像列表包含同一构建下的多个 Dockerfile 产物。
	rec := doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String()+"/images", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list project images = %d body=%s", rec.Code, rec.Body.String())
	}
	var imagesResp struct {
		Items []model.ProjectImage `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &imagesResp); err != nil {
		t.Fatal(err)
	}
	if len(imagesResp.Items) != 2 {
		t.Fatalf("project images = %+v", imagesResp.Items)
	}
	seen := map[uuid.UUID]model.ProjectImage{}
	for _, img := range imagesResp.Items {
		seen[img.ID] = img
		if img.CommitSHA != seeded.build.CommitSHA || img.BuildID != seeded.build.ID {
			t.Fatalf("image metadata = %+v", img)
		}
	}
	if img, ok := seen[second.ID]; !ok || img.Repository != "team/web-api" || img.DockerfilePath != "Dockerfile.api" {
		t.Fatalf("second image = %+v", seen[second.ID])
	}

	// 按 artifact_id 生成 Spec：选用对应镜像与 Dockerfile 推导端口。
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{
		"artifact_id": second.ID.String(),
	})
	if generated.Spec.ImageArtifactID != second.ID {
		t.Fatalf("spec artifact = %v, want %v", generated.Spec.ImageArtifactID, second.ID)
	}
	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Image.Digest != second.Digest || spec.Image.Repository != "harbor.example.com/team/web-api" {
		t.Fatalf("spec image = %+v", spec.Image)
	}
	if len(spec.Ports) == 0 || spec.Ports[0].ContainerPort != 4000 {
		t.Fatalf("spec ports = %+v", spec.Ports)
	}
	if meta, ok := generated.Evidence.Get("ports[0].container_port"); !ok || !strings.Contains(meta.Source, "Dockerfile.api") {
		t.Fatalf("port evidence = %+v", generated.Evidence)
	}

	// artifact 不属于指定构建时返回 422。
	rec = doRequest(t, h, http.MethodPost,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String()+"/specs/generate",
		map[string]any{"build_id": uuid.New().String(), "artifact_id": second.ID.String()}, token)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mismatched artifact = %d body=%s", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatal(err)
	}
	if errResp.Error.Code != model.ErrNoBuild {
		t.Fatalf("error code = %q", errResp.Error.Code)
	}
}
