# 空间成员邀请

成员邀请用于把**尚未注册**的邮箱加入空间：邮箱已注册时直接成为成员；未注册时创建一条 72 小时有效、单次使用的邀请。被邀请人打开链接，登录或注册（邮箱必须与邀请一致）后接受邀请。

角色模型使用系统角色 `owner`、`admin`、`member`、`viewer` 与空间自定义角色，权限细节见 [rbac.md](rbac.md)。邀请与添加成员需要 `member.invite`，邀请/成员角色使用 `role_id`；`owner` 唯一，不能通过邀请或成员接口授予。只有具备 `member.read` 的角色可以查看成员与邀请；撤销/重发邀请需要 `member.invite`。

## 流程

1. 空间 owner 在「设置与审计 → 成员 → 添加成员」输入邮箱与角色。
2. 邮箱已注册：直接写入 `membership`，返回 `{"status":"added","member":...}`，审计 `member.added`。
3. 邮箱未注册：创建邀请，返回 `{"status":"invited","invitation":...,"invite_url":"...","email_sent":false}`。审计 `invitation.created`。
   - 已启用 SMTP 时发送邀请邮件，`email_sent=true`；未启用时只返回 `invite_url`，控制台展示“复制邀请链接”。
4. 被邀请人打开 `/#/invite/{token}`：
   - 未登录：显示空间、角色、邀请人、过期时间与掩码邮箱，并提供登录/注册入口。
   - 登录邮箱与邀请不一致：返回 `INVITATION_EMAIL_MISMATCH`（403）。
   - 接受成功：同一事务写入 `membership`、标记邀请已接受，并写审计 `invitation.accepted`、`member.added`。
5. owner 可在成员页查看邀请列表（待接受/已接受/已过期/已撤销），撤销或重发。
   - 撤销：`DELETE /api/v1/spaces/{sid}/invitations/{id}`，审计 `invitation.revoked`。
   - 重发：生成全新 token，旧 token 立即失效，有效期重新计算 72 小时，审计 `invitation.resent`。
6. 邀请过期、撤销、已接受或邮箱不匹配时，接受接口返回明确错误码；页面给出对应下一步。

## API

| 方法 | 路径 | 权限 | 说明 |
|---|---|---|---|
| POST | `/api/v1/spaces/{sid}/members` | `member.invite` | 已注册直加；未注册创建邀请；`role_id` 必填，不能授予 owner |
| PATCH | `/api/v1/spaces/{sid}/members/{uid}` | `member.update` | 修改成员角色；不能修改 owner |
| DELETE | `/api/v1/spaces/{sid}/members/{uid}` | `member.remove` | 移除成员；不能移除 owner |
| GET | `/api/v1/spaces/{sid}/invitations` | `member.read` | 邀请列表，含推导状态 |
| DELETE | `/api/v1/spaces/{sid}/invitations/{id}` | `member.invite` | 撤销待接受或已过期邀请 |
| POST | `/api/v1/spaces/{sid}/invitations/{id}/resend` | `member.invite` | 轮换 token 并重发 |
| GET | `/api/v1/invitations/{token}` | 匿名 | 空间名、角色、邀请人、过期时间、掩码邮箱 |
| POST | `/api/v1/invitations/{token}/accept` | 登录 | 邮箱匹配后接受，单次事务 |
| POST | `/api/v1/auth/register` | 匿名 | 必须携带 `invite_token`，邮箱必须匹配 |

### 错误码

| code | HTTP | 含义 |
|---|---|---|
| `INVITATION_INVALID` | 404 | token 不存在或已被重发轮换 |
| `INVITATION_EXPIRED` | 410 | 超过 72 小时 |
| `INVITATION_REVOKED` | 410 | 被 owner 撤销 |
| `INVITATION_ALREADY_ACCEPTED` | 409 | 重复接受 |
| `INVITATION_EMAIL_MISMATCH` | 403 | 登录/注册邮箱与邀请不一致 |
| `INVITATION_ALREADY_PENDING` | 409 | 同一空间同一邮箱已有未结束邀请 |
| `MEMBER_ALREADY_EXISTS` | 409 | 已是成员 |
| `EMAIL_ALREADY_REGISTERED` | 409 | 注册时邮箱已存在，应改为登录后接受 |
| `INVITATION_NOT_PENDING` | 409 | 撤销/重发时状态不允许 |
| `RATE_LIMITED` | 429 | 触发进程内限流 |

## SMTP 与 publicURL 配置（页面优先）

平台管理员在「设置与审计 → 系统配置」（`#/settings/system`）修改 SMTP 与 publicURL，保存后立即生效，不需要重启或修改 Helm values。完整的设置项、加密与权限说明见 [system-settings.md](system-settings.md)。

- 读取顺序：**数据库（页面） > 环境变量 / Helm 种子 > 默认值**。
- 未启用 SMTP 时**不会发信**，邀请创建/重发仍成功并返回 `invite_url`。SMTP 不是硬依赖。
- 页面「测试邮件」使用当前已保存的 SMTP 设置，按平台管理员限流（5 次/分钟）；错误码区分未配置、认证失败、连接失败与 TLS 失败。
- 邀请邮件与测试邮件共用同一个发送器与当前 SMTP 设置。

环境变量仍作为首次安装种子与兜底：

| 变量 | 说明 |
|---|---|
| `FAST_CICD_PUBLIC_URL` | 对外地址，例如 `https://fast-cicd.example.com`；用于生成邀请链接。页面值优先，留空时按请求 Host/协议推导 |
| `FAST_CICD_SMTP_ENABLED` | 邮件总开关，默认 `true`；host/from 为空时仍不发信 |
| `FAST_CICD_SMTP_HOST` | SMTP 主机 |
| `FAST_CICD_SMTP_PORT` | 端口，默认 587；465 使用隐式 TLS，其他端口按配置 STARTTLS |
| `FAST_CICD_SMTP_USERNAME` | 用户名，可留空（无认证） |
| `FAST_CICD_SMTP_PASSWORD` | 密码，只能来自环境/Secret 或系统配置页面，不写日志、不回显 |
| `FAST_CICD_SMTP_FROM` | 发件人 |
| `FAST_CICD_SMTP_TLS` | 默认 `true` |

Helm values 仅作种子（页面保存后以数据库为准；新安装无需再为了改 SMTP 而 `helm upgrade`）：

```yaml
config:
  publicURL: https://fast-cicd.example.com
  smtp:
    enabled: true
    host: smtp.example.com
    port: 587
    username: fast-cicd
    from: fast-cicd@example.com
    tls: true
secrets:
  smtpPassword: ""   # 可选种子；推荐安装后在页面填写，禁止提交真实密码
```

`config.smtp.host` 与 `config.smtp.from` 同时为空时不启用邮件。使用 `secrets.existingSecret` 时，可选增加 `smtp-password` key；Deployment 以 `optional: true` 引用，缺省不影响启动。

## 安全设计

- **token**：32 字节 `crypto/rand`，base64url 无填充；数据库只保存 SHA-256 十六进制哈希，原文只在创建/重发响应中出现一次。
- **单次使用**：接受时在同一数据库事务内锁定邀请、写 `membership`、更新 `accepted_at` 与写审计；重复接受返回 `INVITATION_ALREADY_ACCEPTED`。
- **重发轮换**：重发直接替换 `token_hash`，旧 token 立即 404；不会保留旧哈希。
- **邮箱匹配**：接受与邀请注册都在服务端校验邮箱（大小写不敏感，统一小写存储），不依赖前端。
- **注册边界**：`/auth/register` 必须携带有效邀请 token，且邮箱必须与邀请一致；不存在开放注册。已存在用户要求登录后接受，不能通过注册接口重置或接管账号。
- **公开信息最小化**：公开邀请接口只返回空间名/slug、角色、邀请人显示名、过期时间与掩码邮箱；不返回邀请 ID、邀请人 UUID、完整邮箱或 token 哈希。
- **权限**：空间隔离沿用现有应用层过滤（所有邀请查询都带 `space_id`，无 RLS）；非空间成员访问邀请列表返回 404，成员/访客调用管理接口返回 403。
- **审计 append-only**：`invitation.created/accepted/revoked/resent` 与 `member.added` 写入 `audit_event`；接受流程的审计与 membership 同事务。
- **日志**：SMTP 密码、token 原文、邀请链接不写日志；邮件发送失败只记录邀请 ID 与错误码。
- **系统设置**：SMTP 密码与 AI API Key 使用 AES-GCM 加密存储（AAD 绑定 key），API 只返回 `configured`；审计 `system_setting.updated` 只记录 key。
- **限流**：邀请创建、接受、注册、公开查询使用进程内按 IP 固定窗口限流；多副本部署时每副本独立计数，生产仍建议在 Ingress/网关叠加限流。

## 已知未验证项

- 无 PostgreSQL 的环境只运行了内存 fake store 与迁移 checksum/幂等单测；真实 PG 集成测试需设置 `TEST_DATABASE_URL`（含 0008 system_setting）。
- 无真实 SMTP 服务的环境未做真实投递验证；自动化测试使用可注入发送器与本地 fake 配置，覆盖成功、认证失败与连接失败错误码。建议上线前用「系统配置 → 测试邮件」对真实 SMTP 验证一次。
- 多副本共享限流未实现（进程内计数）。
