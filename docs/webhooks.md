# Webhook 自动构建与 PR/MR 预览环境

Webhook 把「代码 push / tag → 自动构建」接进平台：GitHub 或自建 GitLab 项目配置回调后，推送事件会按项目绑定的源码凭证与镜像仓库凭证触发与手动构建一致的构建流程；构建成功后如果项目启用了「发布自动化」，仍按原有自动发布与定时发布窗口规则继续执行。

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
- `refs` 白名单是**精确匹配**，可带或不带 `refs/heads/`、`refs/tags/` 前缀；不区分 branch 与 tag 同名（与自动发布白名单一致），最多 20 项、不支持通配符和空格。
- 事件仓库路径必须与项目绑定仓库一致（`owner/repo` 或 `group/project`，忽略大小写）；不一致返回 422 `WEBHOOK_REPO_MISMATCH`。
- 项目未通过校验（`status != READY`）时返回 200 ignored `project_not_ready`，不创建构建。
- 幂等：使用与手动构建相同的 `idempotency_key`（项目、commit、ref、Dockerfile、构建参数、registry 凭证与密钥列表），相同输入重放返回 200 `deduplicated` 和已有构建，不产生重复构建。
- 构建成功后的自动发布与定时发布窗口逻辑不变：由项目「发布自动化」开关与 `auto_deploy_refs` / `deploy_window_*` 控制，与 Webhook 的 `refs` 白名单分别生效；PR/MR 预览构建不会触发主发布或定时发布窗口（最近成功构建查询会排除预览构建）。

## 2.1 PR / MR 预览环境

- 项目设置 Webhook 卡片可勾选「启用 PR / MR 预览环境」并配置 TTL（15-10080 分钟，默认 1440）；预览环境要求同时启用 Webhook，默认关闭。
- 事件触发：PR/MR `open` / `reopen` / `synchronize` / `update` 会以 head commit、项目绑定源码凭证触发一次构建（草稿 PR 忽略 `preview_draft`），构建成功后自动生成预览 spec/plan 并部署；每个 PR/MR 使用独立应用名 `<project-app>-pr-<number>` 与 `<app>.<target.base_domain>` 域名。预览使用项目首个环境（或 project.target_id）的 target 与 namespace，因此 target 必须配置 `base_domain`，否则返回 200 ignored `preview_no_base_domain`。
- 预览记录状态：`PENDING` → `DEPLOYING` → `ACTIVE` / `FAILED`；PR `closed` / MR `close` / `merge` 转为 `CLOSED`，超过 TTL 的活跃预览由控制面每分钟扫描转为 `EXPIRED`。
- 清理：关闭/合并/过期时按部署清单删除该预览的 Deployment、Service、Ingress 与平台托管 ConfigMap/Secret；共享的 registry imagePullSecret、PVC 与历史构建/部署记录保留。清理失败会记录 warning 与审计失败，不阻止关闭状态落库。
- 相同 PR/MR 相同 commit 重复事件返回 200 `{"status":"deduplicated","reason":"preview_unchanged"}`，不重复构建；不同 commit 复用预览记录并更新构建，旧构建完成后不会再部署。
- 预览环境不使用环境审批闸门，也不参与 `auto_promote`；历史预览构建记录可在项目构建列表查看，预览部署记录与普通部署共用详情页（environment 为 `preview-pr-<n>`）。
- 手动关闭：`POST /api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/close`（需要 `project.update`），立即清理资源并标记 `CLOSED`。
- 审计：`webhook.preview`、`preview.deploy`、`preview.active`、`preview.close`、`preview.expire`（失败记录 `FAILURE`）。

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
| PUT | `/api/v1/spaces/{sid}/projects/{pid}/webhook` | `project.update` | 保存 `{enabled, refs, preview_enabled, preview_ttl_minutes}`；首次启用且未配置密钥时生成并返回一次 `secret`；关闭 Webhook 会同时关闭预览 |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/webhook/rotate` | `project.update` | 生成新密钥并启用，返回一次 `secret`；旧密钥立即失效 |
| DELETE | `/api/v1/spaces/{sid}/projects/{pid}/webhook` | `project.update` | 停用并清除密钥，保留 ref 白名单 |
| POST | `/api/v1/webhooks/github/{pid}` | 公开（GitHub 签名） | GitHub push / ping 回调 |
| POST | `/api/v1/webhooks/gitlab/{pid}` | 公开（`X-Gitlab-Token`） | GitLab Push Hook / Tag Push Hook / Merge Request Hook 回调 |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/previews` | `project.read` | 最近 50 条 PR/MR 预览记录（状态、构建/部署 ID、host/url、TTL） |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/close` | `project.update` | 手动关闭预览并清理集群资源 |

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
    "preview_ttl_minutes": 1440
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
A：可以。Webhook 只负责触发构建；项目设置里的「构建成功后立即自动发布」和「定时发布窗口」按各自规则生效，两者独立配置。
