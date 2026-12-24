// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/authz"
	"github.com/fast-cicd/fast-cicd/internal/model"
	"github.com/fast-cicd/fast-cicd/internal/notify"
	"github.com/fast-cicd/fast-cicd/internal/store"
)

const (
	maxNotificationChannels = 50
	maxNotifySecretLength   = 256
)

// notificationAAD 绑定渠道密文与空间/渠道，防止密文被搬移。
func notificationAAD(spaceID, channelID uuid.UUID) string {
	return spaceID.String() + ":notification:" + channelID.String()
}

type notificationChannelRequest struct {
	ProjectID   string   `json:"project_id"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Target      string   `json:"target"`
	Secret      string   `json:"secret"`
	ClearSecret bool     `json:"clear_secret"`
	Events      []string `json:"events"`
	Enabled     *bool    `json:"enabled"`
	// Apply=false 时测试发送只校验配置，不真正发请求。
	Apply bool `json:"apply"`
}

// normalizeNotifyEvents 去重并按固定顺序输出，避免同一渠道重复通知。
func normalizeNotifyEvents(events []string) []string {
	wanted := map[string]bool{}
	for _, event := range events {
		wanted[strings.TrimSpace(event)] = true
	}
	out := []string{}
	for _, event := range model.NotifyEvents {
		if wanted[event] {
			out = append(out, event)
		}
	}
	return out
}

// validateNotificationTarget 校验渠道目标：webhook 必须是 http(s) URL，邮件必须是邮箱列表。
func validateNotificationTarget(kind, target string) error {
	switch kind {
	case model.NotifyKindFeishu, model.NotifyKindDingTalk:
		parsed, err := url.Parse(target)
		if err != nil || parsed.Host == "" {
			return errors.New("webhook 地址不是合法 URL")
		}
		if parsed.Scheme != "https" && parsed.Scheme != "http" {
			return errors.New("webhook 地址必须是 http 或 https")
		}
	case model.NotifyKindEmail:
		addresses, err := mail.ParseAddressList(target)
		if err != nil || len(addresses) == 0 {
			return errors.New("邮件通知需要填写合法的收件人邮箱，多个邮箱用逗号分隔")
		}
	default:
		return errors.New("通知渠道只支持 feishu / dingtalk / email")
	}
	return nil
}

// splitEmailTargets 把收件人列表拆成单个地址。
func splitEmailTargets(target string) []string {
	parsed, err := mail.ParseAddressList(target)
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(parsed))
	for _, address := range parsed {
		out = append(out, address.Address)
	}
	return out
}

func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	user := userFrom(r.Context())
	allowed, err := s.hasSpacePermission(r.Context(), sid, user.ID, authz.NotificationRead)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	if !allowed {
		writePermissionForbidden(w, r, "notification.list", []string{authz.NotificationRead}, "当前角色无权查看通知设置")
		return
	}
	var projectID *uuid.UUID
	if v := strings.TrimSpace(r.URL.Query().Get("project_id")); v != "" {
		pid, err := uuid.Parse(v)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "project_id 不是合法 UUID")
			return
		}
		if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		projectID = &pid
	}
	channels, err := s.store.ListNotificationChannels(r.Context(), sid, projectID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	canManage, _ := s.hasSpacePermission(r.Context(), sid, user.ID, authz.NotificationManage)
	writeJSON(w, http.StatusOK, map[string]any{
		"items":          channels,
		"supported":      model.NotifyEvents,
		"kinds":          []string{model.NotifyKindFeishu, model.NotifyKindDingTalk, model.NotifyKindEmail},
		"can_manage":     canManage,
		"space_level":    projectID == nil,
		"project_filter": projectID,
	})
}

func (s *Server) handleCreateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return
	}
	if !s.requireSpacePermission(w, r, sid, authz.NotificationManage, "notification.create") {
		return
	}
	var req notificationChannelRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	channel := model.NotificationChannel{
		ID:      uuid.New(),
		SpaceID: sid,
		Kind:    strings.TrimSpace(req.Kind),
	}
	existing, err := s.store.ListNotificationChannels(r.Context(), sid, nil)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if len(existing) >= maxNotificationChannels {
		writeError(w, r, http.StatusConflict, "NOTIFICATION_LIMIT", "空间级通知渠道数量已达上限（50）")
		return
	}
	if v := strings.TrimSpace(req.ProjectID); v != "" {
		pid, err := uuid.Parse(v)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, CodeValidation, "project_id 不是合法 UUID")
			return
		}
		if _, err := s.store.GetProject(r.Context(), sid, pid); err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		channel.ProjectID = &pid
	}
	if err := s.applyNotificationRequest(&channel, req, true); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	created, err := s.store.CreateNotificationChannel(r.Context(), channel)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "notification.create", "notification_channel", created.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusCreated, map[string]any{"channel": created})
}

func (s *Server) handleUpdateNotificationChannel(w http.ResponseWriter, r *http.Request) {
	channel, sid, ok := s.authorizeNotificationChannel(w, r)
	if !ok {
		return
	}
	if !s.requireSpacePermission(w, r, sid, authz.NotificationManage, "notification.update") {
		return
	}
	var req notificationChannelRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.applyNotificationRequest(&channel, req, false); err != nil {
		writeError(w, r, http.StatusBadRequest, CodeValidation, err.Error())
		return
	}
	updated, err := s.store.UpdateNotificationChannel(r.Context(), channel)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "notification.update", "notification_channel", updated.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"channel": updated})
}

func (s *Server) handleDeleteNotificationChannel(w http.ResponseWriter, r *http.Request) {
	channel, sid, ok := s.authorizeNotificationChannel(w, r)
	if !ok {
		return
	}
	if !s.requireSpacePermission(w, r, sid, authz.NotificationManage, "notification.delete") {
		return
	}
	if err := s.store.DeleteNotificationChannel(r.Context(), sid, channel.ID); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.audit(r, &sid, "notification.delete", "notification_channel", channel.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"deleted": channel.ID})
}

// handleTestNotificationChannel 立即发一条测试通知，用于验证 webhook 地址与加签。
func (s *Server) handleTestNotificationChannel(w http.ResponseWriter, r *http.Request) {
	channel, sid, ok := s.authorizeNotificationChannel(w, r)
	if !ok {
		return
	}
	if !s.requireSpacePermission(w, r, sid, authz.NotificationManage, "notification.test") {
		return
	}
	msg := notify.Message{
		Title: "fast-cicd 通知测试",
		Lines: []string{
			"渠道：" + channel.Kind + " · " + channel.Name,
			"时间：" + s.now().Format(time.RFC3339),
			"收到这条消息说明渠道配置可用。",
		},
	}
	base := s.publicBase(r.Context())
	if base != "" {
		msg.URL = base
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := s.sendNotificationOnce(ctx, channel, msg); err != nil {
		_ = s.store.UpdateNotificationChannelResult(r.Context(), channel.ID, model.NotifyStatusFailed, err.Error())
		s.audit(r, &sid, "notification.test", "notification_channel", channel.ID.String(), "FAILURE")
		writeError(w, r, http.StatusBadGateway, "NOTIFY_SEND_FAILED", "测试通知发送失败："+err.Error())
		return
	}
	_ = s.store.UpdateNotificationChannelResult(r.Context(), channel.ID, model.NotifyStatusSuccess, "")
	s.audit(r, &sid, "notification.test", "notification_channel", channel.ID.String(), "SUCCESS")
	writeJSON(w, http.StatusOK, map[string]any{"sent": true})
}

// applyNotificationRequest 把请求合并进渠道；首次创建时 secret 必填校验更严格。
func (s *Server) applyNotificationRequest(channel *model.NotificationChannel, req notificationChannelRequest, creating bool) error {
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = channel.Kind
	}
	if kind != model.NotifyKindFeishu && kind != model.NotifyKindDingTalk && kind != model.NotifyKindEmail {
		return errors.New("通知渠道只支持 feishu / dingtalk / email")
	}
	target := strings.TrimSpace(req.Target)
	if target == "" && creating {
		return errors.New("webhook 地址或收件人邮箱不能为空")
	}
	if target != "" {
		if err := validateNotificationTarget(kind, target); err != nil {
			return err
		}
	}
	events := normalizeNotifyEvents(req.Events)
	if len(events) == 0 {
		return errors.New("至少要订阅一个事件（构建结果、发布结果或环境审批）")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = kind + " 通知"
	}
	if utf8.RuneCountInString(name) > 64 {
		return errors.New("渠道名称不能超过 64 个字符")
	}
	channel.Kind = kind
	channel.Name = name
	if target != "" {
		channel.Target = target
	}
	channel.Events = events
	if req.Enabled != nil {
		channel.Enabled = *req.Enabled
	} else if creating {
		channel.Enabled = true
	}
	// secret 只写不读：空表示保持原值，clear_secret 显式清除。
	switch {
	case req.ClearSecret:
		channel.SecretEnc = ""
	case strings.TrimSpace(req.Secret) != "":
		if len(req.Secret) > maxNotifySecretLength {
			return errors.New("签名密钥过长")
		}
		enc, err := s.enc.Encrypt([]byte(req.Secret), notificationAAD(channel.SpaceID, channel.ID))
		if err != nil {
			return errors.New("签名密钥加密失败")
		}
		channel.SecretEnc = enc
	}
	return nil
}

// authorizeNotificationChannel 解析渠道并校验空间归属（路由为 /spaces/{sid}/notifications/{cid}）。
func (s *Server) authorizeNotificationChannel(w http.ResponseWriter, r *http.Request) (model.NotificationChannel, uuid.UUID, bool) {
	sid, ok := pathUUID(w, r, "sid", "资源不存在")
	if !ok {
		return model.NotificationChannel{}, uuid.Nil, false
	}
	cid, err := uuid.Parse(chi.URLParam(r, "cid"))
	if err != nil {
		writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
		return model.NotificationChannel{}, uuid.Nil, false
	}
	channel, err := s.store.GetNotificationChannel(r.Context(), sid, cid)
	if err != nil {
		s.writeStoreError(w, r, err)
		return model.NotificationChannel{}, uuid.Nil, false
	}
	return channel, sid, true
}

// requireSpacePermission 是通知接口统一的权限闸门。
func (s *Server) requireSpacePermission(w http.ResponseWriter, r *http.Request, spaceID uuid.UUID, perm, action string) bool {
	allowed, err := s.hasSpacePermission(r.Context(), spaceID, userFrom(r.Context()).ID, perm)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, http.StatusNotFound, CodeNotFound, "资源不存在")
			return false
		}
		s.writeStoreError(w, r, err)
		return false
	}
	if !allowed {
		writePermissionForbidden(w, r, action, []string{perm}, "当前角色无权执行该操作")
		return false
	}
	return true
}

// sendNotificationOnce 按渠道类型发送一条通知。
func (s *Server) sendNotificationOnce(ctx context.Context, channel model.NotificationChannel, msg notify.Message) error {
	if channel.Kind == model.NotifyKindEmail {
		if s.settings == nil || s.mailSender == nil {
			return errors.New("邮件通知不可用：未配置 SMTP")
		}
		cfg, enabled, err := s.settings.MailConfig(ctx)
		if err != nil {
			return errors.New("读取 SMTP 设置失败")
		}
		if !enabled {
			return errors.New("邮件通知不可用：SMTP 未启用")
		}
		cfg.Proxy = s.proxy
		sender := s.mailSender(cfg)
		if sender == nil {
			return errors.New("邮件通知不可用：无法构造发信器")
		}
		addresses := splitEmailTargets(channel.Target)
		if len(addresses) == 0 {
			return errors.New("邮件通知缺少合法收件人")
		}
		for _, address := range addresses {
			if err := sender.Send(ctx, address, msg.Title, msg.Text()); err != nil {
				return err
			}
		}
		return nil
	}
	secret := ""
	if channel.SecretEnc != "" {
		plain, err := s.enc.Decrypt(channel.SecretEnc, notificationAAD(channel.SpaceID, channel.ID))
		if err != nil {
			return errors.New("签名密钥解密失败，请重新填写")
		}
		secret = string(plain)
	}
	sender := s.notifySender
	if sender == nil {
		sender = notify.NewWebhookSender(s.controlPlaneHTTPClient(10 * time.Second))
	}
	return sender.Send(ctx, channel.Kind, channel.Target, secret, msg)
}

// dispatchNotification 把事件异步推送给订阅了该事件的渠道；不阻塞主流程。
func (s *Server) dispatchNotification(spaceID, projectID uuid.UUID, event string, msg notify.Message) {
	if s.store == nil {
		return
	}
	lookupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	channels, err := s.store.ListNotificationChannels(lookupCtx, spaceID, &projectID)
	if err != nil {
		s.log.Warn("list notification channels failed", "event", event, "error", err)
		return
	}
	for _, item := range channels {
		if !item.Subscribed(event) {
			continue
		}
		channel := item
		if s.notifySync {
			s.deliverNotification(channel, event, msg)
			continue
		}
		go s.deliverNotification(channel, event, msg)
	}
}

// deliverNotification 发送并记录结果，失败重试两次（间隔 2s、4s）。
func (s *Server) deliverNotification(channel model.NotificationChannel, event string, msg notify.Message) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				lastErr = errors.New("通知发送超时")
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
			if lastErr != nil {
				break
			}
		}
		if err := s.sendNotificationOnce(ctx, channel, msg); err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		break
	}
	status := model.NotifyStatusSuccess
	message := ""
	if lastErr != nil {
		status = model.NotifyStatusFailed
		message = lastErr.Error()
	}
	if err := s.store.UpdateNotificationChannelResult(context.Background(), channel.ID, status, message); err != nil {
		s.log.Warn("update notification result failed", "channel_id", channel.ID, "error", err)
	}
	auditResult := model.NotifyStatusSuccess
	if status != model.NotifyStatusSuccess {
		auditResult = "FAILURE"
	}
	s.auditBackground(context.Background(), nil, &channel.SpaceID, "notification.send", "notification_channel", channel.ID.String(), auditResult)
	if lastErr != nil {
		s.log.Warn("notification send failed", "channel_id", channel.ID, "event", event, "error", lastErr)
	}
}

// publicBase 返回控制台对外地址，用于通知里的详情链接。
func (s *Server) publicBase(ctx context.Context) string {
	base := strings.TrimRight(strings.TrimSpace(s.publicURL), "/")
	if s.settings != nil {
		if value, err := s.settings.PublicURL(ctx); err == nil {
			if trimmed := strings.TrimRight(strings.TrimSpace(value), "/"); trimmed != "" {
				base = trimmed
			}
		}
	}
	return base
}

// notifyBuildResult 在构建结束后推送通知。
func (s *Server) notifyBuildResult(ctx context.Context, build model.Build, artifacts []model.ImageArtifact) {
	event := model.NotifyEventBuildFailed
	if build.Status == model.BuildSucceeded {
		event = model.NotifyEventBuildSucceeded
	}
	title := "构建成功"
	if event == model.NotifyEventBuildFailed {
		title = "构建失败"
	}
	lines := []string{
		"构建：" + shortID(build.ID.String()),
		"分支/tag：" + fallbackText(build.Ref, "—"),
		"状态：" + build.Status,
	}
	if len(artifacts) > 0 {
		lines = append(lines, "镜像 digest："+artifacts[0].Digest)
	}
	if build.CommitSHA != "" {
		lines = append(lines, "提交："+shortID(build.CommitSHA))
	}
	lines = append(lines, "时间："+s.now().Format(time.RFC3339))
	msg := notify.Message{Title: title, Lines: lines}
	if base := s.publicBase(ctx); base != "" {
		msg.URL = base + "/#/builds/" + build.ID.String()
	}
	s.dispatchNotification(build.SpaceID, build.ProjectID, event, msg)
}

// notifyDeploymentResult 在部署结束后推送通知。
func (s *Server) notifyDeploymentResult(deployment model.Deployment, detail string) {
	event := model.NotifyEventDeployFailed
	title := "发布失败"
	if deployment.Status == model.DeploySucceeded {
		event = model.NotifyEventDeploySucceeded
		title = "发布成功"
	}
	lines := []string{
		"应用：" + fallbackText(deployment.AppName, "—"),
		"revision：" + fmt.Sprint(deployment.Revision),
		"namespace：" + fallbackText(deployment.Namespace, "—"),
		"状态：" + deployment.Status,
	}
	if deployment.ImageDigest != "" {
		lines = append(lines, "镜像 digest："+deployment.ImageDigest)
	}
	if detail != "" {
		lines = append(lines, "错误："+deployment.ErrorCode+" "+detail)
	}
	lines = append(lines, "时间："+s.now().Format(time.RFC3339))
	msg := notify.Message{Title: title, Lines: lines}
	if base := s.publicBase(context.Background()); base != "" {
		msg.URL = base + "/#/deployments/" + deployment.ID.String()
	}
	s.dispatchNotification(deployment.SpaceID, deployment.ProjectID, event, msg)
}

// notifyApproval 推送环境审批相关通知（请求待处理、通过、拒绝、过期）。
func (s *Server) notifyApproval(approval model.PromotionApproval, event, title, extra string) {
	lines := []string{
		"审批：" + shortID(approval.ID.String()),
		"目标环境：" + fallbackText(approval.TargetEnvironment, "—"),
		"来源：" + fallbackText(approval.FromEnvironment, "直接部署"),
		"镜像 digest：" + fallbackText(approval.ImageDigest, "—"),
		fmt.Sprintf("需要审批：%d 人", approval.RequiredApprovals),
		"状态：" + approval.Status,
	}
	if approval.RequestedBy != nil {
		lines = append(lines, "发起人："+shortID(approval.RequestedBy.String()))
	} else {
		lines = append(lines, "发起人：系统 / 自动晋级")
	}
	if !approval.ExpiresAt.IsZero() && approval.Status == model.ApprovalPending {
		lines = append(lines, "有效期至："+approval.ExpiresAt.Format(time.RFC3339))
	}
	if strings.TrimSpace(approval.DecisionNote) != "" {
		lines = append(lines, "说明："+approval.DecisionNote)
	}
	if strings.TrimSpace(extra) != "" {
		lines = append(lines, extra)
	}
	lines = append(lines, "时间："+s.now().Format(time.RFC3339))
	msg := notify.Message{Title: title, Lines: lines}
	if base := s.publicBase(context.Background()); base != "" {
		msg.URL = base + "/#/projects/" + approval.ProjectID.String() + "/deployments"
	}
	s.dispatchNotification(approval.SpaceID, approval.ProjectID, event, msg)
}

func shortID(value string) string {
	if len(value) > 8 {
		return value[:8]
	}
	return value
}

func fallbackText(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
