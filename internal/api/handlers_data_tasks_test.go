// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// ---------- m1Store 内存实现（数据任务） ----------

func (m *m1Store) ListDataTasks(_ context.Context, spaceID, projectID uuid.UUID) ([]model.DataTask, error) {
	tasks := []model.DataTask{}
	for _, task := range m.dataTasks {
		if task.SpaceID != spaceID || task.ProjectID != projectID {
			continue
		}
		task.LastRun = m.latestDataTaskRun(task.ID)
		tasks = append(tasks, task)
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].CreatedAt.Equal(tasks[j].CreatedAt) {
			return tasks[i].ID.String() < tasks[j].ID.String()
		}
		return tasks[i].CreatedAt.Before(tasks[j].CreatedAt)
	})
	return tasks, nil
}

func (m *m1Store) latestDataTaskRun(taskID uuid.UUID) *model.DataTaskRun {
	var latest *model.DataTaskRun
	for _, run := range m.dataTaskRuns {
		if run.TaskID != taskID {
			continue
		}
		if latest == nil || run.CreatedAt.After(latest.CreatedAt) ||
			(run.CreatedAt.Equal(latest.CreatedAt) && run.ID.String() > latest.ID.String()) {
			runCopy := run
			runCopy.LogText = ""
			latest = &runCopy
		}
	}
	return latest
}

func (m *m1Store) GetDataTask(_ context.Context, spaceID, projectID, taskID uuid.UUID) (model.DataTask, error) {
	task, ok := m.dataTasks[taskID]
	if !ok || task.SpaceID != spaceID || task.ProjectID != projectID {
		return model.DataTask{}, store.ErrNotFound
	}
	task.LastRun = m.latestDataTaskRun(task.ID)
	return task, nil
}

func (m *m1Store) CreateDataTask(_ context.Context, task model.DataTask) (model.DataTask, error) {
	for _, existing := range m.dataTasks {
		if existing.ProjectID == task.ProjectID && existing.Name == task.Name {
			return model.DataTask{}, store.ErrConflict
		}
	}
	now := time.Unix(1000+int64(len(m.dataTasks)), 0).UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = task.CreatedAt
	m.dataTasks[task.ID] = task
	return task, nil
}

func (m *m1Store) UpdateDataTask(_ context.Context, task model.DataTask) (model.DataTask, error) {
	existing, ok := m.dataTasks[task.ID]
	if !ok || existing.SpaceID != task.SpaceID || existing.ProjectID != task.ProjectID {
		return model.DataTask{}, store.ErrNotFound
	}
	for _, other := range m.dataTasks {
		if other.ID != task.ID && other.ProjectID == task.ProjectID && other.Name == task.Name {
			return model.DataTask{}, store.ErrConflict
		}
	}
	task.CreatedAt = existing.CreatedAt
	task.UpdatedAt = existing.UpdatedAt.Add(time.Second)
	m.dataTasks[task.ID] = task
	return task, nil
}

func (m *m1Store) DeleteDataTask(_ context.Context, spaceID, projectID, taskID uuid.UUID) error {
	task, ok := m.dataTasks[taskID]
	if !ok || task.SpaceID != spaceID || task.ProjectID != projectID {
		return store.ErrNotFound
	}
	for _, run := range m.dataTaskRuns {
		if run.TaskID == taskID && (run.Status == model.DataTaskRunQueued || run.Status == model.DataTaskRunRunning) {
			return store.ErrDataTaskInProgress
		}
	}
	delete(m.dataTasks, taskID)
	for id, run := range m.dataTaskRuns {
		if run.TaskID == taskID {
			delete(m.dataTaskRuns, id)
		}
	}
	return nil
}

func (m *m1Store) ListDataTaskRuns(_ context.Context, spaceID, projectID uuid.UUID, taskID *uuid.UUID, limit int) ([]model.DataTaskRun, error) {
	runs := []model.DataTaskRun{}
	for _, run := range m.dataTaskRuns {
		if run.SpaceID != spaceID || run.ProjectID != projectID {
			continue
		}
		if taskID != nil && run.TaskID != *taskID {
			continue
		}
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].CreatedAt.Equal(runs[j].CreatedAt) {
			return runs[i].ID.String() > runs[j].ID.String()
		}
		return runs[i].CreatedAt.After(runs[j].CreatedAt)
	})
	if limit > 0 && len(runs) > limit {
		runs = runs[:limit]
	}
	return runs, nil
}

func (m *m1Store) GetDataTaskRun(_ context.Context, spaceID, projectID, taskID, runID uuid.UUID) (model.DataTaskRun, error) {
	run, ok := m.dataTaskRuns[runID]
	if !ok || run.SpaceID != spaceID || run.ProjectID != projectID || run.TaskID != taskID {
		return model.DataTaskRun{}, store.ErrNotFound
	}
	return run, nil
}

func (m *m1Store) CreateDataTaskRun(_ context.Context, run model.DataTaskRun) (model.DataTaskRun, error) {
	for _, existing := range m.dataTaskRuns {
		if existing.TaskID == run.TaskID && (existing.Status == model.DataTaskRunQueued || existing.Status == model.DataTaskRunRunning) {
			return model.DataTaskRun{}, store.ErrDataTaskInProgress
		}
	}
	run.CreatedAt = time.Unix(2000+int64(len(m.dataTaskRuns)), 0).UTC()
	run.UpdatedAt = run.CreatedAt
	m.dataTaskRuns[run.ID] = run
	return run, nil
}

func (m *m1Store) UpdateDataTaskRun(_ context.Context, runID uuid.UUID, status, errorCode, errorDetail, logText string, started, finished bool) (model.DataTaskRun, error) {
	run, ok := m.dataTaskRuns[runID]
	if !ok {
		return model.DataTaskRun{}, store.ErrNotFound
	}
	run.Status = status
	run.ErrorCode = errorCode
	run.ErrorDetail = errorDetail
	run.LogText = logText
	if started && run.StartedAt == nil {
		now := run.CreatedAt.Add(time.Second)
		run.StartedAt = &now
	}
	if finished {
		now := run.CreatedAt.Add(2 * time.Second)
		run.FinishedAt = &now
	}
	run.UpdatedAt = run.CreatedAt.Add(3 * time.Second)
	m.dataTaskRuns[runID] = run
	return run, nil
}

// ---------- 测试辅助 ----------

type dataTaskListResponse struct {
	Items        []model.DataTask    `json:"items"`
	RecentRuns   []model.DataTaskRun `json:"recent_runs"`
	Environments []string            `json:"environments"`
}

func decodeDataTaskResp(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
}

func dataTaskBaseURL(spaceID, projectID uuid.UUID) string {
	return fmt.Sprintf("/api/v1/spaces/%s/projects/%s/data-tasks", spaceID, projectID)
}

func createDataTaskAPI(t *testing.T, h http.Handler, token, base string, body map[string]any) model.DataTask {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, base, body, token)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create data task = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Task model.DataTask `json:"task"`
	}
	decodeDataTaskResp(t, rec, &out)
	return out.Task
}

func runDataTaskAPI(t *testing.T, h http.Handler, token, base string, taskID uuid.UUID) (int, model.DataTaskRun, string) {
	t.Helper()
	rec := doRequest(t, h, http.MethodPost, base+"/"+taskID.String()+"/run", map[string]any{}, token)
	var out struct {
		Run model.DataTaskRun `json:"run"`
	}
	if rec.Code == http.StatusOK || rec.Code == http.StatusAccepted {
		decodeDataTaskResp(t, rec, &out)
		return rec.Code, out.Run, rec.Body.String()
	}
	return rec.Code, model.DataTaskRun{}, rec.Body.String()
}

func hasAuditAction(events []model.AuditEvent, action, result string) bool {
	for _, event := range events {
		if event.Action == action && (result == "" || event.Result == result) {
			return true
		}
	}
	return false
}

// ---------- 测试用例 ----------

func TestDataTaskCRUDAndValidation(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()
	base := dataTaskBaseURL(spaceID, seeded.project.ID)

	rec := doRequest(t, h, http.MethodGet, base, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d body=%s", rec.Code, rec.Body.String())
	}
	var list dataTaskListResponse
	decodeDataTaskResp(t, rec, &list)
	if len(list.Items) != 0 || len(list.RecentRuns) != 0 {
		t.Fatalf("expected empty list, got items=%d runs=%d", len(list.Items), len(list.RecentRuns))
	}
	if len(list.Environments) != 1 || list.Environments[0] != "default" {
		t.Fatalf("environments = %v, want [default]", list.Environments)
	}

	invalidCases := []map[string]any{
		{"name": "", "command": "echo hi"},
		{"name": strings.Repeat("a", 65), "command": "echo hi"},
		{"name": "bad-cmd", "command": "  "},
		{"name": "bad-env", "command": "echo hi", "environment": "prod"},
		{"name": "bad-timeout", "command": "echo hi", "timeout_seconds": 10},
		{"name": "bad-secret", "command": "echo hi", "secret_name": "Bad_Secret"},
		{"name": "bad-image", "command": "echo hi", "image": "harbor.example.com/team/web:tag extra"},
	}
	for _, body := range invalidCases {
		rec := doRequest(t, h, http.MethodPost, base, body, token)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid body %v => %d body=%s", body, rec.Code, rec.Body.String())
		}
		var resp errorEnvelope
		decodeDataTaskResp(t, rec, &resp)
		if resp.Error.Code != CodeValidation {
			t.Fatalf("code = %q, want %q", resp.Error.Code, CodeValidation)
		}
	}

	task := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":             "migrate",
		"description":      "数据库迁移",
		"command":          "npm run migrate",
		"rollback_command": "npm run migrate:down",
		"secret_name":      "db-secret",
	})
	if task.TimeoutSeconds != dataTaskTimeoutDefault {
		t.Fatalf("timeout = %d, want %d", task.TimeoutSeconds, dataTaskTimeoutDefault)
	}
	if task.Image != "" || task.Environment != "" {
		t.Fatalf("unexpected defaults: image=%q env=%q", task.Image, task.Environment)
	}

	rec = doRequest(t, h, http.MethodPost, base, map[string]any{"name": "migrate", "command": "echo dup"}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate name = %d body=%s", rec.Code, rec.Body.String())
	}

	rec = doRequest(t, h, http.MethodPatch, base+"/"+task.ID.String(), map[string]any{
		"name":             "migrate-v2",
		"description":      "updated",
		"environment":      "default",
		"image":            "harbor.example.com/team/web:custom",
		"command":          "npm run migrate:prod",
		"rollback_command": "npm run migrate:undo",
		"timeout_seconds":  120,
	}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch = %d body=%s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Task model.DataTask `json:"task"`
	}
	decodeDataTaskResp(t, rec, &updated)
	if updated.Task.Name != "migrate-v2" || updated.Task.Environment != "default" ||
		updated.Task.TimeoutSeconds != 120 || updated.Task.Command != "npm run migrate:prod" {
		t.Fatalf("unexpected updated task: %+v", updated.Task)
	}

	if !hasAuditAction(st.auditEvents, "data_task.create", "SUCCESS") || !hasAuditAction(st.auditEvents, "data_task.update", "SUCCESS") {
		t.Fatalf("missing audit events: %+v", st.auditEvents)
	}

	rec = doRequest(t, h, http.MethodGet, base, nil, token)
	decodeDataTaskResp(t, rec, &list)
	if len(list.Items) != 1 || list.Items[0].Name != "migrate-v2" {
		t.Fatalf("list after create = %+v", list.Items)
	}

	rec = doRequest(t, h, http.MethodDelete, base+"/"+task.ID.String(), map[string]any{}, token)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPatch, base+"/"+task.ID.String(), map[string]any{"name": "x", "command": "echo x"}, token)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("patch deleted = %d body=%s", rec.Code, rec.Body.String())
	}
	if !hasAuditAction(st.auditEvents, "data_task.delete", "SUCCESS") {
		t.Fatalf("missing delete audit: %+v", st.auditEvents)
	}
}

func TestDataTaskRunUsesLatestBuildImageAndLogs(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()
	base := dataTaskBaseURL(spaceID, seeded.project.ID)

	task := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":        "seed-data",
		"command":     "echo hi",
		"secret_name": "db-secret",
	})
	code, run, body := runDataTaskAPI(t, h, token, base, task.ID)
	if code != http.StatusOK {
		t.Fatalf("run = %d body=%s", code, body)
	}
	wantImage := "harbor.example.com/team/web@sha256:" + strings.Repeat("a", 64)
	if run.Status != model.DataTaskRunSucceeded {
		t.Fatalf("status = %s, want SUCCEEDED", run.Status)
	}
	if run.Image != wantImage {
		t.Fatalf("image = %q, want %q", run.Image, wantImage)
	}
	if !strings.HasPrefix(run.JobName, "fc-data-") || len(run.JobName) != len("fc-data-")+12 {
		t.Fatalf("job_name = %q", run.JobName)
	}
	if run.Namespace != "app-a" || run.Kind != model.DataTaskKindForward || run.ErrorCode != "" {
		t.Fatalf("unexpected run: %+v", run)
	}
	if run.LogText != fake.LogsText {
		t.Fatalf("log_text = %q, want %q", run.LogText, fake.LogsText)
	}
	if run.StartedAt == nil || run.FinishedAt == nil {
		t.Fatalf("expected started/finished timestamps: %+v", run)
	}
	if len(fake.JobCalls) != 1 {
		t.Fatalf("job calls = %d, want 1", len(fake.JobCalls))
	}
	call := fake.JobCalls[0]
	if call.Name != run.JobName || call.Image != wantImage || call.Command != "echo hi" ||
		call.SecretName != "db-secret" || call.ImagePullSecrets != imagePullSecretName ||
		call.Timeout != time.Duration(dataTaskTimeoutDefault)*time.Second {
		t.Fatalf("unexpected job input: %+v", call)
	}
	if !fake.SecretEnsured {
		t.Fatalf("expected image pull secret ensured")
	}

	rec := doRequest(t, h, http.MethodGet, base+"/"+task.ID.String()+"/runs/"+run.ID.String(), nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("get run = %d body=%s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Run model.DataTaskRun `json:"run"`
	}
	decodeDataTaskResp(t, rec, &detail)
	if detail.Run.LogText != fake.LogsText {
		t.Fatalf("detail log = %q", detail.Run.LogText)
	}

	rec = doRequest(t, h, http.MethodGet, base, nil, token)
	var list dataTaskListResponse
	decodeDataTaskResp(t, rec, &list)
	if len(list.Items) != 1 || list.Items[0].LastRun == nil || list.Items[0].LastRun.Status != model.DataTaskRunSucceeded {
		t.Fatalf("list last_run = %+v", list.Items)
	}
	if len(list.RecentRuns) != 1 || list.RecentRuns[0].LogText != "" {
		t.Fatalf("recent runs should omit logs: %+v", list.RecentRuns)
	}
	if !hasAuditAction(st.auditEvents, "data_task.run.start", "SUCCESS") || !hasAuditAction(st.auditEvents, "data_task.run.finish", "SUCCESS") {
		t.Fatalf("missing run audit events: %+v", st.auditEvents)
	}
}

func TestDataTaskRunFailures(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()
	base := dataTaskBaseURL(spaceID, seeded.project.ID)
	task := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":            "import",
		"image":           "harbor.example.com/team/web:custom",
		"command":         "exit 1",
		"timeout_seconds": 60,
	})

	fake.JobResult = deploy.JobResult{Status: deploy.JobStatusFailed, Message: "exit code 1", Logs: "boom\n"}
	code, run, body := runDataTaskAPI(t, h, token, base, task.ID)
	if code != http.StatusOK {
		t.Fatalf("run failed job = %d body=%s", code, body)
	}
	if run.Status != model.DataTaskRunFailed || run.ErrorCode != deploy.ErrJobFailed || run.ErrorDetail != "exit code 1" {
		t.Fatalf("unexpected failed run: %+v", run)
	}
	if run.LogText != "boom\n" {
		t.Fatalf("log = %q", run.LogText)
	}

	fake.JobResult = deploy.JobResult{}
	fake.JobErr = deploy.NewError(deploy.ErrRBACDenied, "无权创建 Job")
	code, run, body = runDataTaskAPI(t, h, token, base, task.ID)
	if code != http.StatusOK || run.Status != model.DataTaskRunFailed || run.ErrorCode != deploy.ErrRBACDenied {
		t.Fatalf("rbac run = %d run=%+v body=%s", code, run, body)
	}
	if !strings.Contains(run.ErrorDetail, "无权创建 Job") {
		t.Fatalf("detail = %q", run.ErrorDetail)
	}

	fake.JobErr = deploy.NewError(deploy.ErrJobTimeout, "任务执行超时")
	code, run, body = runDataTaskAPI(t, h, token, base, task.ID)
	if code != http.StatusOK || run.Status != model.DataTaskRunTimedOut || run.ErrorCode != deploy.ErrJobTimeout {
		t.Fatalf("timeout run = %d run=%+v body=%s", code, run, body)
	}
	fake.JobErr = nil

	if !hasAuditAction(st.auditEvents, "data_task.run.finish", "FAILURE") {
		t.Fatalf("missing failure finish audit: %+v", st.auditEvents)
	}
}

func TestDataTaskRollback(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, fake := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()
	base := dataTaskBaseURL(spaceID, seeded.project.ID)

	task := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":             "migrate",
		"environment":      "default",
		"image":            "harbor.example.com/team/web:custom",
		"command":          "npm run migrate",
		"rollback_command": "npm run migrate:down",
	})
	_, source, body := runDataTaskAPI(t, h, token, base, task.ID)
	if source.Status != model.DataTaskRunSucceeded {
		t.Fatalf("source run = %+v body=%s", source, body)
	}
	if source.Environment != "default" {
		t.Fatalf("source env = %q, want default", source.Environment)
	}

	rollbackURL := base + "/" + task.ID.String() + "/runs/" + source.ID.String() + "/rollback"
	rec := doRequest(t, h, http.MethodPost, rollbackURL, map[string]any{}, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Run model.DataTaskRun `json:"run"`
	}
	decodeDataTaskResp(t, rec, &out)
	rollback := out.Run
	if rollback.Kind != model.DataTaskKindRollback || rollback.Status != model.DataTaskRunSucceeded {
		t.Fatalf("unexpected rollback run: %+v", rollback)
	}
	if rollback.RollbackOf == nil || *rollback.RollbackOf != source.ID {
		t.Fatalf("rollback_of = %v, want %s", rollback.RollbackOf, source.ID)
	}
	if rollback.Command != "npm run migrate:down" || rollback.Image != source.Image ||
		rollback.Namespace != source.Namespace || rollback.Environment != source.Environment {
		t.Fatalf("rollback should reuse source target/image/env: %+v", rollback)
	}
	if len(fake.JobCalls) != 2 || fake.JobCalls[1].Command != "npm run migrate:down" {
		t.Fatalf("job calls = %+v", fake.JobCalls)
	}

	// 回滚记录本身不能再回滚。
	rec = doRequest(t, h, http.MethodPost, base+"/"+task.ID.String()+"/runs/"+rollback.ID.String()+"/rollback", map[string]any{}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("rollback of rollback = %d body=%s", rec.Code, rec.Body.String())
	}
	var conflict errorEnvelope
	decodeDataTaskResp(t, rec, &conflict)
	if conflict.Error.Code != CodeRollbackNotAllowed {
		t.Fatalf("code = %q, want %q", conflict.Error.Code, CodeRollbackNotAllowed)
	}

	// 未配置回滚命令的任务不可回滚。
	noRollback := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":    "no-rollback",
		"image":   "harbor.example.com/team/web:custom",
		"command": "echo ok",
	})
	_, noRollbackRun, _ := runDataTaskAPI(t, h, token, base, noRollback.ID)
	rec = doRequest(t, h, http.MethodPost, base+"/"+noRollback.ID.String()+"/runs/"+noRollbackRun.ID.String()+"/rollback", map[string]any{}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("rollback without command = %d body=%s", rec.Code, rec.Body.String())
	}

	// 失败的正向执行不可回滚。
	fake.JobResult = deploy.JobResult{Status: deploy.JobStatusFailed, Message: "boom"}
	failedTask := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":             "failed-task",
		"image":            "harbor.example.com/team/web:custom",
		"command":          "exit 1",
		"rollback_command": "echo back",
	})
	_, failedRun, _ := runDataTaskAPI(t, h, token, base, failedTask.ID)
	fake.JobResult = deploy.JobResult{}
	rec = doRequest(t, h, http.MethodPost, base+"/"+failedTask.ID.String()+"/runs/"+failedRun.ID.String()+"/rollback", map[string]any{}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("rollback failed run = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDataTaskActiveRunConflict(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()
	base := dataTaskBaseURL(spaceID, seeded.project.ID)
	task := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":    "long-task",
		"image":   "harbor.example.com/team/web:custom",
		"command": "sleep 100",
	})

	activeID := uuid.New()
	st.dataTaskRuns[activeID] = model.DataTaskRun{
		ID: activeID, SpaceID: spaceID, ProjectID: seeded.project.ID, TaskID: task.ID,
		Kind: model.DataTaskKindForward, Status: model.DataTaskRunRunning,
		CreatedAt: time.Unix(5000, 0).UTC(),
	}

	rec := doRequest(t, h, http.MethodPost, base+"/"+task.ID.String()+"/run", map[string]any{}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("run while active = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp errorEnvelope
	decodeDataTaskResp(t, rec, &resp)
	if resp.Error.Code != CodeDataTaskInProgress {
		t.Fatalf("code = %q, want %q", resp.Error.Code, CodeDataTaskInProgress)
	}

	rec = doRequest(t, h, http.MethodDelete, base+"/"+task.ID.String(), map[string]any{}, token)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete while active = %d body=%s", rec.Code, rec.Body.String())
	}

	if _, err := st.UpdateDataTaskRun(context.Background(), activeID, model.DataTaskRunSucceeded, "", "", "", false, true); err != nil {
		t.Fatal(err)
	}
	rec = doRequest(t, h, http.MethodDelete, base+"/"+task.ID.String(), map[string]any{}, token)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete after finish = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDataTaskPermissions(t *testing.T) {
	st := newM2Store()
	srv, token, spaceID, seeded, _ := newM3Server(t, st, map[string]string{"Dockerfile": "FROM node:20\n"})
	h := srv.Handler()
	base := dataTaskBaseURL(spaceID, seeded.project.ID)
	_, viewerToken := addFakeMember(t, srv, st.fakeStore, spaceID, "viewer@example.com", model.RoleViewer)
	_, memberToken := addFakeMember(t, srv, st.fakeStore, spaceID, "member@example.com", model.RoleMember)

	rec := doRequest(t, h, http.MethodGet, base, nil, viewerToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer list = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, base, map[string]any{"name": "t", "command": "echo t"}, viewerToken)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, base, map[string]any{"name": "t", "command": "echo t"}, memberToken)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member create = %d body=%s", rec.Code, rec.Body.String())
	}

	task := createDataTaskAPI(t, h, token, base, map[string]any{
		"name":    "perm-task",
		"image":   "harbor.example.com/team/web:custom",
		"command": "echo ok",
	})
	rec = doRequest(t, h, http.MethodPost, base+"/"+task.ID.String()+"/run", map[string]any{}, viewerToken)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer run = %d body=%s", rec.Code, rec.Body.String())
	}
	rec = doRequest(t, h, http.MethodPost, base+"/"+task.ID.String()+"/run", map[string]any{}, memberToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("member run = %d body=%s", rec.Code, rec.Body.String())
	}
}
