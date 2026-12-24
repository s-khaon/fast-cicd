// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/source"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

// previewGateProvider 打开项目的源码适配器并返回 PR 门禁能力。
func (s *Server) previewGateProvider(ctx context.Context, project model.Project) (source.PullRequestGateProvider, func(), error) {
	sc, err := s.store.GetSourceConnection(ctx, project.ID)
	if err != nil {
		return nil, nil, err
	}
	provider, err := s.projectSource(ctx, project, sc, nil)
	if err != nil {
		return nil, nil, err
	}
	gate, ok := provider.(source.PullRequestGateProvider)
	if !ok {
		provider.Close()
		return nil, nil, errors.New("当前源码类型不支持 PR 审批门禁")
	}
	return gate, func() { _ = provider.Close() }, nil
}

func previewGateCommitSHA(preview model.ProjectPreview, hints ...string) string {
	if validCommitRef(preview.CommitSHA) {
		return preview.CommitSHA
	}
	for _, hint := range hints {
		if validCommitRef(hint) {
			return hint
		}
	}
	if validCommitRef(preview.Ref) {
		return preview.Ref
	}
	return ""
}

func previewGateExternalState(gateStatus string) string {
	switch gateStatus {
	case model.PreviewGateSuccess:
		return "success"
	case model.PreviewGateFailure:
		return "failure"
	default:
		return "pending"
	}
}

// refreshPreviewGate 计算 PR/MR 门禁状态并写入代码托管平台提交状态。
// 语义：预览部署成功且当前有效审批人数达到项目要求时为 SUCCESS，否则保持 PENDING/FAILURE。
func (s *Server) refreshPreviewGate(ctx context.Context, project model.Project, preview model.ProjectPreview, shaHints ...string) model.ProjectPreview {
	if !project.PRGateEnabled {
		return preview
	}
	required := project.PRGateRequiredApprovals
	if required < 0 {
		required = 0
	}
	if required > maxPRGateApprovals {
		required = maxPRGateApprovals
	}
	sha := previewGateCommitSHA(preview, shaHints...)
	approvals := preview.GateApprovals
	gateStatus := model.PreviewGatePending
	detail := ""

	switch preview.Status {
	case model.PreviewClosed:
		gateStatus = model.PreviewGateFailure
		detail = "预览环境已关闭"
		approvals = 0
	case model.PreviewExpired:
		gateStatus = model.PreviewGateFailure
		detail = "预览环境已过期"
		approvals = 0
	case model.PreviewFailed:
		gateStatus = model.PreviewGateFailure
		detail = "预览部署失败：" + firstNonEmptyString(preview.ErrorCode, "DEPLOY_FAILED")
	case model.PreviewActive:
		approvals = 0
		if required > 0 {
			gate, closeProvider, err := s.previewGateProvider(ctx, project)
			if err != nil {
				gateStatus = model.PreviewGatePending
				detail = "读取 PR 审批数失败：" + shortGateDetail(err.Error())
			} else {
				count, countErr := gate.PullRequestApprovalCount(ctx, preview.PRNumber)
				closeProvider()
				if countErr != nil {
					gateStatus = model.PreviewGatePending
					detail = "读取 PR 审批数失败：" + shortGateDetail(countErr.Error())
				} else {
					approvals = count
					if approvals >= required {
						gateStatus = model.PreviewGateSuccess
						detail = fmt.Sprintf("预览已就绪，审批 %d/%d", approvals, required)
					} else {
						gateStatus = model.PreviewGatePending
						detail = fmt.Sprintf("等待审批 %d/%d", approvals, required)
					}
				}
			}
		} else {
			gateStatus = model.PreviewGateSuccess
			detail = "预览已就绪，无需额外审批"
		}
	default:
		gateStatus = model.PreviewGatePending
		detail = "等待预览部署完成"
		if required > 0 {
			detail += fmt.Sprintf("（需要 %d 个审批）", required)
		}
	}

	preview.GateStatus = gateStatus
	preview.GateApprovals = approvals
	preview.GateRequired = required
	preview.GateDetail = detail
	preview.GateSHA = sha
	now := s.now()
	preview.GateUpdatedAt = &now
	updated, err := s.store.UpdateProjectPreviewGate(ctx, preview.ID, gateStatus, approvals, required, detail, sha, now)
	if err != nil {
		if s.log != nil {
			s.log.Warn("update preview gate failed", "preview_id", preview.ID, "error", err)
		}
		return preview
	}
	// 已关闭/过期的预览不再向代码平台写入失败状态，避免干扰后续新提交。
	if (preview.Status == model.PreviewClosed || preview.Status == model.PreviewExpired) || sha == "" {
		return updated
	}
	gate, closeProvider, err := s.previewGateProvider(ctx, project)
	if err != nil {
		if s.log != nil {
			s.log.Warn("open preview gate provider failed", "project_id", project.ID, "error", err)
		}
		return updated
	}
	defer closeProvider()
	targetURL := updated.URL
	if strings.TrimSpace(targetURL) == "" {
		if base := s.publicBase(ctx); base != "" {
			targetURL = base + "/#/projects/" + project.ID.String()
		}
	}
	statusCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := gate.SetCommitStatus(statusCtx, sha, previewGateExternalState(gateStatus), previewGateContext, detail, targetURL); err != nil {
		if s.log != nil {
			s.log.Warn("write preview commit status failed", "project_id", project.ID, "pr", preview.PRNumber, "error", err)
		}
	}
	return updated
}

func shortGateDetail(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 120 {
		return value[:120]
	}
	return value
}

// refreshPreviewGateFromWebhook 处理 review/approval 事件：已有预览时重新计算门禁。
func (s *Server) refreshPreviewGateFromWebhook(ctx context.Context, project model.Project, number int, repo, sha string) (model.ProjectPreview, bool) {
	if !project.PRGateEnabled {
		return model.ProjectPreview{}, false
	}
	if !webhookRepoMatches(project.RepoRef, repo) {
		return model.ProjectPreview{}, false
	}
	preview, err := s.store.GetProjectPreviewByNumber(ctx, project.ID, number)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return model.ProjectPreview{}, false
		}
		if s.log != nil {
			s.log.Warn("load preview for gate failed", "project_id", project.ID, "pr", number, "error", err)
		}
		return model.ProjectPreview{}, false
	}
	if preview.Status == model.PreviewClosed || preview.Status == model.PreviewExpired {
		return preview, true
	}
	return s.refreshPreviewGate(ctx, project, preview, sha), true
}
