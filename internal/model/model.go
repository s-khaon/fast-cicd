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
	ID                uuid.UUID  `json:"id"`
	Email             string     `json:"email"`
	PasswordHash      string     `json:"-"`
	DisplayName       string     `json:"display_name"`
	Status            string     `json:"status"`
	IsPlatformAdmin   bool       `json:"is_platform_admin"`
	PasswordChangedAt *time.Time `json:"-"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// PasswordResetToken 是一次性找回密码令牌；数据库只保存 token 哈希。
type PasswordResetToken struct {
	ID        uuid.UUID  `json:"id"`
	UserID    uuid.UUID  `json:"user_id"`
	TokenHash string     `json:"-"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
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
	// UsageCount 仅在列表响应中计算：被 target / 项目引用的总数（不落库）。
	UsageCount int `json:"usage_count,omitempty"`
}

// CredentialTargetRef 是引用凭证的 K8s target 摘要。
type CredentialTargetRef struct {
	ID        uuid.UUID `json:"id"`
	Name      string    `json:"name"`
	Namespace string    `json:"namespace"`
	Status    string    `json:"status"`
}

// CredentialProjectRef 是引用凭证的项目摘要。
type CredentialProjectRef struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// CredentialReferences 汇总空间内对某个凭证的引用关系，用于轮换/撤销前影响提示。
type CredentialReferences struct {
	Targets          []CredentialTargetRef  `json:"targets"`
	SourceProjects   []CredentialProjectRef `json:"source_projects"`
	RegistryProjects []CredentialProjectRef `json:"registry_projects"`
}

// Total 返回引用总数。
func (r CredentialReferences) Total() int {
	return len(r.Targets) + len(r.SourceProjects) + len(r.RegistryProjects)
}

// Target 对应 k3s_target 表。
type Target struct {
	ID        uuid.UUID `json:"id"`
	SpaceID   uuid.UUID `json:"space_id"`
	Name      string    `json:"name"`
	APIServer string    `json:"api_server"`
	// EffectiveAPIServer 仅在当前进程启用连接覆盖且与存储地址不同时返回。
	EffectiveAPIServer string          `json:"effective_api_server,omitempty"`
	CredentialID       uuid.UUID       `json:"credential_id"`
	Namespace          string          `json:"namespace"`
	IngressClass       string          `json:"ingress_class"`
	BaseDomain         string          `json:"base_domain"`
	Status             string          `json:"status"`
	QuotaSnapshot      json.RawMessage `json:"quota_snapshot,omitempty"`
	LastProbedAt       *time.Time      `json:"last_probed_at,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

// PR/MR 预览环境状态。
const (
	PreviewPending   = "PENDING"
	PreviewDeploying = "DEPLOYING"
	PreviewActive    = "ACTIVE"
	PreviewFailed    = "FAILED"
	PreviewClosed    = "CLOSED"
	PreviewExpired   = "EXPIRED"
)

// ProjectPreview 是一个 GitHub PR / GitLab MR 的临时预览环境记录。
type ProjectPreview struct {
	ID           uuid.UUID  `json:"id"`
	SpaceID      uuid.UUID  `json:"space_id"`
	ProjectID    uuid.UUID  `json:"project_id"`
	Provider     string     `json:"provider"`
	PRNumber     int        `json:"pr_number"`
	Title        string     `json:"title"`
	SourceBranch string     `json:"source_branch,omitempty"`
	TargetBranch string     `json:"target_branch,omitempty"`
	Ref          string     `json:"ref,omitempty"`
	CommitSHA    string     `json:"commit_sha,omitempty"`
	Status       string     `json:"status"`
	BuildID      *uuid.UUID `json:"build_id,omitempty"`
	DeploymentID *uuid.UUID `json:"deployment_id,omitempty"`
	TargetID     *uuid.UUID `json:"target_id,omitempty"`
	Environment  string     `json:"environment,omitempty"`
	Namespace    string     `json:"namespace,omitempty"`
	AppName      string     `json:"app_name"`
	Host         string     `json:"host,omitempty"`
	URL          string     `json:"url,omitempty"`
	ErrorCode    string     `json:"error_code,omitempty"`
	ErrorDetail  string     `json:"error_detail,omitempty"`
	LastEventAt  time.Time  `json:"last_event_at"`
	ExpiresAt    time.Time  `json:"expires_at"`
	// ExpiresRemindedAt 记录到期提醒已发送时间，避免重复提醒；续期后清空。
	ExpiresRemindedAt *time.Time `json:"expires_reminded_at,omitempty"`
	// Gate* 是 PR 审批门禁状态：预览部署成功且达到必需审批人数后为 SUCCESS。
	GateStatus    string     `json:"gate_status,omitempty"`
	GateApprovals int        `json:"gate_approvals"`
	GateRequired  int        `json:"gate_required"`
	GateDetail    string     `json:"gate_detail,omitempty"`
	GateUpdatedAt *time.Time `json:"gate_updated_at,omitempty"`
	GateSHA       string     `json:"gate_sha,omitempty"`
	ClosedAt      *time.Time `json:"closed_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

// PR/MR 审批门禁状态。
const (
	PreviewGatePending = "PENDING"
	PreviewGateSuccess = "SUCCESS"
	PreviewGateFailure = "FAILURE"
)

// PreviewSettings 是项目级 PR/MR 预览环境增强配置。
type PreviewSettings struct {
	Env                   string
	Replicas              int
	CPURequest            string
	CPULimit              string
	MemoryRequest         string
	MemoryLimit           string
	GateEnabled           bool
	GateRequiredApprovals int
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

// Runner 是构建执行器的注册与心跳状态。支持部署级共享 Runner Token（兼容旧配置）
// 以及平台管理员为单个 Runner 签发的独立 Token（数据库只保存哈希与前缀）。
type Runner struct {
	ID              string     `json:"id"`
	Version         string     `json:"version"`
	Hostname        string     `json:"hostname,omitempty"`
	Draining        bool       `json:"draining"`
	Status          string     `json:"status,omitempty"`
	LastSeenAt      time.Time  `json:"last_seen_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	ActiveBuildID   *uuid.UUID `json:"active_build_id,omitempty"`
	HasToken        bool       `json:"has_token"`
	TokenPrefix     string     `json:"token_prefix,omitempty"`
	TokenHash       string     `json:"-"`
	TokenCreatedAt  *time.Time `json:"token_created_at,omitempty"`
	TokenLastUsedAt *time.Time `json:"token_last_used_at,omitempty"`
	TokenRevokedAt  *time.Time `json:"token_revoked_at,omitempty"`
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
	ID             uuid.UUID  `json:"id"`
	SpaceID        *uuid.UUID `json:"space_id,omitempty"`
	ActorID        *uuid.UUID `json:"actor_id,omitempty"`
	ActorType      string     `json:"actor_type,omitempty"`
	TokenID        *uuid.UUID `json:"token_id,omitempty"`
	TokenName      string     `json:"token_name,omitempty"`
	OperationID    string     `json:"operation_id,omitempty"`
	IdempotencyKey string     `json:"idempotency_key,omitempty"`
	Replayed       bool       `json:"replayed,omitempty"`
	Action         string     `json:"action"`
	ResourceType   string     `json:"resource_type"`
	ResourceID     string     `json:"resource_id"`
	Result         string     `json:"result"`
	RequestID      string     `json:"request_id"`
	CreatedAt      time.Time  `json:"created_at"`
}

// AgentToken 是机器身份元数据；明文密钥只在创建时返回一次，库中仅存加盐哈希。
type AgentToken struct {
	ID               uuid.UUID   `json:"id"`
	SpaceID          uuid.UUID   `json:"space_id"`
	Name             string      `json:"name"`
	TokenPrefix      string      `json:"token_prefix"`
	SecretHash       string      `json:"-"`
	RoleID           uuid.UUID   `json:"role_id"`
	Scopes           []string    `json:"scopes"`
	ProjectIDs       []uuid.UUID `json:"project_ids"`
	EnvironmentNames []string    `json:"environment_names"`
	ExpiresAt        *time.Time  `json:"expires_at,omitempty"`
	RevokedAt        *time.Time  `json:"revoked_at,omitempty"`
	LastUsedAt       *time.Time  `json:"last_used_at,omitempty"`
	CreatedBy        uuid.UUID   `json:"created_by"`
	CreatedAt        time.Time   `json:"created_at"`
	UpdatedAt        time.Time   `json:"updated_at"`
}

// CLIAuthRequest 是 CLI 设备授权请求：浏览器批准后由 CLI 一次性兑换 Agent Token。
type CLIAuthRequest struct {
	ID             uuid.UUID  `json:"id"`
	DeviceCodeHash string     `json:"-"`
	UserCode       string     `json:"user_code"`
	ClientName     string     `json:"client_name"`
	Status         string     `json:"status"`
	UserID         *uuid.UUID `json:"user_id,omitempty"`
	SpaceID        *uuid.UUID `json:"space_id,omitempty"`
	RoleID         *uuid.UUID `json:"role_id,omitempty"`
	Scopes         []string   `json:"scopes"`
	ExpiresAt      time.Time  `json:"expires_at"`
	ApprovedAt     *time.Time `json:"approved_at,omitempty"`
	ConsumedAt     *time.Time `json:"consumed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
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
	// MaxConcurrentBuilds 是项目级活动构建上限（BUILDING/PUSHING），0 表示不限制。
	MaxConcurrentBuilds int `json:"max_concurrent_builds"`
	// AutoDeployEnabled 是项目级「构建成功后自动发布」开关，默认关闭，不影响手动部署。
	AutoDeployEnabled bool `json:"auto_deploy_enabled"`
	// AutoDeployRefs 限定触发自动发布的分支或 tag；为空表示任意 ref 都触发。
	AutoDeployRefs []string `json:"auto_deploy_refs"`
	// Webhook* 是项目级自动构建配置：接收 GitHub/GitLab push/tag 与 PR/MR 事件。
	// SecretEnc 加密保存用于校验签名/令牌，接口永不回显；Refs 为空表示所有分支/tag。
	WebhookEnabled         bool       `json:"webhook_enabled"`
	WebhookRefs            []string   `json:"webhook_refs"`
	WebhookSecretEnc       string     `json:"-"`
	WebhookLastTriggeredAt *time.Time `json:"webhook_last_triggered_at,omitempty"`
	WebhookLastBuildID     *uuid.UUID `json:"webhook_last_build_id,omitempty"`
	// Preview* 是 PR/MR 临时预览环境配置：默认关闭，TTL 默认 1440 分钟（15-10080）。
	PreviewEnabled    bool `json:"preview_enabled"`
	PreviewTTLMinutes int  `json:"preview_ttl_minutes"`
	// PreviewEnv 是注入预览容器的 KEY=VALUE 行；Preview 资源字段为空/0 表示沿用生成结果。
	PreviewEnv           string `json:"preview_env"`
	PreviewReplicas      int    `json:"preview_replicas"`
	PreviewCPURequest    string `json:"preview_cpu_request"`
	PreviewCPULimit      string `json:"preview_cpu_limit"`
	PreviewMemoryRequest string `json:"preview_memory_request"`
	PreviewMemoryLimit   string `json:"preview_memory_limit"`
	// PRGateEnabled 开启后，预览与审批数会写入代码托管平台的 fast-cicd/preview 提交状态。
	PRGateEnabled           bool `json:"pr_gate_enabled"`
	PRGateRequiredApprovals int  `json:"pr_gate_required_approvals"`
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

// ProjectEnvironment 是项目的部署环境（dev / staging / prod 等），按 position 升序形成晋级链。
type ProjectEnvironment struct {
	ID        uuid.UUID `json:"id"`
	SpaceID   uuid.UUID `json:"space_id"`
	ProjectID uuid.UUID `json:"project_id"`
	Name      string    `json:"name"`
	TargetID  uuid.UUID `json:"target_id"`
	Position  int       `json:"position"`
	// AutoPromote 表示当前环境部署成功后自动晋级到下一个环境（最后一个环境不允许开启）。
	AutoPromote bool `json:"auto_promote"`
	// ApprovalRequired 表示进入该环境的部署/晋级需要 approval_count 个不同审批人同意；默认关闭。
	ApprovalRequired bool `json:"approval_required"`
	ApprovalCount    int  `json:"approval_count"`
	// ApprovalTTLMinutes 是待审批请求的有效期（分钟），默认 1440（24 小时），过期自动转为 EXPIRED。
	ApprovalTTLMinutes int `json:"approval_ttl_minutes"`
	// Virtual 表示由旧项目 project.target_id 合成的默认环境，尚未持久化。
	Virtual   bool      `json:"virtual,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// 环境审批状态与投票决定。
const (
	ApprovalPending  = "PENDING"
	ApprovalApproved = "APPROVED"
	ApprovalRejected = "REJECTED"
	ApprovalCanceled = "CANCELED"
	ApprovalExpired  = "EXPIRED"

	ApprovalVoteApprove = "APPROVE"
	ApprovalVoteReject  = "REJECT"
)

// PromotionApproval 是一次环境部署/晋级审批请求。
type PromotionApproval struct {
	ID                 uuid.UUID               `json:"id"`
	SpaceID            uuid.UUID               `json:"space_id"`
	ProjectID          uuid.UUID               `json:"project_id"`
	SourceDeploymentID *uuid.UUID              `json:"source_deployment_id,omitempty"`
	FromEnvironment    string                  `json:"from_environment,omitempty"`
	TargetEnvironment  string                  `json:"target_environment"`
	TargetID           uuid.UUID               `json:"target_id"`
	SpecID             uuid.UUID               `json:"spec_id"`
	ImageDigest        string                  `json:"image_digest"`
	RequiredApprovals  int                     `json:"required_approvals"`
	Status             string                  `json:"status"`
	RequestedBy        *uuid.UUID              `json:"requested_by,omitempty"`
	RequestedByTokenID *uuid.UUID              `json:"requested_by_token_id,omitempty"`
	DecisionNote       string                  `json:"decision_note,omitempty"`
	DeploymentID       *uuid.UUID              `json:"deployment_id,omitempty"`
	ExecutionError     string                  `json:"execution_error,omitempty"`
	DecidedAt          *time.Time              `json:"decided_at,omitempty"`
	ExpiresAt          time.Time               `json:"expires_at"`
	LastRemindedAt     *time.Time              `json:"last_reminded_at,omitempty"`
	ReminderCount      int                     `json:"reminder_count"`
	ExpiryRemindedAt   *time.Time              `json:"expiry_reminded_at,omitempty"`
	Votes              []PromotionApprovalVote `json:"votes"`
	CreatedAt          time.Time               `json:"created_at"`
	UpdatedAt          time.Time               `json:"updated_at"`
}

// PromotionApprovalVote 是一名审批人的同意/拒绝记录。
type PromotionApprovalVote struct {
	ApprovalID    uuid.UUID `json:"approval_id"`
	UserID        uuid.UUID `json:"user_id"`
	ApproverEmail string    `json:"approver_email,omitempty"`
	ApproverName  string    `json:"approver_display_name,omitempty"`
	Decision      string    `json:"decision"`
	Comment       string    `json:"comment,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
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
	ID           uuid.UUID `json:"id"`
	SpaceID      uuid.UUID `json:"space_id"`
	ProjectID    uuid.UUID `json:"project_id"`
	CommitSHA    string    `json:"commit_sha"`
	SnapshotHash string    `json:"snapshot_hash"`
	Ref          string    `json:"ref"`
	// RefKind 记录触发 ref 的类型（branch/tag），旧构建可能为空。
	RefKind         string          `json:"ref_kind,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key"`
	Status          string          `json:"status"`
	ErrorCode       string          `json:"error_code"`
	ErrorDetail     string          `json:"error_detail"`
	ConfigJSON      json.RawMessage `json:"-"`
	BuildArgs       json.RawMessage `json:"build_args"`
	SnapshotBytes   int64           `json:"snapshot_bytes"`
	RunnerID        string          `json:"runner_id,omitempty"`
	ClaimCount      int             `json:"claim_count"`
	CancelRequested bool            `json:"cancel_requested"`
	LeaseExpiresAt  *time.Time      `json:"lease_expires_at,omitempty"`
	StartedAt       *time.Time      `json:"started_at,omitempty"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// 构建 ref 类型常量。
const (
	BuildRefKindBranch = "branch"
	BuildRefKindTag    = "tag"
)

// AutoDeployRule 是项目级自动发布规则：按 ref 类型与模式匹配，并选择部署环境。
type AutoDeployRule struct {
	ID          uuid.UUID `json:"id"`
	SpaceID     uuid.UUID `json:"space_id"`
	ProjectID   uuid.UUID `json:"project_id"`
	Name        string    `json:"name"`
	RefKind     string    `json:"ref_kind"`
	MatchMode   string    `json:"match_mode"`
	Pattern     string    `json:"pattern"`
	Environment string    `json:"environment"`
	Priority    int       `json:"priority"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// 自动发布规则 ref 类型与匹配模式。
const (
	AutoDeployRefAny    = "any"
	AutoDeployRefBranch = "branch"
	AutoDeployRefTag    = "tag"

	AutoDeployMatchGlob  = "glob"
	AutoDeployMatchExact = "exact"
	AutoDeployMatchRegex = "regex"
)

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
	// Tags 是自定义镜像 tag；为空时由 buildTags 按 ref/commit 生成默认值。
	Tags []string `json:"tags,omitempty"`
	// Targets 支持一个仓库内多个 Dockerfile 同时构建；为空时回退到单 DockerfilePath。
	Targets []BuildTarget `json:"targets,omitempty"`
}

// ImageArtifact 对应 image_artifact 表。
type ImageArtifact struct {
	ID                   uuid.UUID  `json:"id"`
	BuildID              uuid.UUID  `json:"build_id"`
	Registry             string     `json:"registry"`
	Repository           string     `json:"repository"`
	Tag                  string     `json:"tag"`
	Tags                 []string   `json:"tags"`
	DockerfilePath       string     `json:"dockerfile_path"`
	Digest               string     `json:"digest"`
	Size                 int64      `json:"size"`
	SBOMFormat           string     `json:"sbom_format,omitempty"`
	SBOMDigest           string     `json:"sbom_digest,omitempty"`
	SBOMComponentCount   int        `json:"sbom_component_count,omitempty"`
	AttestationAlgorithm string     `json:"attestation_algorithm,omitempty"`
	AttestationKeyID     string     `json:"attestation_key_id,omitempty"`
	SignedAt             *time.Time `json:"signed_at,omitempty"`
	// SBOMJSON 与 AttestationPayload 仅在证明接口返回，列表接口不携带大字段。
	SBOMJSON             json.RawMessage `json:"-"`
	AttestationPayload   json.RawMessage `json:"-"`
	AttestationSignature string          `json:"-"`
	// AttestationStatus 是读取时校验得到的瞬态状态：VERIFIED/INVALID/UNSIGNED。
	AttestationStatus string    `json:"attestation_status,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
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
	// Environment 是生成该 spec 时选择的部署环境名；空表示旧流程/项目默认目标。
	Environment string     `json:"environment,omitempty"`
	CreatedBy   *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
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
	Environment  string          `json:"environment,omitempty"`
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
	// PromotedFrom 非空表示该部署由环境晋级（手动或自动）从指定部署产生。
	PromotedFrom *uuid.UUID `json:"promoted_from,omitempty"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// 以下字段不落库，由 API 层按 DeploymentSpec 关联镜像构建后填充，用于展示构建 ↔ 部署对应关系。
	BuildID     *uuid.UUID `json:"build_id,omitempty"`
	BuildCommit string     `json:"build_commit,omitempty"`
	BuildRef    string     `json:"build_ref,omitempty"`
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
	// AutoDeployPendingApproval 表示自动发布生成了受审批保护环境的待审批请求。
	AutoDeployPendingApproval = "PENDING_APPROVAL"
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
	NotifyEventBuildSucceeded   = "build.succeeded"
	NotifyEventBuildFailed      = "build.failed"
	NotifyEventDeploySucceeded  = "deploy.succeeded"
	NotifyEventDeployFailed     = "deploy.failed"
	NotifyEventApprovalRequest  = "approval.requested"
	NotifyEventApprovalReminded = "approval.reminded"
	NotifyEventApprovalApprove  = "approval.approved"
	NotifyEventApprovalReject   = "approval.rejected"
	NotifyEventApprovalExpired  = "approval.expired"
	NotifyEventPreviewExpiring  = "preview.expiring"
)

// NotifyEvents 是全部支持订阅的事件（顺序稳定，供前端渲染）。
var NotifyEvents = []string{
	NotifyEventBuildSucceeded,
	NotifyEventBuildFailed,
	NotifyEventDeploySucceeded,
	NotifyEventDeployFailed,
	NotifyEventApprovalRequest,
	NotifyEventApprovalReminded,
	NotifyEventApprovalApprove,
	NotifyEventApprovalReject,
	NotifyEventApprovalExpired,
	NotifyEventPreviewExpiring,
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
	Environment       string     `json:"environment,omitempty"`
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

// 数据任务（路线图 v1.6）：与工作负载发布解耦的一次性运维/数据任务编排与回滚。
const (
	DataTaskRunQueued    = "QUEUED"
	DataTaskRunRunning   = "RUNNING"
	DataTaskRunSucceeded = "SUCCEEDED"
	DataTaskRunFailed    = "FAILED"
	DataTaskRunTimedOut  = "TIMED_OUT"
)

// 数据任务执行类型：正向执行与回滚执行（回滚使用任务配置的 rollback_command）。
const (
	DataTaskKindForward  = "FORWARD"
	DataTaskKindRollback = "ROLLBACK"
)

// DataTask 是项目级数据任务配置。Image 为空时使用项目最近一次成功构建的镜像产物。
type DataTask struct {
	ID              uuid.UUID    `json:"id"`
	SpaceID         uuid.UUID    `json:"space_id"`
	ProjectID       uuid.UUID    `json:"project_id"`
	Name            string       `json:"name"`
	Description     string       `json:"description"`
	Environment     string       `json:"environment,omitempty"`
	Image           string       `json:"image"`
	SecretName      string       `json:"secret_name,omitempty"`
	Command         string       `json:"command"`
	RollbackCommand string       `json:"rollback_command,omitempty"`
	TimeoutSeconds  int          `json:"timeout_seconds"`
	LastRun         *DataTaskRun `json:"last_run,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
}

// DataTaskRun 记录一次数据任务执行；融合正向执行与回滚执行。
type DataTaskRun struct {
	ID             uuid.UUID  `json:"id"`
	SpaceID        uuid.UUID  `json:"space_id"`
	ProjectID      uuid.UUID  `json:"project_id"`
	TaskID         uuid.UUID  `json:"task_id"`
	TaskName       string     `json:"task_name,omitempty"`
	Kind           string     `json:"kind"`
	RollbackOf     *uuid.UUID `json:"rollback_of,omitempty"`
	Environment    string     `json:"environment,omitempty"`
	TargetID       uuid.UUID  `json:"target_id"`
	Namespace      string     `json:"namespace"`
	Image          string     `json:"image"`
	SecretName     string     `json:"secret_name,omitempty"`
	Command        string     `json:"command"`
	TimeoutSeconds int        `json:"timeout_seconds"`
	Status         string     `json:"status"`
	JobName        string     `json:"job_name,omitempty"`
	ErrorCode      string     `json:"error_code,omitempty"`
	ErrorDetail    string     `json:"error_detail,omitempty"`
	LogText        string     `json:"log_text,omitempty"`
	RequestedBy    *uuid.UUID `json:"requested_by,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}
