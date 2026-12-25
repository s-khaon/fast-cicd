# 空间 RBAC 与自定义角色

本文是空间内权限的权威说明。实现位于 `internal/authz`（静态权限目录与判定）、`internal/api/handlers_roles.go`（角色 API）、迁移 `0010_rbac_roles.sql`。平台管理员（`is_platform_admin`）与空间角色相互独立：平台管理员不自动获得任何空间的 owner 权限。

## 1. 这次线上阻塞的定位

现象：被邀请的 `member` 添加 GitHub 仓库、点「测试连接」返回「当前角色无权执行该操作」。

在 `feature` 分支修复前，实际矩阵是：

| 接口 | 修复前要求 | 结果 |
| --- | --- | --- |
| `POST /api/v1/spaces/{sid}/credentials` | owner | member 无法创建任何凭证，包括 private |
| `POST /api/v1/spaces/{sid}/credentials/test` | owner | member 无法测试连接 |
| `POST /api/v1/spaces/{sid}/credentials/ssh-key` | owner | member 无法生成只读 SSH 密钥 |
| `PATCH/DELETE /credentials/{cid}` | owner | member 无法补写 known_hosts 或撤销自己的 private 凭证 |

项目创建、项目校验、构建本身在修复前已经是 member 可用；真正阻塞的是**凭证创建与测试**。因此修复不是放宽项目接口，而是把凭证动作拆成 `private` / `shared` 两组权限。

修复后：

- `member` 可创建、测试、更新、撤销**自己创建的 private 凭证**（GitHub、GitLab、registry、SSH、build_secret 等类型）。
- `shared`（空间共享）凭证仍只由具备 `credential.create_shared` / `test_shared` / `update_shared` / `delete_shared` 的角色管理；默认只有 owner（以及本轮新增的 admin）具备。
- `member` 可以在项目、构建中**使用** shared 凭证（需要 `credential.use`），但列表只返回元数据，任何接口都不返回明文。
- 他人的 private 凭证不可见、不可测试、不可更新、不可撤销；按 ID 直连返回 404，避免泄露存在性。

## 2. 权限目录（静态，代码内常量）

权限不可在运行时新增；自定义角色只能从下表勾选。所有写操作都必须落到某个权限，handler 中不再用 `role == owner/member/viewer` 做判断。

| 分组 | 权限 | 说明 |
| --- | --- | --- |
| space | `space.read` / `space.update` / `space.delete` / `space.transfer` / `space.onboarding` | 查看、改设置、删除、转让、完成个人引导；删除与转让只归 owner |
| member | `member.read` / `member.invite` / `member.update` / `member.remove` | 成员与邀请 |
| role | `role.read` / `role.manage` | 查看角色、管理自定义角色；`role.manage` 只归 owner |
| credential | `credential.read` / `create_private` / `create_shared` / `test_own` / `test_shared` / `update_own` / `update_shared` / `delete_own` / `delete_shared` / `use` | 前缀均为 `credential.` |
| target | `target.read` / `target.create` / `target.update` / `target.delete` / `target.test` | `target.test` 为权限自检与 namespace 读取 |
| project | `project.read` / `project.create` / `project.update` / `project.delete` / `project.build` | `project.build` 用于生成部署信息 |
| build | `build.read` / `build.trigger` / `build.cancel` | |
| deployment | `deployment.read` / `deployment.create` / `deployment.confirm` / `deployment.rollback` / `deployment.approve` | `deployment.approve` 用于审批受保护环境的部署/晋级请求（不能审批自己发起的请求） |
| data_task | `data_task.read` / `data_task.run` / `data_task.manage` | `data_task.read` 查看配置与日志；`data_task.run` 执行与回滚；`data_task.manage` 创建/修改/删除配置（admin+） |
| runner | `runner.read` / `runner.manage` | 查看 Runner 心跳/当前构建；排空/恢复领取（`GET/PATCH /spaces/{sid}/runners`） |
| audit | `audit.read` | 审计事件只读 |

owner 系统角色始终 bypass 权限集合（但仍不能绕过私有凭证“仅创建者”的资源级规则）。

## 3. 默认系统角色矩阵

四个系统角色是全局种子（`role.space_id IS NULL`、`is_system=true`），不可编辑、不可删除。每个空间通过 `membership.role_id` 引用。

| 操作 | owner | admin | member | viewer |
| --- | --- | --- | --- | --- |
| 查看空间、项目、构建、部署、target、凭证元数据、成员、角色 | ✓ | ✓ | ✓ | ✓ |
| 查看审计 | ✓ | ✓ | — | ✓（只读） |
| 创建/修改项目、触发/取消构建、生成/确认部署、回滚 | ✓ | ✓ | ✓ | — |
| 审批受保护环境的部署/晋级（不能审批自己的请求） | ✓ | ✓ | — | — |
| 创建/测试/更新/删除自己的 private 凭证 | ✓ | ✓ | ✓ | — |
| 创建/测试/更新/删除 shared 凭证 | ✓ | ✓ | — | — |
| 使用 shared 凭证（项目/构建/部署） | ✓ | ✓ | ✓ | — |
| 创建/删除 target、权限自检 | ✓ | ✓ | 自检 | — |
| 邀请/移除成员、修改成员角色 | ✓ | — | — | — |
| 创建/编辑/删除/分配自定义角色 | ✓ | — | — | — |
| 空间设置修改 | ✓ | — | — | — |
| 空间转让、删除空间 | ✓ | — | — | — |
| 平台系统配置/升级 | 平台管理员（独立） | 平台管理员 | 平台管理员 | 平台管理员 |
| 平台管理员用户治理（列表/重置密码/禁用启用） | 平台管理员 | 平台管理员 | 平台管理员 | 平台管理员 |

约束：

- 空间 owner 唯一。迁移会把历史多 owner 数据按创建时间保留第一个，其余降级为 **admin**（保留运营权限，但仍不能管理成员、角色或转让空间，避免一次迁移把运营权限清零）；数据库有 `membership_one_owner` 唯一索引兜底。
- owner 不能被邀请、不能通过成员接口添加、不能被修改角色或移除；转让通过 `POST /spaces/{sid}/transfer` 完成（原 owner 降为 admin），删除空间接口本轮未实现，UI 明确标注“未开放”。
- `admin` 可管理运营资源与审计，但不能管理成员、角色、空间转让/删除。
- `viewer` 所有写操作均被服务端拒绝；凭证只返回元数据（`payload_enc` 永不序列化）。

## 4. 资源级规则（不因角色放宽）

- private 凭证：只有 `owner_user_id == 当前用户` 可读、可用、可测试、可更新、可撤销；空间 owner 也不能查看他人 private 凭证；引用关系接口对他人 private 返回 404。
- shared 凭证：具备 `credential.read` 的角色可看到元数据与引用关系；只有具备 `*_shared` 权限的角色可测试/更新/撤销；具备 `credential.use` 的角色可在项目与构建中引用。撤销被 target/项目引用的凭证需要显式 `force=true`，否则返回 `409 CREDENTIAL_IN_USE`。
- 明文：所有 API 只返回指纹与元数据；`PayloadEnc` 标记为 `json:"-"`，日志不记录 payload。
- 非空间成员访问 `/spaces/{sid}/...` 返回 404；空间成员权限不足返回 403。
- 私有凭证直连他人 ID 返回 404，不返回 403，避免泄露存在性。

## 5. API 与权限对照

| 方法 | 路径 | 权限 |
| --- | --- | --- |
| GET | `/spaces/{sid}/permissions` | `space.read`，返回当前角色、permissions、权限目录、系统角色矩阵 |
| POST | `/spaces/{sid}/transfer` | `space.transfer`，仅 owner；新 owner 必须是空间成员，原 owner 降为 admin |
| GET/POST/PATCH/DELETE | `/spaces/{sid}/roles[/{rid}]` | `role.read` / `role.manage` |
| GET | `/spaces/{sid}/members` | `member.read` |
| POST | `/spaces/{sid}/members` | `member.invite`（`role_id` 必填；不能授予 owner） |
| PATCH/DELETE | `/spaces/{sid}/members/{uid}` | `member.update` / `member.remove`（owner 不可变更/移除） |
| GET | `/spaces/{sid}/invitations` | `member.read` |
| DELETE/POST | `/spaces/{sid}/invitations/{iid}(/resend)` | `member.invite` |
| GET | `/spaces/{sid}/credentials` | `credential.read`（private 只返回本人） |
| POST | `/spaces/{sid}/credentials` | 至少一个 `credential.create_*`；private/shared 再按具体权限校验 |
| POST | `/spaces/{sid}/credentials/test` | `test_own` 或 `test_shared`；带 `credential_id` 时按凭证可见性校验 |
| POST | `/spaces/{sid}/credentials/ssh-key` | `create_private` 或 `create_shared` |
| PATCH/DELETE | `/spaces/{sid}/credentials/{cid}` | `update_own|update_shared`、`delete_own|delete_shared` |
| GET | `/spaces/{sid}/targets` | `target.read` |
| POST/DELETE | `/spaces/{sid}/targets[/{tid}]` | `target.create` / `target.delete` |
| POST | `/spaces/{sid}/targets/{tid}/probe` | `target.test` |
| GET/POST | `/spaces/{sid}/projects` | `project.read` / `project.create` |
| POST | `/spaces/{sid}/projects/{pid}/validate` | `project.update` |
| GET | `/spaces/{sid}/projects/{pid}/refs` | `project.read` |
| POST | `/spaces/{sid}/projects/{pid}/builds` | `build.trigger` |
| POST | `/spaces/{sid}/projects/{pid}/specs/generate` | `project.build` |
| GET | `/spaces/{sid}/audit-events` | `audit.read` |
| GET | `/builds/{bid}`、`/builds/{bid}/logs` | `build.read`（按 build 所属空间） |
| POST | `/builds/{bid}/cancel` | `build.cancel` |
| GET/PATCH/POST | `/specs/{id}`、`/specs/{id}/confirm` | `deployment.read` / `deployment.create` / `deployment.confirm` |
| GET/POST | `/plans/{hash}`、`/plans/{hash}/deploy` | `deployment.read` / `deployment.create` |
| GET | `/spaces/{sid}/projects/{pid}/approvals` | `deployment.read` |
| POST | `/spaces/{sid}/projects/{pid}/approvals/{aid}/approve`、`/reject` | `deployment.approve` |
| POST | `/spaces/{sid}/projects/{pid}/approvals/{aid}/cancel` | `deployment.create` |
| POST | `/spaces/{sid}/projects/{pid}/approvals/{aid}/execute` | `deployment.confirm` |
| GET/POST | `/deployments/{id}`、`/rollback` | `deployment.read` / `deployment.rollback` |
| GET/POST/PATCH/DELETE | `/spaces/{sid}/projects/{pid}/data-tasks[/{tid}]` | `data_task.read` / `data_task.manage` |
| POST | `/spaces/{sid}/projects/{pid}/data-tasks/{tid}/run` | `data_task.run` |
| POST | `/spaces/{sid}/projects/{pid}/data-tasks/{tid}/runs/{rid}/rollback` | `data_task.run` |
| GET | `/spaces/{sid}/projects/{pid}/data-tasks/{tid}/runs/{rid}` | `data_task.read` |
| GET | `/self/*`、`/system/settings*` | `is_platform_admin`（与空间角色无关） |

## 6. 403 契约

服务端统一返回：

```json
{
  "error": {
    "code": "FORBIDDEN_PERMISSION",
    "message": "当前角色无权执行该操作",
    "action": "credential.create",
    "required_permissions": ["credential.create_shared"],
    "request_id": "..."
  }
}
```

- `code` 稳定为 `FORBIDDEN_PERMISSION`；私有凭证越权读取/测试/撤销统一 404。
- `required_permissions` 只包含权限键，不包含凭证指纹、payload、资源名等敏感信息。
- 前端在 `api()` 中统一追加“需要什么权限、可以找谁”，凭证动作再追加 private/shared 说明；服务端 403 仍是权威，不依赖前端隐藏。

## 7. 数据模型与迁移

迁移 `0010_rbac_roles.sql`：

- 新增 `role(id, space_id, name, description, permissions jsonb, is_system, created_by, created_at, updated_at)`。
  - 系统角色 `space_id IS NULL`，`is_system=true`；自定义角色必须有 `space_id`。
  - 系统角色名称全局唯一；自定义角色同空间名称唯一。
- `membership` 增加 `role_id`，`invitation` 增加 `role_id`；旧 `role` 文本保留用于回滚读取。
- 回填：`membership.role`、`invitation.role` → 对应系统角色 `role_id`。
- 保护：`role_id` 外键阻止删除已分配角色；应用层再返回 409；系统角色与 owner 角色拒绝删除/编辑；`membership_one_owner` 唯一索引保证 owner 唯一。
- 角色删除前检查 `membership` 引用；未来如需强制删除，应先迁移成员再删角色，不允许级联清空成员。

回滚注意：

1. 旧版本二进制不会读取 `role_id`，会退回旧的 `role` 文本；`admin` 行在旧版本中 rank 为 0，会被拒绝。因此回滚前应把 admin/自定义角色成员改回 owner/member/viewer。
2. 自定义角色与 `role_id` 列可保留，不影响旧版本读取；不要回滚迁移 0010 的 `role` 列。
3. 邀请的 legacy `role` 对自定义角色写为 `member`；回滚后新邀请会按 member 处理。

## 8. 自定义角色

### API

- `GET /spaces/{sid}/roles`：系统 + 当前空间自定义角色。
- `POST /spaces/{sid}/roles`：`{name, description, permissions[]}`，名称 2-32 位小写字母/数字/`_`/`-`，不能与系统角色重名。
- `PATCH /spaces/{sid}/roles/{rid}`：系统角色返回 400。
- `DELETE /spaces/{sid}/roles/{rid}`：系统角色 / owner / 已分配角色拒绝。
- `PATCH /spaces/{sid}/members/{uid}`：`{role_id}`；不能改 owner，不能把成员设为 owner。
- 邀请/添加成员使用 `role_id`；不接受 owner。

### 防提权

- 只有 owner 具备 `role.manage`，且 `role.manage` / `space.transfer` / `space.delete` **不能写入任何自定义角色**。
- 创建或更新角色时，授予者必须自身具备待授予的每个权限；否则 403 并返回第一个不可授予的权限。
- 分配角色时同样校验 `CanGrant`，防止 owner 之外的成员把更高权限角色分配给别人。
- 角色变更审计：`role.created`、`role.updated`、`role.deleted`、`member.role_changed`、`member.added`、`member.removed`。

### 示例

| 角色 | 建议权限 |
| --- | --- |
| `developer` | `space.read`、`member.read`、`role.read`、`credential.read/create_private/test_own/update_own/delete_own/use`、`target.read/test`、`project.*`、`build.*`、`deployment.*` |
| `release-manager` | `space.read`、`member.read`、`role.read`、`credential.read/use`、`target.read`、`project.read/build`、`build.read/trigger/cancel`、`deployment.*` |
| `auditor` | `space.read`、`member.read`、`role.read`、`credential.read`、`target.read`、`project.read`、`build.read`、`deployment.read`、`audit.read` |

`release-manager` 不能创建/测试 shared 凭证；如果需要发布机器人管理共享凭证，应显式授予 `credential.create_shared/test_shared/update_shared/delete_shared`，并理解其影响范围。

## 9. UI 门禁规则

原则：**隐藏改善体验，禁用解释原因，服务端 403 才是安全边界**。不要声称隐藏等于安全。

- 导航：侧栏入口按 `*.read` 渲染；无权限直接 `hidden`；分组内全部子项无权限时整组隐藏。`系统配置`、`平台升级` 只对 `is_platform_admin` 显示。
- 项目详情二级 Tab：构建需 `build.read`，部署需 `deployment.read`，数据任务需 `data_task.read`，无权限不渲染。
- 深层链接：手输 hash 到无权限页面先渲染 403 说明页（所需权限、找谁），**不发起该页 API 请求**；服务端仍会拒绝直接 API 调用。
- 页面内操作：
  - 主入口（新建项目、邀请/添加成员、新建角色、创建凭证、接入 K3s）无权限时隐藏或替换为说明。
  - 表格行内操作（测试/撤销凭证、删除 target、回滚、取消构建、移除成员）无权限时禁用并带 `title` 提示所需权限。
  - viewer 页面纯只读，所有写按钮不可点。
- 权限来源：`/me?space_id=...` 返回当前空间 `permissions[]`；前端统一 `can(permission)`，不硬编码角色名。切换空间或角色变更后重新拉取并重绘导航与按钮。
- 私有/共享凭证：凭证页固定说明 private 仅创建者可见可用可测试；shared 由具备 shared 权限的角色管理，member 只能引用。SSH 行内测试不可用时不提供按钮，改在连接向导中测试主机指纹。
- 390 宽度：权限勾选使用 `grid-template-columns: 1fr`，表格沿用 `.table-wrap` 横向滚动；无内联脚本、无 CDN。
- 自定义角色若不含 `space.read`，默认落地 `#/overview` 会渲染 403（`overview` 依赖 `space.read`）。这是权限模型的直接结果，不是隐藏失效；建议自定义角色保留 `space.read`，或直接访问有权限的 `#/projects` 等路由。

## 10. 未来边界与未验证项

- 未来 SSO/SCIM：空间角色仍以 `role_id` 为准，SSO 组映射到角色 ID，不直接映射权限字符串；需要处理组变更的审计与去授权。
- 资源级权限：当前仅对 private 凭证做“创建者”资源级限制。项目/target/部署级别共享与审批不在本轮范围；若引入，需要独立的 `resource_acl` 表，不能把资源 ID 塞进角色权限。
- 平台管理员与空间 owner 分离：平台管理员不能通过 `is_platform_admin` 读取空间密钥；需要显式加入空间。
- **验证状态（2026-12-20，0.1.9）**：已在真实 PostgreSQL 16.16 上验证全新库 `0001`→`0010`、重复 `migrate` 幂等、`0001–0009` 旧数据回填（owner 唯一、多 owner 降 admin、`role_id` 回填、旧 `role` 文本可读），`TEST_DATABASE_URL` 下全部测试含 `TestRBACIntegration` 通过；已用 headless Chrome 157 在 1440/390 宽度验证 owner/admin/member/viewer/自定义角色的导航与二级 Tab、整组隐藏、深层链接 403（零该页 API 请求）、按钮禁用与 tooltip、角色页与权限勾选、成员/邀请角色下拉、private/shared 凭证说明与测试，均无 console error、CSP 违规或页面级横向溢出。
- **仍未验证**：真实 K3s 部署与回滚、真实 GitHub/GitLab/镜像仓库推送、生产 PostgreSQL 高可用与 TLS、真实 SMTP 发信；这些不能由本轮临时 PG + headless Chrome 覆盖。
