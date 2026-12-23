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
	SetUserPlatformAdmin(ctx context.Context, userID uuid.UUID, admin bool) (model.User, error)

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
	PurgeAuditEventsBefore(ctx context.Context, before time.Time, summary func(PurgeStats) model.AuditEvent) (PurgeStats, error)
	PurgeBuildLogsBefore(ctx context.Context, before time.Time) (PurgeStats, error)

	// 平台系统设置（key 级 upsert；secret 值由 API 层加密后传入）。
	ListSystemSettings(ctx context.Context) ([]model.SystemSetting, error)
	UpsertSystemSetting(ctx context.Context, s model.SystemSetting) (model.SystemSetting, error)

	InsertStateTransition(ctx context.Context, t model.StateTransition) error
	ListStateTransitions(ctx context.Context, resourceType string, resourceID uuid.UUID) ([]model.StateTransition, error)

	CreateProject(ctx context.Context, p model.Project, sc model.SourceConnection) (model.Project, error)
	GetProject(ctx context.Context, spaceID, projectID uuid.UUID) (model.Project, error)
	ListProjects(ctx context.Context, spaceID uuid.UUID) ([]model.Project, error)
	UpdateProjectValidated(ctx context.Context, projectID uuid.UUID, status string, validatedAt time.Time) (model.Project, error)
	UpdateProjectConfig(ctx context.Context, spaceID, projectID uuid.UUID, name, dockerfilePath, imageRepo string, targetID, registryCredentialID *uuid.UUID, buildTimeoutSeconds *int, autoDeployEnabled bool, autoDeployRefs []string, defaultBranch string, status string, validatedAt *time.Time, window model.ProjectDeployWindow) (model.Project, error)
	// ListDeployWindowProjects 返回所有启用定时发布窗口的项目（跨空间，供调度器扫描）。
	ListDeployWindowProjects(ctx context.Context) ([]model.Project, error)
	// ClaimDeployWindowRun 原子抢占窗口触发权：last_run 为空或早于 windowStart 才成功。
	ClaimDeployWindowRun(ctx context.Context, projectID uuid.UUID, windowStart time.Time) (bool, error)
	GetSourceConnection(ctx context.Context, projectID uuid.UUID) (model.SourceConnection, error)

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
	AppendBuildLogs(ctx context.Context, buildID uuid.UUID, lines []string) error
	ListBuildLogs(ctx context.Context, buildID uuid.UUID, afterID int64, limit int) ([]model.BuildLog, error)
	InsertImageArtifact(ctx context.Context, a model.ImageArtifact) (model.ImageArtifact, error)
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
}
