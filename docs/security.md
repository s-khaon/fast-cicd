# 安全模型（v0.1.65）

## 信任边界

- 平台安装在用户已有的 Kubernetes 集群中（K3s 或标准 K8s），**不安装、不升级、不修复集群**。
- 平台控制面只在自己的 namespace 内持有只读 Role，不使用 ClusterRole/ClusterRoleBinding。
- 平台访问用户集群时，只使用用户上传的 namespace 级凭证；凭证经加密后落库。
- 构建 Runner 与控制面分离，不挂载宿主机 `docker.sock`，不使用 `privileged`/`hostPath`/`hostNetwork`。
- Runner 只接收「只读快照 + BuildKit 任务 + Harbor 登录信息 + 构建 secret」，**不接收源码凭证**；控制面不把源码写入磁盘。

### P1-lite 平台自升级权限

`selfManagement.lite.enabled=true` 时，控制面 Deployment 的 `serviceAccountName` 切换到 `<deployment>-self-dispatch`，并自动挂载该 SA 的 token：

- dispatcher：`batch/jobs` create/get/list/watch/delete；`apps/deployments` get；`pods` get/list/watch；`pods/log` get。**不能 patch Deployment、不能读 Secret。**
- upgrader：仅升级 Job Pod 使用，`apps/deployments` get/patch（`resourceNames` 只含配置的 Deployment）、`apps/replicasets` get/list/watch、`pods` get/list/watch、`pods/log` get。**不能读 Secret、不能 delete、不能 cluster-admin。**
- Job 只 JSON Patch `initContainers[migrate].image` 与 `containers[control-plane].image` 及平台注解，不改副本/资源/Env/探针/Ingress。
- 关闭开关时保留原有 `fast-cicd` SA/Role，渲染与 v0.1.2 字节级一致。
- 控制面主 SA 的旧 Role 已移除未使用的 `secrets` 读权限；开启 lite 后该 SA 不再挂载 token。

**风险承认（F4/F7）**：`create jobs` 仍是高权限——能创建 Job 就能在该 namespace 运行任意镜像的 Pod，并引用已有 SA 或 Secret；RBAC 的“不能读 Secret”不等于无法间接取得 Secret。当前实现也没有设计中的“独立 audience projected token”，控制面 Pod 直接使用 dispatcher SA 的默认挂载 token，权限集中在控制面进程。生产环境应叠加：

1. namespace 设置 `pod-security.kubernetes.io/enforce=restricted`；
2. 使用 Kyverno/Gatekeeper 或 chart 可选的 `selfManagement.lite.jobPolicy.enabled=true`（ValidatingAdmissionPolicy，要求 K8s 1.30+；不支持时保持 false）限制自升级 Job 只能使用 upgrader SA；
3. NetworkPolicy 限制该 namespace 出站；
4. 对 `system:serviceaccount:<ns>:<fullname>-self-dispatch` 的 `create jobs` 做审计告警。

## 凭证用途（allowed_uses）

M1 为每个凭证记录允许的用途，使用前逐项校验；类型与默认用途：

| 类型 | 默认用途 | 说明 |
|---|---|---|
| `git` | `git_read` | GitHub PAT / App 私钥 |
| `gitlab` | `git_read` | 自建 GitLab PAT |
| `ssh` | `ssh_read` | SSH 私钥 + `known_hosts`/`host_key` |
| `registry` | `registry_push` | Harbor robot 账号 |
| `build_secret` | `build_secret` | BuildKit `--secret`，payload 为 `{"value": "..."}` |
| `kubeconfig` / `sa_token` | `kube_deploy` | M3 部署执行使用 |

- 创建凭证时可显式传入 `allowed_uses` 子集，但必须属于该类型的允许集合。
- 私有凭证（`visibility=private`）仅创建者可用；其他成员引用返回 404，用途不符返回 403（`CREDENTIAL_USE_NOT_ALLOWED`）。
- 构建请求中的 secret 只按 `id` 引用 `build_secret` 凭证，控制面解密后经内部 API 下发给 Runner，Runner 写成 0600 临时文件并在任务结束删除。

## 出站访问（SSRF 防护）

控制面需要访问用户填写的代码源地址，因此所有外部目标都经过 `internal/netguard` 的统一校验：

- **默认只允许 HTTPS**，端口默认只允许 HTTPS 443/8443、HTTP 80/8080、SSH 22/2222。
- **始终拒绝**环回、链路本地、组播、未指定地址、保留网段与云元数据地址（含 `169.254.169.254`、`100.100.100.200`、`168.63.129.16` 等），白名单也不能放行。
- **私网/共享地址、HTTP、非默认端口必须命中显式白名单** `security.allowed_outbound_hosts`，格式为 `host:port` 或 `CIDR:port`，逗号分隔。
- 域名先解析再逐项校验；真正建连时**重新解析并校验**，并使用已校验的 IP 直连，防止 DNS rebinding。TLS SNI/证书仍按原主机名校验。
- **不跟随重定向**（`3xx` 直接按失败处理），调用方无法通过自定义请求头影响出站请求。
- 未配置控制面代理时**不读取环境代理**；显式配置 `proxy.*` 后目标仍需先通过上述白名单，只有管理员配置的代理端点本身按信任处理。代理凭证只用于连接，不写入日志与错误信息。
- 使用出网代理时，目标的最终 DNS 解析与连接由代理完成，netguard 的“重新解析 + IP 直连”防 rebinding 只在直连模式完全生效；启用代理时必须在代理侧同时限制可达目的地址，或对私网 GitLab 使用直连（将其加入 `NO_PROXY`）。
- **项目创建、凭证校验、分支读取与构建快照**都走同一个 `newSourceProvider`，SSH 也用同一白名单与重新解析拨号；Runner 只从控制面拉取源码快照，不直接访问 GitLab/SSH 地址，无法绕过校验。
- 凭证连接测试超时 12 秒、拨号 5 秒；失败只返回分类错误码与可操作提示，不返回解析到的 IP 或内部网络细节。
- `/credentials/test` 按用户 + IP 双维度限流（10 次/分钟）。
- **已保存凭证测试时只能使用凭证内保存的 `base_url`/`host`**，请求体中的同名字段一律忽略，避免共享 token 被发到攻击者服务器；创建凭证时同样执行出站校验。

### 把自建 GitLab / SSH 加入白名单

以自建 GitLab `https://gitlab.internal.example.com` 与 SSH `gitlab.internal.example.com:22` 为例：

1. 用平台管理员登录，打开「设置与审计 → 系统配置 → 安全」。
2. 在「出站白名单」填写（逗号分隔，可混用域名与 CIDR）：

   ```text
   gitlab.internal.example.com:443,gitlab.internal.example.com:22
   ```

   如 GitLab 使用非默认端口，写实际端口，例如 `gitlab.internal.example.com:8443`；如只按网段放行，可写 `198.51.100.0/24:443`（示例为文档网段，请替换为实际网段）。
3. 保存后立即生效；再回到凭证向导测试连接。
4. 若实例只能使用 HTTP，上述白名单同样可以放行（例如 `gitlab.internal.example.com:80`），但建议只在隔离网络中这样做。
5. 也可以不打开页面，用 Helm 种子一次性注入：

   ```bash
   helm upgrade fast-cicd deploy/helm/fast-cicd -n fast-cicd --reuse-values \
     --set config.allowedOutboundHosts=gitlab.internal.example.com:443
   ```

   环境变量名为 `FAST_CICD_ALLOWED_OUTBOUND_HOSTS`；页面保存后数据库值优先。删除数据库中的 `system_setting` 行才会回退到环境变量。

> 白名单只能放宽“私网/HTTP/端口”，不能放行环回、链路本地与云元数据地址。不要把内网 DNS 记录指向 `127.0.0.1` 或元数据地址来绕过校验。

## Runner 隔离

- 每个构建任务启动独立 `buildkitd` 子进程（rootless，`--oci-worker-no-process-sandbox`），任务结束后清理工作目录。
- Runner 认证支持部署级共享 `FAST_CICD_RUNNER_TOKEN`（≥ 24 字符，Helm 生成并存 Secret，常量时间比较）以及平台管理员为单个 Runner 签发的独立 Token。独立 Token 格式 `fcr_<base64url>`，数据库只保存 SHA-256 哈希与 12 字符前缀，明文仅在签发/轮换响应中返回一次；可随时轮换（旧 Token 立即失效）或吊销。使用独立 Token 时请求体/`X-Runner-Id` 必须与绑定的 Runner ID 一致，否则返回 `403 RUNNER_IDENTITY_MISMATCH`；审计记录 `runner.token.issue` / `runner.token.rotate` / `runner.token.revoke`。共享 Token 保留用于 Helm 内置 Runner 与旧部署兼容。
- 快照解压拒绝绝对路径、`..` 穿越、越界符号链接/硬链接，并限制总字节数。
- 构建参数通过 `--opt build-arg` 传入；secret 通过 `--secret id=...,src=...` 挂载，不写入镜像层。
- 日志按构建 secret 与 registry 密码做掩码；日志只保留构建输出，不记录凭证请求体。
- Harbor 推送使用临时 Docker config（0600），任务结束随工作目录删除。
- 建议为 Runner 配置 NetworkPolicy：仅允许访问控制面 Service、Harbor 与代理/镜像源。

## 代理与 NO_PROXY

控制面出网代理与 Runner 构建代理是**两套独立配置**，不要混用：

| 用途 | 配置位置 | 影响范围 |
| --- | --- | --- |
| 控制面访问 GitHub/GitLab/AI/SMTP | Helm `proxy.httpProxy` / `proxy.httpsProxy` / `proxy.noProxy`，注入控制面容器 | 控制面 API 进程 |
| 构建层拉依赖/基础镜像、推送 Harbor | Helm `runner.env.httpProxy` / `httpsProxy` / `noProxy` | 只影响 Runner |

- 控制面 `noProxy` 留空时自动覆盖 `localhost,127.0.0.1,.svc,.cluster.local,kubernetes.default.svc,<release>,<release>-postgres`；如镜像仓库、外部 PG 也在集群内，请显式追加，避免内部流量绕进代理。
- Runner 推送 Harbor 时会把当前 registry 主机追加进 `NO_PROXY`/`no_proxy`，避免推送被代理拦截。
- 代理 URL 会进入 Helm 渲染的 ConfigMap；如含凭证，请限制 ConfigMap 读权限或用同名 Secret 环境变量覆盖，不要写进 values 文件、Dockerfile 或日志；平台不会回显代理 URL 中的用户名密码。
- 若 Harbor 使用自签证书，优先在 Runner 信任链中安装 CA；`FAST_CICD_REGISTRY_INSECURE=true` 仅用于调试，会降级 digest 回读为 HTTP。

## 构建产物与 imagePullSecret

- 镜像 tag 只作引用；`image_artifact.digest` 以 Harbor `GET /v2/<repo>/manifests/<tag>` 回读的 `Docker-Content-Digest` 为准，并与 buildctl metadata 比对，不一致判为 `REGISTRY_DIGEST_MISMATCH`。
- 构建成功后 best-effort 在目标 namespace 维护 `fast-cicd-registry`（`kubernetes.io/dockerconfigjson`），失败只返回 warning，不改变构建结果。
- 该 Secret 使用 target 的 `kube_deploy` 凭证写入，权限仍受 namespace 级 SSAR 约束。

## 凭证加密

- 算法：AES-256-GCM。
- 主密钥：32 字节，Helm 首次安装生成，存入 Secret 的 `master-key`；升级通过 `lookup` 复用。
- 存储格式：`v1:<base64(nonce||ciphertext)>`，nonce 每次随机。
- AAD：`<space_id>:<credential_id>`。同一密文换空间或换凭证 ID 均无法解密。
- 指纹：`sha256:` + 明文 SHA-256 前 8 字节，用于列表展示与比对，不可逆。
- API 与日志永远不返回 `payload_enc` 或明文；列表接口只返回类型、指纹、状态。
- 主密钥轮换需重新导入凭证（M0 未提供在线轮换）。
- 凭证治理：`GET /credentials/{cid}/references` 汇总 target 与项目（源码/镜像仓库）引用；`DELETE /credentials/{cid}` 在仍有引用时返回 `409 CREDENTIAL_IN_USE` 并列出受影响资源，必须解除引用或显式 `?force=true` 才会撤销；轮换会替换密钥与指纹，后续构建/部署使用新值，旧值立即失效。K8s 目标页展示其绑定凭证是否有效/已撤销/缺失。

## 认证与会话

- 密码：Argon2id，`m=64MiB, t=3, p=2`，PHC 格式存储；用户不存在时执行等价开销的 dummy 校验，降低账号枚举。
- 修改密码：`POST /api/v1/me/password` 校验当前密码（限流 5 次/分钟/用户+IP），成功后写入 `password_changed_at` 并使修改前签发的旧会话全部失效，同时为当前浏览器重新签发会话 Cookie。
- 自助找回密码：登录页「忘记密码？」调用 `POST /api/v1/auth/forgot-password`（IP 限流 10 次/分钟、同邮箱 15 分钟最多 3 封；SMTP 未启用返回 503；未知邮箱或禁用账号仍返回 202 防止枚举）。有效账号收到 30 分钟有效的 32 字节随机令牌邮件（数据库只保存 SHA-256 哈希；再次申请会使旧链接失效）；`POST /api/v1/auth/reset-password` 消费令牌并更新密码与 `password_changed_at`，令牌一次性且过期/禁用账号不可用，成功后旧会话全部失效、需用新密码重新登录。审计 `auth.password_reset.request` / `auth.password_reset`。
- 平台管理员用户治理：`GET /api/v1/users` 查看用户元数据；`POST /api/v1/users/{uid}/reset-password` 为他人重置密码（至少 8 字符，不返回/不回显密码）；`PATCH /api/v1/users/{uid}/status` 禁用/启用账号。不能通过管理员接口修改自己的密码或禁用当前管理员；禁用会推进 `password_changed_at`，旧会话失效且启用后不复用；审计记录 `admin.user.reset_password` / `admin.user.disable` / `admin.user.enable`。
- 会话：HMAC-SHA256 签名的无状态 Cookie（`fc_session`），默认 12 小时；`HttpOnly`、`SameSite=Lax`、默认 `Secure`。新令牌 payload 含签发时间 `iat`，`requireAuth` 会拒绝签发早于 `password_changed_at` 的旧 Cookie；旧三段式令牌回退用 `exp - ttl` 推导签发时间。
- 写操作强制 `Content-Type: application/json`，配合 SameSite 降低 CSRF 面。
- 退出登录只清除客户端 Cookie；修改密码会使该账号旧会话失效；轮换 `FAST_CICD_SESSION_SECRET` 可使全部会话立即失效。

### 登录限流与锁定

- `/api/v1/auth/login` 按 **IP 与邮箱双维度**独立做失败计数：同一维度在窗口内失败达到阈值后锁定，返回 `429 RATE_LIMITED` + `Retry-After`（秒）。
- 默认 5 次失败 / 1 分钟窗口 / 锁定 15 分钟；可在「系统配置 → 安全」修改 `security.login_max_failures`、`security.login_window`、`security.login_lockout`，也可用 `FAST_CICD_LOGIN_*` 环境变量或 Helm `config.login*` 作为种子。
- 未知邮箱与密码错误返回相同的 `401 INVALID_CREDENTIALS` 文案；账号被禁用时也先校验密码，避免用 403 枚举邮箱是否存在。
- 失败写审计 `auth.login`（`FAILURE`），触发锁定时额外写 `auth.login.locked`（`LOCKED`）；锁定期内的 429 拒绝只写 warn 日志，避免攻击者把审计表当作写入放大器。
- **多副本共享**：登录失败计数、锁定状态与通用限流桶存入 PostgreSQL（迁移 `0029_shared_rate_limit.sql` 的 `login_attempt` / `rate_limit_bucket`），跨副本阈值一致；进程内固定窗口保留为第一层快速拦截。数据库不可用时记录 warn 并退回本地计数，避免因限流存储故障阻断登录。共享状态每小时清理 48 小时前的旧行，防止 key 长期累积。生产仍建议在 Ingress/网关叠加登录限流。

### 可信 X-Forwarded-For

- 默认**不信任**任何 `X-Forwarded-For`，限流使用 TCP 对端 `RemoteAddr`。
- 只有 `RemoteAddr` 命中 `security.trusted_proxies`（IP 或 CIDR，逗号分隔）时，才从右往左解析 XFF，跳过可信代理后取第一个非可信地址；链路中出现非法项时回退为远端地址。
- 配置错误会让所有请求看起来来自同一个代理地址，导致限流过严；**不要配置 `0.0.0.0/0` 或 `::/0`**，只填写实际的 Ingress/负载均衡 Pod 或节点网段。
- Traefik 安装示例（把网段替换为你的集群实际 Pod CIDR）：

```bash
# 先确认集群 Pod CIDR，例如查看节点 PodCIDR 或安装参数
kubectl get nodes -o jsonpath='{.items[*].spec.podCIDR}'

# Helm 种子（页面「系统配置 → 安全」保存后以数据库为准）
helm upgrade fast-cicd deploy/helm/fast-cicd -n fast-cicd --reuse-values \
  --set config.trustedProxies=198.51.100.0/24

# 或在页面填写同一值（示例使用 RFC 5737 文档网段，请替换）
```

## 角色矩阵

完整权限目录、默认系统角色（owner/admin/member/viewer）、自定义角色与 403 契约见 [rbac.md](rbac.md)。

| 操作 | viewer | member | admin | owner |
|---|---|---|---|---|
| 读取空间、成员、项目、构建、部署、target、凭证元数据 | ✓ | ✓ | ✓ | ✓ |
| 查看审计 | ✓ | - | ✓ | ✓ |
| 创建/测试/撤销自己的 private 凭证 | - | ✓ | ✓ | ✓ |
| 创建/测试/撤销 shared 凭证 | - | - | ✓ | ✓ |
| 创建项目、构建、部署、回滚、权限自检 | - | ✓ | ✓ | ✓ |
| 查看数据任务配置与执行日志 | ✓ | ✓ | ✓ | ✓ |
| 执行/回滚数据任务 | - | ✓ | ✓ | ✓ |
| 创建/编辑/删除数据任务配置 | - | - | ✓ | ✓ |
| 创建/删除 target | - | - | ✓ | ✓ |
| 添加/移除成员、修改成员角色、管理角色、空间设置 | - | - | - | ✓ |
| 空间转让/删除 | - | - | - | ✓ |
| 平台系统配置/升级 | 平台管理员（独立于空间角色） | | | |

邀请使用 `role_id`，不允许授予 owner；owner 唯一且不可被邀请/移除/改角色。邀请 token 只存哈希、72 小时有效、单次使用，接受时必须邮箱匹配。详见 [members.md](members.md)。

非本空间成员访问 `/spaces/{sid}/...` 一律返回 **404**，避免泄露空间是否存在；本空间权限不足返回 403 + `required_permissions` + `action`。
`credential.visibility=private` 的凭证仅创建者可见、可引用；其他成员在列表中看不到，引用时按 404 处理。

> 数据模型说明：方案第 5 章 credential.type 列出 `git/gitlab/ssh/kubeconfig/registry`。M0 为实现「优先 SA token」增加了 `sa_token` 子类型（与 `kubeconfig` 同属集群凭证）；`state_transition` 为方案 2.1 要求的补充表，因此 M0 共 15 张表；后续版本新增 `invitation` 表用于成员邀请。

## 数据任务安全

- 数据任务与工作负载发布解耦：命令在任务所选环境对应 target 的 namespace 内以一次性 Kubernetes Job 执行，`restartPolicy: Never`、`backoffLimit: 0`、`activeDeadlineSeconds` 与超时配置一致；进入终态或超时后由控制面删除 Job（后台级联清理 Pod）。
- 任务配置**不保存明文密钥**：`secret_name` 只引用目标 namespace 中已存在的 Secret，以 `envFrom` 注入执行容器；项目绑定镜像仓库凭证时复用 `fast-cicd-registry` imagePullSecret。
- 执行日志最多保留 64 KiB（超出截断），日志按原样回显命令输出；请避免在任务命令中打印敏感信息。
- 创建 Job 等价于在 namespace 内运行任意镜像并引用该 namespace 的 Secret，属于高权限操作：`data_task.manage` 与 `data_task.run` 只应授予可信角色。
- target 的 ServiceAccount 在执行数据任务时还需要 `batch/jobs` 的 `create`/`get`/`delete` 以及 `pods` 的 `list`、`pods/log` 的 `get`；当前权限自检快照未覆盖这些 verb，缺少时执行记录会写入 `RBAC_DENIED` 及所需权限提示。

## Kubernetes 权限自检

### 接受的凭证

1. **namespace 级 ServiceAccount token**（推荐）：`api_server` + `token` + 集群 CA（可留空使用系统根证书）。
2. **kubeconfig**：使用当前 context；允许 token 或 client certificate-data。

### 明确拒绝

| 输入 | 错误码 |
|---|---|
| `exec` 认证插件 | `EXEC_AUTH_REJECTED` |
| `auth-provider` 插件 | `EXEC_AUTH_REJECTED` |
| `tokenFile` / 证书文件路径（非 `-data`） | `FILE_REFERENCE_REJECTED` |
| `insecure-skip-tls-verify: true` | `TLS_INSECURE_REJECTED` |
| 非 HTTPS API Server | `CLEARTEXT_REJECTED` |
| `*` on `*`、节点权限、namespace 写权限、ClusterRole/Binding 写权限 | `CLUSTER_ADMIN_REJECTED` |
| 目标 namespace 内缺少任一必需 verb | `RBAC_DENIED` |
| namespace 不存在或不可见 | `NAMESPACE_NOT_FOUND` |

### 必需权限（目标 namespace）

| 资源 | API Group | verbs |
|---|---|---|
| deployments | `apps` | get, list, watch, create, update, patch, delete |
| services | `core` | get, list, watch, create, update, patch, delete |
| ingresses | `networking.k8s.io` | get, list, watch, create, update, patch, delete |
| configmaps | `core` | get, list, watch, create, update, patch, delete |
| secrets | `core` | get, list, watch, create, update, patch, delete |
| pods | `core` | get, list（部署后读取 rollout 与 Pod 状态） |
| persistentvolumeclaims | `core` | get（只读，部署前校验引用的 PVC） |

平台通过 `SelfSubjectAccessReview` 逐项检查（共 38 项），并额外以空 namespace 检查禁止项。
`pods/log`（get）可选：缺少时部署仍可成功，仅无法采集失败 Pod 的日志。

### 创建最小权限 SA（示例）

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: fast-cicd-deployer
  namespace: app-a
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: fast-cicd-deployer
  namespace: app-a
rules:
  - apiGroups: ["apps"]
    resources: ["deployments"]
    verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
  - apiGroups: [""]
    resources: ["services", "configmaps", "secrets"]
    verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
  - apiGroups: ["networking.k8s.io"]
    resources: ["ingresses"]
    verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
  - apiGroups: [""]
    resources: ["persistentvolumeclaims"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list"]
  - apiGroups: [""]
    resources: ["pods/log"]
    verbs: ["get"]
  # 数据任务一次性 Job（不使用数据任务时可省略）
  - apiGroups: ["batch"]
    resources: ["jobs"]
    verbs: ["get", "list", "create", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: fast-cicd-deployer
  namespace: app-a
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: fast-cicd-deployer
subjects:
  - kind: ServiceAccount
    name: fast-cicd-deployer
    namespace: app-a
```

签发 token（Kubernetes 1.24+）：

```bash
kubectl -n app-a create token fast-cicd-deployer --duration=24h
```

自检时还需 `create selfsubjectaccessreviews`（默认 `system:basic-user` 已授予）与可选的 `resourcequotas` / `limitranges` 只读权限（用于配额/LimitRange 展示与部署前配额校验；缺少时跳过并提示，不影响自检通过）。
namespace 列表通常被拒绝，此时接口返回 `limited=true` 且只显示目标 namespace，这是预期行为。

## 审计

- `audit_event` 记录：空间、操作者、动作、资源类型/ID、结果、请求 ID、时间。
- 数据库触发器禁止 UPDATE/DELETE，表为 append-only。
- 登录失败、权限自检失败、凭证创建/撤销、创建空间/成员/target 均留痕。
- 审计不记录凭证明文或 token。

## 日志

- 结构化 JSON 输出到 stdout。
- 记录请求方法、路径、状态码、耗时、请求 ID、操作者 ID；不记录请求体、Cookie、token、密码、密文。
- 权限自检失败只记录错误码，不记录凭证内容。

## 零密钥策略

- 仓库示例统一使用 `<CHANGE_ME_...>`、`example.com` 与 RFC 5737 文档网段。
- CI 使用 gitleaks 全历史扫描；发布前 `scripts/release-check.sh` 额外检查私有网段与内部路径。
- `.env`、`*.log`、`.devdb/` 不进入版本库。
- 发布包排除 `bin/`、`dist/`、`.devdb/`、`.uploads/`、日志与本地 kubeconfig。

## 构建产物供应链（SBOM 与证明）

- **SBOM**：Runner 在构建上下文中读取依赖清单/锁文件（`package-lock.json`、`go.mod`、`requirements.txt`、`Cargo.lock`、`composer.lock`），生成 CycloneDX 1.5 JSON（最多 500 个组件），随构建结果上报；不做镜像层文件系统扫描，因此 Runner 镜像无需额外工具。未识别到清单时返回空组件列表，旧 Runner 未上报时不影响构建成功但界面显示「无 SBOM」。
- **平台限制**：控制面校验 SBOM 大小（≤300KiB）、格式（仅 `cyclonedx-json`）、`bomFormat=CycloneDX` 与组件数（≤1000），压缩后计算 `sha256` 摘要落库；非法 SBOM 的构建结果会被拒绝（400）。
- **产物证明签名**：每个 `image_artifact` 由控制面生成规范化证明载荷（产物 ID、构建 ID、空间/项目、registry/repository、digest、tags、Dockerfile、提交/ref/Runner、SBOM 摘要与组件数、签名时间），使用 Ed25519 签名并随产物存储。签名密钥由部署的 `SESSION_SECRET` 通过固定域分离（`fast-cicd-artifact-attestation-ed25519-v1`）派生，同一部署多副本一致；**轮换 `SESSION_SECRET` 会使旧产物签名验签失败**，需重新构建或保留旧密钥。
- **验签**：`GET /api/v1/builds/{bid}/artifacts/{aid}/attestation` 返回证明载荷、签名、公钥/指纹、SBOM 完整内容与验签结果；校验时重新根据当前产物元数据生成载荷并比对，可发现 digest/标签/SBOM 摘要等被篡改。`GET /api/v1/supply-chain/public-key` 公开当前公钥用于外部离线验签。
- 构建详情页展示每个产物的「已签名/未签名/验签失败」与 SBOM 组件数，并可打开证明弹窗查看载荷、签名与 SBOM。
- 当前实现的是平台内置 Ed25519 证明，不推送 OCI 签名/attestation 到镜像仓库；cosign 兼容的 OCI 签名与镜像层 SBOM/扫描为后续增强项。

## 发布与供应链（M4）

- 版本号唯一来源为 `VERSION`；发布检查校验 Makefile、Chart、二进制、Dockerfile 与 kustomize 一致。
- 发布流水线生成多架构二进制与镜像、`checksums.txt`、SBOM 与镜像 Provenance；Helm chart 通过 OCI 分发。
- 二进制与 chart 使用 SHA-256 checksums 校验；镜像以 digest 引用。
- 发布流水线只使用 GitHub 提供的短期 `GITHUB_TOKEN`，不在仓库中保存长期 registry 凭据。
- Dependabot 监控 Go 依赖、GitHub Actions 与 Docker 基础镜像。
- 安全问题按 [SECURITY.md](../SECURITY.md) 私密报告；修复版本通过 patch release 与 Security Advisory 发布。
- 发布前需在 GitHub 开启 secret scanning 与 push protection，避免密钥进入历史。

## AI 网关（M2）

- 默认使用内置规则 Provider，不发任何网络请求；只有显式配置 `FAST_CICD_AI_ENDPOINT` 才会出网。
- 发送给模型的内容只有源码事实（Dockerfile/清单摘要、端口、env 名称等）与 AppSpec 骨架；**不发送 kubeconfig、ServiceAccount token、凭证密文或集群地址**。
- API Key 只通过 `Authorization: Bearer` 发送，来自环境变量/Secret；不写日志、不写数据库、不进入 prompt。
- 模型输出按 `DisallowUnknownFields` 严格解析为 AppSpec；任何未知字段（如 `hostPath`、`privileged`）都会被拒绝，AI 失败即降级为规则结果。
- 平台不会把模型输出当作 YAML 或命令执行；渲染只由固定模板完成。
- 抓包/单测验证点：`internal/ai` 的 HTTP Provider 测试会断言请求体不含 API Key、`kubeconfig` 与 `client-key-data`。

## DeployPlan（M2）

- plan 在确认时生成，包含 `plan_hash`、`app_spec_hash`、`image_digest`、target、namespace、manifest 与 diff。
- `plan_hash` 绑定签发时间，重新确认得到新 plan；字段改动、新 revision 或重新确认都会把旧 plan 标记为失效。
- plan 默认 30 分钟过期；每次部署前重新校验 plan 未过期、未使用、未失效且操作者仍有权限，并在同一个事务中原子占用。
- 渲染清单固定注入 `runAsNonRoot`、`allowPrivilegeEscalation: false` 与 `seccompProfile: RuntimeDefault`；不接受用户透传 securityContext。`volumes` 支持已有 PVC 引用（`persistent_volume_claim`）与受限 hostPath（`host_path`，仅允许安全绝对路径与 Directory/File 类型，拒绝 `/`、`/etc`、`/proc`、`/sys`、`/dev`、`/var/run` 等系统路径及 Socket/CharDevice/BlockDevice），拒绝 NFS/emptyDir/secret/configMap 等其他来源。

## 部署执行（M3）

- 部署只使用 target 上登记的 `kube_deploy` 凭证（namespace 级 kubeconfig 或 SA token），不读取控制面容器的全局 kubeconfig，也不使用 ClusterRole。
- 凭证在数据库中以 AES-GCM 密文保存，执行时才解密到内存；不写日志、不返回 API、不进入 AI prompt。
- server-side apply 只提交渲染器生成的 Deployment/Service/Ingress，不接受用户直接提交 YAML；`FieldManager` 固定为 `fast-cicd`。
- 预检在 apply 前完成：namespace 可见性、所需 verb、ResourceQuota、Ingress host 冲突、仓库可达性与 imagePullSecret；AppSpec 引用的 PVC 只做只读 `get` 并校验 `Bound`；失败即中止，避免半部署。
- imagePullSecret 由平台写入目标 namespace（`fast-cicd-registry`），内容只来自项目的 `registry_push` 凭证；该 Secret 可被同 namespace 内其他 Pod 引用，建议 namespace 按应用隔离。
- 回滚重新渲染历史 AppSpec + 历史 digest 并 apply，不重新构建、不接受任意镜像覆盖；回滚同样走完整预检。
- Pod 日志仅采集部署相关 label 的 Pod，截断到 64KiB，写入 `deployment_event`；日志可能包含业务输出，按敏感数据管理。
- 部署与回滚写入 `audit_event`（`deployment.create`、`deployment.finish`、`deployment.rollback`、`deployment.auto_rollback`）和 `state_transition`。
- `FAST_CICD_DEPLOY_DRY_RUN=true` 时不访问集群，仅用于演示/无集群环境，生产必须为 false。
- `fast-cicd deploy-check` 只读取本机 kubeconfig 文件（≤1MiB），不持久化、不打印内容；默认 dry-run，`--apply` 需显式开启。

## M1 已知安全边界

- 登录已加 IP + 邮箱双维度失败计数与锁定（见上文），状态由 PostgreSQL 在多副本间共享，本地固定窗口作为第一层；已支持用户自助修改密码、自助找回密码（需启用 SMTP）、平台管理员重置密码与禁用/启用账号（旧会话失效）；无 MFA/SSO（按方案延后）。
- 会话为无状态签名 Cookie：修改密码/管理员重置/禁用账号后旧会话失效、启用不恢复旧会话、轮换全局 `FAST_CICD_SESSION_SECRET` 可使全部会话失效；没有单会话服务端吊销列表。
- 审计写入失败不阻断主流程。
- 内置 PostgreSQL 仅适合试用，生产建议外部托管并启用 TLS 与备份。
- Runner 目前未内置 NetworkPolicy、任务级 CPU/内存隔离与租约到期自动回收；生产需在集群侧补齐 NetworkPolicy 与资源配额。
- 源码 endpoint 是用户输入：GitHub 仅允许官方 `https://api.github.com`；GitLab/SSH 走统一出站校验（默认 HTTPS + 公网，私网/HTTP 必须命中 `security.allowed_outbound_hosts`），并拒绝环回、链路本地与云元数据地址。真实外部 GitLab/SSH 连通性未在自动化测试中验证。
- Runner 以 rootless 方式构建，但构建的 Dockerfile 仍可执行任意 RUN 指令；只应接入可信仓库，并为 Runner 配置独立 namespace 与资源上限。
- 构建日志会保存到 `build_log`，secret 值已掩码，但业务代码主动打印的敏感信息仍可能落库；建议在 CI 侧避免输出敏感内容。
