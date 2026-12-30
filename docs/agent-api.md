# Agent API（OpenAPI）与 Agent CLI 接口规范

状态：已实现（P0）
版本：v0.1
日期：2026-12-28

## 1. 目标与范围

为 AI Agent / 自动化脚本提供受控、可审计的 fast-cicd 接入能力。

第一阶段（P0）交付：

- 机器身份（Agent Token）：独立于登录会话，可限定空间、角色、项目、环境和 scope，可过期、可撤销。
- OpenAPI 3.1 契约：作为 Agent API 的唯一事实来源，覆盖只读查询、构建触发、部署计划、部署执行、晋级、回滚、重试。
- Agent CLI：`fast-cicd` 命令行的 Agent 子命令，非交互、支持 JSON 输出、稳定退出码、幂等键和等待终态。
- 复用现有 REST API、RBAC、环境审批、审计与脱敏逻辑；不新建一套平行 API。

不在 P0 范围：

- MCP Server（P1，基于同一 OpenAPI 契约做薄适配）。
- 任意 Kubernetes 资源、任意 YAML、`kubectl`、Shell 执行。
- 读取凭证明文、kubeconfig、Webhook 密钥、系统设置。
- 通过 Agent Token 审批（approve / reject）或执行审批（execute）。
- 成员、角色、Target、凭证、通知渠道的管理写操作。
- 平台管理员接口（自升级、系统设置、用户管理）。

## 2. 设计原则

1. **协议无关的治理层**：认证、scope、RBAC、资源约束、审批、审计和幂等全部在服务端强制；CLI、MCP、Webhook 只是客户端。
2. **最小权限默认拒绝**：Agent Token 显式授予 scope；未列出的权限一律拒绝。
3. **审计不可绕过**：任何使用 Agent Token 的请求都记录 token 与操作，不因走 CLI 或 MCP 而变化。
4. **复用现有命令语义**：确实需要新接口时才新增；现有接口只做向后兼容的字段和参数补充。
5. **危险操作两步化**：所有部署相关写操作先生成计划（plan hash + 过期时间），再显式 apply；受保护环境继续走人工审批。
6. **机器可读**：JSON 结构稳定、snake_case 与现有模型一致；错误码、退出码、字段命名稳定。
7. **不泄露敏感信息**：Token 只在创建时返回一次；日志与清单沿用服务端脱敏规则。

## 3. 机器身份与认证

### 3.1 Agent Token

- 格式：`fcag_<token_id>_<secret>`；`token_id` 用于索引，`secret` 仅创建时返回一次。
- 存储：仅存 `secret` 的哈希（SHA-256 + 随机盐或 bcrypt/argon2），列表只返回 `token_prefix`。
- 属性：
  - 所属空间 `space_id`
  - 名称 `name`
  - 绑定角色 `role_id`（空间内自定义或系统角色；禁止绑定 owner）
  - 允许的 scope 集合（见 3.2）
  - 资源约束：`project_ids`（空表示空间内全部项目）、`environment_names`（空表示全部环境）
  - 过期时间 `expires_at`、撤销时间 `revoked_at`、最后使用时间 `last_used_at`
  - 创建人 `created_by`（用于审计与追溯，不代表权限继承）
- 创建入口：
  - Web 控制台或已登录用户的 REST 会话（需要 `agent_token.manage`）；
  - CLI 设备授权（每个登录用户都可用，不依赖空间 owner 或 `agent_token.*` 权限）：CLI 调用 `POST /api/v1/auth/cli/start` 获取 `device_code` 与 `user_code`，在控制台 `#/cli/authorize?code=XXXX-XXXX` 用当前登录账号确认空间后，CLI 调用 `POST /api/v1/auth/cli/token` 一次性兑换 Token。Token 的 `created_by` 为批准授权的用户，默认有效期 90 天，空间角色继承该用户在所选空间的成员角色（owner 映射为系统 `admin` 角色，不授予 `agent_token.*` 管理权限）；Scopes 取该角色拥有的 Agent Scopes 子集。
  - 自服务接口：`GET /api/v1/me/agent-tokens` 返回当前用户创建的全部 Token（跨空间），`POST /api/v1/me/agent-tokens/{id}/revoke` 仅允许创建者撤销自己的 Token，不要求 `agent_token.*` 权限。控制台「CLI 接入」页对所有空间成员可见，提供一键提示词与“我的 CLI 授权”列表。
  - Agent Token 本身不能创建、修改或撤销 Token，也不能批准设备授权。
- 授权上限：创建者只能授予自己已拥有且允许分配给 Agent 的 scope，绑定的角色权限也不能超出创建者当前在该空间的权限；禁止创建 owner 角色 Token。

### 3.2 Scope 目录（P0）

Scope 与现有 `internal/authz` 权限名保持一致，不引入第二套命名：

| Scope | 说明 | 对应能力 |
|---|---|---|
| `project.read` | 查看项目、环境、构建列表 | 只读 |
| `build.read` | 查看构建与构建日志 | 只读 |
| `deployment.read` | 查看部署、状态、诊断、YAML 清单、Pod 日志 | 只读 |
| `build.trigger` | 触发构建 | 写 |
| `build.cancel` | 取消构建 | 写 |
| `project.build` | 生成部署 spec（AI/规则推断） | 写 |
| `deployment.create` | 生成部署计划、创建部署、晋级预览、重试、取消审批请求 | 写 |
| `deployment.confirm` | 确认 spec 生成 plan；晋级时直接执行（仅当环境不要求审批） | 高敏写 |
| `deployment.rollback` | 回滚部署 | 写 |

P0 不提供以下 scope：`deployment.approve`、`credential.*`、`member.*`、`role.*`、`space.delete`、`space.transfer`、`target.*`、`data_task.*`、`system.*`。

### 3.3 有效权限判定

每次请求按以下顺序判定：

1. `Authorization: Bearer <token>` 解析 Token，校验存在、未撤销、未过期。
2. Token 必须属于路径空间 `sid`；全局资源（build / spec / plan / deployment）按其 `space_id` 反查。
3. 判定 `token.scopes ∩ role.permissions` 是否包含路由所需权限。
4. 判定资源约束：项目必须在 `project_ids` 内；涉及部署环境时环境必须在 `environment_names` 内。
5. 保留现有业务校验：环境审批、plan hash、过期时间、部署锁、目标环境一致性等。

越权结果约定：

- 缺少 scope：`403 AGENT_SCOPE_DENIED`。
- 有 scope 但角色不允许：`403 FORBIDDEN_PERMISSION`（沿用现有结构）。
- 资源不在 Token 的项目/环境约束内：返回 `404 NOT_FOUND`，避免枚举空间内资源。

### 3.4 认证头与安全约束

- 只接受 `Authorization: Bearer <token>`；不接受 Cookie、URL query token、自定义 token 头。
- Agent Token 认证失败错误码：
  - 缺失或格式错误：`401 AUTH_REQUIRED`
  - 不存在或密钥不匹配：`401 AUTH_REQUIRED`
  - 已过期：`401 AGENT_TOKEN_EXPIRED`
  - 已撤销：`401 AGENT_TOKEN_REVOKED`
- 审计记录 `actor_type=agent_token`、`token_id`、`token_name`、`created_by`、`request_id`、`operation_id`；写操作额外记录 `Idempotency-Key`（若提供）。
- 禁止在日志、错误响应、Trace 中输出完整 Token。

### 3.5 审批与 Agent 身份

- 现有环境审批策略不变：需要审批的环境，`POST /plans/{hash}/deploy` 或 `promote apply=true` 返回 `202 pending_approval`，不会直接部署。
- Agent Token 不能调用 approve / reject / execute 接口；审批必须由拥有 `deployment.approve` / `deployment.confirm` 权限的人类会话完成。
- 审批请求需要记录发起主体。Agent 发起的审批请求不应以“创建人本人”作为发起人，否则会误触发“发起人不能审批自己”。实现上需要区分 `requested_by_user_id`（仅人类发起时填写）与 `requested_by_token_id`；人类创建人可以审批 Agent 发起的请求。

## 4. OpenAPI 契约设计

### 4.1 文件与约束

- 文件：`api/openapi.yaml`，OpenAPI 3.1.0。
- 服务地址：`servers: /api/v1`（相对路径，客户端用 `FAST_CICD_URL` 拼接）。
- `operationId` 稳定，CLI 与后续 MCP 工具直接复用。
- 数据模型与现有 JSON tag 保持一致（snake_case、UUID 字符串、RFC3339 UTC 时间）。
- 成功响应通常不额外包一层 `data`；错误统一使用现有错误信封：

```json
{
  "error": {
    "code": "FORBIDDEN_PERMISSION",
    "message": "当前角色无权执行该操作",
    "details": [],
    "action": "build.create",
    "required_permissions": ["build.trigger"],
    "request_id": "01J..."
  }
}
```

- 新增响应头：`X-Request-Id`（与错误体 `request_id` 一致），便于 CLI 打印与排查。
- 列表接口：现有接口保持原样；新增列表接口统一 `{ "items": [...], "next_cursor": "..." }`。
- 分页：`limit`（默认 50，最大 200），`cursor` 为不透明字符串。
- 文件响应：日志、YAML 清单使用 `text/plain; charset=utf-8` 或 `application/yaml; charset=utf-8`，不作为 JSON Schema 的一部分。

### 4.2 OpenAPI 扩展（x-agent）

为驱动 CLI、权限校验与后续 MCP，给每个操作增加 `x-agent` 扩展，并在 CI 中校验完整性：

```yaml
paths:
  /plans/{plan_hash}/deploy:
    post:
      operationId: deployPlan
      security:
        - bearerAuth: []
      x-agent:
        scope: deployment.create
        mutating: true
        danger: high
        approval: environment   # none | environment
        idempotent: true
        cli: deploy apply
```

约束：

- `mutating: true` 的操作必须有 `scope` 且必须支持 `Idempotency-Key`。
- `danger: high` 的操作必须经过 plan hash 校验，且受保护环境返回 `202 pending_approval`。
- 所有 `operationId` 唯一；每个 CLI 命令至少映射一个 `operationId`。
- 契约测试校验：文档中的路径都存在于路由；Agent scope 列表与 `authz` 权限一致；只读操作不声明 `mutating: true`。

### 4.3 新增接口

#### 4.3.1 Agent Token 管理（仅人类会话）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/spaces/{sid}/agent-tokens` | 列出 Token 元数据（不含密钥） |
| POST | `/spaces/{sid}/agent-tokens` | 创建 Token，响应中仅本次返回明文密钥 |
| POST | `/spaces/{sid}/agent-tokens/{tid}/revoke` | 撤销 Token，立即生效 |

Token 的操作审计复用现有 `/audit-events`，按 `actor_type=agent_token` 与 `token_id` 过滤；不新增独立审计接口。

创建请求示例：

```json
{
  "name": "ci-release-agent",
  "role_id": "uuid",
  "scopes": ["project.read", "build.read", "build.trigger", "project.build", "deployment.read", "deployment.create", "deployment.confirm"],
  "project_ids": ["uuid"],
  "environment_names": ["staging"],
  "expires_at": "2027-03-01T00:00:00Z"
}
```

创建响应示例：

```json
{
  "token": {
    "id": "uuid",
    "name": "ci-release-agent",
    "token_prefix": "fcag_ab12",
    "space_id": "uuid",
    "role_id": "uuid",
    "scopes": ["project.read", "build.read", "build.trigger", "project.build", "deployment.read", "deployment.create", "deployment.confirm"],
    "project_ids": ["uuid"],
    "environment_names": ["staging"],
    "expires_at": "2027-03-01T00:00:00Z",
    "created_by": "uuid",
    "created_at": "2026-12-28T00:00:00Z"
  },
  "secret": "fcag_<token_id>_<secret>"
}
```

需要新增权限 `agent_token.read` / `agent_token.manage`，仅授予人类角色且永不出现在 Agent Token 可申请的 scope 中；P0 默认仅空间 owner 拥有。普通成员不需要这两个权限：控制台「CLI 接入」页对其开放，个人授权通过设备流程完成，Token 列表与撤销走 `/api/v1/me/agent-tokens` 自服务接口。

#### 4.3.2 Token 自检

`GET /agent/me`，返回：

```json
{
  "principal": {
    "type": "agent_token",
    "token_id": "uuid",
    "token_name": "ci-release-agent",
    "space_id": "uuid",
    "role_id": "uuid",
    "scopes": ["project.read", "build.trigger"],
    "project_ids": ["uuid"],
    "environment_names": ["staging"],
    "expires_at": "2027-03-01T00:00:00Z"
  },
  "server": {
    "version": "v0.1.66",
    "api_version": "v1",
    "openapi": "/api/v1/openapi.yaml"
  }
}
```

同时提供 `GET /openapi.yaml`（或 `/api/v1/openapi.yaml`，随控制面静态文件发布），供 CLI、IDE 和 MCP 拉取契约。

#### 4.3.3 项目构建列表

`GET /spaces/{sid}/projects/{pid}/builds?limit=&cursor=&ref=&status=`

返回 `{ "items": [Build], "next_cursor": "..." }`。现有 `GET /projects/{pid}` 内嵌 `builds` 的行为保持不变。

`GET /spaces/{sid}/projects/{pid}/deployments` 增加可选查询参数：`environment`、`status`、`limit`、`cursor`，响应保持 `items` 并补充 `next_cursor`。

### 4.4 P0 操作矩阵

下表是 OpenAPI 需要正式描述的 Agent 可用操作（其余接口不进入 Agent 契约）：

| operationId | 方法与路径 | Scope | 类型 | 备注 |
|---|---|---|---|---|
| getVersion | GET `/version` | 公开 | 只读 | 连通性检查 |
| getAgentMe | GET `/agent/me` | `project.read` | 只读 | Token 自检、能力发现 |
| listSpaces | GET `/spaces` | `project.read` | 只读 | 仅返回 Token 所属空间 |
| listProjects | GET `/spaces/{sid}/projects` | `project.read` | 只读 | 受 `project_ids` 约束 |
| getProject | GET `/spaces/{sid}/projects/{pid}` | `project.read` | 只读 | 现有响应保留 `builds` |
| listProjectBuilds | GET `/spaces/{sid}/projects/{pid}/builds` | `project.read` | 只读 | 新增，支持分页 |
| listProjectEnvironments | GET `/spaces/{sid}/projects/{pid}/environments` | `project.read` | 只读 | 环境与审批配置 |
| listProjectImages | GET `/spaces/{sid}/projects/{pid}/images` | `project.read` | 只读 | 镜像与 digest |
| triggerBuild | POST `/spaces/{sid}/projects/{pid}/builds` | `build.trigger` | 写 | 幂等；`Idempotency-Key` |
| getBuild | GET `/builds/{bid}` | `build.read` | 只读 | 含状态与 artifacts |
| getBuildLogs | GET `/builds/{bid}/logs` | `build.read` | 只读 | 文本响应 |
| cancelBuild | POST `/builds/{bid}/cancel` | `build.cancel` | 写 | 幂等 |
| generateSpec | POST `/spaces/{sid}/projects/{pid}/specs/generate` | `project.build` | 写 | 读取构建产物并生成 spec |
| getSpec | GET `/specs/{spec_id}` | `deployment.read` | 只读 | |
| patchSpec | PATCH `/specs/{spec_id}` | `deployment.create` | 写 | 只允许修改 AppSpec 字段 |
| confirmSpec | POST `/specs/{spec_id}/confirm` | `deployment.confirm` | 写 | 生成 Plan |
| getPlan | GET `/plans/{plan_hash}` | `deployment.read` | 只读 | |
| getPlanManifest | GET `/plans/{plan_hash}/manifest` | `deployment.read` | 只读 | |
| deployPlan | POST `/plans/{plan_hash}/deploy` | `deployment.create` | 写 | 可能返回 `202 pending_approval` |
| promoteEnvironment | POST `/spaces/{sid}/projects/{pid}/environments/{name}/promote` | `deployment.create`（`apply=true` 还需 `deployment.confirm`） | 写 | `apply=false` 预览；`apply=true` 执行/走审批 |
| listDeployments | GET `/spaces/{sid}/projects/{pid}/deployments` | `deployment.read` | 只读 | 新增筛选与分页 |
| getDeployment | GET `/deployments/{did}` | `deployment.read` | 只读 | 含来源构建关联 |
| getDeploymentStatus | GET `/deployments/{did}/status` | `deployment.read` | 只读 | Pods / Events / 配置元数据 |
| getDeploymentDiagnostics | GET `/deployments/{did}/diagnostics` | `deployment.read` | 只读 | |
| getDeploymentManifest | GET `/deployments/{did}/manifest` | `deployment.read` | 只读 | 保存的渲染清单 |
| getDeploymentLiveManifest | GET `/deployments/{did}/live-manifest` | `deployment.read` | 只读 | 集群实时对象，已脱敏 |
| getDeploymentLogs | GET `/deployments/{did}/logs` | `deployment.read` | 只读 | |
| getPodLogs | GET `/deployments/{did}/pods/{pod}/logs` | `deployment.read` | 只读 | `container`、`previous`、`tail` |
| rollbackDeployment | POST `/deployments/{did}/rollback` | `deployment.rollback` | 写 | `apply=false` 预览；`apply=true` 执行 |
| retryDeployment | POST `/deployments/{did}/retry` | `deployment.create` | 写 | `apply=false` 预览；`apply=true` 执行 |
| listApprovals | GET `/spaces/{sid}/projects/{pid}/approvals` | `deployment.read` | 只读 | 查看自己请求的审批状态 |
| cancelApproval | POST `/spaces/{sid}/projects/{pid}/approvals/{aid}/cancel` | `deployment.create` | 写 | 仅允许取消 Agent 自己发起的待审批请求 |

明确禁止通过 Agent Token 调用的现有接口：`approve`、`reject`、`remind`、`execute`、凭证管理、成员/角色管理、Target 管理、通知渠道管理、系统设置、自升级、审计导出。

### 4.5 幂等

- 所有 `mutating: true` 的接口接受 `Idempotency-Key` 请求头（建议 UUID；未提供时构建接口仍使用现有内容幂等逻辑，部署类接口由服务端要求或生成一次请求级幂等键）。
- 服务端存储键：`token_id + method + path + idempotency_key`，保留 24 小时。
- 语义：
  - 同 key + 相同请求体：返回首次响应（状态码与 body），响应头 `Idempotency-Replayed: true`。
  - 同 key + 不同请求体：`409 IDEMPOTENCY_CONFLICT`。
  - 请求处理中收到相同 key：`409 IDEMPOTENCY_IN_PROGRESS`。
- `Idempotency-Key` 缺失且接口要求时返回 `400 VALIDATION_ERROR`。

### 4.6 新增错误码

| HTTP | code | 含义 |
|---|---|---|
| 401 | `AGENT_TOKEN_EXPIRED` | Token 已过期 |
| 401 | `AGENT_TOKEN_REVOKED` | Token 已撤销 |
| 403 | `AGENT_SCOPE_DENIED` | Token 未授予所需 scope |
| 403 | `AGENT_APPROVAL_FORBIDDEN` | Agent Token 不允许调用审批接口 |
| 409 | `IDEMPOTENCY_CONFLICT` | 同幂等键但请求内容不同 |
| 409 | `IDEMPOTENCY_IN_PROGRESS` | 同幂等键的请求仍在处理中 |
| 429 | `RATE_LIMITED` | 复用现有错误码，带 `Retry-After` |

`pending_approval` 仍作为 `202` 成功响应返回，不作为错误：

```json
{
  "status": "pending_approval",
  "approval": { "...": "PromotionApproval" },
  "plan": { "...": "DeployPlan" },
  "required_approvals": 1
}
```

## 5. Agent CLI 规范

### 5.1 二进制与命令组织

复用现有 `fast-cicd` 二进制，新增 Agent 子命令分组；现有 `deploy-check`、`maintenance`、`self-upgrade admin` 保持不变。

- 命令风格：`fast-cicd <noun> <verb> [args] [flags]`。
- 除 `auth login` 会引导用户在浏览器确认设备授权外，所有命令默认非交互，不读取 stdin、不弹出确认。
- 认证配置优先级：flag > 环境变量 > 配置文件。
- 全局 flag：

| Flag | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `--server` | `FAST_CICD_URL` | 配置文件中的 `server` | 控制面地址，如 `https://cicd.petpat.top` |
| `--token` | `FAST_CICD_TOKEN` | 无 | 不推荐在命令行传 Token，避免进程列表泄露 |
| `--token-file` | `FAST_CICD_TOKEN_FILE` | 无 | 从文件读取 Token |
| `--config` | `FAST_CICD_CONFIG` | `~/.config/fast-cicd/config.yaml` | 配置路径，建议权限 0600 |
| `--json` | `FAST_CICD_JSON=1` | false | stdout 输出单个 JSON 文档 |
| `--quiet` | 无 | false | 只输出资源 ID / plan hash，便于脚本组合 |
| `--timeout` | `FAST_CICD_TIMEOUT` | 600s | 整体操作超时（含 `--wait`） |
| `--request-timeout` | 无 | 60s | 单次 HTTP 请求超时 |

配置文件示例：

```yaml
server: https://cicd.petpat.top
token_file: /run/secrets/fast-cicd-token
```

Token 不允许写入命令行日志或 JSON 输出；CLI 必须把 `Authorization` 头排除在调试输出之外。

### 5.2 全局输出与退出码

`--json` 成功输出：

```json
{
  "ok": true,
  "data": { "...": "原始接口响应或 CLI 归一化对象" },
  "meta": {
    "request_id": "01J...",
    "server": "https://cicd.petpat.top",
    "server_version": "v0.1.66"
  }
}
```

`--json` 失败输出（stdout 仍为合法 JSON，不混入日志）：

```json
{
  "ok": false,
  "error": {
    "code": "PLAN_EXPIRED",
    "message": "plan 已过期",
    "details": [],
    "request_id": "01J..."
  }
}
```

进度、重试、warning 全部输出到 stderr；`--json` 模式下 stdout 只能有一个 JSON 文档。

退出码：

| 退出码 | 含义 | 典型场景 |
|---|---|---|
| 0 | 成功 | 请求成功；`--wait` 等到终态成功 |
| 1 | 未知错误 | 未分类内部错误 |
| 2 | 用法或配置错误 | 缺少必填参数、server 未配置、配置文件非法 |
| 3 | 认证失败 | 401、Token 过期/撤销 |
| 4 | 权限不足 | 403、scope/RBAC 拒绝、Agent 调用审批接口 |
| 5 | 资源不存在 | 404 |
| 6 | 状态冲突 | 409、410（plan 过期、不可重试、幂等冲突） |
| 7 | 输入校验失败 | 400、422 |
| 8 | 限流 | 429 |
| 9 | 网络或服务端错误 | 连接失败、超时、5xx |
| 10 | 等待人工审批 | 202 `pending_approval`；不视为失败 |
| 11 | 异步任务失败或超时 | `--wait` 等到 FAILED/CANCELED，或等待超时 |

HTTP 错误到退出码的映射用统一函数实现并写单元测试；遇到未知 code 时按 HTTP 状态码归类。

### 5.3 命令清单

#### 认证与自检

```bash
fast-cicd auth login [--server URL] [--name NAME] [--no-wait] [--wait --device-code CODE] [--json]
fast-cicd auth whoami [--json]
```

- `auth login`：浏览器设备授权。默认（交互式）调用 `POST /api/v1/auth/cli/start`，打印授权链接与授权码，轮询 `POST /api/v1/auth/cli/token`，用户在控制台确认后自动把 `server` 与 `token` 写入配置文件（目录 0700、文件 0600；保留已有超时/JSON 等选项），不会输出 Token 明文。
- 给 AI Agent 使用时推荐两阶段：先 `auth login --server URL --no-wait --json` 拿到 `verification_uri_complete` / `user_code` / `device_code`，展示给用户；再 `auth login --server URL --wait --device-code <device_code> --json` 等待批准并保存配置。设备码 10 分钟有效。
- `auth login` 无需已有 Token；与 OpenAPI 的机器接口不同，这是面向人类账号的自助授权流程。授权被拒绝退出码 4（`CLI_AUTH_DENIED`），过期或已使用退出码 6（`CLI_AUTH_EXPIRED` / `CLI_AUTH_CONSUMED`）。
- 控制面提供公开的 `GET /install.sh`（自动匹配当前服务端版本、下载 GitHub Release 资产、校验 SHA-256、失败回退源码构建）和 `GET /cli.md`（完整安装、登录与排错文档）；控制台「CLI 接入」页的 AI Agent 提示词只需让 Agent 读取 `/cli.md`，不再内嵌长安装脚本。
- `auth whoami`：调用 `getAgentMe`，展示 token 名称、scope、项目/环境约束、过期时间。

#### 项目与环境

```bash
fast-cicd project list [--json]
fast-cicd project get <project-id> [--json]
fast-cicd project envs <project-id> [--json]
fast-cicd project images <project-id> [--json]
```

#### 构建

```bash
fast-cicd build list <project-id> [--limit 50] [--cursor CURSOR] [--ref REF] [--status STATUS] [--json]
fast-cicd build trigger --project <project-id> --ref <branch-or-tag> \
  [--dockerfile <path> ...] [--image-repo <repo>] [--tag <tag> ...] \
  [--build-arg KEY=VALUE ...] [--credential <credential-id>] \
  [--idempotency-key <key>] [--wait] [--json]
fast-cicd build get <build-id> [--json]
fast-cicd build wait <build-id> [--json]
fast-cicd build logs <build-id> [--tail N] [--json]
fast-cicd build cancel <build-id> [--idempotency-key <key>] [--json]
```

- `build trigger` 默认直接调用 `triggerBuild`；成功返回 201 或 200（`deduplicated=true`）。
- `--wait` 轮询 `getBuild` 直到终态（`SUCCEEDED` / `FAILED` / `TIMEOUT` / `CANCELED`）；成功退出 0，失败/超时/取消退出 11。`build wait` 对已存在的构建执行同样的等待逻辑。
- 未传 `--idempotency-key` 时 CLI 为本次写入生成 UUID，并在内部网络重试时复用；重复执行同一命令可能会生成新构建，Agent 应显式传入稳定 key。

#### 部署计划与执行

```bash
# 生成 spec、确认并生成 plan（无副作用；不创建部署）
fast-cicd deploy plan --project <project-id> --environment <env> \
  [--build <build-id>] [--artifact <artifact-id>] \
  [--set-env KEY=VALUE]... [--unset-env KEY]... \
  [--ingress-host <host>] [--sync-cluster=false] \
  [--spec-file <appspec-patch.json>] [--json]

fast-cicd deploy show-plan <plan-hash> [--json]
fast-cicd deploy diff <plan-hash> [--json]

# 执行 plan
fast-cicd deploy apply <plan-hash> --apply \
  [--idempotency-key <key>] [--wait] [--json]

# 晋级（apply=false 预览；--apply 执行）
fast-cicd deploy promote --project <project-id> --to <env> \
  [--from-deployment <deployment-id>] [--ingress-host <host>] \
  [--apply] [--idempotency-key <key>] [--wait] [--json]
```

约定：

- `deploy plan` 内部顺序调用 `generateSpec` →（可选 `patchSpec`）→ `confirmSpec`；任一失败非零退出。需要修改 AppSpec 时通过 `--spec-file` 传入局部补丁、用 `--set-env`/`--unset-env` 增量修改环境变量，或直接调用 REST `patchSpec`。
- `--build` 可省略：传入 `--artifact` 时按该 artifact 反查 `build_id`，否则取项目最近一次 `SUCCEEDED` 构建；找不到返回 `BUILD_NOT_FOUND`（退出码 2）。构建状态非成功时不会自动选取。
- `--set-env KEY=VALUE` 按环境变量 `name` 合并：保留未提及的 env 与 `env_from`/Secret 引用，同 KEY 重复 set 时后者生效；value 支持明文、`@secret/<name>/<key>`（写入 `secret_ref`）、`@configmap/<name>/<key>`（写入 `config_map_ref`）。`--unset-env KEY` 可重复；同一 KEY 同时出现在 set 与 unset 中会报参数错误。两者均在 `--spec-file` 合并结果之上应用，数组字段仍遵循 `--spec-file` 的整体替换语义。
- `confirm` 响应新增 `plan_warnings` 数组（`{code, message}`），用于在真正 apply 前提示目标集群冲突：`HOST_CONFLICT`（Ingress host 被其他 Ingress 占用）、`SELECTOR_IMMUTABLE`（同名 Deployment 的 selector 与当前 AppSpec 不一致）、`SERVICE_SELECTOR_MISMATCH`（同名 Service 的 selector 不一致）。警告不阻止生成 plan，但 CLI 会输出 `plan_warning: <code> <message>`，建议修复后再执行 `deploy apply`；warnings 读取失败不影响 plan 生成。
- `--spec-file` 支持完整 AppSpec 或 `{"app_spec": {...}, "note": "..."}` 包装，也支持只写要变更的字段：CLI 会将其与刚生成的完整 AppSpec 合并（对象递归合并、数组/标量整体替换、`null` 删除字段），因此不会覆盖新构建镜像，也无需复制整份 spec。例如只改为 ConfigMap/Secret 注入并清空明文 env：

```json
{
  "env": [],
  "env_from": [
    {"config_map_ref": "influencer-hub-config"},
    {"secret_ref": "influencer-hub-secret"}
  ],
  "config_maps": [
    {"name": "influencer-hub-config", "data": {"APP_ENV": "production"}}
  ],
  "secrets": [
    {"name": "influencer-hub-secret", "string_data": {"DATABASE_URL": "mysql+pymysql://..."}}
  ]
}
```
- `deploy plan` 需要 `project.build`（生成 spec）与 `deployment.confirm`（确认 spec 生成 plan）两个 scope。
- `deploy apply` 必须带 `--apply` 才真正部署；不带 `--apply` 时等价于校验 plan 并打印将要执行的内容（`--dry-run` 语义）。
- `deploy promote` 默认不加 `--apply` 时只预览，不产生部署；`--apply` 需要 `deployment.confirm` scope 且环境要求审批时返回 `pending_approval`。
- 返回 `pending_approval`：退出码 10，stdout 包含 `status`、`approval.id`、`plan.plan_hash`、`required_approvals`。
- 未传 `--apply` 时任何写操作都不执行，CLI 不得隐式升级为执行。

#### 部署查询、日志与排障

```bash
fast-cicd deploy list <project-id> [--environment <env>] [--status <status>] \
  [--limit 50] [--cursor CURSOR] [--json]
fast-cicd deploy get <deployment-id> [--json]
fast-cicd deploy status <deployment-id> [--wait] [--json]
fast-cicd deploy wait <deployment-id> [--json]
fast-cicd deploy diagnostics <deployment-id> [--json]
fast-cicd deploy logs <deployment-id> [--tail N] [--json]
fast-cicd deploy pods <deployment-id> [--json]
fast-cicd deploy pod-logs <deployment-id> <pod> \
  [--container <name>] [--previous] [--tail 500] [--json]
fast-cicd deploy manifest <deployment-id> [--live] [--json]
```

- `deploy manifest` 默认读取保存的渲染清单；`--live` 读取集群实时 YAML（服务端已隐藏 `status`、`metadata.managedFields`，Secret 值脱敏为 `<redacted>`）。
- `deploy logs` / `build logs` 的文本输出直接写 stdout；`--json` 时固定包装为 `{"ok":true,"data":{"logs":"..."}}`。
- `--wait` 支持 `deploy status`、`deploy apply`、`deploy promote`、`deploy rollback`、`deploy retry`、`build trigger`；`deploy wait` 等待部署进入终态并返回成功结果，失败退出 11。

#### 回滚、重试与审批查询

```bash
fast-cicd deploy rollback <deployment-id> [--target-revision N] \
  [--apply] [--idempotency-key <key>] [--wait] [--json]
fast-cicd deploy retry <deployment-id> \
  [--apply] [--idempotency-key <key>] [--wait] [--json]
fast-cicd approval list --project <project-id> \
  [--status PENDING|APPROVED|REJECTED|EXPIRED|CANCELED] [--json]
fast-cicd approval cancel <approval-id> --project <project-id> \
  [--idempotency-key <key>] [--json]
```

- `rollback` / `retry` 默认预览（`apply=false`）；必须显式 `--apply` 才执行。
- `approval cancel` 只能取消当前 Token 发起的待审批请求；审批通过/拒绝仍需人类在控制台或飞书卡片完成。

### 5.4 CLI 到 OpenAPI 映射

| CLI 命令 | operationId 序列 |
|---|---|
| `auth login` | 设备授权端点：`POST /api/v1/auth/cli/start` → 浏览器批准 → `POST /api/v1/auth/cli/token` |
| `auth whoami` | `getAgentMe` |
| `project list` | `listProjects` |
| `project get` | `getProject` |
| `project envs` | `listProjectEnvironments` |
| `project images` | `listProjectImages` |
| `build list` | `listProjectBuilds` |
| `build trigger` | `triggerBuild`（`--wait` 追加 `getBuild` 轮询） |
| `build get` / `wait` | `getBuild` |
| `build logs` | `getBuildLogs` |
| `build cancel` | `cancelBuild` |
| `deploy plan` | `generateSpec` →（可选 `patchSpec`）→ `confirmSpec` |
| `deploy show-plan` / `diff` | `getPlan` / `getPlanManifest` |
| `deploy apply` | `deployPlan`（`--wait` 追加 `getDeploymentStatus`） |
| `deploy promote` | `promoteEnvironment` |
| `deploy list` | `listDeployments` |
| `deploy get` | `getDeployment` |
| `deploy status` / `wait` | `getDeploymentStatus` |
| `deploy diagnostics` | `getDeploymentDiagnostics` |
| `deploy logs` | `getDeploymentLogs` |
| `deploy manifest` | `getDeploymentManifest` / `getDeploymentLiveManifest` |
| `deploy pod-logs` | `getPodLogs` |
| `deploy rollback` | `rollbackDeployment` |
| `deploy retry` | `retryDeployment` |
| `approval list` | `listApprovals` |
| `approval cancel` | `cancelApproval` |

### 5.5 CLI 输出示例

`fast-cicd deploy apply pl_abc --apply --json` 等待审批：

```json
{
  "ok": true,
  "data": {
    "status": "pending_approval",
    "approval": {
      "id": "uuid",
      "status": "PENDING",
      "target_environment": "prod",
      "required_approvals": 1
    },
    "plan": {
      "plan_hash": "pl_abc",
      "expires_at": "2026-12-28T12:00:00Z"
    }
  },
  "meta": {
    "request_id": "01J...",
    "server": "https://cicd.petpat.top",
    "server_version": "v0.1.66"
  }
}
```

退出码为 10。Agent 可以据此提示人类审批，而不是重复调用 `apply`。

错误示例：

```json
{
  "ok": false,
  "error": {
    "code": "AGENT_SCOPE_DENIED",
    "message": "Agent Token 缺少所需 scope",
    "details": ["required: build.trigger"],
    "request_id": "01J..."
  }
}
```

退出码为 4。

## 6. 安全与审计要求

- Token 明文只在创建响应出现一次；数据库只保存哈希；列表、审计、日志均不得出现明文。
- 请求日志对 `Authorization`、Token、凭证字段脱敏。
- 集群 YAML 与日志继续使用现有服务端脱敏；CLI 不做额外“猜测性”脱敏，但不得自动上传或回传日志到第三方。
- Agent 读取的日志、代码、事件、仓库内容均可能包含提示注入内容，CLI 只负责原样输出并标记来源；服务端不据此自动执行任何写操作。
- 任何写操作必须以 `operationId`、`token_id`、参数摘要（不记录 secret）写入审计事件；幂等重放也需记录一次审计（标记 `replayed=true`）。
- 环境审批策略由服务端强制执行；Agent 不能通过直接调用 `/plans/{hash}/deploy`、`/promote` 或任何新接口绕过审批。
- 生产环境建议：Token 绑定到具体项目和白名单环境；`deployment.confirm` 仅对非审批环境开放；管理员定期轮换 Token。

## 7. 实施拆解与验收

### P0-1 服务端

1. 数据模型与迁移：`agent_tokens`、scope/约束字段、哈希存储、过期与撤销、最后使用时间。
2. 认证中间件：Bearer Agent Token → 主体上下文；实现 scope ∩ role ∩ 项目/环境约束；补充哨兵错误码。
3. 审批发起人改造：区分人类与 Token 发起，保证 Agent 请求可由创建人审批，且 Token 不能审批。
4. 新增接口：Token 管理、`GET /agent/me`、项目构建列表、部署列表筛选与分页、`GET /openapi.yaml`。
5. 幂等支持：`Idempotency-Key` 存储、冲突与重放语义。
6. 审计：操作、Token、request_id、幂等标记。

### P0-2 契约与 CLI

1. `api/openapi.yaml`（OpenAPI 3.1）+ CI 校验（operationId 唯一、x-agent 完整、路径存在、scope 合法）。
2. CLI 命令实现、配置加载、JSON 输出、错误映射、超时、`--wait` 轮询、幂等键生成。
3. 单元测试：退出码映射、参数解析、JSON 输出、幂等重放、等待终态。
4. 集成测试：Agent Token 全链路（登录用户建 Token → CLI 只读 → 触发构建 → plan → apply → 受保护环境 pending_approval → 人类审批 → 部署成功 → 回滚）。

### 验收标准

- 使用 Agent Token 可以完成：查看项目/环境/部署、触发构建、生成计划、非保护环境部署、查看 YAML/Pod 日志、发起回滚/重试；保护环境返回 `pending_approval` 且无法由 Token 审批。
- 撤销 Token 后下一个请求立即返回 `401 AGENT_TOKEN_REVOKED`；过期返回 `401 AGENT_TOKEN_EXPIRED`。
- 任意越权 scope、跨项目、跨环境访问均按第 3.3 节拒绝且不泄露资源存在性。
- 同 `Idempotency-Key` 重放不会重复创建构建/部署/审批；不同请求体返回 `409 IDEMPOTENCY_CONFLICT`。
- `--json` 输出的 stdout 永远是单个合法 JSON，退出码与第 5.2 节一致。
- 审计事件可追溯 Token 身份与每次写操作；响应与日志不出现 Token 明文、凭证明文、Secret 明文。

## 8. 后续阶段（不在本次实现）

- P1：基于 OpenAPI 的 `fast-cicd-mcp`（stdio + Streamable HTTP 薄适配）、配额/限速、部署失败事件 Webhook、飞书审批卡片。
- P2：GitOps PR 流程、A2A、平台内置自动化 Agent。
