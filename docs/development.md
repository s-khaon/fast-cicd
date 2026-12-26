# 开发说明

## 环境要求

- Go 1.25+
- PostgreSQL 14+（生产与集成测试）
- 可选：Helm 3.14+、kubectl 1.27+（校验部署清单）
- 不需要 Docker 即可运行、测试与安装平台（构建镜像除外）

## 目录与分层

```
cmd/fast-cicd         控制面进程入口：serve / migrate / version / deploy-check
cmd/runner            M1 Runner 进程入口：领取构建任务、执行 rootless BuildKit
internal/config       环境变量读取与校验
internal/api          HTTP 路由、认证/角色中间件、handler、内置控制台、Runner 内部 API
internal/auth         Argon2id 密码、HMAC 会话令牌
internal/crypto       AES-256-GCM 凭证加解密与指纹
internal/deploy       M3 部署适配层：预检、server-side apply、rollout、Pod 状态/日志、FakeCluster
internal/kube         kubeconfig/SA token 解析、SSAR 权限自检、imagePullSecret
internal/model        数据模型（与 SQL schema 对齐）
internal/runner       快照解压、buildkitd/buildctl 编排、digest 回读、失败分类与脱敏
internal/source       GitHub / 自建 GitLab / SSH 路径只读源码适配器
internal/store        持久化接口
internal/store/postgres  pgx 实现、内嵌迁移与集成测试
deploy/helm           默认安装方式
deploy/kustomize      离线安装清单
examples              演示项目（demo-node/demo-go）与 Helm values 示例
VERSION               发布版本号（Makefile 与发布检查读取）
.goreleaser.yaml      多架构二进制、checksums、SBOM
.github/workflows     ci.yml / release.yml
```

依赖方向：`cmd → api → store/deploy/kube/crypto/auth/source → model`。`store` 只定义接口，不反向依赖 API。
Runner 通过 HTTP 与控制面交互，不共享数据库，也不接收源码凭证。

## 本地数据库

```bash
eval "$(bash scripts/dev-db.sh | tail -2)"
make migrate
```

`scripts/dev-db.sh` 使用本机 `initdb/pg_ctl/createdb` 在 `.devdb/` 初始化实例（端口 55432），不依赖 Docker。
已有 PostgreSQL 时直接设置：

```bash
export FAST_CICD_DATABASE_URL='postgres://user:pass@127.0.0.1:5432/fastcicd?sslmode=disable'
```

## 运行

```bash
export FAST_CICD_MASTER_KEY="$(openssl rand -base64 32)"
export FAST_CICD_SESSION_SECRET="$(openssl rand -hex 32)"
export FAST_CICD_BOOTSTRAP_EMAIL="admin@example.com"
export FAST_CICD_BOOTSTRAP_PASSWORD="local-dev-password"
export FAST_CICD_COOKIE_SECURE="false"
make run
```

打开 `http://127.0.0.1:8080`。`FAST_CICD_COOKIE_SECURE=true`（默认）时，浏览器在 HTTP 下不会保存会话 Cookie。

## 运行 Runner（M1）

控制面需要配置 `FAST_CICD_RUNNER_TOKEN`（≥ 24 字符）。Runner 与本机需要 `buildkitd`、`buildctl`（rootless 版本），例如使用 `moby/buildkit:v0.18.2-rootless` 镜像内的二进制。

```bash
export FAST_CICD_CONTROL_PLANE_URL="http://127.0.0.1:8080"
export FAST_CICD_RUNNER_TOKEN="local-runner-token-at-least-24-chars"
export FAST_CICD_RUNNER_ID="local-runner"
export HTTPS_PROXY="http://proxy.example.com:3128"   # 拉依赖走代理
export NO_PROXY="localhost,127.0.0.1,harbor.example.com"  # 推送 Harbor 不走代理
go run ./cmd/runner
```

Runner 采用 pull 模型：轮询 `/internal/v1/runner/claim`，领取后从 `/internal/v1/builds/{bid}/snapshot` 流式下载 tar，解压到 `FAST_CICD_RUNNER_WORKDIR` 下的临时目录，启动独立 `buildkitd` 并执行 `buildctl build --output type=image,...,push=true`，最后回读 Harbor manifest digest 并上报结果。任务结束会清理工作目录。

调试构建链路时常用：

```bash
# 查看队列中的构建
psql "$FAST_CICD_DATABASE_URL" -c "select id,status,ref,commit_sha,runner_id from build order by created_at desc limit 10;"
# 查看构建日志
psql "$FAST_CICD_DATABASE_URL" -c "select id,line from build_log where build_id='<id>' order by id;"
```

## AppSpec 与 AI 网关（M2）

默认不配置任何 AI 环境变量即可运行：`internal/ai` 会使用确定性 Mock Provider，完全离线。

启用云端 OpenAI 兼容网关：

```bash
export FAST_CICD_AI_ENDPOINT="https://api.example.com/v1"
export FAST_CICD_AI_MODEL="your-model"
export FAST_CICD_AI_API_KEY="******"       # 只从环境/Secret 注入，禁止写入仓库
export FAST_CICD_AI_TIMEOUT="60s"
export FAST_CICD_PLAN_TTL="30m"
```

调试确认链路：

```bash
# 生成 AppSpec（mock 即可）
curl -s -X POST "$BASE/api/v1/spaces/$SID/projects/$PID/specs/generate" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"ai_provider":"mock"}'

# 确认并生成 plan
curl -s -X POST "$BASE/api/v1/specs/$SPEC/confirm" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{}'
```

注意：

- `ai_provider` 支持 `auto|mock|http|none`；`http` 未配置 endpoint 时返回 `AI_NOT_CONFIGURED`。
- 证据、校验结果、plan 都可以直接从 `deployment_spec` / `deploy_plan` 表查看；`app_spec_json` 是唯一权威结构。
- 渲染器 `Render` 不读环境、不读时间，任何非确定性输入都视为缺陷；改动渲染逻辑必须保留双重渲染测试。

## 部署执行（M3）

没有 K3s 时用 dry-run 或假的 `Cluster` 实现开发：

```bash
export FAST_CICD_DEPLOY_DRY_RUN=true   # 不访问集群，部署直接成功
export FAST_CICD_DEPLOY_TIMEOUT=5m     # rollout/readiness 等待上限（30s–15m）
export FAST_CICD_DEPLOY_POLL=2s        # 轮询间隔（500ms–30s）
```

平台镜像自升级（P1-lite）默认关闭；本地 `serve` 没有 in-cluster token 时页面会显示“无 in-cluster 凭据”，这是预期行为，升级 Job 只能在集群内运行：

```bash
export FAST_CICD_SELF_LITE_ENABLED=false
export FAST_CICD_SELF_LITE_NAMESPACE=fast-cicd
export FAST_CICD_SELF_LITE_DEPLOYMENT=fast-cicd
export FAST_CICD_SELF_LITE_TIMEOUT=20m          # 5m–45m；Job activeDeadline = timeout + 5m（30m–60m）
export FAST_CICD_SELF_LITE_REPOSITORY=   # 留空从当前 control-plane 镜像推导；跨仓库会被拒绝
export FAST_CICD_SELF_LITE_READYZ_URL=   # 留空用 http://<deployment>.<ns>.svc/readyz；非 80 端口请显式配置
```

`lite` 包的 fake clientset 测试覆盖成功、迁移失败、ImagePullBackOff、rollout 超时、回滚失败与幂等重跑；`self-upgrade image` 在 Pod 外会以 `NOT_IN_CLUSTER` 明确拒绝。

`internal/deploy` 的 `Cluster` 接口把集群操作收敛到 6 个方法；`FakeCluster` 用于 API 层测试，`KubeCluster` 用 client-go 的 typed client（Deployment/Pod/Ingress/Quota）与 dynamic client（server-side apply）。

调试部署链路：

```bash
# 最近部署
psql "$FAST_CICD_DATABASE_URL" -c "select id,revision,status,error_code,image_digest from deployment order by created_at desc limit 10;"
# 部署事件与 Pod 日志快照
psql "$FAST_CICD_DATABASE_URL" -c "select id,phase,left(message,120) from deployment_event where deployment_id='<id>' order by id;"
```

本地对渲染清单做真实集群验证（默认只预检）：

```bash
fast-cicd deploy-check --kubeconfig "$HOME/.kube/config" --manifest ./rendered.yaml --namespace app-a
```

注意：

- 控制面只使用 target 的 `kube_deploy` 凭证；`FAST_CICD_KUBECONFIG` 仅供 `deploy-check` 使用。
- 自动回滚只对 `CRASH_LOOP_BACKOFF`、`READINESS_TIMEOUT`、`ROLLOUT_TIMEOUT` 生效，新增可回滚类型需同步改 `deploy.AutoRollbackable` 与测试。
- 回滚必须重新渲染并 apply 历史 revision，禁止调用 `kubectl rollout undo`。
- 部署执行是异步 goroutine；API 测试通过 `deployAsync=false` 同步断言。

## 发布（M4）

版本号唯一来源是 `VERSION`；`Makefile`、`Chart.yaml`、`cmd/*/main.go`、`Dockerfile*` 与 kustomize 需要保持一致。

```bash
bash scripts/release-check.sh     # 版本一致性、测试、清单、SPDX、gitleaks、去内部化
make release-check                # 同一入口
make release-snapshot             # goreleaser 快照（需 goreleaser + syft）
```

日常发布以部署在 K3s 的 fast-cicd 服务自构建为主（`scripts/ship.sh`）：

- 平台侧准备：K3s 平台中存在指向 `s-khaon/fast-cicd` 的 `fast-cicd` 项目（源码凭证需 `git_read`，镜像仓库凭证需
  `registry_push` 且对应 CCR）；首次可提供 `FAST_CICD_GITHUB_TOKEN` 由脚本创建源码凭证与项目，或手动创建项目后
  由脚本自动发现（也可用 `FAST_CICD_SOURCE_CREDENTIAL_ID` / `FAST_CICD_REGISTRY_CREDENTIAL_ID` 显式指定）。
- 流程：校验远端 `ref` 与本地 HEAD 一致（平台从远端 Git 构建，不读取本地工作区）-> 登录部署在 K3s 的 fast-cicd
  API -> 触发 `dockerfile_paths: ["Dockerfile", "Dockerfile.runner"]`、`tags: [vX.Y.Z]`、`build_args: {VERSION, COMMIT}`
  构建 -> 轮询至 `SUCCEEDED` -> 校验控制面与 Runner 两个 artifact 的 registry/repository/tag/digest ->
  `helm upgrade --atomic --wait --reuse-values` -> 校验 Helm 状态、Deployment 镜像、`/healthz`、`/readyz` 与
  `/api/v1/version`（version/commit 一致）-> 推送 `vX.Y.Z` tag。
- 构建由 K3s 内 `fast-cicd-runner`（rootless BuildKit + 持久缓存）执行；脚本等待构建完成后再执行 Helm 升级，
  因此不会因替换 Runner Pod 打断本次构建。只推 CCR `linux/amd64` 产物；二进制、SBOM、OCI chart 与多架构镜像
  仍由完整发布兜底。
- 配置：`FAST_CICD_URL`（默认 `https://cicd.petpat.top`）、`FAST_CICD_EMAIL` / `FAST_CICD_PASSWORD`（未提供时从集群
  ConfigMap/Secret 读取 bootstrap 账号）、`FAST_CICD_GITHUB_TOKEN` 等；`--dry-run` 只打印计划，完整参数见
  `bash scripts/ship.sh --help`。
- 快路径要求工作区干净、远端 ref 指向当前 HEAD；同一 `vX.Y.Z` 不复用于不同提交（发布锁 `SHIP_LOCK_DIR`）。
- 自定义 `tags` 需要平台版本包含对应 Build API 能力；首次从旧版本升级时可先手动触发 `release.yml`（或让旧平台用
  默认 tag 构建一次）完成平台升级，之后日常发布即可直接使用 `ship.sh`。

完整发布通过 `.github/workflows/release.yml` 手动 `workflow_dispatch` 兜底（`v*` tag 推送不再自动触发）：

- 输入已存在的 `tag`（必须与 `VERSION` 一致）与 `platforms`（默认 `linux/amd64,linux/arm64`），所有 job 均
  checkout 该 tag。
- goreleaser：linux/darwin/windows × amd64/arm64 二进制、`checksums.txt`、SBOM、draft release。
- buildx：控制面（`Dockerfile`）与 Runner（`Dockerfile.runner`）按 `platforms` 输入构建镜像，
  同时推送到腾讯云 CCR（`IMAGE_REPO` / `RUNNER_IMAGE_REPO`）与公开 GHCR
  （`GHCR_IMAGE_REPO` / `GHCR_RUNNER_IMAGE_REPO`）；两者使用同一个 `vX.Y.Z` tag，Runner 二进制
  版本由 `--build-arg VERSION` 注入并在推送后执行 `fast-cicd-runner version` 断言。发布不再需要以旧版本
  镜像为基底手工追加 Runner 层。
- Helm：`helm package` 后推送 `oci://ghcr.io/s-khaon/charts/fast-cicd`（即
  `oci://ghcr.io/${{ github.repository_owner }}/charts/fast-cicd`），并附加到 release。
- 发布门禁：`release.yml` 的 `verify` job 先执行 gofmt / vet / build / test、gitleaks、helm lint/template、
  `node --check` 与 `scripts/release-check.sh`；`binaries`、`images`、`chart` 等发布 job 全部 `needs: verify`。
- PR / main 校验仍由 `.github/workflows/ci.yml` 负责。

注意事项：

- 首次发布前完成 [release-checklist.md](release-checklist.md) 中的仓库设置（secret scanning、push protection、Advisories、分支保护、DCO）。
- 镜像与 chart 的默认地址是 `ghcr.io/s-khaon/...`（chart values、kustomize、README 与文档一致）；如果组织名不同，
  需同步 chart 默认值、kustomize、README、release footer 与 OCI 路径。
- 发布包必须排除 `bin/`、`dist/`、`.devdb/`、`.uploads/`、日志与任何本地 kubeconfig。
- 演示项目只使用保留域名与文档网段；新增示例同样遵守该规则。

## 迁移

- 迁移文件位于 `internal/store/postgres/migrations/`，按文件名升序执行。
- 每个文件在独立事务内执行，并写入 `schema_migrations(version, checksum)`。
- 已应用文件的 checksum 被修改会直接报错；不要修改历史迁移，新增迁移文件。
- 执行：`make migrate` 或 `fast-cicd migrate`；Helm 通过 initContainer 自动执行。
- 迁移 SQL 使用 `IF NOT EXISTS`，可重复执行；表 `"user"` 含 PostgreSQL 关键字，需保留双引号参与查询。

## 测试

```bash
make test          # 单元测试，不依赖外部服务
make test-integration TEST_DATABASE_URL=...   # 真实 PostgreSQL：迁移、触发器、存储读写
```

测试策略：

- `internal/crypto`：往返、错误 AAD、篡改密文、指纹。
- `internal/auth`：Argon2id 校验、会话签名、过期与篡改。
- `internal/kube`：`httptest` 启动最小 Kubernetes API 假服务，覆盖 SA token、kubeconfig、cluster-admin、缺权限、namespace 不存在、exec 拒绝、TLS 拒绝。
- `internal/api`：假 Store + 真实路由，覆盖跨空间 404、viewer 越权 403、凭证落库为密文、响应不含明文、健康检查、JSON Content-Type 约束；M1 覆盖项目创建校验、构建幂等、Runner claim/snapshot/logs/stage/result、SSE 回放与 `allowed_uses` 拒绝。
- `internal/source`：`httptest` 假 GitHub/GitLab API，覆盖分支、commit、Dockerfile 探测、tar.gz 快照、401 与配置错误；SSH 适配器仅做配置与命令拼接校验，真实 SSH 需目标环境。
- `internal/runner`：tar 安全解压（路径穿越、绝对/越界链接、大小上限）、buildctl 参数、NO_PROXY 合并、失败分类、日志脱敏、registry digest 回读（header/body/401/配额/不可达）。
- `internal/kube`：除权限自检外，M1 使用假 API Server 验证 imagePullSecret 创建、更新与输入校验。
- `internal/store/postgres`：内嵌迁移完整性 + `TEST_DATABASE_URL` 下的真实 schema/存储/append-only 审计测试；M1 覆盖项目、源码连接、构建幂等、claim、日志、artifact、状态迁移；M2 覆盖 deployment_spec 修订、supersede、plan 创建/查询/host 冲突/失效；M3 覆盖 plan 单次占用、revision、部署状态、上一成功 revision 与事件。
- `internal/appspec`：5 类仓库自动填充率、Dockerfile/清单行号证据、6 类语义拦截、危险字段扫描、双重渲染一致、diff、plan hash 与过期。
- `internal/ai`：Mock 确定性与缺口补全、HTTP Provider 请求体不含密钥/kubeconfig、未知字段拒绝、超时与 HTTP 错误映射。
- `internal/deploy`：配额计算与旧占用抵扣、host 冲突、清单检查、rollout 成功/超时/ImagePullBackOff、致命容器原因映射、自动回滚判定、`FakeCluster`。
- `internal/api`（`m3_test.go`）：3 次部署与手动回滚 digest 一致、readiness 失败自动回滚、ImagePullBackOff 提示、配额预检不 apply、过期/已用 plan、dry-run、事件与 SSE 日志。

CI 在 PostgreSQL service 容器上运行 `go test -race ./...`。

## 清单校验

```bash
helm lint deploy/helm/fast-cicd
helm template fast-cicd deploy/helm/fast-cicd -n fast-cicd
kubectl kustomize deploy/kustomize
```

Helm chart 中的 Secret 使用 `lookup` 复用已有值；`helm template` 没有集群上下文时会生成随机值，仅用于渲染校验。

## 约定

- 所有源码、脚本、SQL、YAML 首部带 `SPDX-License-Identifier: Apache-2.0`，`make check-spdx` 校验。
- 提交信息使用 Conventional Commits（`feat:`、`fix:`、`chore:`）。
- 新增 API 必须同时补：错误码、角色要求、handler 测试；涉及凭证时禁止打印 payload。
- 数据库字段变更只允许新增迁移文件，禁止改历史迁移。
- 日志使用 `slog` 结构化输出；只记录资源 ID、路径、状态码，不记录请求体。

## 排查

| 现象 | 排查 |
|---|---|
| `/readyz` 返回 503 | 检查 `FAST_CICD_DATABASE_URL`、PostgreSQL 连通性、迁移是否执行 |
| 启动报主密钥错误 | `FAST_CICD_MASTER_KEY` 必须是 base64 编码的 32 字节 |
| 登录后仍 401 | `FAST_CICD_COOKIE_SECURE=true` 时不能用 HTTP 访问 |
| 权限自检 `API_UNREACHABLE` | API Server 地址、CA、网络策略；SA token 是否过期 |
| `RBAC_DENIED` | 按 `details` 补齐 Role 的资源和 verb |
| `CLUSTER_ADMIN_REJECTED` | 凭证权限过大，按 `docs/security.md` 重新创建 namespace 级 SA |
| 构建一直 `QUEUED` | Runner 是否运行、`FAST_CICD_RUNNER_TOKEN` 是否一致、`runner.mode` 是否为 `disabled` |
| 构建 `PROXY_UNREACHABLE` | Runner 的 `HTTP_PROXY`/`HTTPS_PROXY`、代理是否允许访问镜像源 |
| 推送 `REGISTRY_AUTH` | Harbor robot 账号、项目权限、凭证 `allowed_uses` 是否包含 `registry_push` |
| 推送成功但 `REGISTRY_UNREACHABLE` | Harbor 地址是否被代理拦截（检查 `NO_PROXY`）、证书是否自签（`FAST_CICD_REGISTRY_INSECURE`） |
| 源码 `SOURCE_AUTH_FAILED` / `PATH_NOT_FOUND` | GitHub/GitLab token 权限、repo_ref、SSH 私钥与 known_hosts/host_key |
| `ARCHIVE_TOO_LARGE` | 仓库快照超过 `FAST_CICD_MAX_SNAPSHOT_BYTES` |
| 部署 `NAMESPACE_NOT_FOUND` | target 的 namespace 是否拼写正确、SA 是否在该 namespace |
| 部署 `QUOTA_EXCEEDED` | `deployment.health_result` 的 quota 快照、`kubectl -n <ns> describe quota` |
| 部署 `HOST_CONFLICT` | `kubectl -n <ns> get ingress`，确认 host 是否被其他 Ingress 占用 |
| 部署 `IMAGE_PULL_BACKOFF` | `kubectl -n <ns> get secret fast-cicd-registry`、项目 registry 凭证与镜像 tag |
| 部署 `APPLY_FAILED` | 详情中的 API Server 报错；确认字段被 CRD/webhook 拒绝 |
| 部署长期 `DEPLOYING` | 控制面是否重启（异步任务不恢复）；检查 `FAST_CICD_DEPLOY_TIMEOUT` |
| 回滚 `NO_PREVIOUS_REVISION` | 该 app 没有成功 revision；先修复并成功部署一次 |
