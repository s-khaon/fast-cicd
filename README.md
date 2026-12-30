# fast-cicd

给「已经有 Dockerfile 和 Kubernetes、发布还在手写 YAML」的小团队，一条 15 分钟跑通的路径：
**接仓库 → 构建镜像 → AI 补全 AppSpec → 人工确认 → 部署到指定 namespace → 一键回滚。**

当前版本 **0.1.66**（MVP + 运维增强）· Apache-2.0 · Go 1.25 · Kubernetes ≥ v1.27（默认验证 K3s）

![架构](docs/assets/architecture.svg)

- **演示入口**：[15 分钟演示](docs/demo.md) · [示例项目](examples/README.md)
- **安装**：[5 分钟安装](#5-分钟安装k3s) · [Quickstart](docs/quickstart.md)
- **安全**：[信任边界与最小权限](docs/security.md) · [SECURITY.md](SECURITY.md)

## 为什么

- 你已经有 Kubernetes 集群（K3s 或标准 K8s）和 Dockerfile，但上线仍是手工 `docker build`、`docker push`、改 YAML、`kubectl apply`。
- 团队里不是每个人都熟悉 Deployment/Service/Ingress、探针、资源配额与 digest。
- 出问题时要能回答「上一版是哪个 digest、谁在什么时候部署到哪个 namespace」，并且一键回滚。

fast-cicd 把这条链路收进一个自托管平台：**平台不安装/不升级你的集群，不使用 cluster-admin，只通过 namespace 级凭证操作你指定的 namespace。**

## 功能

| 模块 | 能力 |
|---|---|
| 接入 | GitHub（PAT / App）、自建 GitLab（PAT）、SSH 服务器路径；分支与 Dockerfile 在线校验；只读快照流式转发，源码不落控制面磁盘 |
| 触发 | 手动构建；GitHub / 自建 GitLab Webhook push/tag 自动触发构建，精确分支/tag 白名单；项目级自动发布规则（分支/Tag、通配符/精确/正则、优先级、目标环境）；GitHub HMAC-SHA256 签名与 GitLab Token 校验，事件幂等去重 |
| 构建 | rootless BuildKit Runner（pull 模型），无 `docker.sock`、无 `privileged`/`hostPath`；构建参数与 `--secret`；代理与镜像源；Harbor digest 回读；SSE 日志与失败分类；幂等构建；项目级构建并发上限与排队（`max_concurrent_builds`）；租约过期构建后台自动回收（重排或失败收敛）；构建上下文依赖清单生成 CycloneDX SBOM、产物 Ed25519 证明与验签 |
| AI AppSpec | 从 Dockerfile、已有 K8s 清单、`.env.example` 抽取证据（文件 + 行号）；固定 Schema；逐字段置信度；内置规则 Provider 离线可用，可接 OpenAI 兼容网关 |
| 确认闸门 | 语义校验拦截端口、digest、privileged、任意 hostPath 注入（仅接受 `volumes[].host_path` 安全路径）、hostNetwork、Ingress host 冲突；确定性渲染；清单预览与 diff；不可变 DeployPlan（默认 30 分钟过期） |
| 部署 | 预检（namespace/RBAC、ResourceQuota、host 冲突、仓库可达、imagePullSecret）→ server-side apply → rollout/readiness；Pod 状态与日志；revision、部署详情与故障诊断（实时状态/事件/日志聚合、根因与排查建议）；部署详情实时展示平台托管 ConfigMap / Secret 的名称、类型与键名（不读取 Secret 值） |
| 环境晋级 | 项目可配置多个有序部署环境（各绑定 target/namespace），项目概览展示环境晋级链、最近部署与直达部署入口；向导选择环境；成功部署一键晋级到下一环境，可 opt-in 自动晋级；按环境可配置审批开关、人数（1-5 人）与有效期（5-10080 分钟，默认 24h，默认关闭，发起人不可审批自己的请求）；审批请求/通过/拒绝/过期/催办推送通知、人工催办与过期前自动提醒；复用镜像 digest 重新生成目标环境 spec/plan 并部署，不重新构建 |
| 回滚 | 失败自动回滚（CrashLoop、readiness/rollout 超时）；手动回滚支持上一成功 revision 与任意历史成功 revision（详情页列出候选），确认前展示 AppSpec/digest 差异；重新渲染历史 spec 并 apply，**不重新构建**、不依赖 `kubectl rollout undo` |
| 数据任务 | 与工作负载发布解耦的项目级一次性运维/数据任务：显式镜像或复用最近成功构建产物、环境/Secret/超时配置、目标 namespace 一次性 Job 执行（禁止重试、超时终止）与日志查看；对成功正向执行按回滚命令回滚，同一任务并发互斥；需 target SA 具备 `batch/jobs` create/get/delete 与 `pods` list、`pods/log` get |
| 平台 | 空间与三角色、AES-256-GCM 凭证加密、kubeconfig/SA token 权限自检、append-only 审计、Helm chart 与 kustomize 离线清单；修改密码后旧会话失效；自助找回密码（SMTP 一次性令牌）；平台管理员用户治理（重置密码/禁用启用）；Runner 注册/心跳/排空管理、单 Runner 独立 Token 签发/轮换/吊销（兼容共享 Token）；多副本共享登录锁定与限流；target 配额与 LimitRange 展示、部署向导/预检配额告警；跨集群凭证引用关系展示与撤销保护 |

**MVP 不做**：与发布耦合的自动数据迁移与回滚、其他 K8s 发行版的官方支持、SSO、计费、break-glass、双人审批、Tag 规则引擎、自动晋级审批、集群安装与升级。顺序见 [ROADMAP.md](ROADMAP.md)。

## 15 分钟演示

按 [docs/demo.md](docs/demo.md) 用 `examples/demo-node` 完成：

1. `helm install` 安装平台并登录。
2. 接入演示仓库，构建并推送 Harbor。
3. 生成 AppSpec：`examples/demo-node/k8s/deployment.yaml` 故意缺少 digest、requests/limits、探针与部分 env 值，观察平台如何给出建议并要求确认。
4. 确认 DeployPlan → 部署 → 打开 Ingress 地址。
5. 再部署一版后回滚，验证 revision 递增、digest 回到上一版且没有新的构建。

演示只使用保留域名 `example.com`，可在任意测试集群执行。

## 架构

```
浏览器 ──HTTPS──▶ Ingress(Traefik) ──▶ [ns: fast-cicd]
                                     控制面 Deployment（Go API + 内置控制台）
                                     PostgreSQL StatefulSet / 外部 PG
                                     Runner Deployment（rootless BuildKit）
                    │ pull 任务 / 流式快照        │ push
                    ▼                              ▼
          GitHub / GitLab / SSH 路径          Harbor（OCI Distribution）
                    │
                    ▼
  用户 namespace：预检 → server-side apply → rollout/readiness → revision / 回滚
```

- 控制面默认在自己的 namespace 内只持有只读 Role；启用 P1-lite 后改用仅能创建/查询 Job 的 dispatcher SA，upgrader SA 只存在于升级 Job Pod 内。操作用户集群时只使用 target 上加密保存的 namespace 级凭证。
- Runner 不接收源码凭证，只接收只读快照、构建参数、Harbor 登录信息与构建 secret。
- 部署只 apply 渲染器生成的 Deployment/Service/Ingress；模型输出不会被当作 YAML 或命令执行。

## 5 分钟安装（K3s）

前置：K3s ≥ v1.27、`kubectl`、`helm` ≥ 3.14、默认 StorageClass、IngressClass `traefik`、可用的 Harbor。**安装平台不需要 Docker。**

### 方式 A：Helm OCI（镜像与 chart 发布后推荐）

```bash
# 1. 安装（首次安装会生成主密钥、会话密钥、数据库密码、Runner 令牌与管理员初始密码）
helm install fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.66 \
  --namespace fast-cicd --create-namespace \
  --set ingress.host=fast-cicd.example.com

# 2. 读取初始管理员密码（默认邮箱 admin@example.com）
kubectl -n fast-cicd get secret fast-cicd-app \
  -o jsonpath='{.data.bootstrap-password}' | base64 -d; echo

# 3. 验证登录（生产走 Ingress/TLS；本地 HTTP 调试见下方说明）
EMAIL=admin@example.com PASSWORD='<初始密码>' \
  BASE_URL=https://fast-cicd.example.com bash scripts/smoke.sh
```

镜像与 chart 都在公开 GHCR：`ghcr.io/s-khaon/fast-cicd`、`ghcr.io/s-khaon/fast-cicd-runner`、
`oci://ghcr.io/s-khaon/charts/fast-cicd`。仓库 owner 首次发布后必须把这三个 package 设为 **public**，
否则匿名 `helm pull` / 节点拉镜像会 401（验证方法见 [docs/release-checklist.md](docs/release-checklist.md)）。

**首次登录与 Cookie（默认 `config.cookieSecure=true`）**：

- **生产**：给 Ingress 配置 TLS（`ingress.tls.enabled=true` + `ingress.tls.secretName`），用 `https://` 访问并登录。
- **本地 HTTP 调试（仅调试，禁止用于生产）**：必须显式 `--set config.cookieSecure=false`，否则登录成功后
  浏览器不会回传会话 Cookie，表现为“登录后仍是未认证”。

```bash
helm install fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd --version 0.1.66 \
  -n fast-cicd --create-namespace --set ingress.host=fast-cicd.example.com \
  --set config.cookieSecure=false   # 仅本地 HTTP 调试
kubectl -n fast-cicd port-forward svc/fast-cicd 8080:80
# 浏览器打开 http://127.0.0.1:8080
```

默认镜像 tag 为 `v0.1.66`：`image.tag` / `runner.image.tag` 留空时 chart 取 `v<appVersion>`，与 release 流水线推送的 `vX.Y.Z` 一致（不会回退到 `latest`）。使用自建仓库（如腾讯云 CCR）或自定义版本时显式覆盖：

```bash
helm install fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.66 -n fast-cicd --create-namespace \
  --set image.repository=ccr.ccs.tencentyun.com/<namespace>/fast-cicd \
  --set image.tag=v0.1.66 \
  --set runner.image.repository=ccr.ccs.tencentyun.com/<namespace>/fast-cicd-runner \
  --set runner.image.tag=v0.1.66
```

### 方式 B：本地 Helm chart（当前仓库）

```bash
# 1. 构建并推送两个镜像（只有这一步需要 Docker/BuildKit）
docker build -t registry.example.com/fast-cicd/fast-cicd:v0.1.66 .
docker build -f Dockerfile.runner -t registry.example.com/fast-cicd/fast-cicd-runner:v0.1.66 .
docker push registry.example.com/fast-cicd/fast-cicd:v0.1.66
docker push registry.example.com/fast-cicd/fast-cicd-runner:v0.1.66

# 2. 安装（示例 values 只使用保留域名，按需替换）
helm install fast-cicd ./deploy/helm/fast-cicd \
  --namespace fast-cicd --create-namespace \
  -f examples/helm/values-quickstart.yaml \
  --set ingress.host=fast-cicd.example.com
```

本地 chart 同样默认取 `v0.1.66`；自建仓库构建的镜像需与默认 tag 一致，或用 `--set image.repository=... --set image.tag=v0.1.66 --set runner.image.repository=... --set runner.image.tag=v0.1.66` 覆盖。

### 方式 C：kustomize 离线

```bash
# 先替换 deploy/kustomize/secret.yaml 中所有 <CHANGE_ME_...> 与镜像地址
kubectl apply -k deploy/kustomize
kubectl -n fast-cicd rollout status deploy/fast-cicd
```

安装前置检查（不依赖 Docker）：

```bash
HARBOR_URL=https://harbor.example.com bash scripts/install-check.sh
```

更多安装方式、验证命令与外部 PostgreSQL 配置见 [docs/quickstart.md](docs/quickstart.md) 与 [docs/install-k3s.md](docs/install-k3s.md)。

### 升级

```bash
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.66 -n fast-cicd --reuse-values
# 或：helm upgrade fast-cicd ./deploy/helm/fast-cicd -n fast-cicd -f <values> --reuse-values
```

- 数据库迁移由控制面 Deployment 的 initContainer 自动执行。
- 升级通过 `lookup` 复用已有 Secret，不会轮换主密钥、会话密钥或数据库密码。
- `--reuse-values` 不会合并 chart 新增的默认值；当前 chart 已为 `selfManagement.*` 与 `backup.*` 提供分层默认值，
  旧 release 缺少这些 key 也能正常升级（详见 [docs/quickstart.md](docs/quickstart.md#升级)）。
- **升级前必须备份并校验**。chart 提供可选备份 CronJob 与 `pre-upgrade` 备份 hook（默认关闭），
  完整步骤、owner/0011 数据修复检查与失败恢复见 [docs/upgrade-rollback.md](docs/upgrade-rollback.md)。
  Helm 回滚不会回滚数据库，数据库只能从备份恢复。

### 平台镜像自升级（P1-lite，可选）

P1-lite 只替换控制面 Deployment 中 `migrate` 与 `control-plane` 两个 image，不改副本/资源/Env/探针/Ingress，也不改 Service/ConfigMap/SA/RBAC/Secret/PG。

```bash
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.66 -n fast-cicd --reuse-values \
  --set selfManagement.lite.enabled=true
  # 可选：--set selfManagement.lite.repository=<registry>/<repo>
```

- `repository` 留空时从当前 `control-plane` 镜像推导；显式配置时目标必须与当前镜像同源，跨仓库会被拒绝。
- 私有仓库请配置 `imagePullSecrets`；chart 会把 `.Values.imagePullSecrets` 同时挂到控制面与 upgrader SA，Job 也会复制当前 Deployment 的 pull secrets。
- 启用后控制面使用 dispatcher SA 创建 Job；Job 内 upgrader SA 只能 patch 指定 Deployment 的两个 image。
- 平台管理员在控制台“设置与审计 → 平台升级”输入 `repo@sha256:<64hex>`，确认后 Job 执行并轮询 rollout/`readyz`；失败自动把镜像换回旧值。
- **0.1.4 起可在页面自升级；0.1.3 及更早（尤其私有仓库）必须先 `helm upgrade` 到 0.1.4**，再在页面升级到 0.1.66。0.1.2 及更早没有 `self-upgrade` 子命令，同样必须先用 Helm。
- **Helm 升级会覆盖镜像**：每次 `helm upgrade` 都会把 image 重置为 chart values；升级后需在页面重新应用期望 digest，或直接把 chart `image.tag` 设为期望版本。
- 关闭 `selfManagement.lite.enabled` 时渲染结果与 v0.1.2 字节级一致，API 返回 `SELF_UPGRADE_DISABLED`。

### 卸载

```bash
helm uninstall fast-cicd -n fast-cicd
# PVC 默认保留，确认不再需要后手动删除
kubectl -n fast-cicd get pvc
kubectl -n fast-cicd delete pvc -l app.kubernetes.io/name=fast-cicd
```

`kubectl delete -k deploy/kustomize` 用于离线安装；Secret 与 PVC 同样需要手动清理。卸载不会删除你部署到应用 namespace 的资源。

## 配置

`publicURL`、SMTP、AI 与运行限制可在平台管理员「系统配置」页面（`#/settings/system`）修改，保存后立即生效，不需要重启或 `helm upgrade`。环境变量与 Helm values 仅作为首次安装种子与兜底，读取顺序为 **数据库 > 环境变量/Helm > 默认值**。详见 [docs/system-settings.md](docs/system-settings.md)。

| 环境变量 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `FAST_CICD_ADDR` | 否 | `:8080` | 监听地址 |
| `FAST_CICD_DATABASE_URL` | 是 | - | PostgreSQL DSN |
| `FAST_CICD_MASTER_KEY` | 是 | - | base64 编码的 32 字节凭证加密主密钥 |
| `FAST_CICD_SESSION_SECRET` | 是 | - | ≥ 32 字符的会话签名密钥 |
| `FAST_CICD_COOKIE_SECURE` | 否 | `true` | 会话 Cookie 是否仅 HTTPS |
| `FAST_CICD_SESSION_TTL` | 否 | `12h` | 会话有效期（5m–720h） |
| `FAST_CICD_LOG_LEVEL` | 否 | `info` | debug/info/warn/error |
| `FAST_CICD_BOOTSTRAP_EMAIL` | 否 | - | 初始管理员邮箱；与密码同时配置才生效 |
| `FAST_CICD_BOOTSTRAP_PASSWORD` | 否 | - | 初始管理员密码（≥ 12 字符），仅在用户表为空时创建 |
| `FAST_CICD_RUNNER_TOKEN` | 否 | - | 内部 Runner API 令牌（≥ 24 字符）；未配置时内部 API 返回 503 |
| `FAST_CICD_BUILD_TIMEOUT` | 否 | `40m` | 构建超时全局兜底（项目级 `build_timeout_seconds` 优先，1m–4h） |
| `FAST_CICD_MAX_SNAPSHOT_BYTES` | 否 | `209715200` | 只读快照上限（1MiB–2GiB） |
| `FAST_CICD_RUNNER_LEASE` | 否 | `10m` | Runner 心跳租约（1m–1h） |
| `FAST_CICD_AI_ENDPOINT` | 否 | - | OpenAI 兼容 AI 网关地址；留空使用内置规则 Provider，不发起外网请求 |
| `FAST_CICD_AI_MODEL` | 条件 | - | 配置 endpoint 时必填 |
| `FAST_CICD_AI_API_KEY` | 否 | - | 云端 AI 密钥；可由 Secret/环境种子注入，页面保存后加密入库，不写日志、不回显 |
| `FAST_CICD_AI_TIMEOUT` | 否 | `20s` | AI 补全超时（5s–2m） |
| `FAST_CICD_PLAN_TTL` | 否 | `30m` | DeployPlan 有效期（5m–24h） |
| `FAST_CICD_DEPLOY_TIMEOUT` | 否 | `5m` | 部署 rollout/readiness 等待上限（30s–15m） |
| `FAST_CICD_DEPLOY_POLL` | 否 | `2s` | rollout 轮询间隔（500ms–30s） |
| `FAST_CICD_DEPLOY_DRY_RUN` | 否 | `false` | 为 `true` 时不访问集群，直接标记部署成功（仅演示/无集群环境） |
| `FAST_CICD_KUBE_SERVER_OVERRIDES` | 否 | - | 仅当前进程生效的集群 API Server 地址覆盖，逗号分隔 `from=to`（如 `198.51.100.10:6443=k3s-api.example.com:6443`）；不改写已存储凭证，用于本地网络与线上不同路径 |
| `FAST_CICD_PUBLIC_URL` | 否 | - | 对外访问地址，用于生成邀请链接；页面值优先，留空按请求 Host/协议推导 |
| `FAST_CICD_SMTP_ENABLED` | 否 | `true` | 邮件总开关（页面值优先） |
| `FAST_CICD_SMTP_HOST` | 否 | - | SMTP 主机；与 `FAST_CICD_SMTP_FROM` 同时配置才启用邀请邮件 |
| `FAST_CICD_SMTP_PORT` | 否 | `587` | SMTP 端口；465 使用隐式 TLS，其余端口按需 STARTTLS |
| `FAST_CICD_SMTP_USERNAME` | 否 | - | SMTP 用户名；与密码同时配置 |
| `FAST_CICD_SMTP_PASSWORD` | 否 | - | SMTP 密码；只能由 Secret/环境或系统配置页面写入，不写日志、不回显、不返回接口 |
| `FAST_CICD_SMTP_FROM` | 否 | - | 邀请邮件发件人地址 |
| `FAST_CICD_SMTP_TLS` | 否 | `true` | 是否使用 STARTTLS/隐式 TLS |

`FAST_CICD_KUBE_SERVER_OVERRIDES` 只在当前控制面进程构造集群连接时生效：仅替换匹配的 API Server 主机名，不修改数据库中的 target/凭证地址；启动日志会输出生效的映射，K8s 目标页在覆盖生效时展示「当前实际连接」地址。目标地址的证书 SAN 必须包含 `to` 主机名，且运行环境能解析该主机名（例如通过 `/etc/hosts`）。线上实例不设置该变量时保持原有连接地址。

Runner 进程（`cmd/runner`）额外配置：

| 环境变量 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `FAST_CICD_CONTROL_PLANE_URL` | 是 | - | 控制面地址，如 `http://fast-cicd.fast-cicd.svc` |
| `FAST_CICD_RUNNER_TOKEN` | 是 | - | 与控制面一致 |
| `FAST_CICD_RUNNER_ID` | 否 | 主机名 | Runner 标识 |
| `FAST_CICD_RUNNER_WORKDIR` | 否 | `/tmp/fast-cicd-runner` | 临时工作目录（任务结束即清理） |
| `FAST_CICD_RUNNER_POLL_INTERVAL` | 否 | `3s` | 领取任务轮询间隔 |
| `FAST_CICD_BUILDKITD_BIN` / `FAST_CICD_BUILDCTL_BIN` | 否 | `buildkitd` / `buildctl` | 二进制路径 |
| `FAST_CICD_BUILDKIT_CONFIG` | 否 | - | 自定义 `buildkitd.toml`（设置后忽略 mirrors） |
| `FAST_CICD_REGISTRY_MIRRORS` | 否 | - | 例：`docker.io=https://mirror.example.com\|https://mirror2;ghcr.io=https://ghcr-mirror` |
| `FAST_CICD_REGISTRY_INSECURE` | 否 | `false` | digest 回读使用 http（仅自签 Harbor 调试） |
| `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` | 否 | - | 拉依赖走代理；推送 Harbor 的主机会自动追加进 NO_PROXY |

`FAST_CICD_KUBECONFIG` 只用于本地/运维执行 `fast-cicd deploy-check`；控制面部署使用 target 上加密保存的 `kube_deploy` 凭证，不读取该文件。

Helm 安装时上述密钥均由 chart 生成并存入 Secret；升级通过 `lookup` 复用。示例 values 见 [examples/helm](examples/helm)。

## 使用流程

### 接入一个项目并构建

1. 在「凭证」中创建源码凭证：GitHub 用 `git`（PAT 或 App 私钥），GitLab 用 `gitlab`（PAT），SSH 路径用 `ssh`（私钥 + `known_hosts` 或 `host_key`）。
2. 创建 `registry` 凭证，`registry` 只填主机名（如 `harbor.example.com`），不要带仓库路径。
3. 在「新建项目」选择来源、填写仓库/路径、Dockerfile 路径与凭证。平台会在线探测分支与 Dockerfile，失败不会落库。
4. 选择项目并「构建」：可填分支与 `KEY=VALUE` 构建参数；需要 secret 时在构建请求中引用 `build_secret` 凭证。
5. 页面通过 SSE 展示实时日志、阶段（BUILDING/PUSHING）与失败分类；构建成功后展示 digest 与 tags。

构建失败分类：

| 错误码 | 含义 | 常见处理 |
|---|---|---|
| `DOCKERFILE_SYNTAX` | Dockerfile 解析失败 | 修正指令或路径 |
| `BASE_IMAGE_PULL` | 基础镜像拉取失败 | 检查镜像名/tag、镜像源或代理 |
| `PROXY_UNREACHABLE` | 代理不可达 | 检查 Runner 的 HTTP(S)_PROXY |
| `REGISTRY_AUTH` | Harbor 401 | 检查 robot 账号、项目权限与 `registry_push` 用途 |
| `REGISTRY_UNREACHABLE` / `REGISTRY_DIGEST_MISMATCH` | 推送后无法回读 digest 或 digest 不一致 | 检查 Harbor 地址、NO_PROXY 与网络策略 |
| `REGISTRY_QUOTA` | Harbor 配额/限流 | 清理仓库或扩容配额 |
| `TIMEOUT` | 超过 `timeout_seconds` | 调整构建超时或优化构建 |
| `DISK_FULL` | Runner 磁盘满 | 扩容 Runner emptyDir（`runner.cache.emptyDirSizeLimit`） |
| `CANCELED` | 用户取消 | - |
| `ARCHIVE_TOO_LARGE` / `SNAPSHOT_FAILED` | 快照超限或拉取失败 | 检查仓库大小与网络 |

### 生成 AppSpec 并确认

1. 先完成一次成功构建（`build.status=SUCCEEDED` 且已写入 `image_artifact.digest`）。
2. 在「AppSpec 与确认闸门」选择项目与成功构建，点击「生成 AppSpec」。控制面会重新读取只读快照抽取证据，并按需调用 AI 补全缺口。
3. 查看字段证据：灰色为 AI/默认建议，橙色为低置信度；低置信度或必填为空的字段会阻止确认。
4. 修改表单后「保存修改」：平台会重算 `app_spec_hash`，并立即作废该 spec 之前未使用的 DeployPlan。
5. 「确认并生成 DeployPlan」：服务端再次执行语义校验与渲染，返回不可变 plan、清单预览与与上一版的 diff。
6. `GET /plans/{plan_hash}/manifest` 可获取最终渲染清单；确认 plan 后在「部署与回滚」区块执行 apply。

> 有状态应用请先建 PVC：在目标 namespace `kubectl apply` PVC 并确认 `Bound`，再在部署向导「网络与存储 → 存储卷」引用；平台只引用、不创建/删除 PVC。详见 [存储卷](docs/storage.md)。

AI 默认使用内置规则 Provider。启用云端网关时：

```bash
helm upgrade fast-cicd deploy/helm/fast-cicd \
  --set config.aiEndpoint=https://api.example.com/v1 \
  --set config.aiModel=your-model \
  --set secrets.aiApiKey='******'
```

密钥只进入 Secret；平台不会把 kubeconfig、凭证或集群 token 发送给 AI。字段与校验规则见 [docs/ai-spec.md](docs/ai-spec.md)。

### 部署与回滚

1. 确认 AppSpec 生成 DeployPlan 后，「部署当前 DeployPlan」按钮变为可用；同一个 plan 只能使用一次。
2. 点击部署：控制面按 `QUEUED → DEPLOYING → SUCCEEDED/FAILED/ROLLED_BACK` 推进，依次执行预检、确保 imagePullSecret、server-side apply、等待 rollout/readiness，并展示 Pod 状态、事件与 Pod 日志；部署详情页可生成故障诊断，聚合实时状态、告警事件与问题 Pod 日志并给出排查建议。
3. 成功后显示 Ingress 访问地址（`https://<host><path>`）；失败时展示稳定错误码与可操作提示。
4. 部署历史按 revision 列出；`GET /deployments/{did}/manifest` 可取原始渲染清单。
5. 回滚：`POST /deployments/{did}/rollback`（`{"apply": false}` 只返回新 plan 预览，`{"apply": true}` 直接执行）。可选 `target_revision` 指定小于当前 revision 的任意历史成功 revision（省略则取上一成功 revision）；预览额外返回 `target_revision`、`target_deployment_id`、`target_digest` 与 `diff`（`digest_changed`、`app_spec_changed`、unified 格式 `app_spec_diff`）。回滚取目标 revision 的 AppSpec 与历史 digest 重新渲染并 apply，生成新 revision，**不重新构建**；部署详情返回早于当前 revision 的成功历史 `rollback_candidates`（最多 20 条）。
6. 自动回滚：`CrashLoopBackOff`、readiness/rollout 超时会自动部署上一 revision 并把原部署标记 `ROLLED_BACK`；`ImagePullBackOff`、`APPLY_FAILED` 等保持 `FAILED` 转人工处理。

没有 K3s 时可用 dry-run 跑通界面与状态机：

```bash
helm upgrade fast-cicd deploy/helm/fast-cicd --reuse-values --set config.deployDryRun=true
```

预检规则、错误码、真集群验证步骤与 `deploy-check` 用法见 [docs/deploy.md](docs/deploy.md)。

### 接入一个 Kubernetes namespace

1. 在目标 namespace 创建专用 ServiceAccount 与最小权限 Role（示例见 [docs/security.md](docs/security.md)）。
2. 为 SA 签发短期 token。
3. 在控制台「K8s 目标」选择 `ServiceAccount token`，填写 API Server、token 与集群 CA。
4. 点击「权限自检」：通过后 target 变为 `VERIFIED`，返回 namespace 是否存在、可见 namespace、ResourceQuota 快照与逐资源检查结果。

cluster-admin、具备节点权限或 namespace 写权限的凭证会被拒绝；`exec` 插件、tokenFile、本地文件路径、`insecure-skip-tls-verify` 与明文 HTTP 同样被拒绝。

## API

所有写操作要求 `Content-Type: application/json`；错误统一返回
`{"error":{"code","message","details","request_id"}}`。

| 方法 | 路径 | 最低角色 |
|---|---|---|
| GET | `/healthz`、`/readyz`、`/api/v1/version` | 匿名 |
| POST | `/api/v1/auth/login` | 匿名 |
| POST | `/api/v1/auth/register` | 匿名（必须携带有效邀请 token） |
| POST | `/api/v1/auth/forgot-password` | 匿名（限流；SMTP 未启用返回 503；始终 202 防邮箱枚举） |
| POST | `/api/v1/auth/reset-password` | 匿名（一次性令牌，30 分钟有效，重置后旧会话失效） |
| POST | `/api/v1/auth/logout` | 登录用户 |
| POST | `/api/v1/me/password`（校验当前密码并重新签发当前会话） | 登录用户 |
| GET | `/api/v1/me` | 登录用户 |
| GET | `/api/v1/users`（平台管理员用户列表） | 平台管理员 |
| POST | `/api/v1/users/{uid}/reset-password`（重置他人密码，旧会话失效） | 平台管理员 |
| PATCH | `/api/v1/users/{uid}/status`（`ACTIVE`/`DISABLED`，禁用推进 `password_changed_at`） | 平台管理员 |
| POST | `/api/v1/runners/{rid}/token`（签发/轮换单 Runner 独立 Token，明文只返回一次） | 平台管理员 |
| DELETE | `/api/v1/runners/{rid}/token`（吊销独立 Token） | 平台管理员 |
| GET/POST | `/api/v1/spaces` | 登录用户 |
| GET | `/api/v1/spaces/{sid}/members` | viewer |
| POST | `/api/v1/spaces/{sid}/members` | owner（已注册直加；未注册创建邀请） |
| GET | `/api/v1/spaces/{sid}/invitations` | owner |
| DELETE | `/api/v1/spaces/{sid}/invitations/{id}` | owner |
| POST | `/api/v1/spaces/{sid}/invitations/{id}/resend` | owner |
| GET | `/api/v1/invitations/{token}` | 匿名（仅最小信息 + 掩码邮箱） |
| POST | `/api/v1/invitations/{token}/accept` | 登录用户（邮箱必须匹配） |
| GET | `/api/v1/spaces/{sid}/credentials`（含引用计数） | member |
| POST | `/api/v1/spaces/{sid}/credentials` | owner |
| GET | `/api/v1/spaces/{sid}/credentials/{cid}/references`（target/项目引用关系） | member |
| DELETE | `/api/v1/spaces/{sid}/credentials/{cid}`（被引用返回 `409 CREDENTIAL_IN_USE`，`?force=true` 强制撤销） | owner |
| GET/POST | `/api/v1/spaces/{sid}/targets` | member / owner |
| POST | `/api/v1/spaces/{sid}/targets/{tid}/probe` | member |
| GET | `/api/v1/spaces/{sid}/targets/{tid}/namespaces` | member |
| GET | `/api/v1/spaces/{sid}/projects` | viewer |
| POST | `/api/v1/spaces/{sid}/projects` | member |
| GET | `/api/v1/spaces/{sid}/projects/{pid}` | viewer |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/validate` | member |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/refs` | member |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/builds` | member |
| GET | `/api/v1/builds/{bid}` | viewer |
| GET | `/api/v1/builds/{bid}/artifacts/{aid}/attestation`（证明与 SBOM） | viewer |
| GET | `/api/v1/supply-chain/public-key`（产物验签公钥，公开） | 公开 |
| GET | `/api/v1/builds/{bid}/logs`（SSE） | viewer |
| POST | `/api/v1/builds/{bid}/cancel` | member |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/specs/generate` | member |
| GET | `/api/v1/specs/{spec_id}` | viewer |
| PATCH | `/api/v1/specs/{spec_id}` | member |
| POST | `/api/v1/specs/{spec_id}/confirm` | member |
| GET | `/api/v1/plans/{plan_hash}` | viewer |
| GET | `/api/v1/plans/{plan_hash}/manifest` | viewer |
| POST | `/api/v1/plans/{plan_hash}/deploy` | member |
| GET | `/api/v1/deployments/{did}` | viewer |
| GET | `/api/v1/deployments/{did}/status`（实时状态/Pod/事件） | viewer |
| GET | `/api/v1/deployments/{did}/diagnostics`（故障诊断） | viewer |
| GET | `/api/v1/deployments/{did}/logs`（SSE） | viewer |
| GET | `/api/v1/deployments/{did}/manifest` | viewer |
| POST | `/api/v1/deployments/{did}/rollback` | member |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/deployments` | viewer |
| GET | `/api/v1/spaces/{sid}/audit-events` | owner |
| GET | `/api/v1/spaces/{sid}/audit/export`（CSV，`from`/`to`/`limit`） | `audit.read` |
| GET | `/api/v1/spaces/{sid}/runners`（心跳/在线状态/当前构建） | `runner.read` |
| PATCH | `/api/v1/spaces/{sid}/runners/{rid}`（`{"draining": true|false}`） | `runner.manage` |
| GET/PUT | `/api/v1/spaces/{sid}/projects/{pid}/environments`（`auto_promote`、`approval_required`、`approval_count`、`approval_ttl_minutes` 可选配置） | `project.read` / `project.update` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/environments/{name}/promote` | `deployment.create`（直接执行需 `deployment.confirm`） |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/approvals` | `deployment.read` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/approve` / `reject` | `deployment.approve` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/cancel` | `deployment.create` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/remind`（催办，5 分钟冷却） | `deployment.create` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/execute` | `deployment.confirm` |
| GET/PUT/DELETE | `/api/v1/spaces/{sid}/projects/{pid}/webhook` | `project.read` / `project.update`（首次启用返回一次密钥） |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/webhook/rotate` | `project.update` |
| GET | `/api/v1/spaces/{sid}/projects/{pid}/previews` | `project.read` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/close`（关闭并清理预览资源） | `project.update` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/renew`（手动续期，`extend_minutes` 15-10080） | `project.update` |
| POST | `/api/v1/spaces/{sid}/projects/{pid}/previews/{prid}/gate/refresh`（刷新 PR 审批门禁） | `project.update` |
| POST | `/api/v1/webhooks/github/{pid}`、`/api/v1/webhooks/gitlab/{pid}` | 公开（项目密钥签名 / `X-Gitlab-Token` 校验） |

Webhook 回调由项目级密钥保护，详见 [docs/webhooks.md](docs/webhooks.md)。

Runner 内部 API（`X-Runner-Token`，支持平台管理员签发的单 Runner 独立 Token，也兼容与控制面 `FAST_CICD_RUNNER_TOKEN` 相同的共享 Token）：

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/internal/v1/runner/claim` | 原子领取一个 QUEUED 构建，返回任务与镜像 tag |
| GET | `/internal/v1/builds/{bid}/snapshot` | 流式返回只读 tar 快照（不落控制面磁盘） |
| POST | `/internal/v1/builds/{bid}/logs` | 批量上报日志（≤200 行/次） |
| POST | `/internal/v1/builds/{bid}/stage` | BUILDING → PUSHING 阶段推进 |
| POST | `/internal/v1/builds/{bid}/heartbeat` | 续租并返回 `cancel_requested` |
| POST | `/internal/v1/builds/{bid}/result` | 成功回传 digest/tags；失败回传分类错误码 |

角色矩阵与凭证自检规则见 [docs/security.md](docs/security.md)。

## 安全

- 平台安装在用户已有的 K3s 中，**不安装、不升级、不修复集群**；控制面只在自己的 namespace 内持有只读 Role。
- 接入用户集群只使用 namespace 级 kubeconfig / SA token；拒绝 cluster-admin、节点权限与 namespace 写权限。
- 凭证 AES-256-GCM 加密，AAD 绑定 `space_id:credential_id`；API、日志与 AI 请求不含明文。
- 项目 Webhook 密钥同样 AES-256-GCM 加密，仅生成/轮换时返回一次明文；GitHub 校验 HMAC-SHA256 签名、GitLab 校验 Token，停用后回调立即 404。
- Runner rootless，不挂 `docker.sock`；快照解压拒绝路径穿越与越界链接。
- 部署只 apply 渲染器生成的清单；回滚重新渲染历史 revision；模型输出不会被当作 YAML 执行。
- 仓库与发布包不含真实密钥、内网地址或 kubeconfig；CI 使用 gitleaks 全历史扫描。

漏洞报告请按 [SECURITY.md](SECURITY.md) 私密提交，不要开公开 issue。

## 已知限制

- 没有真实 K3s/Harbor 的自动化端到端验证：部署执行由 `FakeCluster` 与 fake clientset 覆盖，真实环境需按 [docs/deploy.md](docs/deploy.md) 验证。
- 自动回滚仅覆盖 `CRASH_LOOP_BACKOFF`、`READINESS_TIMEOUT`、`ROLLOUT_TIMEOUT`。
- 环境晋级默认需人工触发；可为非最后一个环境开启 `auto_promote` 在成功部署后自动晋级下一环境；可按环境开启 `approval_required`、1-5 名审批人与 5-10080 分钟有效期（默认关闭，发起人不能审批自己的请求；过期自动 `EXPIRED` 并通知；支持人工催办与过期前自动提醒，暂无多级审批链或按人指定审批人；回滚豁免）；环境绑定 target 变化后旧环境 plan 需重新生成，删除环境不清理已部署工作负载，详见 [docs/environments.md](docs/environments.md)。
- rollout 判定基于 Deployment 条件与 Pod 状态，不校验业务健康检查接口；探针由 AppSpec 固定生成。
- Ingress host 冲突只检查同集群可见的 Ingress；无 list 权限时预检以 `RBAC_DENIED` 中止。
- 仓库可达性检查为 `GET /v2/`，不校验项目权限与实际镜像是否存在。
- Pod 日志只保留部署结束时的一次快照（≤64KiB），不做长期日志存储。
- 回滚使用历史 AppSpec + 历史 digest 重新渲染；期间配额/host 变化可能导致回滚预检失败。
- 资源配额校验使用实时 `ResourceQuota` 与同名 Deployment 旧占用，不覆盖 LimitRange 自动注入。
- 部署为异步执行，进程重启后停留在 `DEPLOYING` 的记录不会自动恢复。
- 注册仅在有效空间邀请下开放（必须携带 invite token 且邮箱匹配）；已登录用户可通过 `POST /api/v1/me/password` 修改密码；启用 SMTP 后可通过 `POST /api/v1/auth/forgot-password` 自助找回（30 分钟一次性邮件链接），否则由平台管理员在「设置与审计 → 用户」重置密码、禁用/启用账号。成员邀请流程见 [docs/members.md](docs/members.md)。
- 会话为无状态签名 Cookie：退出仅清除客户端 Cookie；修改密码、管理员重置密码或禁用账号会使目标用户此前签发的旧会话失效，启用不会恢复旧会话；轮换 `FAST_CICD_SESSION_SECRET` 可使全部会话失效。
- 构建支持手动触发与 GitHub / 自建 GitLab Webhook push/tag 自动构建；Webhook 的 `refs` 白名单仍为精确匹配、不区分同名分支与 Tag；自动发布侧支持项目级规则（分支/Tag 类型、通配符/精确/正则、优先级与目标环境），配置规则后由规则接管自动发布，命中规则的分支/Tag 也会放行 Webhook 白名单以触发构建。可选开启 PR/MR 预览环境（默认关闭）：每个 PR/MR 在项目主 target namespace 中以独立应用名 `<project-app>-pr-<n>` 部署，需要 target 配置 Base Domain；支持预览环境变量注入、副本数/CPU/内存覆盖、TTL 到期前 30 分钟提醒与手动续期；PR 关闭/合并或超过 TTL 后清理 Deployment/Service/Ingress 与平台托管 ConfigMap/Secret，共享 PVC、镜像仓库 imagePullSecret 与历史构建/部署记录保留。PR 审批门禁可选开启（默认关闭）：按 GitHub/GitLab 有效审批人数与预览状态写入 `fast-cicd/preview` 提交状态，需在代码平台分支保护中要求该检查通过后才允许合并；不支持自定义预览 namespace。
- 数据任务（v1.6）与工作负载发布解耦：不提供与发布流程绑定的自动数据迁移；任务在目标环境 namespace 以一次性 Job 执行，同一任务同时只允许一个进行中执行，日志最多保留 64 KiB，删除任务会级联删除其执行记录；target SA 需额外具备 `batch/jobs` create/get/delete 与 `pods` list、`pods/log` get。
- Runner 每个任务启动独立 `buildkitd`，不复用跨任务构建缓存；高并发建议横向扩容副本。Runner 管理页支持排空/恢复领取；平台管理员可签发/轮换/吊销单 Runner 独立 Token（绑定 Runner ID，旧 Token 立即失效），Helm 内置 Runner 默认仍使用部署级共享 Token。
- Runner 崩溃后构建会在租约到期后由控制面后台回收：未耗尽重试的回到 `QUEUED` 等待重新领取，已取消或连续过期 3 次的收敛为 `FAILED`（`BUILD_LEASE_EXPIRED`/`CANCELED`）；回收周期为 30 秒，状态更新最多延迟一个周期。项目可配置 `max_concurrent_builds`（0-20，0 表示不限制）限制同时 `BUILDING/PUSHING` 的构建数，超额构建保持 `QUEUED` 排队。
- 登录失败锁定、凭证测试与邀请/找回密码限流使用 PostgreSQL 共享状态（本地固定窗口作为第一层），多副本共享阈值；状态每 48 小时清理一次，生产仍建议在 Ingress/网关层叠加入口限流。
- 内置 PostgreSQL 适合试用；生产建议外部托管 PG，并开启 chart 备份（`backup.enabled`/`backup.preUpgrade.enabled`）或使用托管备份/PITR。
- 审计写入失败只记录错误日志，不阻断主流程。

## FAQ

**Q：必须用 Harbor 吗？**
A：任何实现 OCI Distribution 的仓库都可以；平台通过 `GET /v2/<repo>/manifests/<tag>` 回读 `Docker-Content-Digest`。

**Q：必须用 K3s 吗？**
A：不必须。target 通过标准 Kubernetes API 工作，支持 K3s 与标准 K8s，使用 kubeconfig 或 namespace 级 ServiceAccount token；IngressClass 可按集群修改（默认 traefik）。当前默认安装与完整验收路径以 K3s（Traefik + local-path）为主，其他发行版需确认 StorageClass、IngressClass 与 RBAC 模型。

**Q：需要给平台 cluster-admin 吗？**
A：不需要，也不接受。请为每个应用 namespace 创建最小权限 SA，见 [docs/security.md](docs/security.md)。

**Q：平台会安装/升级集群吗？**
A：不会。平台只通过 Kubernetes API 操作你指定的 namespace。

**Q：没有公网 AI 能用吗？**
A：可以。默认内置规则 Provider 完全离线；只有显式配置 `FAST_CICD_AI_ENDPOINT` 才会出网。

**Q：没有真实集群能演示吗？**
A：可以。`config.deployDryRun=true` 会跳过集群访问，仍能看到 revision、状态与回滚流程。

**Q：升级会轮换密钥或丢数据吗？**
A：不会。Helm 通过 `lookup` 复用已有 Secret；但迁移与数据修复不可逆，升级前仍必须备份并按
[升级与回滚 runbook](docs/upgrade-rollback.md) 校验恢复路径。

**Q：回滚会重新构建镜像吗？**
A：不会。回滚使用上一成功 revision 的历史 digest 重新渲染并 apply。

## 参与贡献

- 开发环境、分支模型、DCO、测试要求与新增 AppSpec 字段步骤见 [CONTRIBUTING.md](CONTRIBUTING.md)。
- 行为准则见 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。
- 路线图与不做范围见 [ROADMAP.md](ROADMAP.md)。
- 发布前检查见 [docs/release-checklist.md](docs/release-checklist.md)。

## 文档

- [Quickstart](docs/quickstart.md)
- [15 分钟演示](docs/demo.md)
- [K3s 安装说明](docs/install-k3s.md)
- [升级与回滚 runbook（备份/恢复/0011 数据修复）](docs/upgrade-rollback.md)
- [开发说明](docs/development.md)
- [AppSpec 与确认闸门](docs/ai-spec.md)
- [部署与回滚](docs/deploy.md)
- [多环境与晋级链](docs/environments.md)
- [Webhook 自动构建](docs/webhooks.md)
- [存储卷（引用已有 PVC）](docs/storage.md)
- [系统配置（SMTP / publicURL / AI）](docs/system-settings.md)
- [成员邀请](docs/members.md)
- [安全模型与最小权限](docs/security.md)
- [验收对照（M0–M4）](docs/acceptance.md)
- [发布前检查清单](docs/release-checklist.md)

## License

Apache-2.0，见 [LICENSE](LICENSE) 与 [NOTICE](NOTICE)。变更记录见 [CHANGELOG.md](CHANGELOG.md)。
