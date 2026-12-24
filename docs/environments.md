# 多环境部署与晋级链

一个项目可以配置多个有序的部署环境（如 `dev` → `staging` → `prod`），每个环境绑定一个 Kubernetes `target`（集群 + namespace + 域名）。部署向导可选择环境；部署详情可把上一环境的成功部署一键晋级到下一环境，**复用原构建的镜像 digest，不重新构建**。

> 验证状态：环境配置、按环境生成/确认/部署、晋级预览与直接部署、来源环境校验、权限与 SQL 迁移由 Go 单元与真实 PostgreSQL 集成测试覆盖；**真实多集群/多 namespace 的网络、配额与 Ingress host 行为未在本仓库 CI 中验证**，上线前请在目标环境演练一次开发到生产的晋级。

## 1. 配置环境

控制台 **项目设置 → 部署环境与晋级链**：

1. 「+ 添加环境」新增行，填写环境名称（小写字母/数字/连字符，1-32 字符，不可重复）并选择 target。
2. 用 ↑ / ↓ 调整顺序；顺序即晋级链顺序，**第一个环境是主环境**（自动发布与定时发布窗口使用它）。
3. 「保存环境与晋级链」整体提交；项目默认 `target_id` 会同步为第一个环境的 target。
4. 非最后一个环境可勾选「自动晋级」：该环境部署成功后自动晋级到下一个环境（默认关闭，最后一个环境不可开启）。
5. 每个环境可勾选「需审批」（默认关闭）并选择审批人数（1-5，默认 1）与审批有效期（分钟，默认 1440，范围 5-10080）：开启后，进入该环境的部署/晋级都需要 `approval_count` 位不同审批人同意，发起人不能审批自己的请求；超时未处理的待审批请求自动标记 `EXPIRED`。

最多 10 个环境。环境名称不能以连字符开头或结尾；建议使用 `dev`、`staging`、`prod`。

旧项目升级：迁移 `0022_project_environments.sql` 会为已有 `project.target_id` 的项目回填一个 `default` 环境；尚未持久化环境的项目在读取接口时返回合成的 `default`（`virtual=true`），保存后落库。

## 2. 按环境部署

- 部署向导步骤 1 的「部署环境」下拉列出项目环境；切换环境会清空当前已生成的 AppSpec，必须重新生成（避免跨环境复用 host/探针/配置证据）。
- `POST /specs/generate` 增加可选字段 `environment`；生成时会读取该环境 target 的 namespace/quota/线上部署，并把环境名写入 `deployment_spec.environment_name`、`deploy_plan.environment_name` 与 `deployment.environment_name`。
- 确认与部署按 spec/plan 上的环境校验目标绑定；非第一个环境的 plan 也可通过 `POST /plans/{hash}/deploy` 正常执行。
- 不传 `environment` 时保持旧行为（使用 `project.target_id`，环境名为空）。自动发布与定时发布窗口在项目配置了环境时使用第一个环境及其 target。

## 3. 一键晋级与审批闸门

在某个环境的成功部署详情页，若存在下一环境会显示「晋级到 <env>」：

1. 点击后调用预览 `POST .../environments/{env}/promote`（`apply=false`）：定位上一环境的最近成功部署（或指定 `from_deployment_id`），复用其构建的镜像 artifact 与镜像 digest，为目标环境 target 重新生成 AppSpec 与 DeployPlan，返回清单差异以及 `approval_required` / `required_approvals`。
2. 确认后以 `apply=true` 执行：目标环境未开启审批时直接创建并执行部署；开启审批时只创建待审批请求（返回 `202 pending_approval`），审批通过后才创建并执行部署。均不会触发新构建。

**审批门禁覆盖范围（可配置，默认全部关闭）**：

| 入口 | `approval_required=false`（默认） | `approval_required=true` |
|---|---|---|
| 手动晋级 `environments/{name}/promote` | 立即部署（apply=true） | 创建 PENDING 审批，返回 202；审批通过后部署 |
| 自动晋级 `auto_promote` | 立即晋级部署 | 自动创建 PENDING 审批（`requested_by=null` 系统触发） |
| 部署向导 / `POST /plans/{hash}/deploy` | 立即部署 | 创建 PENDING 审批，返回 202，不产生部署 |
| 失败部署重试 `POST /deployments/{id}/retry` | 立即部署 | 创建 PENDING 审批，返回 202 |
| 构建成功自动发布 / 定时发布窗口 | 立即部署 | 自动发布尝试记为 `PENDING_APPROVAL`，创建审批不部署 |
| 回滚（手动/自动回滚） | 允许 | **豁免**（回滚到既有版本属于恢复动作，不叠加审批） |

审批流程：

- 审批权限为 `deployment.approve`（默认 owner/admin 拥有；自定义角色可勾选）。同一审批人对同一请求只能提交一次意见；**发起人不能审批自己的请求**（自动晋级 `requested_by` 为空，任何具备权限的成员可审批）。
- `approve` 累计同意票，达到 `required_approvals` 后请求变为 `APPROVED`，平台立即按当前环境 target 重新生成 plan 并创建/执行部署；`reject` 任意一名审批人拒绝即变为 `REJECTED`；`cancel` 可取消 PENDING 请求。
- 同一 `spec + 目标环境` 同时只保留一个 PENDING 请求（重复提交复用已有请求）；审批通过后会生成新的 plan 再部署，原 plan 不用于绕过。
- 审批通过前目标环境被删除、绑定 target 变更或 spec 无法解析时，执行返回 `TARGET_ENVIRONMENT_GONE` / `TARGET_ENVIRONMENT_CHANGED` 等错误并写入 `execution_error`；可修复后对已通过请求调用 `execute` 重试。
- 待审批请求有效期为 `approval_ttl_minutes`（默认 1440 分钟）；控制面每分钟扫描到期请求并原子转为 `EXPIRED`，过期后审批/取消返回 `APPROVAL_NOT_PENDING`。发起/通过/拒绝/过期/催办事件会异步推送到通知渠道（`approval.requested`、`approval.approved`、`approval.rejected`、`approval.expired`、`approval.reminded`）。
- 审批催办与过期前提醒：`POST .../approvals/{aid}/remind`（需 `deployment.create`）可人工催办 PENDING 请求，同一请求 5 分钟内只能催办一次（超限返回 429 `APPROVAL_REMIND_COOLDOWN`），记录 `reminder_count` / `last_reminded_at`；控制面每分钟还会给即将过期的 PENDING 请求自动提醒一次（剩余时间不超过 TTL/4 与 1 小时较小值，且已过 TTL 一半），写审计 `deployment.approval.remind` / `deployment.approval.remind_auto` 并推送 `approval.reminded`。
- 控制台「项目详情 → 部署」显示审批卡片：待审批排序优先，展示目标环境、来源部署、镜像 digest、同意/拒绝票数与审批人、发起人、有效期与催办次数；PENDING 请求提供「催办」按钮；发起人不可审批自己的请求；项目其它页面有顶部待审批提示。

**晋级规则与约束**：

- 只有上一环境（`position` 前一位）可以晋级；第一个环境返回 400。
- 默认取上一环境最近一次 `SUCCEEDED` 部署；也可指定 `from_deployment_id`，但它必须属于上一环境且状态为 `SUCCEEDED`。
- 晋级产生的部署记录 `promoted_from` 指向来源部署，详情页与回滚/审计可追溯来源；只复用来源构建的镜像产物/digest，不创建新构建。
- **自动晋级（opt-in）**：环境配置 `auto_promote=true` 时，该环境部署成功后会异步自动晋级到下一个环境（系统触发，不额外要求操作者 `deployment.confirm`）。同一成功部署通过 `auto_promote_claimed_at` 原子抢占保证只自动触发一次；回滚产生的部署不会触发自动晋级。目标环境需要审批时自动晋级只提交审批。自动晋级失败只在来源部署事件（`AUTO_PROMOTE`）与审计 `deployment.auto_promote`（`FAILURE`）中留痕，不自动重试。
- 目标环境未传 `ingress_host` 且配置了 `base_domain` 时，按 `<app_name>.<base_domain>` 生成并视为显式确认；其他需要补全的字段若校验未通过，返回 422 `SPEC_NEEDS_INPUT` 并保存为待确认 spec（错误 details 含 `spec_id`）。
- 晋级不清理来源环境的部署；目标环境仍走完整预检（namespace/RBAC、配额、Ingress host、imagePullSecret、PVC）与 rollout 等待，失败沿用自动回滚策略。
- 部署环境变更或删除后，旧环境名的 plan/spec 再部署会返回 `TARGET_MISMATCH` / `环境不存在`，需要重新生成；历史部署记录保留环境名。

## 4. API

写操作要求 `Content-Type: application/json`。

| 方法 | 路径 | 权限 | 说明 |
|---|---|---|---|
| GET | `/api/v1/spaces/{sid}/projects/{pid}/environments` | `project.read` | 返回 `{items, primary_target_id, max_environments}`；旧项目无记录时返回合成 `default` |
| PUT | `/api/v1/spaces/{sid}/projects/{pid}/environments` | `project.update` | 整体替换有序环境：`{environments:[{name,target_id,auto_promote,approval_required,approval_count,approval_ttl_minutes}]}`；`approval_count` 1-5（省略/0 视为 1）；`approval_ttl_minutes` 5-10080（省略/0 视为 1440）；空数组清空环境与 `target_id` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/environments/{name}/promote` | `deployment.create`（`apply=true` 还需 `deployment.confirm`） | `{from_deployment_id?, apply, ingress_host?}`；预览返回差异；提交审批时返回 202 `pending_approval` |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/approvals?status=` | `deployment.read` | 最近 30 条审批请求及投票，状态可为 `PENDING/APPROVED/REJECTED/CANCELED/EXPIRED` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/approve` | `deployment.approve` | `{comment?}` 同意；达到人数后立即生成 plan 并执行部署 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/reject` | `deployment.approve` | `{comment?}` 拒绝，立即结束请求 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/cancel` | `deployment.create` | `{comment?}` 取消 PENDING 请求 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/remind` | `deployment.create` | 催办 PENDING 请求：5 分钟冷却，超限 429 `APPROVAL_REMIND_COOLDOWN`；推送 `approval.reminded` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/execute` | `deployment.confirm` | 对已通过但执行失败的请求重试执行部署 |

审计事件：`project.environments.update`、`deployment.promote_plan`、`deployment.promote`、`deployment.auto_promote`、`deployment.approval.request`、`deployment.approval.approve`、`deployment.approval.reject`、`deployment.approval.cancel`、`deployment.approval.expire`、`deployment.approval.execute`、`deployment.approval.remind`、`deployment.approval.remind_auto`。通知事件：`approval.requested`、`approval.approved`、`approval.rejected`、`approval.expired`、`approval.reminded`。

## 5. 数据模型

- `project_environment(id, space_id, project_id, name, target_id, position, auto_promote, approval_required, approval_count, approval_ttl_minutes, created_at, updated_at)`。
- `environment_approval(id, space_id, project_id, source_deployment_id, from_environment, target_environment, target_id, spec_id, image_digest, required_approvals, status, requested_by, decision_note, deployment_id, execution_error, decided_at, expires_at, last_reminded_at, reminder_count, expiry_reminded_at, created_at, updated_at)`；`PENDING` 请求对 `(spec_id, target_environment)` 唯一。
- `environment_approval_vote(approval_id, user_id, approver_email, approver_display_name, decision, comment, created_at)`，主键 `(approval_id, user_id)`。
- `deployment_spec.environment_name`、`deploy_plan.environment_name`、`deployment.environment_name`。
- `deployment.promoted_from_deployment_id` 记录晋级来源；`deployment.auto_promote_claimed_at` 用于自动晋级幂等抢占。

## 6. 已知边界

- 自动晋级按环境开关显式开启；审批按环境开关显式开启（默认关闭），审批人数 1-5 与有效期 5-10080 分钟可配置；审批事件与催办提醒通过现有通知渠道推送，但暂无按人指定审批人或升级催办策略。
- 审批只覆盖进入受保护环境的部署/晋级/自动发布/重试，回滚豁免；不提供多级审批链或按角色指定审批人，仅按 `deployment.approve` 权限 + 非发起人校验。
- 同一 target 可用于多个环境，但会共享该 target/namespace 下的 revision 序列；通常建议每个环境独立 namespace。
- 没有环境级独立凭证/配额隔离：环境只绑定 target，而 target 已包含 namespace 与凭证。
- 晋级会为目标环境新生成一个 spec revision；旧环境 spec 与 plan 会按现有规则被 supersede/invalidate。
- 自动晋级失败不自动重试，需查看来源部署事件/审计后手动晋级。
