// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

func (m *m2Store) ListDeployWindowProjects(_ context.Context) ([]model.Project, error) {
	out := []model.Project{}
	for _, p := range m.projects {
		if p.DeployWindowEnabled {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *m2Store) ClaimDeployWindowRun(_ context.Context, projectID uuid.UUID, windowStart time.Time) (bool, error) {
	p, ok := m.projects[projectID]
	if !ok {
		return false, store.ErrNotFound
	}
	if p.DeployWindowLastRun != nil && !p.DeployWindowLastRun.Before(windowStart) {
		return false, nil
	}
	now := time.Now()
	p.DeployWindowLastRun = &now
	m.projects[projectID] = p
	return true, nil
}

func TestDeployWindowStartAt(t *testing.T) {
	// 显式使用 UTC，避免测试机器本地时区影响判断。
	base := model.Project{DeployWindowEnabled: true, DeployWindowStart: "02:00", DeployWindowEnd: "05:00", DeployWindowTZ: "UTC"}
	utc, err := time.LoadLocation("UTC")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 12, day, hour, minute, 0, 0, utc)
	}
	cases := []struct {
		name    string
		project model.Project
		now     time.Time
		ok      bool
	}{
		{name: "窗口内命中", project: base, now: at(22, 3, 0), ok: true},
		{name: "窗口前不命中", project: base, now: at(22, 1, 59), ok: false},
		{name: "窗口后不命中", project: base, now: at(22, 5, 1), ok: false},
		{name: "开关关闭不命中", project: model.Project{DeployWindowEnabled: false, DeployWindowStart: "02:00", DeployWindowEnd: "05:00", DeployWindowTZ: "UTC"}, now: at(22, 3, 0), ok: false},
		{name: "跨午夜当晚命中", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "22:00", DeployWindowEnd: "02:00", DeployWindowTZ: "UTC"}, now: at(22, 23, 0), ok: true},
		{name: "跨午夜次日凌晨命中", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "22:00", DeployWindowEnd: "02:00", DeployWindowTZ: "UTC"}, now: at(23, 1, 0), ok: true},
		{name: "跨午夜开始前不命中", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "22:00", DeployWindowEnd: "02:00", DeployWindowTZ: "UTC"}, now: at(22, 21, 0), ok: false},
		{name: "星期匹配命中", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "02:00", DeployWindowEnd: "05:00", DeployWindowDays: "2", DeployWindowTZ: "UTC"}, now: at(22, 3, 0), ok: true},
		{name: "星期不匹配", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "02:00", DeployWindowEnd: "05:00", DeployWindowDays: "1,3", DeployWindowTZ: "UTC"}, now: at(22, 3, 0), ok: false},
		{name: "跨午夜按开始日判断星期", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "22:00", DeployWindowEnd: "02:00", DeployWindowDays: "2", DeployWindowTZ: "UTC"}, now: at(23, 1, 0), ok: true},
		{name: "时区不命中", project: model.Project{DeployWindowEnabled: true, DeployWindowStart: "02:00", DeployWindowEnd: "05:00", DeployWindowTZ: "Asia/Tokyo"}, now: at(22, 3, 0), ok: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := deployWindowStartAt(tc.project, tc.now)
			if ok != tc.ok {
				t.Fatalf("deployWindowStartAt = %v, want %v", ok, tc.ok)
			}
		})
	}

	// 命中时返回的窗口开始时刻用于 last_run 去重判断。
	start, ok := deployWindowStartAt(base, at(22, 3, 0))
	if !ok || start.In(utc).Hour() != 2 || start.In(utc).Day() != 22 {
		t.Fatalf("window start = %v", start)
	}
	cross := model.Project{DeployWindowEnabled: true, DeployWindowStart: "22:00", DeployWindowEnd: "02:00", DeployWindowTZ: "UTC"}
	start, ok = deployWindowStartAt(cross, at(23, 1, 0))
	if !ok || start.In(utc).Day() != 22 || start.In(utc).Hour() != 22 {
		t.Fatalf("cross-midnight window start = %v", start)
	}
}

func TestNormalizeDeployWindowDays(t *testing.T) {
	if got, err := normalizeDeployWindowDays(""); err != nil || got != "" {
		t.Fatalf("empty days = %q err=%v", got, err)
	}
	if got, err := normalizeDeployWindowDays("2, 1,1"); err != nil || got != "1,2" {
		t.Fatalf("normalized = %q err=%v", got, err)
	}
	if _, err := normalizeDeployWindowDays("8"); err == nil {
		t.Fatal("day 8 must be rejected")
	}
	if _, err := normalizeDeployWindowDays("x"); err == nil {
		t.Fatal("non-numeric day must be rejected")
	}
}

func TestUpdateProjectDeployWindowValidation(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()

	patch := func(body map[string]any) (int, []byte) {
		rec := doRequest(t, h, http.MethodPatch,
			"/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String(), body, token)
		return rec.Code, rec.Body.Bytes()
	}

	// 非法配置必须被拒绝。
	bad := []map[string]any{
		{"deploy_window_enabled": true, "deploy_window_start": "25:00", "deploy_window_end": "10:00"},
		{"deploy_window_enabled": true, "deploy_window_start": "02:60", "deploy_window_end": "10:00"},
		{"deploy_window_enabled": true, "deploy_window_start": "0200", "deploy_window_end": "10:00"},
		{"deploy_window_enabled": true, "deploy_window_start": "02:00", "deploy_window_end": "02:00"},
		{"deploy_window_enabled": true, "deploy_window_start": "02:00", "deploy_window_end": "05:00", "deploy_window_days": "8"},
		{"deploy_window_enabled": true, "deploy_window_start": "02:00", "deploy_window_end": "05:00", "deploy_window_days": "x"},
		{"deploy_window_enabled": true, "deploy_window_start": "02:00", "deploy_window_end": "05:00", "deploy_window_tz": "Not/AZone"},
		{"deploy_window_enabled": true},
	}
	for _, body := range bad {
		if code, _ := patch(body); code != http.StatusBadRequest {
			t.Fatalf("invalid window %v = %d, want 400", body, code)
		}
	}

	// 合法配置：非补零时间归一化、星期去重排序、时区保留。
	code, raw := patch(map[string]any{
		"deploy_window_enabled": true,
		"deploy_window_start":   "1:00",
		"deploy_window_end":     "23:00",
		"deploy_window_days":    "2,1,1",
		"deploy_window_tz":      "Asia/Shanghai",
	})
	if code != http.StatusOK {
		t.Fatalf("valid window = %d body=%s", code, raw)
	}
	var updated struct {
		Project model.Project `json:"project"`
	}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatal(err)
	}
	if !updated.Project.DeployWindowEnabled || updated.Project.DeployWindowStart != "01:00" || updated.Project.DeployWindowEnd != "23:00" {
		t.Fatalf("project window = %+v", updated.Project)
	}
	if updated.Project.DeployWindowDays != "1,2" || updated.Project.DeployWindowTZ != "Asia/Shanghai" {
		t.Fatalf("days/tz = %q / %q", updated.Project.DeployWindowDays, updated.Project.DeployWindowTZ)
	}

	// 关闭开关时允许清空星期等字段。
	code, raw = patch(map[string]any{"deploy_window_enabled": false, "deploy_window_days": ""})
	if code != http.StatusOK {
		t.Fatalf("disable window = %d body=%s", code, raw)
	}
	if err := json.Unmarshal(raw, &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Project.DeployWindowEnabled || updated.Project.DeployWindowDays != "" {
		t.Fatalf("disabled window = %+v", updated.Project)
	}
}

func TestDeployWindowSchedulerDeploysLatestBuild(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{
		"Dockerfile": "FROM node:20\nEXPOSE 3000\n",
	})
	h := srv.Handler()

	// 构建成功但未开自动发布：只有定时窗口应当发布它。
	digest := "sha256:" + strings.Repeat("e", 64)
	build := seedQueuedBuild(st, seeded, "main")
	reportBuildResult(t, h, build, model.BuildSucceeded, digest)
	if len(st.deployments) != 0 {
		t.Fatalf("no deploy expected before window enabled")
	}

	// 启用覆盖「测试固定时钟」的窗口：newM1Server 把 srv.now 固定在 Unix(1000)，
	// 窗口按该时刻 ±分钟动态构造，避免测试运行在窗口边界外。
	fixed := srv.now()
	windowBody := map[string]any{
		"deploy_window_enabled": true,
		"deploy_window_start":   fixed.Add(-time.Minute).Format("15:04"),
		"deploy_window_end":     fixed.Add(2 * time.Minute).Format("15:04"),
	}
	rec := doRequest(t, h, http.MethodPatch,
		"/api/v1/spaces/"+spaceID.String()+"/projects/"+seeded.project.ID.String(), windowBody, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable window = %d body=%s", rec.Code, rec.Body.String())
	}

	// 一轮调度后自动发布最近成功构建。
	srv.runDeployWindowCycle(context.Background(), st)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(st.deployments) == 1 {
			var item model.Deployment
			for _, d := range st.deployments {
				item = d
			}
			if item.Status == model.DeploySucceeded {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(st.deployments) != 1 {
		t.Fatalf("window deploy expected, deployments=%d", len(st.deployments))
	}
	var deployment model.Deployment
	for _, item := range st.deployments {
		deployment = item
	}
	if deployment.Status != model.DeploySucceeded || deployment.ImageDigest != digest {
		t.Fatalf("deployment = %+v", deployment)
	}
	if deployment.TriggerBuildID == nil || *deployment.TriggerBuildID != build.ID {
		t.Fatalf("trigger build = %v", deployment.TriggerBuildID)
	}
	if len(st.autoDeploys) != 1 {
		t.Fatalf("attempts=%d", len(st.autoDeploys))
	}
	for _, attempt := range st.autoDeploys {
		// attempt 的 Reason 在收尾时被覆写为结果；触发来源记录在部署事件（下方 noteSeen 断言）。
		if attempt.Status != model.AutoDeploySucceeded {
			t.Fatalf("attempt = %+v", attempt)
		}
	}
	var noteSeen bool
	for _, events := range st.deploymentEvents {
		for _, event := range events {
			if strings.Contains(event.Message, "定时发布窗口触发") {
				noteSeen = true
			}
		}
	}
	if !noteSeen {
		t.Fatalf("deployment event should record scheduled trigger note")
	}

	// 触发权已被抢占：同一窗口内重复调度不再发布。
	srv.runDeployWindowCycle(context.Background(), st)
	time.Sleep(300 * time.Millisecond)
	if len(st.deployments) != 1 || len(st.autoDeploys) != 1 {
		t.Fatalf("window must deploy once per window: deployments=%d attempts=%d", len(st.deployments), len(st.autoDeploys))
	}
}

func TestScheduledDeploySkipsRunningDigest(t *testing.T) {
	st := newM2Store()
	srv, _, _, seeded, _ := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()

	digest := "sha256:" + strings.Repeat("f", 64)
	build := seedQueuedBuild(st, seeded, "main")
	reportBuildResult(t, h, build, model.BuildSucceeded, digest)

	// 手动部署同一 digest 成功后，窗口调度不应重复发布。
	deployed := model.Deployment{
		ID: uuid.New(), SpaceID: seeded.project.SpaceID, ProjectID: seeded.project.ID,
		Status: model.DeploySucceeded, ImageDigest: digest, Namespace: "demo", AppName: seeded.project.AppName,
	}
	st.deployments[deployed.ID] = deployed

	project, err := st.GetProject(context.Background(), seeded.project.SpaceID, seeded.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.runScheduledDeploy(context.Background(), project, time.Now().Add(-time.Minute))
	if len(st.autoDeploys) != 0 || len(st.deployments) != 1 {
		t.Fatalf("already running digest must be skipped: attempts=%d deployments=%d", len(st.autoDeploys), len(st.deployments))
	}
}
