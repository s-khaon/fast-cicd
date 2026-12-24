// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/appspec"
	"github.com/fast-cicd/fast-cicd/internal/model"
)

const (
	maxAutoDeployRefs    = 20
	maxAutoDeployRefSize = 255
	// autoDeployTimeout 覆盖「生成 spec + 渲染 plan + 一次部署」的总时长。
	autoDeployTimeout = 30 * time.Minute
)

// normalizeAutoDeployRefs 清洗自动发布的分支/tag 白名单：去空白、去重、拒绝通配符。
// 返回空切片表示「所有 ref 都触发」，调用方永不传 nil 给数据库（列为 NOT NULL）。
func normalizeAutoDeployRefs(input []string) ([]string, error) {
	out := make([]string, 0, len(input))
	seen := map[string]bool{}
	for _, raw := range input {
		ref := strings.TrimSpace(raw)
		if ref == "" {
			continue
		}
		if len(ref) > maxAutoDeployRefSize {
			return nil, fmt.Errorf("分支/tag 名称不能超过 %d 个字符", maxAutoDeployRefSize)
		}
		if strings.ContainsAny(ref, "*? \t") {
			return nil, fmt.Errorf("分支/tag 只做精确匹配，不能包含通配符或空格：%s", ref)
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		out = append(out, ref)
	}
	if len(out) > maxAutoDeployRefs {
		return nil, fmt.Errorf("最多配置 %d 个分支/tag", maxAutoDeployRefs)
	}
	return out, nil
}

// autoDeployRefMatch 判断构建 ref 是否命中白名单；空白名单表示全部命中。
func autoDeployRefMatch(refs []string, ref string) bool {
	if len(refs) == 0 {
		return true
	}
	ref = strings.TrimSpace(ref)
	for _, item := range refs {
		if item == ref {
			return true
		}
	}
	return false
}

// pickAutoDeployArtifact 多 Dockerfile 构建时优先选择与项目镜像仓库一致的产物。
func pickAutoDeployArtifact(project model.Project, artifacts []model.ImageArtifact) model.ImageArtifact {
	for _, artifact := range artifacts {
		if artifact.Repository == project.ImageRepository {
			return artifact
		}
	}
	return artifacts[0]
}

// maybeAutoDeploy 在构建成功后按项目开关触发自动发布；不阻塞 Runner 上报构建结果。
// 只在「开关打开 + ref 命中」时启动；构建失败不会走到这里。
func (s *Server) maybeAutoDeploy(ctx context.Context, build model.Build, artifacts []model.ImageArtifact) {
	if len(artifacts) == 0 {
		return
	}
	// PR/MR 预览构建走独立预览部署链路，不能触发主发布或定时发布窗口。
	if preview, err := s.store.GetProjectPreviewByBuild(ctx, build.ID); err == nil && preview.BuildID != nil && *preview.BuildID == build.ID {
		return
	}
	project, err := s.store.GetProject(ctx, build.SpaceID, build.ProjectID)
	if err != nil {
		s.log.Warn("auto deploy: load project failed", "build_id", build.ID, "error", err)
		return
	}
	environment := ""
	ruleNote := ""
	rules, supported, ruleErr := s.listAutoDeployRules(ctx, project)
	if ruleErr != nil {
		s.log.Warn("auto deploy: list rules failed", "project_id", project.ID, "error", ruleErr)
		return
	}
	if supported && len(rules) > 0 {
		// 配置了自动发布规则后由规则接管；全部停用即不自动发布，不回退旧开关。
		matched := matchAutoDeployRule(rules, build.Ref, build.RefKind)
		if matched == nil {
			return
		}
		environment = matched.Environment
		ruleNote = "，命中规则「" + matched.Name + "」"
		if environment != "" {
			ruleNote += "，目标环境 " + environment
		}
	} else if !project.AutoDeployEnabled || !autoDeployRefMatch(project.AutoDeployRefs, build.Ref) {
		return
	}
	artifact := pickAutoDeployArtifact(project, artifacts)
	attempt, err := s.store.CreateAutoDeployAttempt(ctx, model.AutoDeployAttempt{
		ID:        uuid.New(),
		SpaceID:   build.SpaceID,
		ProjectID: build.ProjectID,
		BuildID:   build.ID,
		Ref:       build.Ref,
		Status:    model.AutoDeployStarted,
		Reason:    "构建 " + shortSHA(build.CommitSHA) + " 成功" + ruleNote + "，开始自动发布",
	})
	if err != nil {
		s.log.Error("auto deploy: create attempt failed", "build_id", build.ID, "error", err)
		return
	}
	s.auditContext(ctx, nil, &build.SpaceID, "auto_deploy.start", "build", build.ID.String(), "SUCCESS")
	note := "由构建 " + shortSHA(build.CommitSHA) + "（ref: " + firstNonEmptyString(build.Ref, "-") + "）成功后自动触发发布" + ruleNote
	if s.deployAsync {
		// 部署可能持续数分钟，必须脱离请求生命周期执行。
		go s.runAutoDeploy(context.Background(), attempt, project, build, artifact, environment, note)
		return
	}
	s.runAutoDeploy(ctx, attempt, project, build, artifact, environment, note)
}

// runAutoDeploy 走与手动部署一致的路径：生成 spec → 渲染 plan → 创建部署 → 执行，
// 并在构建上留下 STARTED/SUCCEEDED/FAILED/SKIPPED 的站内记录；note 写入部署事件说明触发来源。
func (s *Server) runAutoDeploy(ctx context.Context, attempt model.AutoDeployAttempt, project model.Project, build model.Build, artifact model.ImageArtifact, environment, note string) {
	runCtx, cancel := context.WithTimeout(ctx, autoDeployTimeout)
	defer cancel()

	finish := func(status, code, reason string) {
		if _, err := s.store.UpdateAutoDeployAttempt(runCtx, attempt.ID, status, code, reason, nil); err != nil {
			s.log.Error("auto deploy: update attempt failed", "attempt_id", attempt.ID, "error", err)
			return
		}
		result := "SUCCESS"
		if status != model.AutoDeploySucceeded {
			result = "FAILURE"
		}
		s.auditContext(runCtx, nil, &attempt.SpaceID, "auto_deploy.finish", "build", attempt.BuildID.String(), result)
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			s.log.Error("auto deploy panic", "build_id", attempt.BuildID, "error", fmt.Sprint(recovered))
			finish(model.AutoDeployFailed, "AUTO_DEPLOY_PANIC", "自动发布异常终止")
		}
	}()

	var target model.Target
	var hasTarget bool
	var err error
	if strings.TrimSpace(environment) == "" {
		environment, target, hasTarget, err = s.primaryEnvironmentTarget(runCtx, project)
	} else {
		target, hasTarget, _, err = s.resolveProjectTarget(runCtx, project, environment)
	}
	if err != nil {
		finish(model.AutoDeployFailed, "TARGET_LOAD_FAILED", "读取部署目标失败："+err.Error())
		return
	}
	if !hasTarget {
		finish(model.AutoDeploySkipped, "NO_TARGET", "项目未绑定 Kubernetes target，已跳过自动发布")
		return
	}
	sc, err := s.store.GetSourceConnection(runCtx, project.ID)
	if err != nil {
		finish(model.AutoDeployFailed, "SOURCE_CONFIG_FAILED", "读取仓库配置失败："+err.Error())
		return
	}
	// 系统触发不绑定登录用户：凭证权限校验交给构建时已选定的凭证。
	files, err := s.readSpecEvidence(runCtx, project, sc, build, nil)
	if err != nil {
		finish(model.AutoDeployFailed, "SOURCE_READ_FAILED", "读取仓库文件失败："+err.Error())
		return
	}
	live := s.readLiveStateForSpec(runCtx, project, target, true, nil)
	gen, err := s.generateSpec(runCtx, project, build, artifact, files, target, true, "", "", environment, uuid.Nil, live)
	if err != nil {
		finish(model.AutoDeployFailed, "SPEC_GENERATE_FAILED", "生成部署 spec 失败："+err.Error())
		return
	}
	if gen.Spec.Status != model.SpecPendingConfirm {
		finish(model.AutoDeploySkipped, gen.Spec.Status, autoDeploySkipReason(gen))
		return
	}
	var current appspec.AppSpec
	if err := json.Unmarshal(gen.Spec.AppSpecJSON, &current); err != nil {
		finish(model.AutoDeployFailed, "SPEC_INVALID", "生成的 spec 无法解析，已跳过自动发布")
		return
	}
	plan, err := s.planForSpec(runCtx, uuid.Nil, gen.Spec, project, target, target.Namespace, current)
	if err != nil {
		finish(model.AutoDeployFailed, "PLAN_FAILED", "生成部署计划失败："+err.Error())
		return
	}
	// 受审批保护的环境：自动发布不直接部署，提交审批后等待审批人同意。
	if env, hasEnv, envErr := s.approvalEnvironmentFor(runCtx, project, environment, target.ID); envErr != nil {
		finish(model.AutoDeployFailed, "APPROVAL_CHECK_FAILED", "检查环境审批配置失败："+envErr.Error())
		return
	} else if hasEnv && env.ApprovalRequired {
		approval, err := s.requestEnvironmentApproval(runCtx, project, env, gen.Spec, plan.ImageDigest, nil, "", nil, uuid.Nil)
		if err != nil {
			finish(model.AutoDeployFailed, "APPROVAL_REQUEST_FAILED", "创建环境审批请求失败："+err.Error())
			return
		}
		finish(model.AutoDeployPendingApproval, "APPROVAL_REQUIRED",
			fmt.Sprintf("环境 %s 需要 %d 人审批，已提交请求 %s；审批通过后自动部署", env.Name, approval.RequiredApprovals, approval.ID))
		return
	}
	deployment, err := s.createDeploymentRecord(runCtx, project, gen.Spec, plan, target, nil, &build.ID, nil, uuid.Nil)
	if err != nil {
		finish(model.AutoDeployFailed, "DEPLOY_CREATE_FAILED", "创建部署失败："+err.Error())
		return
	}
	if started, err := s.store.UpdateAutoDeployAttempt(runCtx, attempt.ID, model.AutoDeployStarted, "",
		fmt.Sprintf("自动发布开始：部署 revision %d", deployment.Revision), &deployment.ID); err == nil {
		attempt = started
	}
	s.auditContext(runCtx, nil, &attempt.SpaceID, "auto_deploy.deploy", "deployment", deployment.ID.String(), "SUCCESS")
	s.addDeployEvent(runCtx, deployment.ID, "AUTO_DEPLOY", note)
	s.executeDeployment(runCtx, deployment, plan, gen.Spec, project, target, nil, true)

	latest, err := s.store.GetDeployment(runCtx, deployment.ID)
	if err != nil {
		finish(model.AutoDeployFailed, "DEPLOY_STATUS_UNKNOWN", "无法读取部署结果："+err.Error())
		return
	}
	if latest.Status == model.DeploySucceeded {
		finish(model.AutoDeploySucceeded, "", fmt.Sprintf("自动发布成功：部署 revision %d 已就绪", latest.Revision))
		return
	}
	finish(model.AutoDeployFailed, firstNonEmptyString(latest.ErrorCode, "DEPLOY_FAILED"),
		"自动发布失败："+firstNonEmptyString(latest.ErrorDetail, "部署未成功，请查看部署详情"))
}

// autoDeploySkipReason 把不可自动部署的 spec 状态转成可读原因，避免静默跳过。
func autoDeploySkipReason(gen specGeneration) string {
	prefix := "生成的 spec 状态为 " + gen.Spec.Status + "，已跳过自动发布"
	if gen.Spec.Status == model.SpecNeedsInput {
		prefix = "生成的 spec 需要人工补全，已跳过自动发布"
	}
	fields := make([]string, 0, 3)
	for _, issue := range gen.Validation.Issues {
		if issue.Field == "" {
			continue
		}
		fields = append(fields, issue.Field+"："+issue.Message)
		if len(fields) >= 3 {
			break
		}
	}
	if len(fields) == 0 {
		return prefix + "，请到项目页手动补全后部署"
	}
	return prefix + "（" + strings.Join(fields, "；") + "），请到项目页手动补全后部署"
}
