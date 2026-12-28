// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

// TestDeploymentLiveStatus 校验部署详情能读到 Deployment 副本、多个 Pod 与事件。
func TestDeploymentLiveStatus(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)

	fake.Status = deploy.WorkloadStatus{
		Found:             true,
		DesiredReplicas:   2,
		UpdatedReplicas:   2,
		ReadyReplicas:     2,
		AvailableReplicas: 2,
		Conditions:        []string{"Available=True()"},
		Pods: []deploy.PodStatus{
			{Name: deployment.AppName + "-a", Phase: "Running", Ready: true},
			{Name: deployment.AppName + "-b", Phase: "Running", Ready: true},
		},
		Events: []deploy.Event{{Type: "Normal", Reason: "ScalingReplicaSet", Message: "Scaled up replica set", Object: "Deployment/" + deployment.AppName, Count: 1}},
	}
	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployment.ID.String()+"/status", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Status deploy.WorkloadStatus `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Status.Found || resp.Status.DesiredReplicas != 2 || resp.Status.ReadyReplicas != 2 {
		t.Fatalf("status = %+v", resp.Status)
	}
	if len(resp.Status.Pods) != 2 {
		t.Fatalf("pods = %+v", resp.Status.Pods)
	}
	if len(resp.Status.Events) != 1 || resp.Status.Events[0].Reason != "ScalingReplicaSet" {
		t.Fatalf("events = %+v", resp.Status.Events)
	}
}

// TestDeploymentPodLogs 校验可以按 Pod 读取日志，并拒绝非法 Pod 名。
func TestDeploymentPodLogs(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)
	pod := deployment.AppName + "-0"
	fake.PodLogsText = "server started\n"

	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployment.ID.String()+"/pods/"+pod+"/logs?container=app&tail=100", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("pod logs = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "server started") {
		t.Fatalf("log body = %q", rec.Body.String())
	}
	if len(fake.PodLogCalls) != 1 || fake.PodLogCalls[0] != pod+"/app" {
		t.Fatalf("pod log calls = %+v", fake.PodLogCalls)
	}

	bad := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployment.ID.String()+"/pods/Bad_Pod/logs", nil, token)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid pod name = %d body=%s", bad.Code, bad.Body.String())
	}
}

// TestDeploymentLiveManifest 校验读取集群实时 YAML 的接口与权限。
func TestDeploymentLiveManifest(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)
	fake.LiveManifestText = "# 来自集群实时对象\nkind: Deployment\nmetadata:\n  name: demo\n"

	rec := doRequest(t, h, http.MethodGet, "/api/v1/deployments/"+deployment.ID.String()+"/live-manifest", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("live manifest = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "yaml") {
		t.Fatalf("content-type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "来自集群实时对象") || !strings.Contains(rec.Body.String(), "kind: Deployment") {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if fake.LiveManifestCalls != 1 {
		t.Fatalf("live manifest calls = %d", fake.LiveManifestCalls)
	}
}

// TestDeploymentListIncludesSourceBuild 校验部署列表会补充来源构建信息，便于前端展示构建 ↔ 部署对应关系。
func TestDeploymentListIncludesSourceBuild(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	_, plan := preparePlan(t, h, token, spaceID, seeded.project.ID)
	deployment := deployPlan(t, h, token, plan.PlanHash)

	rec := doRequest(t, h, http.MethodGet, "/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String()+"/deployments", nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list deployments = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []model.Deployment `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, item := range resp.Items {
		if item.ID != deployment.ID {
			continue
		}
		if item.BuildID == nil || *item.BuildID != seeded.build.ID {
			t.Fatalf("build_id = %v, want %s", item.BuildID, seeded.build.ID)
		}
		if item.BuildCommit != seeded.build.CommitSHA || item.BuildRef != seeded.build.Ref {
			t.Fatalf("build = %q/%q, want %q/%q", item.BuildCommit, item.BuildRef, seeded.build.CommitSHA, seeded.build.Ref)
		}
		return
	}
	t.Fatalf("deployment %s not found in list", deployment.ID)
}

// TestSpecSecretMaskingAndMerge 校验 Secret 值只写不读，且 PATCH 不会清空已保存的值。
func TestSpecSecretMaskingAndMerge(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded := newM2Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()
	generated := generateSpec(t, h, token, spaceID, seeded.project.ID, map[string]any{})
	var spec appspec.AppSpec
	if err := json.Unmarshal(generated.Spec.AppSpecJSON, &spec); err != nil {
		t.Fatal(err)
	}
	spec.Secrets = []appspec.ManagedSecret{{
		Name:       spec.App.Name + "-secret",
		StringData: map[string]string{"DATABASE_PASSWORD": "s3cr3t"},
		MountPath:  "/etc/app-secret",
	}}
	spec.ConfigMaps = []appspec.ConfigMap{{
		Name:      spec.App.Name + "-config",
		Data:      map[string]string{"LOG_LEVEL": "debug"},
		MountPath: "/etc/app-config",
	}}
	patched := doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(), map[string]any{"app_spec": spec}, token)
	if patched.Code != http.StatusOK {
		t.Fatalf("patch = %d body=%s", patched.Code, patched.Body.String())
	}
	var patchResp struct {
		Spec model.DeploymentSpec `json:"spec"`
	}
	if err := json.Unmarshal(patched.Body.Bytes(), &patchResp); err != nil {
		t.Fatal(err)
	}
	var returned appspec.AppSpec
	if err := json.Unmarshal(patchResp.Spec.AppSpecJSON, &returned); err != nil {
		t.Fatal(err)
	}
	if len(returned.Secrets) != 1 || returned.Secrets[0].StringData["DATABASE_PASSWORD"] != appspec.MaskedSecretValue {
		t.Fatalf("响应中的 Secret 必须打码: %+v", returned.Secrets)
	}
	if returned.ConfigMaps[0].Data["LOG_LEVEL"] != "debug" {
		t.Fatalf("ConfigMap 应原样返回: %+v", returned.ConfigMaps)
	}
	stored := st.specs[generated.Spec.ID]
	var storedSpec appspec.AppSpec
	if err := json.Unmarshal(stored.AppSpecJSON, &storedSpec); err != nil {
		t.Fatal(err)
	}
	if storedSpec.Secrets[0].StringData["DATABASE_PASSWORD"] != "s3cr3t" {
		t.Fatalf("数据库必须保存真实值: %+v", storedSpec.Secrets)
	}

	// 用户把打码值原样回传（只改副本数）时，服务端必须保留旧密钥。
	returned.Replicas = 3
	again := doRequest(t, h, http.MethodPatch, "/api/v1/specs/"+generated.Spec.ID.String(), map[string]any{"app_spec": returned}, token)
	if again.Code != http.StatusOK {
		t.Fatalf("second patch = %d body=%s", again.Code, again.Body.String())
	}
	stored = st.specs[generated.Spec.ID]
	storedSpec = appspec.AppSpec{}
	if err := json.Unmarshal(stored.AppSpecJSON, &storedSpec); err != nil {
		t.Fatal(err)
	}
	if storedSpec.Secrets[0].StringData["DATABASE_PASSWORD"] != "s3cr3t" {
		t.Fatalf("回传打码值不能清空已保存的密钥: %+v", storedSpec.Secrets)
	}
	if storedSpec.Replicas != 3 {
		t.Fatalf("replicas = %d", storedSpec.Replicas)
	}
}
