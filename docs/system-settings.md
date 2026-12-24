# 系统配置

平台管理员可在控制台「设置与审计 → 系统配置」（`#/settings/system`）修改 `publicURL`、SMTP 邮件、AI 网关、运行限制与数据保留，保存后立即生效，不需要重启控制面，也不需要修改 Helm values。

## 权限

- 只有 `user.is_platform_admin = true` 的平台管理员可访问 `GET/PUT /api/v1/system/settings` 与 `POST /api/v1/system/settings/test-email`。
- 空间内的 `owner`、`member`、`viewer` 都不是平台管理员，统一返回 `403 FORBIDDEN`；页面直接显示 403 状态。
- 读写都会写审计：`system_setting.updated`（每个变更 key 一条）与 `system_setting.test_email`。审计只记录 key、操作者、结果，不记录 value。

## 读取顺序

固定为 **数据库 > 环境变量 / Helm 种子 > 默认值**：

1. 页面保存过的值存在 `system_setting` 表，优先使用；
2. 没有数据库记录时读 `FAST_CICD_*` 环境变量（由 Helm ConfigMap/Secret 注入）；
3. 都没有时使用内置默认值。

每次操作都会读取当前设置，因此保存后立即生效。`system_setting` 未迁移或数据库不可读时，邀请/邮件等链路会回退到启动配置或返回明确错误，不会静默使用错误值。

## 设置项

| key | 页面 | 类型 | 默认 | 环境变量兜底 | 说明 |
|---|---|---|---|---|---|
| `general.public_url` | 通用 | URL | 空 | `FAST_CICD_PUBLIC_URL` | 邀请链接前缀；留空按请求 Host/协议推导 |
| `security.allowed_outbound_hosts` | 安全 | 文本 | 空 | `FAST_CICD_ALLOWED_OUTBOUND_HOSTS` | `host:port` 或 `CIDR:port`，逗号分隔；空 = 只允许公网 HTTPS 默认端口 |
| `security.trusted_proxies` | 安全 | 文本 | 空 | `FAST_CICD_TRUSTED_PROXIES` | 只有 RemoteAddr 命中时才解析 XFF；不要配 `0.0.0.0/0` |
| `security.login_max_failures` | 安全 | 整数 | `5` | `FAST_CICD_LOGIN_MAX_FAILURES` | 同一 IP 或邮箱在窗口内的失败上限，1-50 |
| `security.login_window` | 安全 | 时长 | `1m` | `FAST_CICD_LOGIN_WINDOW` | 失败计数窗口，10s-1h |
| `security.login_lockout` | 安全 | 时长 | `15m` | `FAST_CICD_LOGIN_LOCKOUT` | 触发锁定后的 429 时长，1m-24h |
| `mail.enabled` | 邮件 | 布尔 | `true` | `FAST_CICD_SMTP_ENABLED` | 关闭后不发信，但邀请仍返回链接 |
| `mail.host` | 邮件 | 文本 | 空 | `FAST_CICD_SMTP_HOST` | SMTP 主机 |
| `mail.port` | 邮件 | 整数 | `587` | `FAST_CICD_SMTP_PORT` | 1–65535；465 隐式 TLS，其余 STARTTLS |
| `mail.username` | 邮件 | 文本 | 空 | `FAST_CICD_SMTP_USERNAME` | 可留空表示无认证 |
| `mail.password` | 邮件 | 密码（secret） | 空 | `FAST_CICD_SMTP_PASSWORD` | 只写不读 |
| `mail.from` | 邮件 | 邮箱 | 空 | `FAST_CICD_SMTP_FROM` | 发件人 |
| `mail.tls` | 邮件 | 布尔 | `true` | `FAST_CICD_SMTP_TLS` | 是否启用 TLS |
| `ai.endpoint` | AI | URL | 空 | `FAST_CICD_AI_ENDPOINT` | 空 = 内置规则 Provider，不发起外网请求 |
| `ai.model` | AI | 文本 | 空 | `FAST_CICD_AI_MODEL` | OpenAI 兼容模型名 |
| `ai.api_key` | AI | 密码（secret） | 空 | `FAST_CICD_AI_API_KEY` | 只写不读 |
| `ai.timeout` | AI | 时长 | `20s` | `FAST_CICD_AI_TIMEOUT` | 5s–2m |
| `runtime.plan_ttl` | 运行限制 | 时长 | `30m` | `FAST_CICD_PLAN_TTL` | DeployPlan 有效期，5m–24h |
| `runtime.build_timeout` | 运行限制 | 时长 | `40m` | `FAST_CICD_BUILD_TIMEOUT` | 构建超时全局兜底（项目未设 `build_timeout_seconds` 时生效），1m–4h |
| `runtime.deploy_timeout` | 运行限制 | 时长 | `5m` | `FAST_CICD_DEPLOY_TIMEOUT` | 部署等待上限，30s–15m |
| `retention.audit_days` | 数据保留 | 整数 | `365` | `FAST_CICD_RETENTION_AUDIT_DAYS` | `fast-cicd maintenance` 清理审计事件的天数；`0` 不清理 |
| `retention.build_log_days` | 数据保留 | 整数 | `30` | `FAST_CICD_RETENTION_BUILD_LOG_DAYS` | 清理 `build_log` 的天数；`0` 不清理 |
| `retention.approval_days` | 数据保留 | 整数 | `0` | `FAST_CICD_RETENTION_APPROVAL_DAYS` | 清理已结束（`APPROVED/REJECTED/CANCELED/EXPIRED`）审批的天数；`0` 不清理，`PENDING` 永不清理 |
| `retention.auto_deploy_days` | 数据保留 | 整数 | `0` | `FAST_CICD_RETENTION_AUTO_DEPLOY_DAYS` | 清理 `auto_deploy_attempt` 的天数；`0` 不清理，不影响构建/部署历史 |

运行限制在每次创建构建、生成计划或执行部署时读取并校验；已有进行中的任务不会被追溯修改。

## 数据保留与审计导出

- 「数据保留」分组的 `retention.*` 都是非 secret，只有平台管理员可改；空间 owner 不能修改，但具备
  `audit.read` 的角色可以导出本空间审计。
- 清理是显式运维动作，不在控制面后台静默执行：

  ```bash
  kubectl -n fast-cicd exec deploy/fast-cicd -c control-plane -- \
    /fast-cicd maintenance --dry-run
  kubectl -n fast-cicd exec deploy/fast-cicd -c control-plane -- \
    /fast-cicd maintenance --actor-email admin@example.com
  ```

  `maintenance` 读取 `retention.audit_days` / `retention.build_log_days` / `retention.approval_days` /
  `retention.auto_deploy_days`，也可用 `--audit-days` / `--build-log-days` / `--approval-days` /
  `--auto-deploy-days` 临时覆盖；`--dry-run` 只统计不删除。
  已结束审批按结束时间（`COALESCE(decided_at, updated_at)`）早于截止时间清理，投票随外键级联删除；`PENDING` 请求即使很旧也不会被清理。
  自动发布尝试按 `created_at` 清理，只删除 `auto_deploy_attempt` 记录，不删除构建与部署历史。
  清理结果写审计 `environment_approval.retention.purge` / `auto_deploy_attempt.retention.purge`；
  审计清理与“删除条数、时间范围、执行者”留痕在同一个数据库事务内完成，失败整体回滚；
  普通 API 对 `audit_event` 仍是 append-only。
- `GET /api/v1/spaces/{sid}/audit/export?from=<RFC3339>&to=<RFC3339>&limit=<1-50000>`：
  需要 `audit.read`，导出固定字段 CSV；默认最近 30 天、10000 行，单次最多 90 天、50000 行。
  CSV 使用 RFC 4180 转义，并对以 `= + - @` 开头的单元格前置单引号防公式注入；不包含 secret 明文。

## 安全设置

「安全」分组只允许平台管理员修改，全部为非 secret，保存后立即生效：

- **出站白名单**：控制面访问自建 GitLab/SSH 时使用。默认只允许公网 HTTPS 默认端口；私网地址、HTTP、非默认端口必须显式加入。格式 `host:port` 或 `CIDR:port`，逗号分隔。
- **可信代理网段**：只有 `RemoteAddr` 命中时才解析 `X-Forwarded-For`（从右往左取第一个非可信地址）；留空表示完全不信任 XFF。不要填写 `0.0.0.0/0`。
- **登录失败次数 / 窗口 / 锁定**：`/auth/login` 按 IP 与邮箱双维度独立计数，状态在 PostgreSQL 中跨副本共享，达到阈值后返回 `429` + `Retry-After`；未知邮箱与密码错误使用同一文案。

### 自建 GitLab 接入步骤

1. 管理员打开「设置与审计 → 系统配置 → 安全」，在「出站白名单」填写 `gitlab.internal.example.com:443`（自建 SSH 再加 `gitlab.internal.example.com:22`）。
2. 保存后立即生效；若实例使用非默认端口或 HTTP，填写实际 `host:端口`。
3. 回到「凭证」向导，填写 GitLab 根地址并测试连接；已保存凭证只使用凭证内的 `base_url`/`host`，不会读取请求体覆盖。
4. 也可以用 Helm 种子：`--set config.allowedOutboundHosts=gitlab.internal.example.com:443` 或环境变量 `FAST_CICD_ALLOWED_OUTBOUND_HOSTS`。

### 多副本边界

登录失败计数、凭证测试、邀请、找回密码与 Webhook 等限流都先经过进程内固定窗口，再写入 PostgreSQL 共享桶（`rate_limit_bucket` / `login_attempt`），多副本共享同一阈值；数据库异常时限流退回本地计数（记录 warn），避免放大为全站登录阻断。共享状态每小时清理 48 小时前的旧行；生产仍建议在 Ingress/网关叠加限流。

## 加密与只写不读

- secret（`mail.password`、`ai.api_key`）使用现有 AES-256-GCM 加密，密文格式 `v1:base64(nonce||ciphertext)`。
- AAD 固定为 `system_setting:<key>`，防止把某 key 的密文挪到另一个 key 解密。
- `GET /api/v1/system/settings` 只返回：分组、非敏感值、secret 的 `configured` 标记、`source`（`db` / `env` / `default`）。**绝不返回密码或 API Key 明文、密文或指纹。**
- `PUT` 语义：
  - 请求体 `{"values": {"<key>": "<value>"}, "clear": ["<key>"]}`；
  - `values` 中 secret 为空字符串表示**保留已有值**；
  - `clear` 显式清除；清除 secret 会写入空值密文并在页面显示“未设置”，不会回退到环境变量（除非删除数据库行）。
  - 只接受白名单 key；未知 key、端口越界、URL/邮箱/布尔/时长非法均返回 `400 VALIDATION_ERROR`。
- 日志、审计与错误信息不包含 secret 明文；设置服务解密失败时只记录 key。

## 测试邮件

- `POST /api/v1/system/settings/test-email`，请求体 `{"to":"ops@example.com"}`。
- 使用**当前已保存**的 SMTP 设置，与邀请邮件共用同一发送器。
- 按平台管理员 + IP 限流：5 次/分钟。
- 错误码：

| 错误码 | HTTP | 含义 |
|---|---|---|
| `SMTP_NOT_CONFIGURED` | 400 | 邮件关闭，或 host/from 未配置 |
| `SMTP_AUTH_FAILED` | 502 | 用户名/密码认证失败 |
| `SMTP_CONNECT_FAILED` | 502 | 无法连接 host:port |
| `SMTP_TLS_FAILED` | 502 | STARTTLS/隐式 TLS 失败或服务器不支持 |
| `SMTP_SEND_FAILED` | 502 | MAIL FROM / RCPT TO / DATA 等发送阶段失败 |

## 邀请邮件与 publicURL

- `internal/mail` 不再依赖启动时注入的 SMTP；每次发信从设置服务读取当前 SMTP。
- 创建/重发邀请时，`invite_url` 使用当前 `general.public_url`；为空时回退到请求的 Host/协议。
- SMTP 未启用时仍返回 `invite_url` 与 `email_sent=false`，不阻塞邀请流程。
- 测试邮件与邀请邮件共用同一个 `mail.Sender` 与错误分类。

## Helm 种子

Helm 中的 `config.publicURL`、`config.smtp.*`、`config.ai*` 仍然渲染为环境变量，但只作为首次安装种子与兜底。页面保存后数据库值优先：

- 不需要为了改 SMTP 地址、密码、发件人而执行 `helm upgrade`；
- `secrets.smtpPassword` 可继续作为初始种子；推荐安装后在页面填写并清除 values 中的真实密码；
- 删除数据库中的对应 `system_setting` 行才会重新回退到环境变量。

## 适合迁到页面 vs 必须留在 Helm

| 配置 | 位置 | 原因 |
|---|---|---|
| `publicURL` | 页面 | 纯运行期展示/链接前缀，保存即可生效 |
| SMTP host/port/username/password/from/TLS/启用 | 页面 | 运行期读取；密码加密入库 |
| `ai.endpoint/model/api_key/timeout` | 页面 | 运行期读取；API Key 加密入库 |
| `planTTL`、`buildTimeout`、`deployTimeout` | 页面 | 每次操作读取并校验范围 |
| `retention.audit_days`、`retention.build_log_days`、`retention.approval_days`、`retention.auto_deploy_days` | 页面 | 非 secret；由显式 `maintenance` 命令读取，`0` 表示不清理 |
| master key、session secret、runner token、bootstrap 密码 | Helm/Secret | 启动时用于解密、签名、准入与首次引导；页面存储会形成自举/提权风险 |
| 数据库连接串 | Helm/Secret | 启动前必须存在，无法存数据库 |
| Ingress / TLS 证书 / Service | Helm | 属于集群入口与证书生命周期，需 GitOps/证书管理器 |
| 副本数、资源 requests/limits、存储、探针 | Helm | 属于部署拓扑与容量，改页面会导致滚动更新/漂移 |
| Runner 代理、镜像源、Runner 镜像/令牌 | Helm | Runner 进程需重启并重新注入环境；不在控制面进程内 |
| 控制面/Runner 镜像 tag、仓库 | Helm/发布流水线 | 属于制品发布，必须可审计、可回滚 |
| `deployDryRun` | Helm | 安全演示开关，误开会让部署“假成功”，不允许页面误触 |

原则：**页面只承载“运行期、低风险、可立即生效”的业务配置**；涉及启动自举、集群拓扑、制品与安全边界的配置继续留在 Helm，不为了“统一”而迁移。

## P1 / 未实现

- `logLevel`：日志器在进程启动时固定级别；动态改级别需要把 `slog.LevelVar` 从 `main` 注入所有组件并重新验证，风险高于本期范围，暂留 Helm `config.logLevel`。
- `POST /api/v1/system/settings/test-ai`：AI 设置已可页面保存并生效，但未提供在线连通性测试按钮；建议在生成 AppSpec 时观察降级警告，或后续补 test-ai。
- `deployPoll`、self-upgrade timeout、session TTL 等未迁移：分别属于部署节奏与自升级/会话边界，保持 Helm 配置。
- 登录锁定与通用限流已使用 PostgreSQL 共享状态（本地固定窗口作为第一层）；生产仍建议在 Ingress/网关叠加。

## 测试

- 单元测试：设置服务覆盖 `DB > env > default`、AES-GCM 加密/解密、secret 掩码、空值保留、显式清除、校验与运行时读取。
- API 测试：平台管理员之外的角色（空间 owner/member/viewer）访问返回 403；GET 不泄露 secret；PUT 校验与审计只记录 key；测试邮件成功/未配置/认证失败与限流；邀请使用数据库中的 SMTP 与 publicURL。
- 集成测试：设置 `TEST_DATABASE_URL` 后运行 `go test ./internal/store/postgres/` 覆盖 0008 迁移与 `system_setting` upsert/version。
- **未验证**：没有真实 SMTP 服务；自动测试使用可注入发送器与本地 fake 配置，未做真实投递。上线前请用页面「测试邮件」对真实 SMTP 验证一次。
