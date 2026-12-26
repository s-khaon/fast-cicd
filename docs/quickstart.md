# Quickstart

三种安装方式：Helm OCI（发布后推荐）、本地 Helm chart（当前仓库）、kustomize 离线清单。平台自身安装不需要 Docker。

## 前置条件

- 已有 Kubernetes ≥ v1.27（K3s 为默认验证路径，标准 K8s 同样可用），`kubectl` 可访问
- `helm` ≥ 3.14（kustomize 方式不需要）
- 默认 StorageClass（K3s 自带 `local-path`；标准 K8s 按集群配置）与 IngressClass `traefik`（可按集群修改）
- 一个 Harbor 或兼容 OCI Distribution 的镜像仓库（构建产物需要推送）
- 一个可解析的域名（示例统一使用 `fast-cicd.example.com`）
- 有状态应用请先建 PVC：在目标 namespace 创建并确认 `Bound`，平台只引用、不创建/删除

```bash
HARBOR_URL=https://harbor.example.com bash scripts/install-check.sh
```

## 方式 A：Helm OCI（镜像与 chart 发布后）

镜像与 chart 发布在公开 GHCR：`ghcr.io/s-khaon/fast-cicd`、`ghcr.io/s-khaon/fast-cicd-runner`、
`oci://ghcr.io/s-khaon/charts/fast-cicd`。仓库 owner 首次发布后必须把对应 package 设为 **public**，
否则匿名 `helm pull` 会 401；验证方法见 [release-checklist.md](release-checklist.md#6-供应链与发布流水线)。

```bash
helm install fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.44 \
  --namespace fast-cicd --create-namespace \
  --set ingress.host=fast-cicd.example.com
```

默认镜像 tag 为 `v0.1.44`（`image.tag` / `runner.image.tag` 留空时取 `v<appVersion>`，与 release 推送的 `vX.Y.Z` 一致）。使用自建仓库（如腾讯云 CCR）或自定义版本时显式覆盖：

```bash
helm install fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.44 -n fast-cicd --create-namespace \
  --set image.repository=ccr.ccs.tencentyun.com/<namespace>/fast-cicd --set image.tag=v0.1.44 \
  --set runner.image.repository=ccr.ccs.tencentyun.com/<namespace>/fast-cicd-runner --set runner.image.tag=v0.1.44
```

## 方式 B：本地 Helm chart（当前仓库）

```bash
# 1. 构建并推送镜像（只在这一步需要 Docker/BuildKit）
docker build -t registry.example.com/fast-cicd/fast-cicd:v0.1.44 .
docker build -f Dockerfile.runner -t registry.example.com/fast-cicd/fast-cicd-runner:v0.1.44 .
docker push registry.example.com/fast-cicd/fast-cicd:v0.1.44
docker push registry.example.com/fast-cicd/fast-cicd-runner:v0.1.44

# 2. 安装
helm install fast-cicd ./deploy/helm/fast-cicd \
  --namespace fast-cicd --create-namespace \
  -f examples/helm/values-quickstart.yaml \
  --set ingress.host=fast-cicd.example.com
```

本地 chart 默认 tag 同为 `v0.1.44`；镜像地址或版本不同时用 `--set image.repository` / `--set image.tag` / `--set runner.image.repository` / `--set runner.image.tag` 覆盖。

## 方式 C：kustomize 离线

```bash
# 1. 替换 deploy/kustomize/secret.yaml 中所有 <CHANGE_ME_...>
# 2. 替换 deploy/kustomize/{deployment,runner}.yaml 的镜像地址与 tag
kubectl apply -k deploy/kustomize
kubectl -n fast-cicd rollout status deploy/fast-cicd
```

## 登录

`config.cookieSecure` 默认为 `true`：浏览器只在 HTTPS 下回传会话 Cookie。首次登录必须二选一，否则会表现为
“登录成功但仍是未认证”。

**路径 1：生产（TLS，保留默认值）**

```bash
# ingress.tls.enabled=true 时必须提供 secretName（证书/私钥的 k8s.io/tls Secret）
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd --version 0.1.44 -n fast-cicd \
  --reuse-values \
  --set ingress.tls.enabled=true \
  --set ingress.tls.secretName=fast-cicd-tls
```

打开 `https://fast-cicd.example.com`，用默认管理员邮箱 `admin@example.com` 与初始密码登录。

**路径 2：本地 HTTP 调试（仅调试，禁止用于生产）**

必须显式关闭 `cookieSecure`，否则 HTTP 下登录后拿不到会话：

```bash
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd --version 0.1.44 -n fast-cicd \
  --reuse-values --set config.cookieSecure=false   # 仅本地 HTTP 调试
kubectl -n fast-cicd port-forward svc/fast-cicd 8080:80
# 浏览器打开 http://127.0.0.1:8080
```

初始管理员密码：

```bash
kubectl -n fast-cicd get secret fast-cicd-app \
  -o jsonpath='{.data.bootstrap-password}' | base64 -d; echo
```

安装后必须验证登录（不会回显密码）：

```bash
EMAIL=admin@example.com PASSWORD='<初始密码>' \
  BASE_URL=https://fast-cicd.example.com bash scripts/smoke.sh
```

`smoke.sh` 依次检查 `/healthz`、`/readyz`、`/api/v1/auth/login`、`/api/v1/me` 与 `/api/v1/spaces`；
任一步失败都会以非零退出码结束。

## 验证

```bash
kubectl -n fast-cicd get pods
curl -fsS http://fast-cicd.example.com/healthz
curl -fsS http://fast-cicd.example.com/readyz
curl -fsS http://fast-cicd.example.com/api/v1/version
```

## 升级

```bash
# Helm：复用已有 Secret，不会轮换主密钥
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.44 -n fast-cicd --reuse-values
# 或本地 chart
helm upgrade fast-cicd ./deploy/helm/fast-cicd -n fast-cicd \
  -f examples/helm/values-quickstart.yaml --reuse-values
```

`--reuse-values` 只复用已发布 release 的 values，不会自动补上 chart 新增的默认值。仓库当前 chart 已为
`selfManagement.*` 加分层默认值（缺失时按关闭处理），因此从 0.1.5 及更早版本升级时，旧 values 里没有
`selfManagement` / `lite` / `jobPolicy` 也能正常渲染，不会 nil pointer。
已发布的旧 chart 包（0.1.6 及更早）没有该保护；如果升级时报 `nil pointer evaluating interface {}.lite`，
可显式追加 `--set selfManagement.lite.enabled=false`，或按下面的自升级小节传完整显式参数。

迁移由控制面 Deployment 的 initContainer 自动执行；升级前必须备份并校验，且 Helm 回滚不会回滚数据库。
chart 可选开启备份 CronJob 与升级前备份 hook：

```bash
# 第一步：创建独立备份 PVC 与 CronJob（旧 release 先完成这一步）
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.44 -n fast-cicd --reuse-values \
  --set backup.enabled=true \
  --set backup.retentionDays=14 \
  --set backup.storage.size=20Gi

# 第二步：确认 PVC 与手动/定时备份成功后，开启升级前备份 hook
helm upgrade fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.44 -n fast-cicd --reuse-values \
  --set backup.enabled=true \
  --set backup.preUpgrade.enabled=true
```

生产建议开启 `backup.enabled` 与 `backup.preUpgrade.enabled`；`0.1.6→0.1.44` 的 owner 唯一检查、
`0011` 数据修复说明、外部 PG 恢复与失败回滚顺序见 [升级与回滚 runbook](upgrade-rollback.md)。
首次在旧 release 上同时开启两者时，`pre-upgrade` hook 可能因 PVC 尚未创建而 Pending，因此按上面的两步执行。

## 平台镜像自升级（P1-lite）

启用后可在控制台“设置与审计 → 平台升级”只替换 `migrate` 与 `control-plane` 两个 image：

```bash
helm upgrade fast-cicd ./deploy/helm/fast-cicd -n fast-cicd --reuse-values \
  --set selfManagement.lite.enabled=true
  # 可选：--set selfManagement.lite.repository=<registry>/<repo>
```

- 输入必须是 `repo@sha256:<64hex>`，且与当前 `control-plane` 镜像同源；拒绝裸 tag 和跨仓库。
- `selfManagement.lite.repository` 留空时从当前镜像推导；显式配置时必须与当前镜像一致。
- 私有仓库请配置 `imagePullSecrets`，chart 会把它挂到 upgrader SA，Job 也会复制当前 Deployment 的 pull secrets。
- 只换镜像，不改副本/资源/Env/探针/Ingress；结构变更仍用 Helm。
- 失败会自动把两个 image 换回旧值；`kubectl -n fast-cicd logs job/<job-name>` 可看 Job 日志。
- **0.1.4 起可在页面自升级；0.1.3 及更早（尤其私有仓库）必须先 `helm upgrade` 到 0.1.4**，再在页面升级到 0.1.44；0.1.2 及更早没有 `self-upgrade` 子命令，同样必须先用 Helm。
- **Helm 升级会覆盖镜像**：每次 `helm upgrade` 后 image 会回到 chart values，需要在页面重新应用期望 digest。
- 非平台管理员访问 `/api/v1/self/*` 返回 403；授权：

```bash
kubectl -n fast-cicd exec deploy/fast-cicd -c control-plane -- \
  /fast-cicd self-upgrade grant --email admin@example.com
```

## 卸载

```bash
helm uninstall fast-cicd -n fast-cicd
# 内置 PostgreSQL 的 PVC 默认保留；确认不再需要后手动删除
kubectl -n fast-cicd get pvc
kubectl -n fast-cicd delete pvc -l app.kubernetes.io/name=fast-cicd
```

`kubectl delete -k deploy/kustomize` 卸载离线安装；同样需要手动处理 PVC 与 Secret。

## 下一步

- [15 分钟演示](demo.md)
- [K3s 安装说明](install-k3s.md)
- [升级与回滚 runbook](upgrade-rollback.md)
- [部署与回滚](deploy.md)
- [存储卷（有状态应用请先建 PVC）](storage.md)
- [安全模型与最小权限](security.md)
