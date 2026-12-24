# Webhook 自动构建与 PR/MR 预览环境

Webhook 把「代码 push / tag → 自动构建」接进平台：GitHub 或自建 GitLab 项目配置回调后，推送事件会按项目绑定的源码凭证与镜像仓库凭证触发与手动构建一致的构建流程；构建成功后可继续按项目级「自动发布规则」或旧版自动发布开关与定时发布窗口执行。

可选开启 **PR / MR 预览环境**（默认关闭）：为每个 GitHub Pull Request / GitLab Merge Request 构建并部署独立的临时预览应用与访问域名，PR 关闭/合并或到期后自动清理集群资源。

> 验证状态：签名/令牌校验、幂等去重、ref 过滤、权限与错误码由 `go test ./internal/api` 覆盖；**真实 GitHub / GitLab 回调投递与内网穿透未在本仓库 CI 中验证**，上线前请用仓库的「测试推送」或 push 一次提交确认返回 2xx。

## 1. 配置步骤

先选择一个 GitHub 或自建 GitLab 来源的项目，进入 **项目设置 → Webhook 自动构建**：

1. 点击「生成密钥并启用」。页面会显示回调地址与密钥；**密钥只显示这一次**，平台只保存 AES-256-GCM 密文。
2. 复制回调地址与密钥填入代码仓库：
   - **GitHub**：仓库 `Settings → Webhooks → Add webhook`
     - Payload URL：页面显示的回调地址
     - Content type：`application/json`
     - Secret：页面显示的 Webhook 密钥
     - 事件：`Just the push event`；需要 PR 预览时额外勾选 `Pull requests`
   - **GitLab**：项目 `Settings → Webhooks → Add new webhook`
     - URL：页面显示的回调地址
     - Secret token：页面显示的 Webhook 密钥
     - 触发事件：勾选 `Push events`；需要 tag 自动构建时同时勾选 `Tag push events`；需要 MR 预览时额外勾选 `Merge request events`
3. 按需填写「允许触发的分支 / tag」后保存。留空表示所有分支与 tag 都触发。
4. 在仓库侧执行一次测试推送或提交代码，确认「最近触发」显示构建链接。

回调地址来自平台 **系统配置 → publicURL**（留空时按当前请求 Host 与协议推导）。如果代码源在公网而平台在内网，需要由你的网关把 `/api/v1/webhooks/{github|gitlab}/{project_id}` 暴露给代码源，并保持 TLS。

## 2. 触发规则

- 支持事件：
  - GitHub：`push`（包括分支与 tag）与 `pull_request`（opened / synchronize / reopened / closed）；`ping` 返回 200 pong，不创建构建；其他事件返回 200 `{"status":"ignored","reason":"event_not_supported"}`。
  - GitLab：`Push Hook`、`Tag Push Hook` 与 `Merge Request Hook`（open / update / reopen / close / merge）；其他事件返回 200 ignored。
- 只接受 `refs/heads/<branch>` 与 `refs/tags/<tag>`；其他 ref 返回 200 ignored。
- 删除分支 / 删除 tag 的事件（`after` 全为 0 或 `deleted=true`）不创建构建，返回 `ref_deleted`。
- `refs` 白名单是**精确匹配**，可带或不带 `refs/heads/`、`refs/tags/` 前缀；不区分 branch 与 tag 同名，最多 20 项、不支持通配符和空格。若 ref 未命中该白名单，但命中了项目已启用的自动发布规则，仍会放行触发构建。
- 事件仓库路径必须与项目绑定仓库一致（`owner/repo` 或 `group/project`，忽略大小写）；不一致返回 422 `WEBHOOK_REPO_MISMATCH`。
- 项目未通过校验（`status != READY`）时返回 200 ignored `project_not_ready`，不创建构建。
- 幂等：使用与手动构建相同的 `idempotency_key`（项目、commit、ref、Dockerfile、构建参数、registry 凭证与密钥列表），相同输入重放返回 200 `deduplicated` 和已有构建，不产生重复构建。
- 构建成功后的自动发布：项目配置了任意自动发布规则时由规则接管（按优先级、ref 类型与模式匹配，并选择规则绑定的部署环境；全部停用即不自动发布，不回退旧开关）；未配置规则时沿用项目「发布自动化」开关与 `auto_deploy_refs` / `deploy_window_*` 精确白名单。PR/MR 预览构建不会触发主发布或定时发布窗口（最近成功构建查询会排除预览构建）。

## 2.1 PR / MR 预览环境

- 项目设置 Webhook 卡片可勾选「启用 PR / MR 预览环境」并配置 TTL（15-10080 分钟，默认 1440）；预览环境要求同时启用 Webhook，默认关闭。
- 事件触发：PR/MR `open` / `reopen` / `synchronize` / `update` 会以 head commit、项目绑定源码凭证触发一次构建（草稿 PR 忽略 `preview_draft`），构建成功后自动生成预览 spec/plan 并部署；每个 PR/MR 使用独立应用名 `<project-app>-pr-<number>` 与 `<app>.<target.base_domain>` 域名。预览使用项目首个环境（或 project.target_id）的 target 与 namespace，因此 target 必须配置 `base_domain`，否则返回 200 ignored `preview_no_base_domain`。
- 预览记录状态：`PENDING` → `DEPLOYING` → `ACTIVE` / `FAILED`；PR `closed` / MR `close` / `merge` 转为 `CLOSED`，超过 TTL 的活跃预览由控制面每分钟扫描转为 `EXPIRED`。
- 清理：关闭/合并/过期时按部署清单删除该预览的 Deployment、Service、Ingress 与平台托管 ConfigMap/Secret；共享的 registry imagePullSecret、PVC 与历史构建/部署记录保留。清理失败会记录 warning 与审计失败，不阻止关闭状态落库。
- 相同 PR/MR 相同 commit 重复事件返回 200 `{"status":"deduplicated","reason":"preview_unchanged"}`，不重复构建；不同 commit 复用预览记录并更新构建，旧构建完成后不会再部署。
- 预览环境不使用环境审批闸门，也不参与 `auto_promote`；历史预览构建记录可在项目构建列表查看，预览部署记录与普通部署共用详情页（environment 为 `preview-pr-<n>`）。
- 预览环境增强（项目设置 Webhook 卡片）：
  - `preview_env`：每行一个 `KEY=VALUE`，最多 50 个、单值 2048 字节、总大小 16KB；在生成预览 AppSpec 后覆盖同名环境变量（清除 Secret/ConfigMap 引用）或追加，校验失败返回 400 `VALIDATION`。
  - `preview_replicas`：0 表示沿用生成结果，1-10 强制覆盖预览副本数；`preview_cpu_request` / `preview_cpu_limit` / `preview_memory_request` / `preview_memory_limit` 留空沿用生成结果，格式非法返回 400。
  - 到期提醒：控制面每分钟扫描 30 分钟内到期且未提醒过的活跃预览，发送 `preview.expiring` 通知（每个 TTL 周期只提醒一次，续期后清空提醒标记）。
  - 手动续期：`POST /api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/renew`（`{"extend_minutes": 60}`，15-10080，缺省取项目 TTL），在原到期时间上延长并受最大 TTL 10080 分钟约束；已关闭/过期返回 400 `PREVIEW_CLOSED`。
- PR/MR 审批门禁（可选，默认关闭）：
  - 项目配置 `pr_gate_enabled`、`pr_gate_required_approvals`（0-10）。开启后控制面计算门禁并写入代码托管平台提交状态，context 固定为 `fast-cicd/preview`：
    - 预览 `ACTIVE` 且当前有效审批人数 ≥ 必需人数 → `success`；
    - 等待/部署中或审批人数不足 → `pending`；
    - 预览部署失败/关闭/过期 → `failure`（关闭/过期不再写外部状态）。
  - GitHub 通过 PR reviews 统计每个用户最新 review 状态为 `APPROVED` 的人数；GitLab 通过 MR approvals 接口读取 `approved_by` 去重人数。审批变更由 `pull_request_review`（GitHub）与 MR `approved` / `unapproved` / `approval`（GitLab）事件触发刷新，也可在控制台或 API 手动刷新。
  - **合并门禁需配合代码平台分支保护**：在 GitHub Branch protection / GitLab Merge request approvals 中要求状态检查 `fast-cicd/preview` 通过后才允许合并；平台不直接阻止代码平台合并操作。
  - 手动刷新：`POST /api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/gate/refresh`（`project.update`）。
- 手动关闭：`POST /api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/close`（需要 `project.update`），立即清理资源并标记 `CLOSED`。
- 审计：`webhook.preview`、`preview.deploy`、`preview.active`、`preview.close`、`preview.expire`、`preview.renew`、`preview.remind`、`preview.gate.refresh`（失败记录 `FAILURE`）。

## 2.2 自动发布规则

- 每个项目最多 50 条规则，字段：`name`、`ref_kind`（`any` / `branch` / `tag`）、`match_mode`（`glob` / `exact` / `regex`）、`pattern`、`environment`（留空表示主环境，否则必须是项目已配置的部署环境）、`priority`（0-9999，数字越小越先匹配）、`enabled`。
- `glob` 支持 `*`（匹配任意字符，含 `/`）与 `?`（单个字符），锚定匹配整个 ref 名称；`regex` 使用 Go 正则直接匹配 ref 名称；匹配前会去掉 `refs/heads/`、`refs/tags/`、`tags/` 前缀。
- 规则命中的 ref 会在 Webhook 精确白名单之外额外放行构建；构建记录保存 `ref_kind`（branch/tag），用于区分同名分支与 Tag。旧构建 `ref_kind` 为空时只按 ref 模式匹配。
- 自动发布尝试的初始 reason 与部署事件会记录命中规则名称与目标环境；配置了规则但全部停用时不会回退到旧版自动发布开关。
- 配置支持「测试匹配」接口，只返回命中结果与原因，不会创建构建或部署。

## 3. 安全模型

- 公开入口不依赖登录会话，但项目必须 `webhook_enabled=true` 且已配置密钥；未启用、来源不匹配、项目不存在统一返回 404，避免泄露项目状态。
- GitHub 校验 `X-Hub-Signature-256: sha256=<hex>`（HMAC-SHA256，签名原文为请求体）；GitLab 校验 `X-Gitlab-Token`（常量时间比较）。校验失败返回 401 `WEBHOOK_UNAUTHORIZED`，不创建构建。
- 密钥随机生成 32 字节，AES-256-GCM 加密存储，AAD 绑定 `space_id:project-webhook:project_id`；仅生成或轮换的响应返回一次明文，GET 接口只返回 `secret_configured`。
- 轮换密钥立即让旧密钥失效，需要同步更新仓库侧配置；停用并清除密钥后公开入口立即返回 404。
- 系统触发构建使用项目绑定的源码/镜像仓库凭证（可包含私有凭证），跳过登录用户权限，但保留凭证 `allowed_uses` 校验；审计事件 `webhook.build` 的 actor 为空表示系统触发。
- 公开入口按 IP 限流（120 次/分钟，PostgreSQL 共享计数 + 本地第一层）；生产建议在 Ingress/网关层再叠加限流。
- 请求体上限 2 MiB；只解析事件字段，不执行仓库内容。

## 4. API

写操作要求 `Content-Type: application/json`。

| 方法 | 路径 | 权限 | 说明 |
|---|---|---|---|
| GET | `/api/v1/spaces/{sid}/projects/{pid}/webhook` | `project.read` | 读取启用状态、回调地址、ref 白名单与最近触发构建；不回显密钥 |
| PUT | `/api/v1/spaces/{sid}/projects/{pid}/webhook` | `project.update` | 保存 `{enabled, refs, preview_enabled, preview_ttl_minutes, preview_env, preview_replicas, preview_cpu_request, preview_cpu_limit, preview_memory_request, preview_memory_limit, pr_gate_enabled, pr_gate_required_approvals}`；首次启用且未配置密钥时生成并返回一次 `secret`；关闭 Webhook 会同时关闭预览 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/webhook/rotate` | `project.update` | 生成新密钥并启用，返回一次 `secret`；旧密钥立即失效 |
| DELETE | `/api/v1/spaces/{sid}/projects/{pid}/webhook` | `project.update` | 停用并清除密钥，保留 ref 白名单 |
| POST | `/api/v1/webhooks/github/{pid}` | 公开（GitHub 签名） | GitHub push / ping 回调 |
| POST | `/api/v1/webhooks/gitlab/{pid}` | 公开（`X-Gitlab-Token`） | GitLab Push Hook / Tag Push Hook / Merge Request Hook 回调 |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/previews` | `project.read` | 最近 50 条 PR/MR 预览记录（状态、构建/部署 ID、host/url、TTL） |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/close` | `project.update` | 手动关闭预览并清理集群资源 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/renew` | `project.update` | 手动续期预览（`extend_minutes` 15-10080，默认项目 TTL），清空到期提醒标记 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/gate/refresh` | `project.update` | 重新计算 PR/MR 审批门禁并写入 `fast-cicd/preview` 提交状态 |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/auto-deploy-rules` | `project.read` | 列出项目自动发布规则（按 priority、创建时间排序） |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/auto-deploy-rules` | `project.update` | 创建规则 `{name, ref_kind, match_mode, pattern, environment, priority, enabled}` |
| PUT | `/api/v1/spaces/{sid}/projects/{pid}/auto-deploy-rules/{rid}` | `project.update` | 更新规则字段，语义同创建 |
| DELETE | `/api/v1/spaces/{sid}/projects/{pid}/auto-deploy-rules/{rid}` | `project.update` | 删除规则 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/auto-deploy-rules/preview` | `project.read` | 测试 `{ref, ref_kind}` 命中哪条规则或旧版配置；不创建构建/部署 |

配置响应示例：

```json
{
  "webhook": {
    "project_id": "…",
    "enabled": true,
    "provider": "gitlab",
    "supported": true,
    "refs": ["main", "release"],
    "secret_configured": true,
    "path": "/api/v1/webhooks/gitlab/…",
    "url": "https://fast-cicd.example.com/api/v1/webhooks/gitlab/…",
    "last_triggered_at": "2026-12-23T10:00:00Z",
    "last_build_id": "…",
    "preview_enabled": false,
    "preview_supported": true,
    "preview_ttl_minutes": 1440,
    "preview_env": "",
    "preview_replicas": 0,
    "preview_cpu_request": "",
    "preview_cpu_limit": "",
    "preview_memory_request": "",
    "preview_memory_limit": "",
    "pr_gate_enabled": false,
    "pr_gate_required_approvals": 0
  }
}
```

回调响应：

- `202`：`{"status":"queued","build_id":"…","ref":"main","commit_sha":"…","deduplicated":false}`
- `200`：`{"status":"deduplicated","build_id":"…",...}` 或 `{"status":"ignored","reason":"ref_filtered|ref_deleted|ref_not_supported|event_not_supported|project_not_ready"}`
- `401 WEBHOOK_UNAUTHORIZED`：签名/令牌缺失或不匹配
- `404 NOT_FOUND`：项目不存在、未启用或来源不一致
- `422 WEBHOOK_REPO_MISMATCH`：事件仓库与项目仓库不一致
- 构建触发失败（例如代码源不可达、Dockerfile 缺失）返回与手动构建一致的稳定错误码，并在仓库 Webhook 投递记录中保留失败状态。

## 5. 常见问题

**Q：勾选了 GitHub push 但 tag 不触发？**
A：GitHub push 事件按 `refs/tags/...` 也能触发；确认 `refs` 白名单包含该 tag（或留空），且仓库 Webhook 没有过滤 tag。GitLab 需额外勾选 `Tag push events`。

**Q：返回 200 ignored 是失败吗？**
A：不是。`ref_filtered` / `ref_deleted` / `event_not_supported` 属于预期跳过；仓库侧显示投递成功。只有 4xx/5xx 才是配置或系统异常。

**Q：轮换密钥后旧配置还能用吗？**
A：不能，旧密钥立即失效。轮换后需把新密钥更新到 GitHub Secret 或 GitLab Secret token。

**Q：Webhook 构建可以自动发布吗？**
A：可以。Webhook 只负责触发构建；构建成功后的环境选择由项目「自动发布规则」决定（支持分支/Tag 类型、通配符/精确/正则与优先级）；未配置规则时沿用「构建成功后立即自动发布」和「定时发布窗口」的旧版配置。

**Q：为什么配了自动发布规则，构建成功后没有自动发布？**
A：确认项目是否已有规则但全部处于停用状态（规则模式不会回退旧开关），以及规则的 ref 类型、匹配模式和优先级是否命中该次构建；可在项目设置点击「测试匹配」验证。另需注意规则绑定的部署环境必须存在且 target 可用。
