// SPDX-License-Identifier: Apache-2.0

// Package authz 提供静态权限目录、系统角色默认权限与集中式判定。
// 不引入第三方策略引擎；权限集合由 role 表持久化，owner 角色始终 bypass。
package authz

import (
	"sort"
	"strings"

	"github.com/fast-cicd/fast-cicd/internal/model"
)

// 权限常量。命名与路由动作保持一致，便于审计与 UI 展示。
const (
	SpaceRead       = "space.read"
	SpaceUpdate     = "space.update"
	SpaceDelete     = "space.delete"
	SpaceTransfer   = "space.transfer"
	SpaceOnboarding = "space.onboarding"

	MemberRead   = "member.read"
	MemberInvite = "member.invite"
	MemberUpdate = "member.update"
	MemberRemove = "member.remove"

	RoleRead   = "role.read"
	RoleManage = "role.manage"

	CredentialRead          = "credential.read"
	CredentialCreatePrivate = "credential.create_private"
	CredentialCreateShared  = "credential.create_shared"
	CredentialTestOwn       = "credential.test_own"
	CredentialTestShared    = "credential.test_shared"
	CredentialUpdateOwn     = "credential.update_own"
	CredentialUpdateShared  = "credential.update_shared"
	CredentialDeleteOwn     = "credential.delete_own"
	CredentialDeleteShared  = "credential.delete_shared"
	CredentialUse           = "credential.use"

	TargetRead   = "target.read"
	TargetCreate = "target.create"
	TargetUpdate = "target.update"
	TargetDelete = "target.delete"
	TargetTest   = "target.test"

	ProjectRead   = "project.read"
	ProjectCreate = "project.create"
	ProjectUpdate = "project.update"
	ProjectDelete = "project.delete"
	ProjectBuild  = "project.build"

	BuildRead    = "build.read"
	BuildTrigger = "build.trigger"
	BuildCancel  = "build.cancel"

	DeploymentRead     = "deployment.read"
	DeploymentCreate   = "deployment.create"
	DeploymentConfirm  = "deployment.confirm"
	DeploymentRollback = "deployment.rollback"
	DeploymentApprove  = "deployment.approve"

	DataTaskRead   = "data_task.read"
	DataTaskRun    = "data_task.run"
	DataTaskManage = "data_task.manage"

	RunnerRead   = "runner.read"
	RunnerManage = "runner.manage"

	NotificationRead   = "notification.read"
	NotificationManage = "notification.manage"

	AuditRead = "audit.read"

	// Agent Token 管理权限仅授予人类角色，永不出现在 Agent Token 可申请的 scope 中。
	AgentTokenRead   = "agent_token.read"
	AgentTokenManage = "agent_token.manage"
)

// AgentScopes 是 P0 允许授予 Agent Token 的 scope 目录，与权限名保持一致。
var AgentScopes = []string{
	ProjectRead,
	BuildRead,
	DeploymentRead,
	BuildTrigger,
	BuildCancel,
	ProjectBuild,
	DeploymentCreate,
	DeploymentConfirm,
	DeploymentRollback,
}

// IsAgentScope 判断权限是否可作为 Agent Token scope。
func IsAgentScope(perm string) bool {
	for _, p := range AgentScopes {
		if p == perm {
			return true
		}
	}
	return false
}

// PermissionDef 描述一个权限的展示信息。
type PermissionDef struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Group 是 UI 勾选用的权限分组。
type Group struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Permissions []PermissionDef `json:"permissions"`
}

// Catalog 是唯一的静态权限目录。
var Catalog = []Group{
	{Key: "space", Label: "空间", Permissions: []PermissionDef{
		{SpaceRead, "查看空间", "查看空间基本信息与导航"},
		{SpaceUpdate, "修改空间设置", "修改空间名称等设置"},
		{SpaceDelete, "删除空间", "仅 owner 可执行"},
		{SpaceTransfer, "转让空间", "仅 owner 可执行"},
		{SpaceOnboarding, "完成个人引导", "记录当前用户的空间引导状态"},
	}},
	{Key: "member", Label: "成员", Permissions: []PermissionDef{
		{MemberRead, "查看成员", "查看成员与邀请列表"},
		{MemberInvite, "邀请成员", "创建与重发邀请"},
		{MemberUpdate, "修改成员角色", "调整成员角色"},
		{MemberRemove, "移除成员", "移除空间成员"},
	}},
	{Key: "role", Label: "角色", Permissions: []PermissionDef{
		{RoleRead, "查看角色", "查看系统与自定义角色"},
		{RoleManage, "管理角色", "创建、编辑、删除、分配自定义角色；仅 owner"},
	}},
	{Key: "credential", Label: "凭证", Permissions: []PermissionDef{
		{CredentialRead, "查看凭证元数据", "只返回元数据，不返回明文"},
		{CredentialCreatePrivate, "创建 private 凭证", "仅创建者可见、可用"},
		{CredentialCreateShared, "创建 shared 凭证", "空间共享，仅 owner 管理"},
		{CredentialTestOwn, "测试自己的 private 凭证", ""},
		{CredentialTestShared, "测试 shared 凭证", ""},
		{CredentialUpdateOwn, "更新自己的 private 凭证", ""},
		{CredentialUpdateShared, "更新 shared 凭证", ""},
		{CredentialDeleteOwn, "删除自己的 private 凭证", ""},
		{CredentialDeleteShared, "删除 shared 凭证", ""},
		{CredentialUse, "使用凭证", "在项目、构建、部署中引用；不返回明文"},
	}},
	{Key: "target", Label: "K8s 目标", Permissions: []PermissionDef{
		{TargetRead, "查看 target", ""},
		{TargetCreate, "创建 target", ""},
		{TargetUpdate, "修改 target", ""},
		{TargetDelete, "删除 target", ""},
		{TargetTest, "测试 target", "权限自检与命名空间探测"},
	}},
	{Key: "project", Label: "项目", Permissions: []PermissionDef{
		{ProjectRead, "查看项目", ""},
		{ProjectCreate, "创建项目", ""},
		{ProjectUpdate, "修改项目", ""},
		{ProjectDelete, "删除项目", ""},
		{ProjectBuild, "构建项目", "触发项目构建"},
	}},
	{Key: "build", Label: "构建", Permissions: []PermissionDef{
		{BuildRead, "查看构建", ""},
		{BuildTrigger, "触发构建", ""},
		{BuildCancel, "取消构建", ""},
	}},
	{Key: "deployment", Label: "部署", Permissions: []PermissionDef{
		{DeploymentRead, "查看部署", ""},
		{DeploymentCreate, "创建部署", "生成并确认部署计划"},
		{DeploymentConfirm, "确认部署", ""},
		{DeploymentRollback, "回滚部署", ""},
		{DeploymentApprove, "审批晋级", "审批环境晋级/受保护环境部署请求，不能审批自己发起的请求"},
	}},
	{Key: "data_task", Label: "数据任务", Permissions: []PermissionDef{
		{DataTaskRead, "查看数据任务", "查看数据任务配置与执行记录日志"},
		{DataTaskRun, "执行数据任务", "在目标 namespace 执行数据任务与回滚"},
		{DataTaskManage, "管理数据任务", "创建、修改、删除数据任务配置"},
	}},
	{Key: "runner", Label: "Runner", Permissions: []PermissionDef{
		{RunnerRead, "查看 runner", ""},
		{RunnerManage, "管理 runner", ""},
	}},
	{Key: "notification", Label: "通知", Permissions: []PermissionDef{
		{NotificationRead, "查看通知渠道", "查看空间/项目的飞书、钉钉与邮件订阅"},
		{NotificationManage, "管理通知渠道", "新增、修改、删除渠道并发送测试通知"},
	}},
	{Key: "audit", Label: "审计", Permissions: []PermissionDef{
		{AuditRead, "查看/导出审计事件", "查看审计事件并按时间范围导出 CSV"},
	}},
	{Key: "agent_token", Label: "Agent Token", Permissions: []PermissionDef{
		{AgentTokenRead, "查看 Agent Token", "查看 Token 元数据（不含密钥）"},
		{AgentTokenManage, "管理 Agent Token", "创建与撤销 Agent Token；仅 owner 默认可用"},
	}},
}

// All 返回全部权限（排序）。
func All() []string {
	out := []string{}
	for _, g := range Catalog {
		for _, p := range g.Permissions {
			out = append(out, p.Key)
		}
	}
	sort.Strings(out)
	return out
}

// Valid 判断权限是否在目录中。
func Valid(perm string) bool {
	for _, g := range Catalog {
		for _, p := range g.Permissions {
			if p.Key == perm {
				return true
			}
		}
	}
	return false
}

// Normalize 去重、过滤非法权限并排序，避免客户端注入未知权限。
func Normalize(perms []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, p := range perms {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] || !Valid(p) {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// SystemPermissions 返回系统角色默认权限。owner 为全部权限。
func SystemPermissions(name string) []string {
	switch name {
	case model.RoleOwner:
		return All()
	case model.RoleAdmin:
		return Normalize([]string{
			SpaceRead, SpaceOnboarding, MemberRead, RoleRead,
			CredentialRead, CredentialCreatePrivate, CredentialCreateShared,
			CredentialTestOwn, CredentialTestShared, CredentialUpdateOwn, CredentialUpdateShared,
			CredentialDeleteOwn, CredentialDeleteShared, CredentialUse,
			TargetRead, TargetCreate, TargetUpdate, TargetDelete, TargetTest,
			ProjectRead, ProjectCreate, ProjectUpdate, ProjectDelete, ProjectBuild,
			BuildRead, BuildTrigger, BuildCancel,
			DeploymentRead, DeploymentCreate, DeploymentConfirm, DeploymentRollback, DeploymentApprove,
			DataTaskRead, DataTaskRun, DataTaskManage,
			RunnerRead, RunnerManage, AuditRead,
			NotificationRead, NotificationManage,
		})
	case model.RoleMember:
		return Normalize([]string{
			SpaceRead, SpaceOnboarding, MemberRead, RoleRead,
			CredentialRead, CredentialCreatePrivate, CredentialTestOwn, CredentialUpdateOwn, CredentialDeleteOwn, CredentialUse,
			TargetRead, TargetTest,
			ProjectRead, ProjectCreate, ProjectUpdate, ProjectBuild,
			BuildRead, BuildTrigger, BuildCancel,
			DeploymentRead, DeploymentCreate, DeploymentConfirm, DeploymentRollback,
			DataTaskRead, DataTaskRun,
			NotificationRead,
		})
	case model.RoleViewer:
		return Normalize([]string{
			SpaceRead, MemberRead, RoleRead, CredentialRead,
			TargetRead, ProjectRead, BuildRead, DeploymentRead, DataTaskRead, RunnerRead, AuditRead, NotificationRead,
		})
	default:
		return nil
	}
}

// Has 判断角色是否具备权限；owner 始终 bypass。
func Has(role model.Role, perm string) bool {
	if role.Name == model.RoleOwner && role.IsSystem {
		return true
	}
	for _, p := range role.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}

// HasAny 判断是否具备任一权限。
func HasAny(role model.Role, perms ...string) bool {
	for _, p := range perms {
		if Has(role, p) {
			return true
		}
	}
	return false
}

// CanGrant 校验授予者能否把 permissions 授予角色：不能授予自己不具备的权限，
// 且 role.manage、space.transfer、space.delete 只归 owner。
func CanGrant(actor model.Role, permissions []string) (string, bool) {
	for _, p := range permissions {
		if !Valid(p) {
			return p, false
		}
		if p == RoleManage || p == SpaceTransfer || p == SpaceDelete {
			return p, false
		}
		if !Has(actor, p) {
			return p, false
		}
	}
	return "", true
}

// IsOwnerRole 判断是否 owner 系统角色。
func IsOwnerRole(role model.Role) bool {
	return role.IsSystem && role.Name == model.RoleOwner
}
