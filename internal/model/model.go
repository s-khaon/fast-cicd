// SPDX-License-Identifier: Apache-2.0

// Package model 定义 M0 最小数据模型（对应方案第 5 章）。
package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// 空间成员角色。
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleViewer = "viewer"
)

// 系统角色名称（全局种子，space_id 为空）。
var SystemRoleNames = []string{RoleOwner, RoleAdmin, RoleMember, RoleViewer}

// Role 对应 role 表；系统角色 SpaceID 为空且不可编辑。
type Role struct {
	ID          uuid.UUID  `json:"id"`
	SpaceID     *uuid.UUID `json:"space_id,omitempty"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Permissions []string   `json:"permissions"`
	IsSystem    bool       `json:"is_system"`
	CreatedBy   *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// 空间类型。
const (
	SpacePersonal = "personal"
	SpaceTeam     = "team"
)

// 凭证类型。
const (
	CredentialKubeconfig  = "kubeconfig"
	CredentialSAToken     = "sa_token"
	CredentialGit         = "git"
	CredentialGitLab      = "gitlab"
	CredentialSSH         = "ssh"
	CredentialRegistry    = "registry"
	CredentialBuildSecret = "build_secret"
)

// 目标状态。
const (
	TargetUnverified = "UNVERIFIED"
	TargetVerified   = "VERIFIED"
	TargetDegraded   = "DEGRADED"
)

// User 对应 user 表。
type User struct {
	ID              uuid.UUID `json:"id"`
	Email           string    `json:"email"`
	PasswordHash    string    `json:"-"`
	DisplayName     string    `json:"display_name"`
	Status          string    `json:"status"`
	IsPlatformAdmin bool      `json:"is_platform_admin"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Space 对应 space 表。
type Space struct {
	ID          uuid.UUID `json:"id"`
	Type        string    `json:"type"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	OwnerUserID uuid.UUID `json:"owner_user_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SpaceWithRole 用于「当前用户可见空间」列表。
type SpaceWithRole struct {
	Space
	Role        string    `json:"role"`
	RoleID      uuid.UUID `json:"role_id"`
	Permissions []string  `json:"permissions"`
}

// Membership 对应 membership 表。
type Membership struct {
	ID          uuid.UUID `json:"id"`
	SpaceID     uuid.UUID `json:"space_id"`
	UserID      uuid.UUID `json:"user_id"`
	Role        string    `json:"role"`
	RoleID      uuid.UUID `json:"role_id"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"created_at"`
}

// Member 是带用户信息的成员视图。
type Member struct {
	UserID      uuid.UUID `json:"user_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	RoleID      uuid.UUID `json:"role_id"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"created_at"`
}

// 邀请状态（由数据库字段推导，不单独落库）。
const (
	InvitationPending  = "pending"
	InvitationAccepted = "accepted"
	InvitationExpired  = "expired"
	InvitationRevoked  = "revoked"
)

// Invitation 对应 invitation 表。TokenHash 永不序列化到 API。
type Invitation struct {
	ID            uuid.UUID  `json:"id"`
	SpaceID       uuid.UUID  `json:"space_id"`
	Email         string     `json:"email"`
	Role          string     `json:"role"`
	RoleID        uuid.UUID  `json:"role_id"`
	TokenHash     string     `json:"-"`
	InvitedBy     uuid.UUID  `json:"invited_by"`
	InvitedByName string     `json:"invited_by_name,omitempty"`
	ExpiresAt     time.Time  `json:"expires_at"`
	AcceptedAt    *time.Time `json:"accepted_at,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	LastSentAt    time.Time  `json:"last_sent_at"`
	Status        string     `json:"status"`
}

// Credential 对应 credential 表；PayloadEnc 永不序列化到 API。
type Credential struct {
	ID          uuid.UUID  `json:"id"`
	SpaceID     uuid.UUID  `json:"space_id"`
	OwnerUserID uuid.UUID  `json:"owner_user_id"`
	Visibility  string     `json:"visibility"`
	Type        string     `json:"type"`
	BaseURL     string     `json:"base_url,omitempty"`
	AllowedUses []string   `json:"allowed_uses"`
	PayloadEnc  string     `json:"-"`
	Fingerprint string     `json:"fingerprint"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Target 对应 k3s_target 表。
type Target struct {
	ID            uuid.UUID       `json:"id"`
	SpaceID       uuid.UUID       `json:"space_id"`
	Name          string          `json:"name"`
	APIServer     string          `json:"api_server"`
	CredentialID  uuid.UUID       `json:"credential_id"`
	Namespace     string          `json:"namespace"`
	IngressClass  string          `json:"ingress_class"`
	BaseDomain    string          `json:"base_domain"`
	Status        string          `json:"status"`
	QuotaSnapshot json.RawMessage `json:"quota_snapshot,omitempty"`
	LastProbedAt  *time.Time      `json:"last_probed_at,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}

// StateTransition 对应 state_transition 表（方案 2.1：禁止原地改状态）。
type StateTransition struct {
	ID           uuid.UUID  `json:"id"`
	SpaceID      *uuid.UUID `json:"space_id,omitempty"`
	ResourceType string     `json:"resource_type"`
	ResourceID   uuid.UUID  `json:"resource_id"`
	FromState    string     `json:"from_state"`
	ToState      string     `json:"to_state"`
	ActorID      *uuid.UUID `json:"actor_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

// SystemSetting 对应 system_setting 表；secret 的 Value 是 AES-GCM 密文，永不序列化。
type SystemSetting struct {
	Key       string     `json:"key"`
	Value     string     `json:"-"`
	IsSecret  bool       `json:"is_secret"`
	UpdatedBy *uuid.UUID `json:"updated_by,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
	Version   int        `json:"version"`
}

// OnboardingState 只保存用户显式跳过/完成；四步进度由真实资源推导。
type OnboardingState struct {
	SpaceID     uuid.UUID  `json:"space_id"`
	UserID      uuid.UUID  `json:"user_id"`
	SkippedAt   *time.Time `json:"skipped_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// AuditEvent 对应 audit_event 表（append-only）。
type AuditEvent struct {
	ID           uuid.UUID  `json:"id"`
	SpaceID      *uuid.UUID `json:"space_id,omitempty"`
	ActorID      *uuid.UUID `json:"actor_id,omitempty"`
	Action       string     `json:"action"`
	ResourceType string     `json:"resource_type"`
	ResourceID   string     `json:"resource_id"`
	Result       string     `json:"result"`
	RequestID    string     `json:"request_id"`
	CreatedAt    time.Time  `json:"created_at"`
}

// Project 对应 project 表。
type Project struct {
	ID                   uuid.UUID  `json:"id"`
	SpaceID              uuid.UUID  `json:"space_id"`
	Name                 string     `json:"name"`
	AppName              string     `json:"app_name"`
	SourceKind           string     `json:"source_kind"`
	RepoRef              string     `json:"repo_ref"`
	DockerfilePath       string     `json:"dockerfile_path"`
	TargetID             *uuid.UUID `json:"target_id,omitempty"`
	SourceCredentialID   *uuid.UUID `json:"source_credential_id,omitempty"`
	RegistryCredentialID *uuid.UUID `json:"registry_credential_id,omitempty"`
	ImageRepository      string     `json:"image_repository"`
	// BuildTimeoutSeconds 是项目级构建超时；为空时回退全局 runtime.build_timeout。
	BuildTimeoutSeconds *int `json:"build_timeout_seconds,omitempty"`
	// AutoDeployEnabled 是项目级「构建成功后自动发布」开关，默认关闭，不影响手动部署。
	AutoDeployEnabled bool `json:"auto_deploy_enabled"`
	// AutoDeployRefs 限定触发自动发布的分支或 tag；为空表示任意 ref 都触发。
	AutoDeployRefs []string `json:"auto_deploy_refs"`
	// DeployWindow* 是项目级「定时发布窗口」：窗口内自动发布最近一次成功构建的镜像。
	// Start/End 是 HH:MM；Start > End 表示跨午夜窗口；Days 是 0-6 逗号列表（0=周日），空表示每天；
	// TZ 是 IANA 时区名，空表示服务器本地时区；LastRun 记录窗口触发权被抢占的时间。
	DeployWindowEnabled bool       `json:"deploy_window_enabled"`
	DeployWindowStart   string     `json:"deploy_window_start"`
	DeployWindowEnd     string     `json:"deploy_window_end"`
	DeployWindowDays    string     `json:"deploy_window_days"`
	DeployWindowTZ      string     `json:"deploy_window_tz"`
	DeployWindowLastRun *time.Time `json:"deploy_window_last_run,omitempty"`
	Status              string     `json:"status"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// ProjectDeployWindow 是定时发布窗口的持久化字段，独立成结构便于 UpdateProjectConfig 传参。
type ProjectDeployWindow struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"`
	End     string `json:"end"`
	Days    string `json:"days"`
	TZ      string `json:"tz"`
}

// SourceConnection 对应 source_connection 表。
type SourceConnection struct {
	ID              uuid.UUID  `json:"id"`
	ProjectID       uuid.UUID  `json:"project_id"`
	Kind            string     `json:"kind"`
	Endpoint        string     `json:"endpoint"`
	Path            string     `json:"path"`
	DefaultBranch   string     `json:"default_branch"`
	LastValidatedAt *time.Time `json:"last_validated_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// 构建状态与来源类型。
const (
	BuildQueued    = "QUEUED"
	BuildBuilding  = "BUILDING"
	BuildPushing   = "PUSHING"
	BuildSucceeded = "SUCCEEDED"
	BuildFailed    = "FAILED"
	BuildTimeout   = "TIMEOUT"

	SourceGitHub = "github"
	SourceGitLab = "gitlab"
	SourceSSH    = "ssh_path"
	SourceDemo   = "demo"

	ProjectDraft    = "DRAFT"
	ProjectReady    = "READY"
	ProjectDisabled = "DISABLED"
)

// 构建失败分类（对外稳定错误码）。
const (
	ErrDockerfileSyntax       = "DOCKERFILE_SYNTAX"
	ErrBaseImagePull          = "BASE_IMAGE_PULL"
	ErrProxyUnreachable       = "PROXY_UNREACHABLE"
	ErrRegistryAuth           = "REGISTRY_AUTH"
	ErrRegistryUnreachable    = "REGISTRY_UNREACHABLE"
	ErrRegistryDigestMismatch = "REGISTRY_DIGEST_MISMATCH"
	ErrRegistryQuota          = "REGISTRY_QUOTA"
	ErrBuildTimeout           = "TIMEOUT"
	ErrDiskFull               = "DISK_FULL"
	ErrBuildFailed            = "BUILD_FAILED"
	ErrCanceled               = "CANCELED"
	ErrSnapshotFailed         = "SNAPSHOT_FAILED"
	ErrArchiveTooLarge        = "ARCHIVE_TOO_LARGE"
	ErrSourceAuth             = "SOURCE_AUTH_FAILED"
	ErrSourcePath             = "PATH_NOT_FOUND"
	ErrSourceUnreachable      = "SOURCE_UNREACHABLE"
	ErrHostKeyMismatch        = "HOST_KEY_MISMATCH"
	ErrNoDockerfile           = "NO_DOCKERFILE"
)

// Build 对应 build 表（含 M1 扩展字段）。
type Build struct {
	ID              uuid.UUID       `json:"id"`
	SpaceID         uuid.UUID       `json:"space_id"`
	ProjectID       uuid.UUID       `json:"project_id"`
	CommitSHA       string          `json:"commit_sha"`
	SnapshotHash    string          `json:"snapshot_hash"`
	Ref             string          `json:"ref"`
	IdempotencyKey  string          `json:"idempotency_key"`
	Status          string          `json:"status"`
	ErrorCode       string          `json:"error_code"`
	ErrorDetail     string          `json:"error_detail"`
	ConfigJSON      json.RawMessage `json:"-"`
	BuildArgs       json.RawMessage `json:"build_args"`
	SnapshotBytes   int64           `json:"snapshot_bytes"`
	RunnerID        string          `json:"runner_id,omitempty"`
	CancelRequested bool            `json:"cancel_requested"`
	LeaseExpiresAt  *time.Time      `json:"lease_expires_at,omitempty"`
	StartedAt       *time.Time      `json:"started_at,omitempty"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// BuildLog 是构建日志行（build_log 表）。
type BuildLog struct {
	ID        int64     `json:"id"`
	BuildID   uuid.UUID `json:"build_id"`
	Line      string    `json:"line"`
	CreatedAt time.Time `json:"created_at"`
}

// BuildSecretRef 引用空间内用于 BuildKit secret 的凭证。
type BuildSecretRef struct {
	ID           string    `json:"id"`
	CredentialID uuid.UUID `json:"credential_id"`
}

// BuildTarget 是一次构建中的一个 Dockerfile → 镜像仓库映射。
type BuildTarget struct {
	DockerfilePath  string `json:"dockerfile_path"`
	ImageRepository string `json:"image_repository"`
}

// BuildConfig 是构建触发时的不可变配置快照（不含凭证明文）。
type BuildConfig struct {
	SourceKind           string            `json:"source_kind"`
	Endpoint             string            `json:"endpoint"`
	RepoRef              string            `json:"repo_ref"`
	Path                 string            `json:"path"`
	Ref                  string            `json:"ref"`
	CommitSHA            string            `json:"commit_sha"`
	DockerfilePath       string            `json:"dockerfile_path"`
	SourceCredentialID   uuid.UUID         `json:"source_credential_id"`
	RegistryCredentialID uuid.UUID         `json:"registry_credential_id"`
	ImageRepository      string            `json:"image_repository"`
	BuildArgs            map[string]string `json:"build_args"`
	Secrets              []BuildSecretRef  `json:"secrets"`
	TimeoutSeconds       int               `json:"timeout_seconds"`
	// Targets 支持一个仓库内多个 Dockerfile 同时构建；为空时回退到单 DockerfilePath。
	Targets []BuildTarget `json:"targets,omitempty"`
}

// ImageArtifact 对应 image_artifact 表。
type ImageArtifact struct {
	ID             uuid.UUID `json:"id"`
	BuildID        uuid.UUID `json:"build_id"`
	Registry       string    `json:"registry"`
	Repository     string    `json:"repository"`
	Tag            string    `json:"tag"`
	Tags           []string  `json:"tags"`
	DockerfilePath string    `json:"dockerfile_path"`
	Digest         string    `json:"digest"`
	Size           int64     `json:"size"`
	CreatedAt      time.Time `json:"created_at"`
}

// ProjectImage 是项目镜像列表项：每个 Dockerfile/仓库组合下最近一次成功构建的镜像。
type ProjectImage struct {
	ImageArtifact
	CommitSHA      string    `json:"commit_sha"`
	Ref            string    `json:"ref"`
	BuildCreatedAt time.Time `json:"build_created_at"`
}

// DeploymentSpec 状态（方案 2.1 状态机）。
const (
	SpecDraft          = "DRAFT"
	SpecNeedsInput     = "NEEDS_INPUT"
	SpecPendingConfirm = "PENDING_CONFIRM"
	SpecConfirmed      = "CONFIRMED"
	SpecSuperseded     = "SUPERSEDED"
)

// M2 相关错误码。
const (
	ErrSpecNotConfirmable = "SPEC_NOT_CONFIRMABLE"
	ErrPlanExpired        = "PLAN_EXPIRED"
	ErrPlanInvalidated    = "PLAN_INVALIDATED"
	ErrPlanUsed           = "PLAN_USED"
	ErrAIUnavailable      = "AI_UNAVAILABLE"
	ErrAIInvalidOutput    = "AI_INVALID_OUTPUT"
	ErrAIDisabled         = "AI_DISABLED"
	ErrNoTarget           = "TARGET_REQUIRED"
	ErrNoBuild            = "BUILD_NOT_FOUND"
	ErrImageNotPushed     = "IMAGE_NOT_PUSHED"
)

// DeploymentSpec 对应 deployment_spec 表（含 M2 扩展字段）。
type DeploymentSpec struct {
	ID              uuid.UUID       `json:"id"`
	SpaceID         uuid.UUID       `json:"space_id"`
	ProjectID       uuid.UUID       `json:"project_id"`
	ImageArtifactID uuid.UUID       `json:"image_artifact_id"`
	Revision        int             `json:"revision"`
	AppSpecJSON     json.RawMessage `json:"app_spec"`
	AppSpecHash     string          `json:"app_spec_hash"`
	EvidenceJSON    json.RawMessage `json:"evidence"`
	EvidenceHash    string          `json:"evidence_hash"`
	ValidationJSON  json.RawMessage `json:"validation"`
	Status          string          `json:"status"`
	AIProvider      string          `json:"ai_provider"`
	AIModel         string          `json:"ai_model"`
	CreatedBy       *uuid.UUID      `json:"created_by,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// Deployment 状态（方案 2.1 状态机）。
const (
	DeployQueued     = "QUEUED"
	DeployDeploying  = "DEPLOYING"
	DeploySucceeded  = "SUCCEEDED"
	DeployFailed     = "FAILED"
	DeployRolledBack = "ROLLED_BACK"
)

// Deployment 对应 deployment 表（含 M3 扩展字段）。
type Deployment struct {
	ID           uuid.UUID       `json:"id"`
	SpaceID      uuid.UUID       `json:"space_id"`
	ProjectID    uuid.UUID       `json:"project_id"`
	SpecID       uuid.UUID       `json:"spec_id"`
	PlanID       uuid.UUID       `json:"plan_id"`
	PlanHash     string          `json:"plan_hash"`
	TargetID     uuid.UUID       `json:"target_id"`
	Namespace    string          `json:"namespace"`
	AppName      string          `json:"app_name"`
	Revision     int             `json:"revision"`
	ImageDigest  string          `json:"image_digest"`
	Status       string          `json:"status"`
	ErrorCode    string          `json:"error_code"`
	ErrorDetail  string          `json:"error_detail"`
	AppSpecJSON  json.RawMessage `json:"app_spec"`
	ManifestYAML string          `json:"-"`
	HealthResult json.RawMessage `json:"health_result"`
	LogRef       string          `json:"log_ref"`
	RollbackOf   *uuid.UUID      `json:"rollback_of,omitempty"`
	// TriggerBuildID 非空表示该部署由对应构建成功后自动触发。
	TriggerBuildID *uuid.UUID `json:"trigger_build_id,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// DeploymentEvent 是部署时间线与 Pod 日志快照。
type DeploymentEvent struct {
	ID           int64     `json:"id"`
	DeploymentID uuid.UUID `json:"deployment_id"`
	Phase        string    `json:"phase"`
	Message      string    `json:"message"`
	CreatedAt    time.Time `json:"created_at"`
}

// 自动发布尝试状态。
const (
	AutoDeployStarted   = "STARTED"
	AutoDeploySucceeded = "SUCCEEDED"
	AutoDeployFailed    = "FAILED"
	AutoDeploySkipped   = "SKIPPED"
)

// AutoDeployAttempt 记录一次「构建成功后自动发布」的尝试与结果，用于站内提醒与追溯。
type AutoDeployAttempt struct {
	ID           uuid.UUID  `json:"id"`
	SpaceID      uuid.UUID  `json:"space_id"`
	ProjectID    uuid.UUID  `json:"project_id"`
	BuildID      uuid.UUID  `json:"build_id"`
	Ref          string     `json:"ref"`
	Status       string     `json:"status"`
	ReasonCode   string     `json:"reason_code,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	DeploymentID *uuid.UUID `json:"deployment_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// 通知渠道类型。
const (
	NotifyKindFeishu   = "feishu"
	NotifyKindDingTalk = "dingtalk"
	NotifyKindEmail    = "email"
)

// 可订阅的通知事件：构建与发布结果各自独立订阅。
const (
	NotifyEventBuildSucceeded  = "build.succeeded"
	NotifyEventBuildFailed     = "build.failed"
	NotifyEventDeploySucceeded = "deploy.succeeded"
	NotifyEventDeployFailed    = "deploy.failed"
)

// NotifyEvents 是全部支持订阅的事件（顺序稳定，供前端渲染）。
var NotifyEvents = []string{
	NotifyEventBuildSucceeded,
	NotifyEventBuildFailed,
	NotifyEventDeploySucceeded,
	NotifyEventDeployFailed,
}

// 通知发送结果。
const (
	NotifyStatusSuccess = "SUCCESS"
	NotifyStatusFailed  = "FAILED"
)

// NotificationChannel 是空间级或项目级的通知渠道。
// ProjectID 为空表示空间级；项目级渠道只接收该项目的事件。
// SecretEnc 是飞书/钉钉加签密钥的密文，永不序列化到 API。
type NotificationChannel struct {
	ID         uuid.UUID  `json:"id"`
	SpaceID    uuid.UUID  `json:"space_id"`
	ProjectID  *uuid.UUID `json:"project_id,omitempty"`
	Kind       string     `json:"kind"`
	Name       string     `json:"name"`
	Target     string     `json:"target"`
	SecretEnc  string     `json:"-"`
	HasSecret  bool       `json:"has_secret"`
	Events     []string   `json:"events"`
	Enabled    bool       `json:"enabled"`
	LastStatus string     `json:"last_status,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	LastSentAt *time.Time `json:"last_sent_at,omitempty"`
	CreatedBy  *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Subscribed 判断渠道是否订阅了某个事件。
func (c NotificationChannel) Subscribed(event string) bool {
	if !c.Enabled {
		return false
	}
	for _, item := range c.Events {
		if item == event {
			return true
		}
	}
	return false
}

// P1-lite 平台镜像自升级状态。
const (
	UpgradePendingConfirm    = "PENDING_CONFIRM"
	UpgradeSuperseded        = "SUPERSEDED"
	UpgradeApproved          = "APPROVED"
	UpgradeRunning           = "RUNNING"
	UpgradeSucceeded         = "SUCCEEDED"
	UpgradeFailedPreflight   = "FAILED_PREFLIGHT"
	UpgradeFailedRolledBack  = "FAILED_ROLLED_BACK"
	UpgradeFailedRollbackReq = "FAILED_ROLLBACK_REQUIRED"
	UpgradeAborted           = "ABORTED"
	UpgradeStale             = "STALE"
	UpgradeScopeImageOnly    = "image_only"
	UpgradeScopeFull         = "full"
)

// SystemUpgrade 对应 system_upgrade 表（P1-lite 只使用 image_only）。
type SystemUpgrade struct {
	ID             uuid.UUID  `json:"id"`
	Scope          string     `json:"scope"`
	Namespace      string     `json:"namespace"`
	DeploymentName string     `json:"deployment_name"`
	FromImage      string     `json:"from_image"`
	ToImage        string     `json:"to_image"`
	FromDigest     string     `json:"from_digest"`
	ToDigest       string     `json:"to_digest"`
	PlanHash       string     `json:"plan_hash"`
	Status         string     `json:"status"`
	Phase          string     `json:"phase"`
	JobName        string     `json:"job_name"`
	BackupRef      string     `json:"backup_ref"`
	MigrationAck   bool       `json:"migration_ack"`
	ErrorCode      string     `json:"error_code"`
	ErrorDetail    string     `json:"error_detail"`
	RollbackOf     *uuid.UUID `json:"rollback_of,omitempty"`
	RequestedBy    *uuid.UUID `json:"requested_by,omitempty"`
	ApprovedBy     *uuid.UUID `json:"approved_by,omitempty"`
	ExpiresAt      time.Time  `json:"expires_at"`
	UsedAt         *time.Time `json:"used_at,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type DeployPlan struct {
	ID                uuid.UUID  `json:"id"`
	SpaceID           uuid.UUID  `json:"space_id"`
	SpecID            uuid.UUID  `json:"spec_id"`
	PlanHash          string     `json:"plan_hash"`
	AppSpecHash       string     `json:"app_spec_hash"`
	ImageDigest       string     `json:"image_digest"`
	TargetID          uuid.UUID  `json:"target_id"`
	Namespace         string     `json:"namespace"`
	IngressHost       string     `json:"ingress_host,omitempty"`
	ManifestYAML      string     `json:"-"`
	ManifestHash      string     `json:"manifest_hash"`
	DiffYAML          string     `json:"diff"`
	ExpiresAt         time.Time  `json:"expires_at"`
	UsedAt            *time.Time `json:"used_at,omitempty"`
	InvalidatedAt     *time.Time `json:"invalidated_at,omitempty"`
	InvalidatedReason string     `json:"invalidated_reason,omitempty"`
	ConfirmedBy       uuid.UUID  `json:"confirmed_by"`
	CreatedAt         time.Time  `json:"created_at"`
}
