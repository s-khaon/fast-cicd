# 15 分钟演示

目标：从零完成「安装平台 → 接入 demo → 构建 → AI 补全 AppSpec → 确认 → 部署 → 回滚」，并看到 Ingress 地址。

> 演示只使用保留域名 `example.com`。请把 `demo-node.example.com` 解析到你的 Ingress 地址，或先用 `kubectl -n <ns> port-forward` 验证。

## 0. 准备（约 3 分钟）

- 已有 K3s ≥ v1.27，`kubectl` / `helm` 可用，IngressClass 为 `traefik`
- 一个可达的 Harbor（或兼容 OCI Distribution 的仓库）与 robot 账号
- 本仓库的演示项目 `examples/demo-node` 已推送到你的 GitHub / GitLab 仓库（也可以使用 SSH 路径来源）

```bash
# 安装前置检查：只检查，不安装
HARBOR_URL=https://harbor.example.com bash scripts/install-check.sh
```

## 1. 安装平台（约 3 分钟）

镜像发布后（推荐）：

```bash
helm install fast-cicd oci://ghcr.io/s-khaon/charts/fast-cicd \
  --version 0.1.12 -n fast-cicd --create-namespace \
  --set ingress.host=fast-cicd.example.com
```

从源码安装（当前仓库未发布公共镜像时）：

```bash
# 构建并推送控制面与 Runner 镜像（仅构建镜像需要 Docker/BuildKit）
docker build -t registry.example.com/fast-cicd/fast-cicd:v0.1.12 .
docker build -f Dockerfile.runner -t registry.example.com/fast-cicd/fast-cicd-runner:v0.1.12 .
docker push registry.example.com/fast-cicd/fast-cicd:v0.1.12
docker push registry.example.com/fast-cicd/fast-cicd-runner:v0.1.12

helm install fast-cicd ./deploy/helm/fast-cicd -n fast-cicd --create-namespace \
  -f examples/helm/values-quickstart.yaml \
  --set ingress.host=fast-cicd.example.com
```

打开 `http://fast-cicd.example.com`（或 `kubectl -n fast-cicd port-forward svc/fast-cicd 8080:80`），用
`admin@example.com` 与下面的初始密码登录：

```bash
kubectl -n fast-cicd get secret fast-cicd-app \
  -o jsonpath='{.data.bootstrap-password}' | base64 -d; echo
```

## 2. 接入与构建（约 4 分钟）

1. 「凭证」新建 `registry` 凭证：主机名只填 `harbor.example.com`（不要带仓库路径），填入 robot 账号。
2. 如使用私有 Git 仓库，再建 `git` 或 `gitlab` 凭证。
3. 「新建项目」：
   - 来源选择你的 GitHub / GitLab 仓库（指向刚推送的 `demo-node`）
   - Dockerfile 路径填 `Dockerfile`
   - 镜像仓库与项目填 `harbor.example.com/demo/node`
4. 选择项目点击「构建」，观察 SSE 日志直到 `SUCCEEDED`，记录 digest。

预期：约 30–90 秒完成（`node:20-alpine` 只拉一次，之后走缓存/镜像源）。

## 3. AI 补全与确认（约 3 分钟）

1. 在「AppSpec 与确认闸门」选择项目与成功构建，点击「生成 AppSpec」。
2. 检查证据与缺口（与 `examples/demo-node/k8s/deployment.yaml` 对应）：

| 字段 | 演示中应看到 |
|---|---|
| 端口 | 来自 Dockerfile `EXPOSE 3000`，与清单一致 |
| 镜像 | 必须是刚构建的 digest，`demo-node:latest` 只作为线索 |
| env | `APP_VERSION`、`GREETING` 来自 `.env.example`，标记为建议值 |
| resources | 由基线建议补全，低置信度字段需要确认 |
| 探针 | 根据端口建议 HTTP `/healthz` |
| Ingress host | 来自清单中的 `demo-node.example.com` |

3. 修改任意字段（例：replicas 改为 2），点击「保存修改」，再「确认并生成 DeployPlan」；查看清单与 diff。

## 4. 部署（约 3 分钟）

1. 在「部署与回滚」点击「部署当前 DeployPlan」。
2. 观察状态 `QUEUED → DEPLOYING → SUCCEEDED`、Pod 表格与事件日志。
3. 拿到访问地址 `https://demo-node.example.com/`，或：

```bash
kubectl -n demo get deploy,svc,ingress
kubectl -n demo port-forward svc/demo-node 3000:80
curl -s http://127.0.0.1:3000/healthz
```

## 5. 回滚（约 2 分钟）

1. 修改 `examples/demo-node/.env.example` 的 `APP_VERSION`（如 `0.1.12`）并推送，重新构建、生成并确认新的 AppSpec。
2. 再部署一次，得到 revision 2。
3. 在部署详情点击「回滚到上一成功 revision」，确认回滚。
4. 预期：新增 revision 3，`image_digest` 等于 revision 1 的 digest，且**没有新的构建记录**；Pod 恢复上一版本。

## 演示检查点

- [ ] 登录后能看到空间与项目
- [ ] 构建日志实时滚动并成功
- [ ] AppSpec 的端口、env、镜像 digest 与证据一致
- [ ] 部署成功并显示 Ingress 地址
- [ ] 回滚后 digest 与上一 revision 一致

## 常见问题

| 现象 | 处理 |
|---|---|
| 构建一直 `QUEUED` | 检查 Runner 是否运行、`FAST_CICD_RUNNER_TOKEN` 是否一致 |
| 推送 `REGISTRY_AUTH` | Harbor robot 权限与 `registry_push` 用途 |
| 部署 `NAMESPACE_NOT_FOUND` | target 的 namespace 是否存在、SA 是否在该 namespace |
| 部署 `IMAGE_PULL_BACKOFF` | 检查 `fast-cicd-registry` Secret 与 Harbor 凭证 |
| 没有 Ingress 地址 | 检查 IngressClass 与 DNS；可先用 port-forward |

演示用的域名、仓库地址与凭据必须替换为你自己的环境；不要提交真实凭据。
