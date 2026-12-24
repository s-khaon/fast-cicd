// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

// deployWindowStore 由 PostgreSQL 实现；内存 fake 跳过定时发布调度。
type deployWindowStore interface {
	ListDeployWindowProjects(ctx context.Context) ([]model.Project, error)
	ClaimDeployWindowRun(ctx context.Context, projectID uuid.UUID, windowStart time.Time) (bool, error)
}

// StartDeployWindowScheduler 每分钟扫描启用定时发布窗口的项目，
// 窗口内自动发布最近一次成功构建的镜像；多副本靠 Claim 条件更新保证同一窗口只触发一次。
func (s *Server) StartDeployWindowScheduler(ctx context.Context) {
	store, ok := s.store.(deployWindowStore)
	if !ok {
		return
	}
	go func() {
		s.runDeployWindowCycle(ctx, store)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runDeployWindowCycle(ctx, store)
			}
		}
	}()
}

func (s *Server) runDeployWindowCycle(ctx context.Context, store deployWindowStore) {
	cycleCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	projects, err := store.ListDeployWindowProjects(cycleCtx)
	if err != nil {
		if s.log != nil {
			s.log.Warn("deploy window: list projects failed", "error", err)
		}
		return
	}
	now := s.now()
	for _, project := range projects {
		windowStart, ok := deployWindowStartAt(project, now)
		if !ok {
			continue
		}
		// 触发权由 ClaimDeployWindowRun 原子抢占；这里先按快照过滤减少无效抢占。
		if project.DeployWindowLastRun != nil && !project.DeployWindowLastRun.Before(windowStart) {
			continue
		}
		s.deployWindowWG.Add(1)
		go func(project model.Project, windowStart time.Time) {
			defer s.deployWindowWG.Done()
			s.runScheduledDeploy(context.Background(), project, windowStart)
		}(project, windowStart)
	}
}

// runScheduledDeploy 在窗口内发布最近一次成功构建：无成功构建、无产物或已是当前运行镜像时静默跳过；
// 通过 Claim 抢占本窗口触发权后走与「构建成功自动发布」一致的链路（生成 spec → plan → 部署 → 记录）。
func (s *Server) runScheduledDeploy(ctx context.Context, project model.Project, windowStart time.Time) {
	store, ok := s.store.(deployWindowStore)
	if !ok {
		return
	}
	runCtx, cancel := context.WithTimeout(ctx, autoDeployTimeout)
	defer cancel()
	build, err := s.store.LatestSucceededBuild(runCtx, project.ID)
	if err != nil {
		return
	}
	artifacts, err := s.store.ListArtifactsByBuild(runCtx, build.ID)
	if err != nil || len(artifacts) == 0 {
		return
	}
	artifact := pickAutoDeployArtifact(project, artifacts)
	// 已在运行的镜像不重复发布：窗口的意义是把「尚未发布的最新构建」发出去。
	deps, depErr := s.store.ListDeploymentsByProject(runCtx, project.ID, 1)
	if depErr == nil && len(deps) == 1 && deps[0].Status == model.DeploySucceeded && deps[0].ImageDigest == artifact.Digest {
		return
	}
	claimed, err := store.ClaimDeployWindowRun(runCtx, project.ID, windowStart)
	if err != nil || !claimed {
		return
	}
	attempt, err := s.store.CreateAutoDeployAttempt(runCtx, model.AutoDeployAttempt{
		ID:        uuid.New(),
		SpaceID:   project.SpaceID,
		ProjectID: project.ID,
		BuildID:   build.ID,
		Ref:       build.Ref,
		Status:    model.AutoDeployStarted,
		Reason:    "定时发布窗口触发：自动发布最近成功构建 " + shortSHA(build.CommitSHA),
	})
	if err != nil {
		// 同一构建可能已有自动发布记录（如构建成功时已触发过但未成功）：复用记录继续发布。
		existing, getErr := s.store.GetAutoDeployAttemptByBuild(runCtx, build.ID)
		if getErr != nil {
			if s.log != nil {
				s.log.Error("deploy window: create attempt failed", "project_id", project.ID, "error", err)
			}
			return
		}
		attempt = existing
	}
	if s.log != nil {
		s.log.Info("deploy window: scheduled deploy started", "project_id", project.ID, "build_id", build.ID)
	}
	s.auditContext(runCtx, nil, &project.SpaceID, "deploy_window.start", "project", project.ID.String(), "SUCCESS")
	s.runAutoDeploy(runCtx, attempt, project, build, artifact, "",
		"定时发布窗口触发：发布构建 "+shortSHA(build.CommitSHA)+"（ref: "+firstNonEmptyString(build.Ref, "-")+"）")
}

// parseHHMM 解析 "HH:MM"，返回当天分钟数（0-1439）。
func parseHHMM(value string) (int, error) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) != 2 {
		return 0, errors.New("时间必须是 HH:MM")
	}
	hour, err := strconv.Atoi(parts[0])
	if err != nil || hour < 0 || hour > 23 {
		return 0, errors.New("小时必须是 00-23")
	}
	minute, err := strconv.Atoi(parts[1])
	if err != nil || minute < 0 || minute > 59 {
		return 0, errors.New("分钟必须是 00-59")
	}
	return hour*60 + minute, nil
}

// normalizeDeployWindowDays 清洗星期列表：0-6 逗号分隔（0=周日），去重排序；空表示每天。
func normalizeDeployWindowDays(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	seen := map[int]bool{}
	for _, item := range strings.Split(trimmed, ",") {
		day, err := strconv.Atoi(strings.TrimSpace(item))
		if err != nil || day < 0 || day > 6 {
			return "", errors.New("星期列表只能是 0-6 的数字（0=周日），逗号分隔；留空表示每天")
		}
		seen[day] = true
	}
	out := make([]string, 0, len(seen))
	for day := 0; day <= 6; day++ {
		if seen[day] {
			out = append(out, strconv.Itoa(day))
		}
	}
	return strings.Join(out, ","), nil
}

func deployWindowDaysMatch(days string, weekday int) bool {
	if strings.TrimSpace(days) == "" {
		return true
	}
	for _, item := range strings.Split(days, ",") {
		if day, err := strconv.Atoi(strings.TrimSpace(item)); err == nil && day == weekday {
			return true
		}
	}
	return false
}

// validateDeployWindow 校验窗口配置并把 HH:MM 归一化为补零写法；只有启用时才强制填写完整。
func validateDeployWindow(window *model.ProjectDeployWindow) error {
	if !window.Enabled {
		return nil
	}
	startMin, err := parseHHMM(window.Start)
	if err != nil {
		return errors.New("窗口开始时间必须是 HH:MM（00:00-23:59）")
	}
	endMin, err := parseHHMM(window.End)
	if err != nil {
		return errors.New("窗口结束时间必须是 HH:MM（00:00-23:59）")
	}
	if startMin == endMin {
		return errors.New("窗口开始与结束时间不能相同")
	}
	if _, err := normalizeDeployWindowDays(window.Days); err != nil {
		return err
	}
	if window.TZ != "" {
		if _, err := time.LoadLocation(window.TZ); err != nil {
			return errors.New("时区无效（需要 IANA 名称，如 Asia/Shanghai）")
		}
	}
	window.Start = fmt.Sprintf("%02d:%02d", startMin/60, startMin%60)
	window.End = fmt.Sprintf("%02d:%02d", endMin/60, endMin%60)
	return nil
}

// deployWindowStartAt 返回 now 所处定时发布窗口的开始时刻；不在窗口内时 ok=false。
// 窗口为闭区间；Start > End 表示跨午夜窗口，按开始日判断星期归属。
func deployWindowStartAt(project model.Project, now time.Time) (time.Time, bool) {
	if !project.DeployWindowEnabled {
		return time.Time{}, false
	}
	loc := time.Local
	if strings.TrimSpace(project.DeployWindowTZ) != "" {
		loaded, err := time.LoadLocation(strings.TrimSpace(project.DeployWindowTZ))
		if err != nil {
			return time.Time{}, false
		}
		loc = loaded
	}
	startMin, err := parseHHMM(project.DeployWindowStart)
	if err != nil {
		return time.Time{}, false
	}
	endMin, err := parseHHMM(project.DeployWindowEnd)
	if err != nil || startMin == endMin {
		return time.Time{}, false
	}
	local := now.In(loc)
	nowMin := local.Hour()*60 + local.Minute()
	dateAt := func(day time.Time, minutes int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), minutes/60, minutes%60, 0, 0, loc)
	}
	todayStart := dateAt(local, startMin)
	if startMin < endMin {
		if nowMin >= startMin && nowMin <= endMin && deployWindowDaysMatch(project.DeployWindowDays, int(local.Weekday())) {
			return todayStart, true
		}
		return time.Time{}, false
	}
	// 跨午夜：窗口从开始日的 start 延续到次日 end。
	if nowMin >= startMin {
		if deployWindowDaysMatch(project.DeployWindowDays, int(local.Weekday())) {
			return todayStart, true
		}
		return time.Time{}, false
	}
	yesterday := local.AddDate(0, 0, -1)
	if nowMin <= endMin && deployWindowDaysMatch(project.DeployWindowDays, int(yesterday.Weekday())) {
		return dateAt(yesterday, startMin), true
	}
	return time.Time{}, false
}
