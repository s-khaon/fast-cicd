# 在 K3s 上安装 fast-cicd（v0.1.42）

## 前置条件

- 已有 K3s（建议 v1.27+），`kubectl` 可访问。
- 默认 StorageClass（K3s 自带 `local-path`）。
- 默认 IngressClass（K3s 自带 Traefik）。
- 已自建 Harbor（构建推送需要，兼容 OCI Distribution）。
- **不需要 Docker**。平台自身、数据库与 Runner 都作为 Pod 运行。

检查：

```bash
HARBOR_URL=https://harbor.example.com bash scripts/install-check.sh
```

## 方式一：Helm（推荐）

### 镜像准备

控制面与 Runner 默认使用公开 GHCR 镜像（`ghcr.io/s-khaon/fast-cicd`、`ghcr.io/s-khaon/fast-cicd-runner`），
无法访问 GHCR 或需要自建仓库（如腾讯云 CCR）时，先构建并推送自有镜像，再用
`--set image.repository` / `--set runner.image.repository` 覆盖（构建镜像可使用 Docker/BuildKit，安装本身不需要 Docker）：

```bash
docker build -t registry.example.com/fast-cicd/fast-cicd:v0.1.42 .
docker push registry.example.com/fast-cicd/fast-cicd:v0.1.42
docker build -f Dockerfile.runner -t registry.example.com/fast-cicd/fast-cicd-runner:v0.1.42 .
docker push registry.example.com/fast-cicd/fast-cicd-runner:v0.1.42
```

内网环境可提前在节点 `crictl pull`，或在 K3s 配置 registry mirror。

```bash
# 访问公开 GHCR 时可省略 image.repository / runner.image.repository
helm install fast-cicd ./deploy/helm/fast-cicd \
  --namespace fast-cicd --create-namespace \
  --set ingress.host=fast-cicd.example.com \
  --set config.bootstrapEmail=admin@example.com \
  --set image.repository=registry.example.com/fast-cicd/fast-cicd \
  --set runner.image.repository=registry.example.com/fast-cicd/fast-cicd-runner \
  --set runner.env.httpsProxy=http://proxy.example.com:3128
```

安装过程：

1. 创建 `fast-cicd` namespace。
2. 生成并保存主密钥、会话密钥、数据库密码、Runner 令牌与管理员初始密码到 Secret `<release>-fast-cicd-app`。
3. 创建控制面 Deployment（initContainer 执行迁移）、内置 PostgreSQL StatefulSet（PVC）、Runner Deployment、Service、Ingress、SA/Role。
4. 控制面通过 `/readyz` 就绪后可从 Ingress 访问；Runner 通过 `http://<release>-fast-cicd.<ns>.svc` 领取任务。

### 关键 values

| Key | 默认 | 说明 |
|---|---|---|
| `ingress.enabled` | `true` | 是否创建 Ingress |
| `ingress.className` | `traefik` | K3s 默认 IngressClass |
| `ingress.host` | `fast-cicd.example.com` | 必须替换 |
| `ingress.tls.enabled` | `false` | 启用后需提供 `ingress.tls.secretName` |
| `image.repository` | `ghcr.io/s-khaon/fast-cicd` | 控制面镜像仓库；内网/CCR 用 `--set image.repository=...` 覆盖 |
| `image.tag` | `v0.1.42`（取 `v<appVersion>`） | 留空即默认 `v0.1.42`，与 release 推送的 `vX.Y.Z` 一致；自定义版本时显式覆盖 |
| `runner.image.repository` | `ghcr.io/s-khaon/fast-cicd-runner` | Runner 镜像仓库；内网/CCR 用 `--set runner.image.repository=...` 覆盖 |
| `runner.image.tag` | `v0.1.42`（取 `v<appVersion>`） | 与控制面一致，留空即默认 `v0.1.42`；自定义版本时显式覆盖 |
| `config.cookieSecure` | `true` | 生产保持 true 并配置 TLS；本地 HTTP 调试必须显式 `--set config.cookieSecure=false`（仅调试） |
| `config.bootstrapEmail` | `admin@example.com` | 初始管理员邮箱 |
| `secrets.bootstrapPassword` | 自动生成 | 也可显式提供（≥12 字符） |
| `postgres.enabled` | `true` | 使用内置 PostgreSQL |
| `postgres.storage` | `8Gi` | 内置 PG 的 PVC 大小 |
| `externalDatabase.url` | 空 | 设置后忽略内置 PostgreSQL |
| `backup.enabled` | `false` | 创建独立备份 PVC 与 `pg_dump` CronJob；生产建议开启 |
| `backup.schedule` / `retentionDays` | `0 2 * * *` / `7` | 备份计划（UTC）与 dump/checksum 保留天数 |
| `backup.storage.size` | `5Gi` | 独立备份 PVC 大小；external 场景也可用 `backup.storage.existingClaim` |
| `backup.preUpgrade.enabled` | `false` | Helm 升级前备份 hook；失败会阻断 upgrade，生产建议开启 |
| `runner.mode` | `internal` | `internal` 部署 Runner；`external` 使用集群外 Runner；`disabled` 不部署 |
| `runner.image.repository` | `ghcr.io/s-khaon/fast-cicd-runner` | 内网/CCR 时覆盖为镜像仓库地址 |
| `replicaCount` | `1` | 生产建议 `2`；2 副本自动启用 PDB（minAvailable 1）与软打散，详见 [operations.md](operations.md) |
| `proxy.httpProxy` / `httpsProxy` | 空 | **控制面**访问 GitHub/GitLab/AI/SMTP 的出网代理，与 `runner.env` 分离 |
| `proxy.noProxy` | 自动 | 留空时覆盖 `localhost,127.0.0.1,.svc,.cluster.local,kubernetes.default.svc,<release>,<release>-postgres` |
| `metrics.enabled` / `metrics.port` | `true` / `9090` | `/metrics` Service 端口 |
| `metrics.serviceMonitor.enabled` | `false` | 集群已装 Prometheus Operator CRD 时启用 |
| `runner.env.httpProxy` / `httpsProxy` | 空 | 拉取基础镜像与依赖使用的代理（只影响 Runner） |
| `runner.env.noProxy` | `localhost,127.0.0.1,.svc,.cluster.local` | 推送 Harbor 时 Runner 会自动追加 registry 主机 |
| `runner.mirrors` | `{}` | 例：`--set 'runner.mirrors.docker\.io[0]=https://mirror.example.com'` |
| `runner.insecureRegistry` | `false` | Harbor 自签证书调试用，生产应安装 CA |
| `config.buildTimeout` | `40m` | 构建超时全局兜底（项目级 `build_timeout_seconds` 优先） |
| `config.maxSnapshotBytes` | `209715200` | 只读快照上限 |
| `config.runnerLease` | `10m` | Runner 心跳租约 |
| `config.allowedOutboundHosts` | 空 | 出站白名单，`host:port` 或 `CIDR:port`；自建 GitLab/SSH 必须加入，详见 [security.md](security.md) |
| `config.trustedProxies` | 空 | 只有命中该网段的 RemoteAddr 才解析 XFF；按实际 Traefik Pod/节点网段填写，**不要用 `0.0.0.0/0`** |
| `config.loginMaxFailures` / `loginWindow` / `loginLockout` | `5` / `1m` / `15m` | 登录 IP + 邮箱双维度失败计数与锁定；页面保存后优先 |

使用外部 PostgreSQL：

```bash
helm install fast-cicd ./deploy/helm/fast-cicd -n fast-cicd --create-namespace \
  --set ingress.host=fast-cicd.example.com \
  --set postgres.enabled=false \
  --set externalDatabase.url='postgres://user:pass@pg.example.com:5432/fastcicd?sslmode=require'
```

使用已有 Secret（必须包含 `master-key`、`session-secret`、`bootstrap-password`、`database-url`、`db-password`、`runner-token`）：

```bash
--set secrets.existingSecret=my-fast-cicd-secret
```

### 验证

```bash
kubectl -n fast-cicd get pods
kubectl -n fast-cicd rollout status deploy/fast-cicd
kubectl -n fast-cicd get ingress
kubectl -n fast-cicd get secret fast-cicd-app \
  -o jsonpath='{.data.bootstrap-password}' | base64 -d; echo
```

浏览器打开 Ingress 地址，使用初始管理员登录；**安装后必须验证登录成功**（`smoke.sh` 会检查
`/healthz`、`/readyz`、登录、`/me` 与 `/spaces`，失败即非零退出）：

```bash
# 生产：Ingress 已配置 TLS（config.cookieSecure=true）
EMAIL=admin@example.com PASSWORD='<初始密码>' \
  BASE_URL=https://fast-cicd.example.com bash scripts/smoke.sh

# 本地 HTTP 调试：先 --set config.cookieSecure=false 再端口转发（仅调试，禁止用于生产）
kubectl -n fast-cicd port-forward svc/fast-cicd 8080:80
EMAIL=admin@example.com PASSWORD='<初始密码>' \
  BASE_URL=http://127.0.0.1:8080 bash scripts/smoke.sh
```

### 升级

```bash
helm upgrade fast-cicd ./deploy/helm/fast-cicd -n fast-cicd --reuse-values
```

`--reuse-values` 复用的旧 values 不会自动合并 chart 新增的 `selfManagement.*` 默认值。仓库当前 chart 已为
`selfManagement`、`lite`、`jobPolicy` 提供分层默认值，缺失时一律按功能关闭处理，所以从 0.1.5 及更早升级
不会再触发 nil pointer；已发布的旧 chart 包（0.1.6 及更早）没有该保护，报错时可追加
`--set selfManagement.lite.enabled=false` 或改用完整显式参数。

升级会复用已有 Secret，不会轮换主密钥、Runner 令牌与初始密码；initContainer 自动执行全部迁移。
**升级前必须备份并校验**：可开启 chart 的 `backup.enabled` 与 `backup.preUpgrade.enabled`，
完整步骤、owner/`0011` 检查与失败恢复见 [升级与回滚 runbook](upgrade-rollback.md)。
Helm 回滚不会回滚数据库。

平台镜像自升级（P1-lite）是可选能力：`--set selfManagement.lite.enabled=true`，`repository` 可留空（从当前 `control-plane` 镜像推导）或显式设为同源仓库（跨仓库会被拒绝）。私有仓库需配置 `imagePullSecrets`，chart 会挂到 upgrader SA。它只换 `migrate` 与 `control-plane` 的 image，不改结构；**0.1.4 起可在页面自升级；0.1.3 及更早（尤其私有仓库）必须先 `helm upgrade` 到 0.1.4**，再在页面升级到 0.1.42；0.1.2 及更早没有 `self-upgrade` 子命令，同样必须先用 Helm。注意 **Helm 升级会覆盖镜像**，升级后需重新应用期望 digest。详见 [quickstart](quickstart.md#平台镜像自升级p1-lite)。

### 卸载

```bash
helm uninstall fast-cicd -n fast-cicd
# PVC 默认保留，确认不再需要后手动删除：
kubectl -n fast-cicd delete pvc -l app.kubernetes.io/name=fast-cicd
```

## 方式二：kustomize（离线/无 Helm）

```bash
# 1. 替换所有占位符
$EDITOR deploy/kustomize/secret.yaml

# 2. 如使用内网镜像仓库，修改 deploy/kustomize/kustomization.yaml 的 images
kubectl apply -k deploy/kustomize
```

清单包含 namespace、SA/Role、Secret、ConfigMap、PostgreSQL、控制面 Deployment（含迁移 initContainer）、Runner Deployment、Service 与 Ingress。
所有镜像可提前通过 `crictl pull` 或 Harbor 提供，全程不需要 Docker。

## 严格 PodSecurity 集群 / 集群外 Runner

Runner 使用 `seccompProfile: Unconfined`（rootless BuildKit 的 `--oci-worker-no-process-sandbox` 要求）。
如果集群强制 `restricted` PodSecurity，Runner 会 CrashLoop，此时改用在集群外运行同镜像的 Runner：

```bash
# 1. 安装/升级时关闭内置 Runner
helm upgrade fast-cicd ./deploy/helm/fast-cicd -n fast-cicd --set runner.mode=external

# 2. 在集群外主机运行 Runner（与内置 Runner 使用同一镜像与令牌）
kubectl -n fast-cicd get secret fast-cicd-app -o jsonpath='{.data.runner-token}' | base64 -d
export FAST_CICD_CONTROL_PLANE_URL="https://fast-cicd.example.com"
export FAST_CICD_RUNNER_TOKEN="<上面的令牌>"
export FAST_CICD_RUNNER_ID="external-runner-1"
docker run --rm --security-opt seccomp=unconfined \
  -e FAST_CICD_CONTROL_PLANE_URL -e FAST_CICD_RUNNER_TOKEN -e FAST_CICD_RUNNER_ID \
  -e HTTPS_PROXY -e NO_PROXY \
  -v /var/lib/fast-cicd-runner:/tmp/fast-cicd-runner \
  registry.example.com/fast-cicd/fast-cicd-runner:v0.1.42
```

Runner 只需要能访问控制面与 Harbor；源码由控制面流式推送，不需要访问 GitHub/GitLab（SSH 路径除外）。

## 常见问题

| 现象 | 处理 |
|---|---|
| Pod `ImagePullBackOff` | 内网替换 `image.repository` 或配置 `imagePullSecrets` |
| initContainer `migrate` 失败 | 检查数据库连通性、外部 PG 的 `database-url`；内置 PG 是否 Ready |
| `/readyz` 503 | 查看控制面日志与 PostgreSQL 日志；确认迁移成功 |
| Ingress 404 | 检查 `ingress.className`、host 与 DNS/Traefik 配置 |
| 登录后仍未认证 | `config.cookieSecure=true` 时必须用 HTTPS 访问 |
| Runner CrashLoop | 检查集群 PodSecurity 是否允许 `Unconfined`；否则使用 `runner.mode=external` |
| 构建一直 QUEUED | Runner Pod 是否 Ready、`runner-token` 是否一致、`runner.mode` 是否为 `disabled` |
| 构建 `REGISTRY_AUTH` | Harbor robot 账号/项目权限；凭证 `allowed_uses` 需包含 `registry_push` |
| 构建 `PROXY_UNREACHABLE` | Runner 的 `runner.env.httpProxy/httpsProxy` 与代理白名单 |
| 推送时被代理拦截 | 确认 Harbor 主机在 `NO_PROXY`（Runner 会自动追加当前 registry） |
| 自检 `RBAC_DENIED` | 按 `docs/security.md` 补 Role；不要使用 cluster-admin |
