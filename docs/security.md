# 安全模型（v0.1.8）

## 信任边界

- 平台安装在用户已有的 K3s 中，**不安装、不升级、不修复集群**。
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

## Runner 隔离

- 每个构建任务启动独立 `buildkitd` 子进程（rootless，`--oci-worker-no-process-sandbox`），任务结束后清理工作目录。
- Runner 使用专用令牌 `FAST_CICD_RUNNER_TOKEN`（≥ 24 字符，Helm 生成并存 Secret），内部 API 使用常量时间比较。
- 快照解压拒绝绝对路径、`..` 穿越、越界符号链接/硬链接，并限制总字节数。
- 构建参数通过 `--opt build-arg` 传入；secret 通过 `--secret id=...,src=...` 挂载，不写入镜像层。
- 日志按构建 secret 与 registry 密码做掩码；日志只保留构建输出，不记录凭证请求体。
- Harbor 推送使用临时 Docker config（0600），任务结束随工作目录删除。
- 建议为 Runner 配置 NetworkPolicy：仅允许访问控制面 Service、Harbor 与代理/镜像源。

## 代理与 NO_PROXY

- 拉取依赖与基础镜像继承 Runner 的 `HTTP_PROXY`/`HTTPS_PROXY`。
- 推送 Harbor 时，Runner 会把当前 registry 主机追加进 `NO_PROXY`/`no_proxy`，避免推送被代理拦截。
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

## 认证与会话

- 密码：Argon2id，`m=64MiB, t=3, p=2`，PHC 格式存储；用户不存在时执行等价开销的 dummy 校验，降低账号枚举。
- 会话：HMAC-SHA256 签名的无状态 Cookie（`fc_session`），默认 12 小时；`HttpOnly`、`SameSite=Lax`、默认 `Secure`。
- 写操作强制 `Content-Type: application/json`，配合 SameSite 降低 CSRF 面。
- 退出登录只清除客户端 Cookie；轮换 `FAST_CICD_SESSION_SECRET` 可使全部会话立即失效。

## 角色矩阵

完整权限目录、默认系统角色（owner/admin/member/viewer）、自定义角色与 403 契约见 [rbac.md](rbac.md)。

| 操作 | viewer | member | admin | owner |
|---|---|---|---|---|
| 读取空间、成员、项目、构建、部署、target、凭证元数据 | ✓ | ✓ | ✓ | ✓ |
| 查看审计 | ✓ | - | ✓ | ✓ |
| 创建/测试/撤销自己的 private 凭证 | - | ✓ | ✓ | ✓ |
| 创建/测试/撤销 shared 凭证 | - | - | ✓ | ✓ |
| 创建项目、构建、部署、回滚、权限自检 | - | ✓ | ✓ | ✓ |
| 创建/删除 target | - | - | ✓ | ✓ |
| 添加/移除成员、修改成员角色、管理角色、空间设置 | - | - | - | ✓ |
| 空间转让/删除 | - | - | - | ✓ |
| 平台系统配置/升级 | 平台管理员（独立于空间角色） | | | |

邀请使用 `role_id`，不允许授予 owner；owner 唯一且不可被邀请/移除/改角色。邀请 token 只存哈希、72 小时有效、单次使用，接受时必须邮箱匹配。详见 [members.md](members.md)。

非本空间成员访问 `/spaces/{sid}/...` 一律返回 **404**，避免泄露空间是否存在；本空间权限不足返回 403 + `required_permissions` + `action`。
`credential.visibility=private` 的凭证仅创建者可见、可引用；其他成员在列表中看不到，引用时按 404 处理。

> 数据模型说明：方案第 5 章 credential.type 列出 `git/gitlab/ssh/kubeconfig/registry`。M0 为实现「优先 SA token」增加了 `sa_token` 子类型（与 `kubeconfig` 同属集群凭证）；`state_transition` 为方案 2.1 要求的补充表，因此 M0 共 15 张表；后续版本新增 `invitation` 表用于成员邀请。

## K3s 权限自检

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
| persistentvolumeclaims | `core` | get（只读，部署前校验引用的 PVC） |

平台通过 `SelfSubjectAccessReview` 逐项检查（共 36 项），并额外以空 namespace 检查禁止项。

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

自检时还需 `create selfsubjectaccessreviews`（默认 `system:basic-user` 已授予）与可选的 `resourcequotas` 读权限。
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
- 渲染清单固定注入 `runAsNonRoot`、`allowPrivilegeEscalation: false` 与 `seccompProfile: RuntimeDefault`；不接受用户透传 securityContext。`volumes` 只接受对已有 PVC 的引用（`persistentVolumeClaim`），拒绝 hostPath/NFS/emptyDir/secret/configMap 等来源。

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

- 无登录限流/锁定、无密码修改 API、无 MFA/SSO（按方案延后）。
- 会话无法服务端吊销（除非轮换全局密钥）。
- 审计写入失败不阻断主流程。
- 内置 PostgreSQL 仅适合试用，生产建议外部托管并启用 TLS 与备份。
- Runner 目前未内置 NetworkPolicy、任务级 CPU/内存隔离与租约到期自动回收；生产需在集群侧补齐 NetworkPolicy 与资源配额。
- 源码 endpoint 是用户输入：GitHub 仅允许官方 `https://api.github.com`，GitLab 必须是 HTTPS（本机调试回环地址除外），避免控制面被用作 SSRF 代理；生产仍建议出站白名单。
- Runner 以 rootless 方式构建，但构建的 Dockerfile 仍可执行任意 RUN 指令；只应接入可信仓库，并为 Runner 配置独立 namespace 与资源上限。
- 构建日志会保存到 `build_log`，secret 值已掩码，但业务代码主动打印的敏感信息仍可能落库；建议在 CI 侧避免输出敏感内容。
