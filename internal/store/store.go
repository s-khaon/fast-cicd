// SPDX-License-Identifier: Apache-2.0

// Package store 定义平台持久化接口，PostgreSQL 为唯一生产实现。
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

var (
	// ErrNotFound 表示资源不存在或不属于当前空间。
	ErrNotFound = errors.New("资源不存在")
	// ErrConflict 表示唯一约束冲突（邮箱、slug、成员重复等）。
	ErrConflict = errors.New("资源冲突")

	// 邀请相关错误由 API 映射为稳定错误码。
	ErrInvitationInvalid         = errors.New("邀请无效")
	ErrInvitationExpired         = errors.New("邀请已过期")
	ErrInvitationRevoked         = errors.New("邀请已撤销")
	ErrInvitationAccepted        = errors.New("邀请已接受")
	ErrInvitationNotPending      = errors.New("邀请不是待接受状态")
	ErrInvitationEmailMismatch   = errors.New("邀请邮箱不匹配")
	ErrInvitationAlreadyExists   = fmt.Errorf("该邮箱已有待接受邀请: %w", ErrConflict)
	ErrInvitationUserAlready     = fmt.Errorf("该邮箱已注册: %w", ErrConflict)
	ErrInvitationAlreadyMember   = fmt.Errorf("已经是空间成员: %w", ErrConflict)
	ErrInvitationUserUnavailable = errors.New("邀请接受者不可用")

	// RBAC 角色相关错误。
	ErrRoleNotFound     = errors.New("角色不存在")
	ErrRoleSystem       = errors.New("系统角色不可编辑或删除")
	ErrRoleAssigned     = errors.New("角色已分配给成员，不能删除")
	ErrRoleOwner        = errors.New("owner 角色不可删除或变更")
	ErrRoleNotGrantable = errors.New("包含不可授予的权限")

	// 部署并发控制：同一 (target, namespace, app) 同时只允许一个进行中的部署。
	ErrDeployInProgress = errors.New("同一应用已有进行中的部署")
	ErrDeployLocked     = errors.New("部署锁被占用")
	// ErrPlanAlreadyUsed 表示 DeployPlan 已被占用（映射为 CONFLICT）。
	ErrPlanAlreadyUsed = fmt.Errorf("plan 已被使用: %w", ErrConflict)

	// 环境审批错误。
	ErrApprovalNotPending   = errors.New("审批请求已处理")
	ErrApprovalAlreadyVoted = errors.New("已经提交过审批意见")
	ErrApprovalSelfVote     = errors.New("发起人不能审批自己的请求")
	ErrApprovalRemindCool   = errors.New("审批催办过于频繁，请稍后再试")

	// 自助找回密码令牌无效/过期/已使用。
	ErrPasswordResetInvalid = errors.New("重置令牌无效、已过期或已使用")

	// 数据任务：同一任务同时只允许一个 QUEUED/RUNNING 的执行。
	ErrDataTaskInProgress = errors.New("数据任务已有进行中的执行")

	// CLI 设备授权请求状态冲突（非 PENDING 或已过期）。
	ErrCLIAuthNotPending = errors.New("CLI 授权请求已处理或已过期")
)

// PurgeStats 描述一次保留期清理的范围与实际删除行数。
// Oldest/Newest 是被删除数据的时间边界；Deleted=0 时为零值。
type PurgeStats struct {
	Deleted int64
	Oldest  time.Time
	Newest  time.Time
}

// CreateUserParams 描述新建用户所需字段。
type CreateUserParams struct {
	Email        string
	PasswordHash string
	DisplayName  string
}

// RegisterWithInvitationParams 描述通过邀请注册并加入空间所需的字段。
type RegisterWithInvitationParams struct {
	TokenHash    string
	Email        string
	PasswordHash string
	DisplayName  string
	RequestID    string
}

// AcceptInvitationParams 描述登录用户接受邀请所需的字段。
type AcceptInvitationParams struct {
	TokenHash string
	UserID    uuid.UUID
	Email     string
	RequestID string
}

// Store 是 API 层依赖的最小持久化接口。
type Store interface {
	Ping(ctx context.Context) error
	Close()

	CreateUser(ctx context.Context, p CreateUserParams) (model.User, error)
	GetUserByEmail(ctx context.Context, email string) (model.User, error)
	GetUser(ctx context.Context, id uuid.UUID) (model.User, error)
	CountUsers(ctx context.Context) (int, error)
	// ListUsers 返回全部用户元数据（PasswordHash 不序列化），供平台管理员治理页使用。
	ListUsers(ctx context.Context) ([]model.User, error)
	SetUserPlatformAdmin(ctx context.Context, userID uuid.UUID, admin bool) (model.User, error)
	// UpdateUserStatus 修改账号 ACTIVE/DISABLED；禁用时同时更新 password_changed_at 让旧会话失效。
	UpdateUserStatus(ctx context.Context, userID uuid.UUID, status string, changedAt time.Time) (model.User, error)
	// UpdateUserPassword 更新密码哈希与修改时间；旧签发会话据此失效（新会话由调用方重新签发）。
	UpdateUserPassword(ctx context.Context, userID uuid.UUID, passwordHash string, changedAt time.Time) (model.User, error)
	// 自助找回密码：创建令牌会使该用户此前未使用的重置令牌全部失效；消费令牌时原子更新密码并标记已使用。
	CreatePasswordResetToken(ctx context.Context, userID uuid.UUID, tokenHash string, expiresAt time.Time) error
	ConsumePasswordResetToken(ctx context.Context, tokenHash, passwordHash string, now time.Time) (model.User, error)

	CreateSpaceWithOwner(ctx context.Context, name, slug, spaceType string, ownerID uuid.UUID) (model.Space, error)
	TransferSpaceOwner(ctx context.Context, spaceID, newOwnerID uuid.UUID) (model.Space, error)
	GetSpace(ctx context.Context, id uuid.UUID) (model.Space, error)
	ListSpacesForUser(ctx context.Context, userID uuid.UUID) ([]model.SpaceWithRole, error)
	GetMembership(ctx context.Context, spaceID, userID uuid.UUID) (model.Membership, error)
	AddMember(ctx context.Context, spaceID, userID uuid.UUID, role string) (model.Member, error)
	AddMemberWithRole(ctx context.Context, spaceID, userID, roleID uuid.UUID) (model.Member, error)
	UpdateMemberRole(ctx context.Context, spaceID, userID, roleID uuid.UUID) (model.Member, error)
	RemoveMember(ctx context.Context, spaceID, userID uuid.UUID) error
	ListMembers(ctx context.Context, spaceID uuid.UUID) ([]model.Member, error)

	ListRoles(ctx context.Context, spaceID uuid.UUID) ([]model.Role, error)
	GetRole(ctx context.Context, spaceID, roleID uuid.UUID) (model.Role, error)
	GetSystemRole(ctx context.Context, name string) (model.Role, error)
	CreateRole(ctx context.Context, role model.Role) (model.Role, error)
	UpdateRole(ctx context.Context, spaceID, roleID uuid.UUID, name, description string, permissions []string) (model.Role, error)
	DeleteRole(ctx context.Context, spaceID, roleID uuid.UUID) error

	CreateInvitation(ctx context.Context, inv model.Invitation) (model.Invitation, error)
	ListInvitations(ctx context.Context, spaceID uuid.UUID) ([]model.Invitation, error)
	GetInvitationByTokenHash(ctx context.Context, tokenHash string) (model.Invitation, error)
	RevokeInvitation(ctx context.Context, spaceID, id uuid.UUID) (model.Invitation, error)
	ResendInvitation(ctx context.Context, spaceID, id uuid.UUID, tokenHash string, expiresAt time.Time) (model.Invitation, error)
	AcceptInvitation(ctx context.Context, p AcceptInvitationParams) (model.Invitation, model.Member, error)
	RegisterWithInvitation(ctx context.Context, p RegisterWithInvitationParams) (model.User, model.Invitation, model.Member, error)

	CreateCredential(ctx context.Context, c model.Credential) (model.Credential, error)
	ListCredentials(ctx context.Context, spaceID uuid.UUID) ([]model.Credential, error)
	GetCredential(ctx context.Context, spaceID, credentialID uuid.UUID) (model.Credential, error)
	UpdateCredentialPayload(ctx context.Context, spaceID, credentialID uuid.UUID, payloadEnc string, fingerprint string) (model.Credential, error)
	RotateCredential(ctx context.Context, spaceID, credentialID uuid.UUID, payloadEnc, fingerprint, baseURL string) (model.Credential, error)
	RevokeCredential(ctx context.Context, spaceID, credentialID uuid.UUID) error

	CreateTarget(ctx context.Context, t model.Target) (model.Target, error)
	CreateTargetWithCredential(ctx context.Context, t model.Target, c model.Credential) (model.Target, error)
	ListTargets(ctx context.Context, spaceID uuid.UUID) ([]model.Target, error)
	GetTarget(ctx context.Context, spaceID, targetID uuid.UUID) (model.Target, error)
	UpdateTargetProbe(ctx context.Context, spaceID, targetID uuid.UUID, status string, quota json.RawMessage, probedAt time.Time) (model.Target, error)
	DeleteTarget(ctx context.Context, spaceID, targetID uuid.UUID) error

	InsertAuditEvent(ctx context.Context, e model.AuditEvent) error
	ListAuditEvents(ctx context.Context, spaceID uuid.UUID, limit int) ([]model.AuditEvent, error)
	// ListAuditEventsForExport 按时间范围导出空间审计事件（时间升序，最多 limit 条）。
	ListAuditEventsForExport(ctx context.Context, spaceID uuid.UUID, from, to time.Time, limit int) ([]model.AuditEvent, error)
	// 数据保留维护：普通 API 不调用；audit_event 的清理在同一事务内写审计留痕。
	CountAuditEventsBefore(ctx context.Context, before time.Time) (int64, error)
	CountBuildLogsBefore(ctx context.Context, before time.Time) (int64, error)
	CountApprovalRequestsBefore(ctx context.Context, before time.Time) (int64, error)
	CountAutoDeployAttemptsBefore(ctx context.Context, before time.Time) (int64, error)
	PurgeAuditEventsBefore(ctx context.Context, before time.Time, summary func(PurgeStats) model.AuditEvent) (PurgeStats, error)
	PurgeBuildLogsBefore(ctx context.Context, before time.Time) (PurgeStats, error)
	// PurgeApprovalRequestsBefore 删除已结束且结束/更新时间早于 before 的审批请求（PENDING 永不清理）；投票级联删除。
	PurgeApprovalRequestsBefore(ctx context.Context, before time.Time) (PurgeStats, error)
	// PurgeAutoDeployAttemptsBefore 删除创建时间早于 before 的自动发布尝试记录。
	PurgeAutoDeployAttemptsBefore(ctx context.Context, before time.Time) (PurgeStats, error)

	// 平台系统设置（key 级 upsert；secret 值由 API 层加密后传入）。
	ListSystemSettings(ctx context.Context) ([]model.SystemSetting, error)
	UpsertSystemSetting(ctx context.Context, s model.SystemSetting) (model.SystemSetting, error)

	InsertStateTransition(ctx context.Context, t model.StateTransition) error
	ListStateTransitions(ctx context.Context, resourceType string, resourceID uuid.UUID) ([]model.StateTransition, error)

	CreateProject(ctx context.Context, p model.Project, sc model.SourceConnection) (model.Project, error)
	GetProject(ctx context.Context, spaceID, projectID uuid.UUID) (model.Project, error)
	ListProjects(ctx context.Context, spaceID uuid.UUID) ([]model.Project, error)
	UpdateProjectValidated(ctx context.Context, projectID uuid.UUID, status string, validatedAt time.Time) (model.Project, error)
	UpdateProjectConfig(ctx context.Context, spaceID, projectID uuid.UUID, name, dockerfilePath, imageRepo string, targetID, registryCredentialID *uuid.UUID, buildTimeoutSeconds *int, maxConcurrentBuilds int, autoDeployEnabled bool, autoDeployRefs []string, defaultBranch string, status string, validatedAt *time.Time, window model.ProjectDeployWindow) (model.Project, error)
	// ListDeployWindowProjects 返回所有启用定时发布窗口的项目（跨空间，供调度器扫描）。
	ListDeployWindowProjects(ctx context.Context) ([]model.Project, error)
	// ClaimDeployWindowRun 原子抢占窗口触发权：last_run 为空或早于 windowStart 才成功。
	ClaimDeployWindowRun(ctx context.Context, projectID uuid.UUID, windowStart time.Time) (bool, error)
	GetSourceConnection(ctx context.Context, projectID uuid.UUID) (model.SourceConnection, error)

	// 项目环境：有序部署环境（dev/staging/prod...），每个环境绑定一个 target。
	ListProjectEnvironments(ctx context.Context, spaceID, projectID uuid.UUID) ([]model.ProjectEnvironment, error)
	// ReplaceProjectEnvironments 整体替换环境列表，并把 project.target_id 同步为首个环境的 target（空列表清空）。
	ReplaceProjectEnvironments(ctx context.Context, spaceID, projectID uuid.UUID, envs []model.ProjectEnvironment) (model.Project, []model.ProjectEnvironment, error)

	// 环境审批：受保护环境进入前创建 PENDING 请求，收集到 required_approvals 个不同审批人同意后执行。
	CreatePromotionApproval(ctx context.Context, a model.PromotionApproval) (model.PromotionApproval, error)
	GetPromotionApproval(ctx context.Context, spaceID, projectID, approvalID uuid.UUID) (model.PromotionApproval, error)
	ListPromotionApprovals(ctx context.Context, spaceID, projectID uuid.UUID, status string, limit int) ([]model.PromotionApproval, error)
	VotePromotionApproval(ctx context.Context, approvalID, userID uuid.UUID, email, displayName, decision, comment string, at time.Time) (model.PromotionApproval, error)
	CancelPromotionApproval(ctx context.Context, spaceID, projectID, approvalID uuid.UUID, note string, at time.Time) (model.PromotionApproval, error)
	SetPromotionApprovalExecution(ctx context.Context, approvalID uuid.UUID, deploymentID *uuid.UUID, execError string, at time.Time) (model.PromotionApproval, error)
	// RemindPromotionApproval 人工催办待审批请求：校验状态/有效期/冷却时间，累加催办次数并返回最新记录。
	RemindPromotionApproval(ctx context.Context, spaceID, projectID, approvalID uuid.UUID, at time.Time, cooldown time.Duration) (model.PromotionApproval, error)
	// ExpirePromotionApprovals 原子把到期仍为 PENDING 的审批标记为 EXPIRED 并返回（多副本只会处理一次）。
	ExpirePromotionApprovals(ctx context.Context, now time.Time) ([]model.PromotionApproval, error)
	// ClaimPromotionApprovalReminders 原子领取即将过期且未提醒过的 PENDING 审批并标记 expiry_reminded_at。
	ClaimPromotionApprovalReminders(ctx context.Context, now time.Time) ([]model.PromotionApproval, error)

	// PR/MR 预览环境：配置在 project.preview_*，预览记录保存构建/部署/清理状态。
	UpdateProjectPreview(ctx context.Context, spaceID, projectID uuid.UUID, enabled bool, ttlMinutes int, settings model.PreviewSettings) (model.Project, error)
	UpsertProjectPreview(ctx context.Context, p model.ProjectPreview) (model.ProjectPreview, error)
	GetProjectPreviewByNumber(ctx context.Context, projectID uuid.UUID, prNumber int) (model.ProjectPreview, error)
	GetProjectPreviewByBuild(ctx context.Context, buildID uuid.UUID) (model.ProjectPreview, error)
	UpdateProjectPreviewDeploy(ctx context.Context, id uuid.UUID, status string, deploymentID *uuid.UUID, url, errorCode, errorDetail string, at time.Time) (model.ProjectPreview, error)
	UpdateProjectPreviewGate(ctx context.Context, id uuid.UUID, status string, approvals, required int, detail, sha string, at time.Time) (model.ProjectPreview, error)
	RenewProjectPreview(ctx context.Context, id uuid.UUID, expiresAt, at time.Time) (model.ProjectPreview, error)
	CloseProjectPreview(ctx context.Context, id uuid.UUID, status, errorDetail string, at time.Time) (model.ProjectPreview, error)
	ListProjectPreviews(ctx context.Context, spaceID, projectID uuid.UUID, limit int) ([]model.ProjectPreview, error)
	// ClaimExpiredProjectPreviews 原子领取到期未关闭的预览并标记 EXPIRED（多副本只会处理一次）。
	ClaimExpiredProjectPreviews(ctx context.Context, now time.Time, limit int) ([]model.ProjectPreview, error)
	// ClaimExpiringProjectPreviews 原子领取即将到期且未提醒过的预览并标记 expires_reminded_at。
	ClaimExpiringProjectPreviews(ctx context.Context, now, before time.Time, limit int) ([]model.ProjectPreview, error)

	// 项目级 Webhook：按项目 ID 跨空间查找（公开回调入口使用），配置更新与触发记录。
	GetProjectByID(ctx context.Context, projectID uuid.UUID) (model.Project, error)
	// UpdateProjectWebhook 更新启用状态与 ref 白名单；secretEnc 为 nil 表示保留原密钥，空字符串表示清除。
	UpdateProjectWebhook(ctx context.Context, spaceID, projectID uuid.UUID, enabled bool, refs []string, secretEnc *string) (model.Project, error)
	MarkProjectWebhookTriggered(ctx context.Context, projectID, buildID uuid.UUID, at time.Time) error

	// v3 引导层：跳过/完成状态与内置示例项目清理。
	GetOnboardingState(ctx context.Context, spaceID, userID uuid.UUID) (model.OnboardingState, error)
	UpsertOnboardingState(ctx context.Context, state model.OnboardingState) (model.OnboardingState, error)
	ResetDemoProject(ctx context.Context, spaceID, projectID uuid.UUID) error
	DeleteDemoProject(ctx context.Context, spaceID, projectID uuid.UUID) error

	CreateBuild(ctx context.Context, b model.Build) (model.Build, bool, error)
	GetBuild(ctx context.Context, buildID uuid.UUID) (model.Build, error)
	GetBuildByIdempotencyKey(ctx context.Context, key string) (model.Build, error)
	ListBuildsByProject(ctx context.Context, projectID uuid.UUID, limit int) ([]model.Build, error)
	ClaimBuild(ctx context.Context, runnerID string, lease time.Duration) (model.Build, bool, error)
	UpdateBuildStatus(ctx context.Context, buildID uuid.UUID, from, to, errorCode, errorDetail string, finished bool) (model.Build, error)
	UpdateBuildStage(ctx context.Context, buildID uuid.UUID, from, to string) (model.Build, error)
	UpdateBuildSnapshot(ctx context.Context, buildID uuid.UUID, snapshotHash string, size int64) error
	SetBuildCanceled(ctx context.Context, buildID uuid.UUID) (model.Build, error)
	HeartbeatBuild(ctx context.Context, buildID uuid.UUID, runnerID string, lease time.Duration) (bool, error)

	// Runner 注册/心跳与排空：claim、构建心跳与结果上报都会刷新 last_seen_at。
	UpsertRunnerHeartbeat(ctx context.Context, runnerID, version, hostname string, at time.Time) (model.Runner, error)
	ListRunners(ctx context.Context) ([]model.Runner, error)
	SetRunnerDraining(ctx context.Context, runnerID string, draining bool) (model.Runner, error)
	// IssueRunnerToken 为指定 Runner ID 签发/轮换独立 Token（只存哈希与前缀）；返回是否已有旧 Token。
	IssueRunnerToken(ctx context.Context, runnerID, tokenHash, tokenPrefix string, at time.Time) (model.Runner, bool, error)
	// RevokeRunnerToken 吊销指定 Runner 的独立 Token；不存在或当前无 Token 返回 ErrNotFound。
	RevokeRunnerToken(ctx context.Context, runnerID string, at time.Time) (model.Runner, error)
	// VerifyRunnerToken 按 Token 哈希查找未吊销的 Runner 并刷新最近使用时间。
	VerifyRunnerToken(ctx context.Context, tokenHash string, at time.Time) (model.Runner, error)
	AppendBuildLogs(ctx context.Context, buildID uuid.UUID, lines []string) error
	ListBuildLogs(ctx context.Context, buildID uuid.UUID, afterID int64, limit int) ([]model.BuildLog, error)
	InsertImageArtifact(ctx context.Context, a model.ImageArtifact) (model.ImageArtifact, error)
	UpdateImageArtifactAttestation(ctx context.Context, a model.ImageArtifact) (model.ImageArtifact, error)
	ListArtifactsByBuild(ctx context.Context, buildID uuid.UUID) ([]model.ImageArtifact, error)
	GetImageArtifact(ctx context.Context, artifactID uuid.UUID) (model.ImageArtifact, error)
	ListProjectImages(ctx context.Context, projectID uuid.UUID) ([]model.ProjectImage, error)
	LatestSucceededBuild(ctx context.Context, projectID uuid.UUID) (model.Build, error)

	CreateDeploymentSpec(ctx context.Context, spec model.DeploymentSpec) (model.DeploymentSpec, error)
	GetDeploymentSpec(ctx context.Context, specID uuid.UUID) (model.DeploymentSpec, error)
	LatestDeploymentSpec(ctx context.Context, projectID uuid.UUID) (model.DeploymentSpec, error)
	UpdateDeploymentSpec(ctx context.Context, spec model.DeploymentSpec) (model.DeploymentSpec, error)
	SupersedeOpenSpecs(ctx context.Context, projectID, keepID uuid.UUID) ([]uuid.UUID, error)

	CreateDeployPlan(ctx context.Context, plan model.DeployPlan) (model.DeployPlan, error)
	GetDeployPlanByHash(ctx context.Context, planHash string) (model.DeployPlan, error)
	GetLatestPlanForProject(ctx context.Context, projectID, targetID uuid.UUID, namespace string) (model.DeployPlan, error)
	InvalidateOpenPlansForSpec(ctx context.Context, specID uuid.UUID, reason string) (int, error)
	ListPlanHosts(ctx context.Context, spaceID, targetID uuid.UUID, namespace string, excludeProjectID uuid.UUID) ([]string, error)
	UseDeployPlan(ctx context.Context, planID uuid.UUID) (bool, error)

	CreateDeployment(ctx context.Context, d model.Deployment) (model.Deployment, error)
	// CreateDeploymentFromPlan 在 (target_id, namespace) advisory lock 内原子占用 plan、
	// 校验无进行中的部署、计算 revision 并写入 deployment。
	CreateDeploymentFromPlan(ctx context.Context, d model.Deployment) (model.Deployment, error)
	GetDeployment(ctx context.Context, deploymentID uuid.UUID) (model.Deployment, error)
	ListDeploymentsByProject(ctx context.Context, projectID uuid.UUID, limit int) ([]model.Deployment, error)
	NextRevision(ctx context.Context, targetID uuid.UUID, namespace, appName string) (int, error)
	UpdateDeploymentStatus(ctx context.Context, deploymentID uuid.UUID, from, to, errorCode, errorDetail string, health json.RawMessage, started, finished bool) (model.Deployment, error)
	LatestSuccessfulDeployment(ctx context.Context, targetID uuid.UUID, namespace, appName string, beforeRevision int) (model.Deployment, error)
	// ListSuccessfulDeploymentsBefore 返回同目标/namespace/应用下早于 beforeRevision 的成功 revision（降序），用于任意历史回滚与候选展示。
	ListSuccessfulDeploymentsBefore(ctx context.Context, targetID uuid.UUID, namespace, appName string, beforeRevision, limit int) ([]model.Deployment, error)
	// LatestSuccessfulDeploymentByEnvironment 返回项目指定环境最近一次成功部署；
	// 旧部署 environment 为空时按 targetID 匹配。
	LatestSuccessfulDeploymentByEnvironment(ctx context.Context, projectID uuid.UUID, environment string, targetID uuid.UUID) (model.Deployment, error)
	// ClaimAutoPromotion 原子抢占某成功部署的自动晋级触发权，保证同一部署只自动晋级一次。
	ClaimAutoPromotion(ctx context.Context, deploymentID uuid.UUID) (bool, error)
	AppendDeploymentEvent(ctx context.Context, event model.DeploymentEvent) (model.DeploymentEvent, error)
	ListDeploymentEvents(ctx context.Context, deploymentID uuid.UUID, afterID int64, limit int) ([]model.DeploymentEvent, error)

	// 构建成功后自动发布的尝试记录（一个构建最多一条）。
	CreateAutoDeployAttempt(ctx context.Context, a model.AutoDeployAttempt) (model.AutoDeployAttempt, error)
	UpdateAutoDeployAttempt(ctx context.Context, id uuid.UUID, status, reasonCode, reason string, deploymentID *uuid.UUID) (model.AutoDeployAttempt, error)
	GetAutoDeployAttemptByBuild(ctx context.Context, buildID uuid.UUID) (model.AutoDeployAttempt, error)

	// 通知订阅：空间级渠道（projectID 为空）与项目级渠道。
	CreateNotificationChannel(ctx context.Context, ch model.NotificationChannel) (model.NotificationChannel, error)
	UpdateNotificationChannel(ctx context.Context, ch model.NotificationChannel) (model.NotificationChannel, error)
	DeleteNotificationChannel(ctx context.Context, spaceID, channelID uuid.UUID) error
	GetNotificationChannel(ctx context.Context, spaceID, channelID uuid.UUID) (model.NotificationChannel, error)
	// ListNotificationChannels 返回空间级渠道；projectID 非空时同时返回该项目的渠道。
	ListNotificationChannels(ctx context.Context, spaceID uuid.UUID, projectID *uuid.UUID) ([]model.NotificationChannel, error)
	UpdateNotificationChannelResult(ctx context.Context, channelID uuid.UUID, status, message string) error

	// P1-lite 平台镜像自升级。
	CreateSystemUpgrade(ctx context.Context, u model.SystemUpgrade) (model.SystemUpgrade, error)
	GetSystemUpgrade(ctx context.Context, id uuid.UUID) (model.SystemUpgrade, error)
	GetSystemUpgradeByHash(ctx context.Context, planHash string) (model.SystemUpgrade, error)
	GetActiveSystemUpgrade(ctx context.Context, namespace, deployment string) (model.SystemUpgrade, error)
	ListSystemUpgrades(ctx context.Context, limit int) ([]model.SystemUpgrade, error)
	ListOpenSystemUpgrades(ctx context.Context) ([]model.SystemUpgrade, error)
	SupersedePendingSystemUpgrades(ctx context.Context, namespace, deployment string) (int, error)
	ConfirmSystemUpgrade(ctx context.Context, id uuid.UUID, planHash, jobName, backupRef string, acknowledged bool, approvedBy uuid.UUID) (model.SystemUpgrade, error)
	TransitionSystemUpgrade(ctx context.Context, id uuid.UUID, from, to, phase, errorCode, errorDetail string, started, finished bool) (model.SystemUpgrade, error)
	AbortSystemUpgrade(ctx context.Context, id uuid.UUID) (model.SystemUpgrade, error)

	// 数据任务：项目级一次性任务配置与执行记录。
	ListDataTasks(ctx context.Context, spaceID, projectID uuid.UUID) ([]model.DataTask, error)
	GetDataTask(ctx context.Context, spaceID, projectID, taskID uuid.UUID) (model.DataTask, error)
	CreateDataTask(ctx context.Context, task model.DataTask) (model.DataTask, error)
	UpdateDataTask(ctx context.Context, task model.DataTask) (model.DataTask, error)
	// DeleteDataTask 删除任务配置；存在 QUEUED/RUNNING 的执行时返回 ErrDataTaskInProgress。
	DeleteDataTask(ctx context.Context, spaceID, projectID, taskID uuid.UUID) error
	// ListDataTaskRuns 返回项目最近执行记录（taskID 非空时仅该任务），按创建时间倒序。
	ListDataTaskRuns(ctx context.Context, spaceID, projectID uuid.UUID, taskID *uuid.UUID, limit int) ([]model.DataTaskRun, error)
	GetDataTaskRun(ctx context.Context, spaceID, projectID, taskID, runID uuid.UUID) (model.DataTaskRun, error)
	// CreateDataTaskRun 创建执行记录；同一任务存在活动执行时返回 ErrDataTaskInProgress。
	CreateDataTaskRun(ctx context.Context, run model.DataTaskRun) (model.DataTaskRun, error)
	UpdateDataTaskRun(ctx context.Context, runID uuid.UUID, status, errorCode, errorDetail, logText string, started, finished bool) (model.DataTaskRun, error)

	// Agent Token：机器身份元数据与撤销；密钥只存加盐哈希。
	CreateAgentToken(ctx context.Context, token model.AgentToken) (model.AgentToken, error)
	GetAgentToken(ctx context.Context, tokenID uuid.UUID) (model.AgentToken, error)
	ListAgentTokens(ctx context.Context, spaceID uuid.UUID) ([]model.AgentToken, error)
	// ListAgentTokensByCreator 返回指定用户创建的 Agent Token（跨空间，自服务页使用）。
	ListAgentTokensByCreator(ctx context.Context, creatorID uuid.UUID) ([]model.AgentToken, error)
	RevokeAgentToken(ctx context.Context, spaceID, tokenID uuid.UUID, at time.Time) (model.AgentToken, error)
	// RevokeAgentTokenByCreator 仅允许创建者撤销自己的 Token。
	RevokeAgentTokenByCreator(ctx context.Context, tokenID, creatorID uuid.UUID, at time.Time) (model.AgentToken, error)
	TouchAgentToken(ctx context.Context, tokenID uuid.UUID, at time.Time) error

	// CLI 设备授权请求：仅保存 device_code 哈希，批准后一次性兑换 Agent Token。
	CreateCLIAuthRequest(ctx context.Context, req model.CLIAuthRequest) (model.CLIAuthRequest, error)
	GetCLIAuthRequestByUserCode(ctx context.Context, userCode string) (model.CLIAuthRequest, error)
	GetCLIAuthRequestByDeviceCodeHash(ctx context.Context, hash string) (model.CLIAuthRequest, error)
	// ApproveCLIAuthRequest 把 PENDING 请求标记为 APPROVED；状态不符或已过期返回 ErrCLIAuthNotPending。
	ApproveCLIAuthRequest(ctx context.Context, userCode string, userID, spaceID, roleID uuid.UUID, scopes []string, now time.Time) (model.CLIAuthRequest, error)
	// DenyCLIAuthRequest 把 PENDING 请求标记为 DENIED；状态不符或已过期返回 ErrCLIAuthNotPending。
	DenyCLIAuthRequest(ctx context.Context, userCode string, now time.Time) (model.CLIAuthRequest, error)
	// ConsumeCLIAuthRequest 原子地把 APPROVED 请求标记为 CONSUMED 并写入对应的 Agent Token。
	ConsumeCLIAuthRequest(ctx context.Context, deviceCodeHash string, now time.Time, token model.AgentToken) (model.CLIAuthRequest, model.AgentToken, error)

	// Agent 写操作幂等键：Begin 返回已存在的记录与是否新建；Complete 写回响应。
	BeginIdempotency(ctx context.Context, rec IdempotencyRecord) (*IdempotencyRecord, bool, error)
	CompleteIdempotency(ctx context.Context, tokenID uuid.UUID, method, path, key string, status int, contentType string, body []byte) error
	DeleteIdempotency(ctx context.Context, tokenID uuid.UUID, method, path, key string) error
}

// IdempotencyRecord 是 Agent Token 写操作的幂等记录。
type IdempotencyRecord struct {
	TokenID             uuid.UUID
	Method              string
	Path                string
	Key                 string
	RequestHash         string
	State               string
	ResponseStatus      int
	ResponseContentType string
	ResponseBody        []byte
	CreatedAt           time.Time
	ExpiresAt           time.Time
}
