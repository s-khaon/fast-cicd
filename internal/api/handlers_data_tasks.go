// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/deploy"
	"github.com/fast-cicd/fast-cicd/internal/kube"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	CodeDataTaskInProgress = "DATA_TASK_IN_PROGRESS"
	CodeRollbackNotAllowed = "ROLLBACK_NOT_ALLOWED"

	dataTaskTimeoutMin     = 30
	dataTaskTimeoutMax     = 3600
	dataTaskTimeoutDefault = 600
	dataTaskRecentRunLimit = 50
	dataTaskLogLimit       = 64 << 10
	dataTaskDetailLimit    = 4000
)

var (
	errDataTaskNoImage  = errors.New("项目尚无成功构建的镜像产物，无法执行数据任务")
	dataTaskSecretRegex = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
)

type dataTaskRequest struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	Environment     string `json:"environment"`
	Image           string `json:"image"`
	SecretName      string `json:"secret_name"`
	Command         string `json:"command"`
	RollbackCommand string `json:"rollback_command"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
}

func (s *Server) handleListDataTasks(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	tasks, err := s.store.ListDataTasks(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	runs, err := s.store.ListDataTaskRuns(r.Context(), sid, pid, nil, dataTaskRecentRunLimit)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	for i := range runs {
		runs[i].LogText = ""
	}
	envs, err := s.projectEnvironments(r.Context(), project)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	envNames := make([]string, 0, len(envs))
	for _, env := range envs {
		envNames = append(envNames, env.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":                   tasks,
		"recent_runs":             runs,
		"environments":            envNames,
		"max_timeout_seconds":     dataTaskTimeoutMax,
		"default_timeout_seconds": dataTaskTimeoutDefault,
	})
}

func (s *Server) handleCreateDataTask(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	var in dataTaskRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	normalized, msg, err := s.normalizeDataTaskRequest(r.Context(), project, in)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if msg != "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, msg)
		return
	}
	task, err := s.store.CreateDataTask(r.Context(), model.DataTask{
		ID:              uuid.New(),
		SpaceID:         sid,
		ProjectID:       pid,
		Name:            normalized.Name,
		Description:     normalized.Description,
		Environment:     normalized.Environment,
		Image:           normalized.Image,
		SecretName:      normalized.SecretName,
		Command:         normalized.Command,
		RollbackCommand: normalized.RollbackCommand,
		TimeoutSeconds:  normalized.TimeoutSeconds,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, CodeConflict, "项目内已存在同名数据任务")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "data_task.create", "data_task", task.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{"task": task})
}

func (s *Server) handleUpdateDataTask(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "数据任务不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	task, err := s.store.GetDataTask(r.Context(), sid, pid, tid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	var in dataTaskRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	normalized, msg, err := s.normalizeDataTaskRequest(r.Context(), project, in)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if msg != "" {
		writeError(w, r, http.StatusBadRequest, CodeValidation, msg)
		return
	}
	task.Name = normalized.Name
	task.Description = normalized.Description
	task.Environment = normalized.Environment
	task.Image = normalized.Image
	task.SecretName = normalized.SecretName
	task.Command = normalized.Command
	task.RollbackCommand = normalized.RollbackCommand
	task.TimeoutSeconds = normalized.TimeoutSeconds
	updated, err := s.store.UpdateDataTask(r.Context(), task)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, r, http.StatusConflict, CodeConflict, "项目内已存在同名数据任务")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "data_task.update", "data_task", updated.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"task": updated})
}

func (s *Server) handleDeleteDataTask(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "数据任务不存在")
	if !ok {
		return
	}
	if err := s.store.DeleteDataTask(r.Context(), sid, pid, tid); err != nil {
		if errors.Is(err, store.ErrDataTaskInProgress) {
			writeError(w, r, http.StatusConflict, CodeDataTaskInProgress, "该数据任务有进行中的执行，不能删除")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "data_task.delete", "data_task", tid.String(), "SUCCESS")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunDataTask(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "数据任务不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	task, err := s.store.GetDataTask(r.Context(), sid, pid, tid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	target, hasTarget, envName, err := s.resolveProjectTarget(r.Context(), project, task.Environment)
	if err != nil {
		s.writeEnvironmentAwareStoreError(w, r, err)
		return
	}
	if !hasTarget || target.ID == uuid.Nil {
		writeError(w, r, http.StatusUnprocessableEntity, model.ErrNoTarget, "项目尚未绑定 Kubernetes target，无法执行数据任务")
		return
	}
	image, err := s.resolveDataTaskImage(r.Context(), project, task.Image)
	if err != nil {
		if errors.Is(err, errDataTaskNoImage) {
			writeError(w, r, http.StatusConflict, CodeConflict, err.Error())
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	run := model.DataTaskRun{
		ID:             uuid.New(),
		SpaceID:        sid,
		ProjectID:      pid,
		TaskID:         task.ID,
		TaskName:       task.Name,
		Kind:           model.DataTaskKindForward,
		Environment:    envName,
		TargetID:       target.ID,
		Namespace:      target.Namespace,
		Image:          image,
		SecretName:     task.SecretName,
		Command:        task.Command,
		TimeoutSeconds: task.TimeoutSeconds,
		Status:         model.DataTaskRunQueued,
		RequestedBy:    currentActorID(r),
	}
	run.JobName = dataTaskJobName(run.ID)
	s.dispatchDataTaskRun(w, r, run, project, target)
}

func (s *Server) handleRollbackDataTaskRun(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "数据任务不存在")
	if !ok {
		return
	}
	rid, ok := pathUUID(w, r, "rid", "执行记录不存在")
	if !ok {
		return
	}
	project, err := s.store.GetProject(r.Context(), sid, pid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	task, err := s.store.GetDataTask(r.Context(), sid, pid, tid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	source, err := s.store.GetDataTaskRun(r.Context(), sid, pid, tid, rid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if strings.TrimSpace(task.RollbackCommand) == "" {
		writeError(w, r, http.StatusConflict, CodeRollbackNotAllowed, "该数据任务未配置回滚命令")
		return
	}
	if source.Kind != model.DataTaskKindForward {
		writeError(w, r, http.StatusConflict, CodeRollbackNotAllowed, "只有正向执行记录可以回滚")
		return
	}
	if source.Status != model.DataTaskRunSucceeded {
		writeError(w, r, http.StatusConflict, CodeRollbackNotAllowed, "仅成功的执行记录可以回滚")
		return
	}
	target, err := s.store.GetTarget(r.Context(), sid, source.TargetID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	timeout := task.TimeoutSeconds
	if timeout <= 0 {
		timeout = source.TimeoutSeconds
	}
	sourceID := source.ID
	run := model.DataTaskRun{
		ID:             uuid.New(),
		SpaceID:        sid,
		ProjectID:      pid,
		TaskID:         task.ID,
		TaskName:       task.Name,
		Kind:           model.DataTaskKindRollback,
		RollbackOf:     &sourceID,
		Environment:    source.Environment,
		TargetID:       source.TargetID,
		Namespace:      source.Namespace,
		Image:          source.Image,
		SecretName:     source.SecretName,
		Command:        task.RollbackCommand,
		TimeoutSeconds: timeout,
		Status:         model.DataTaskRunQueued,
		RequestedBy:    currentActorID(r),
	}
	run.JobName = dataTaskJobName(run.ID)
	s.dispatchDataTaskRun(w, r, run, project, target)
}

// dispatchDataTaskRun 持久化执行记录并按配置同步或异步执行。
func (s *Server) dispatchDataTaskRun(w http.ResponseWriter, r *http.Request, run model.DataTaskRun, project model.Project, target model.Target) {
	created, err := s.store.CreateDataTaskRun(r.Context(), run)
	if err != nil {
		if errors.Is(err, store.ErrDataTaskInProgress) {
			writeError(w, r, http.StatusConflict, CodeDataTaskInProgress, "该数据任务已有进行中的执行")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &created.SpaceID, "data_task.run.start", "data_task_run", created.ID.String(), "SUCCESS")
	actor := currentActorID(r)
	if s.deployAsync {
		go s.executeDataTaskRun(context.Background(), created, project, target, actor)
		writeJSON(w, http.StatusAccepted, map[string]any{"run": created})
		return
	}
	s.executeDataTaskRun(r.Context(), created, project, target, actor)
	if latest, err := s.store.GetDataTaskRun(r.Context(), created.SpaceID, created.ProjectID, created.TaskID, created.ID); err == nil {
		created = latest
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": created})
}

// executeDataTaskRun 在目标 namespace 执行一次性 Job，并记录结果与日志。
func (s *Server) executeDataTaskRun(ctx context.Context, run model.DataTaskRun, project model.Project, target model.Target, actor *uuid.UUID) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.log.Error("data task panic", "run_id", run.ID, "error", fmt.Sprint(recovered))
			finishCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _ = s.store.UpdateDataTaskRun(finishCtx, run.ID, model.DataTaskRunFailed,
				deploy.ErrApplyFailed, "数据任务执行异常终止", "", false, true)
			s.auditContext(finishCtx, actor, &run.SpaceID, "data_task.run.finish", "data_task_run", run.ID.String(), "FAILURE")
		}
	}()

	current, err := s.store.UpdateDataTaskRun(ctx, run.ID, model.DataTaskRunRunning, "", "", "", true, false)
	if err != nil {
		s.log.Error("start data task failed", "run_id", run.ID, "error", err)
		return
	}
	run = current
	timeout := time.Duration(run.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = dataTaskTimeoutDefault * time.Second
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()

	cluster, err := s.clusterForDeployment(runCtx, target)
	if err != nil {
		code, detail := dataTaskFailure(err)
		s.finishDataTaskRun(run, model.DataTaskRunFailed, code, detail, "", actor)
		return
	}
	pullSecret := ""
	if project.RegistryCredentialID != nil {
		registryAuth, regErr := s.dataTaskRegistryAuth(runCtx, project)
		if regErr != nil {
			code, detail := dataTaskFailure(regErr)
			s.finishDataTaskRun(run, model.DataTaskRunFailed, code, detail, "", actor)
			return
		}
		if err := cluster.EnsureImagePullSecret(runCtx, run.Namespace, imagePullSecretName, *registryAuth); err != nil {
			code, detail := dataTaskFailure(err)
			s.finishDataTaskRun(run, model.DataTaskRunFailed, code, detail, "", actor)
			return
		}
		pullSecret = imagePullSecretName
	}
	result, runErr := cluster.RunJob(runCtx, run.Namespace, deploy.JobInput{
		Name:             run.JobName,
		Image:            run.Image,
		Command:          run.Command,
		SecretName:       run.SecretName,
		ImagePullSecrets: pullSecret,
		Timeout:          timeout,
	})
	logs := truncateDataTaskText(result.Logs, dataTaskLogLimit)
	status := model.DataTaskRunSucceeded
	code, detail := "", ""
	if runErr != nil {
		code, detail = dataTaskFailure(runErr)
		status = model.DataTaskRunFailed
		if code == deploy.ErrJobTimeout {
			status = model.DataTaskRunTimedOut
		}
	} else {
		switch result.Status {
		case deploy.JobStatusFailed:
			status = model.DataTaskRunFailed
			code = deploy.ErrJobFailed
			detail = result.Message
			if detail == "" {
				detail = "任务执行失败"
			}
		case deploy.JobStatusTimedOut:
			status = model.DataTaskRunTimedOut
			code = deploy.ErrJobTimeout
			detail = result.Message
			if detail == "" {
				detail = "任务执行超时"
			}
		}
	}
	if status == model.DataTaskRunSucceeded {
		code, detail = "", ""
	}
	s.finishDataTaskRun(run, status, code, detail, logs, actor)
}

func (s *Server) finishDataTaskRun(run model.DataTaskRun, status, code, detail, logs string, actor *uuid.UUID) {
	finishCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	detail = truncateDataTaskText(detail, dataTaskDetailLimit)
	saved, err := s.store.UpdateDataTaskRun(finishCtx, run.ID, status, code, detail, logs, false, true)
	if err != nil {
		s.log.Error("finish data task failed", "run_id", run.ID, "error", err)
		return
	}
	result := "SUCCESS"
	if saved.Status != model.DataTaskRunSucceeded {
		result = "FAILURE"
	}
	s.auditContext(finishCtx, actor, &run.SpaceID, "data_task.run.finish", "data_task_run", run.ID.String(), result)
}

func (s *Server) handleGetDataTaskRun(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	pid, ok := pathUUID(w, r, "pid", "资源不存在")
	if !ok {
		return
	}
	tid, ok := pathUUID(w, r, "tid", "数据任务不存在")
	if !ok {
		return
	}
	rid, ok := pathUUID(w, r, "rid", "执行记录不存在")
	if !ok {
		return
	}
	run, err := s.store.GetDataTaskRun(r.Context(), sid, pid, tid, rid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

// normalizeDataTaskRequest 修剪并校验数据任务配置；msg 非空表示校验失败。
func (s *Server) normalizeDataTaskRequest(ctx context.Context, project model.Project, in dataTaskRequest) (dataTaskRequest, string, error) {
	out := dataTaskRequest{
		Name:            strings.TrimSpace(in.Name),
		Description:     strings.TrimSpace(in.Description),
		Environment:     strings.TrimSpace(in.Environment),
		Image:           strings.TrimSpace(in.Image),
		SecretName:      strings.TrimSpace(in.SecretName),
		Command:         strings.TrimSpace(in.Command),
		RollbackCommand: strings.TrimSpace(in.RollbackCommand),
		TimeoutSeconds:  in.TimeoutSeconds,
	}
	if out.Name == "" || utf8.RuneCountInString(out.Name) > 64 {
		return out, "任务名称必填且不超过 64 个字符", nil
	}
	if utf8.RuneCountInString(out.Description) > 2000 {
		return out, "任务描述不超过 2000 个字符", nil
	}
	if out.Command == "" || len(out.Command) > 4000 {
		return out, "执行命令必填且不超过 4000 字节", nil
	}
	if len(out.RollbackCommand) > 4000 {
		return out, "回滚命令不超过 4000 字节", nil
	}
	if len(out.Image) > 512 || strings.ContainsAny(out.Image, " \t\r\n") {
		return out, "镜像地址不超过 512 字节且不能包含空白字符", nil
	}
	if out.SecretName != "" {
		if len(out.SecretName) > 253 || !dataTaskSecretRegex.MatchString(out.SecretName) {
			return out, "secret_name 必须是不超过 253 字符的 Kubernetes DNS 子域名（小写字母、数字、- 和 .）", nil
		}
	}
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = dataTaskTimeoutDefault
	}
	if out.TimeoutSeconds < dataTaskTimeoutMin || out.TimeoutSeconds > dataTaskTimeoutMax {
		return out, fmt.Sprintf("超时时间必须在 %d 到 %d 秒之间", dataTaskTimeoutMin, dataTaskTimeoutMax), nil
	}
	if out.Environment != "" {
		envs, err := s.projectEnvironments(ctx, project)
		if err != nil {
			return out, "", err
		}
		found := false
		for _, env := range envs {
			if env.Name == out.Environment {
				found = true
				break
			}
		}
		if !found {
			return out, "environment 必须是项目已配置的环境之一", nil
		}
	}
	return out, "", nil
}

func (s *Server) resolveDataTaskImage(ctx context.Context, project model.Project, image string) (string, error) {
	if strings.TrimSpace(image) != "" {
		return strings.TrimSpace(image), nil
	}
	build, err := s.store.LatestSucceededBuild(ctx, project.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", errDataTaskNoImage
		}
		return "", err
	}
	artifacts, err := s.store.ListArtifactsByBuild(ctx, build.ID)
	if err != nil {
		return "", err
	}
	for _, artifact := range artifacts {
		digest := strings.TrimSpace(artifact.Digest)
		repo := strings.TrimRight(strings.TrimSpace(artifact.Repository), "/")
		if digest == "" || repo == "" {
			continue
		}
		registry := strings.TrimRight(strings.TrimSpace(artifact.Registry), "/")
		if registry != "" && !strings.HasPrefix(repo, registry+"/") {
			repo = registry + "/" + repo
		}
		return repo + "@" + digest, nil
	}
	return "", errDataTaskNoImage
}

func (s *Server) dataTaskRegistryAuth(ctx context.Context, project model.Project) (*deploy.RegistryAuth, error) {
	if project.RegistryCredentialID == nil {
		return nil, nil
	}
	_, raw, err := s.credentialPayload(ctx, project.SpaceID, *project.RegistryCredentialID, "registry_push", nil)
	if err != nil {
		return nil, err
	}
	reg, err := parseRegistryCredential(raw)
	if err != nil {
		return nil, deploy.NewError(deploy.ErrImagePullSecret, "镜像仓库凭证无效: "+err.Error())
	}
	return &deploy.RegistryAuth{Registry: reg.Registry, Username: reg.Username, Password: reg.Password}, nil
}

func dataTaskJobName(runID uuid.UUID) string {
	hex := strings.ReplaceAll(runID.String(), "-", "")
	if len(hex) > 12 {
		hex = hex[:12]
	}
	return "fc-data-" + hex
}

func dataTaskFailure(err error) (string, string) {
	var ke *kube.Error
	if errors.As(err, &ke) {
		detail := ke.Message
		if len(ke.Details) > 0 {
			detail += "：" + strings.Join(ke.Details, "; ")
		}
		return ke.Code, detail
	}
	var de *deploy.Error
	if errors.As(err, &de) {
		detail := de.Message
		if len(de.Details) > 0 {
			detail += "：" + strings.Join(de.Details, "; ")
		}
		return de.Code, detail
	}
	return deploy.ErrApplyFailed, err.Error()
}

func currentActorID(r *http.Request) *uuid.UUID {
	if user := userFrom(r.Context()); user != nil {
		id := user.ID
		return &id
	}
	return nil
}

func truncateDataTaskText(text string, max int) string {
	if len(text) <= max {
		return text
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "\n…（已截断）"
}
