# 部署与回滚（M3）

本文说明 M3 的部署执行链路：预检、server-side apply、rollout/readiness、Pod 状态与日志、revision 记录、自动/手动回滚，以及没有真实 Kubernetes 集群时的 dry-run 与本地验证方式。

## 状态机

```
QUEUED → DEPLOYING → SUCCEEDED
                    ↘ FAILED → （可自动回滚）→ ROLLED_BACK
```

- 每次部署都会写入新的 `revision`（同一 target + namespace + app 递增）。
- 回滚本身也是一次新部署：`revision + 1`，`rollback_of` 指向被回滚的 deployment。
- `FAILED` 保留原始错误码与详情；只有自动回滚成功才把原部署改为 `ROLLED_BACK`，原始渲染清单始终可从 `GET /deployments/{did}/manifest` 读取。

## 执行顺序

1. **校验 plan**：未过期、未使用、未失效，`app_spec_hash` 与 spec 一致，target 仍绑定在该项目上。
2. **原子占用 plan**：`UseDeployPlan` 单次成功，避免并发重复部署。
3. **创建 deployment 记录**：写入 revision、digest、app_spec 与 plan 的渲染清单。
4. **预检**（见下节）。
5. **确保 imagePullSecret**：项目绑定了 Harbor 凭证时，在目标 namespace 维护 `fast-cicd-registry`（`kubernetes.io/dockerconfigjson`）。
6. **server-side apply**：dynamic client 按文档拆分 Deployment/Service/Ingress，逐个 `ApplyPatchType`，`FieldManager=fast-cicd`、`Force=true`。不调用 `kubectl` 二进制。
7. **等待 rollout**：轮询 Deployment 条件与 Pod 状态，直到可用副本达到期望、`ProgressDeadlineExceeded`、出现致命容器等待原因或超时。
8. **收尾**：成功时记录 access URL（`https://<ingress host><path>`）并采集 Pod 日志；失败时记录稳定错误码与可操作详情。

部署默认异步执行（HTTP 202 返回 deployment，前端轮询详情）。`GET /deployments/{did}/logs` 以 SSE 回放事件与 Pod 日志快照。

## 数据任务（独立于部署状态机）

数据任务与工作负载发布解耦，不占用部署 plan、revision 或部署并发锁：`POST /api/v1/spaces/{sid}/projects/{pid}/data-tasks/{tid}/run` 在任务环境对应的 target namespace 创建一次性 Job `fc-data-<runID前12位>`，镜像留空时使用项目最近一次成功构建产物，`secret_name` 以 envFrom 引用已有 Secret，超时由任务配置决定；执行完成后记录 `SUCCEEDED`/`FAILED`/`TIMED_OUT` 与日志。对成功的正向执行可调用 `runs/{rid}/rollback` 使用任务 `rollback_command` 回滚，沿用来源执行的镜像、环境与 namespace。target 的 Role 需在部署权限之外额外授予 `batch/jobs` 的 `create/get/delete` 与 `pods` 的 `list`、`pods/log` 的 `get`。

## 预检规则

| 检查 | 行为 | 失败错误码 |
|---|---|---|
| namespace 存在 | 读取 namespace；不存在或不可见即中止 | `NAMESPACE_NOT_FOUND` |
| 凭证权限 | 复用 `internal/kube` 的 SSAR 自检，确认 deployments/services/ingresses/secrets 等所需 verb | `RBAC_DENIED` |
| 引用的 PVC | AppSpec `volumes` 引用的 PVC 必须存在且 `Bound`；只 `get`，不创建/删除 | `PVC_NOT_FOUND` / `PVC_NOT_BOUND` |
| ResourceQuota | 读取 namespace 内全部 ResourceQuota 的 `status.hard/used`，按 `replicas × (requests/limits)` 计算新增占用，并抵扣同名 Deployment 的旧占用 | `QUOTA_EXCEEDED` |
| Ingress host 冲突 | 列出 namespace 内 Ingress，host 被其他 Ingress 占用即中止；同名 Ingress 视为自身更新 | `HOST_CONFLICT` |
| Deployment selector 不可变 | 读取同名 Deployment；已存在且 `spec.selector.matchLabels` 与当前 AppSpec 生成的稳定 selector 不一致时中止 | `SELECTOR_IMMUTABLE` |
| 镜像仓库可达 | 以项目 registry 凭证请求 `https://<registry>/v2/`（5s 超时） | `REGISTRY_UNREACHABLE` / `REGISTRY_AUTH` |
| imagePullSecret | apply 前创建/更新 `fast-cicd-registry` | `IMAGE_PULL_SECRET_FAILED` |

预检失败发生在 apply 之前，因此不会产生半部署（不会出现只更新了部分资源的中间状态）。

## Plan 前置冲突提示

`confirmSpec` 生成 DeployPlan 时会同时做只读检查，并在响应 `plan_warnings` 中返回不阻断 plan 的冲突提示（CLI `deploy plan` 打印为 `plan_warning: <code> <message>`，控制台部署向导同样展示）：

- `HOST_CONFLICT`：namespace 内其他 Ingress 已占用目标 host；
- `SELECTOR_IMMUTABLE`：同名 Deployment 已存在但 selector 与当前 AppSpec 不一致（Kubernetes 不允许原地修改，apply 预检也会以 `SELECTOR_IMMUTABLE` 中止，需要先删除旧 Deployment 再重建）；
- `SERVICE_SELECTOR_MISMATCH`：同名 Service 已存在但 selector 未指向当前 AppSpec 的 Pod 标签，apply 后会被更新，但滚动期间可能出现短暂流量不匹配，建议确认或先删除旧 Service。

## 失败分类

| 错误码 | 触发时机 | 常见处理 |
|---|---|---|
| `PREFLIGHT_FAILED` | 预检内部错误（如读取 quota 失败） | 查看详情，检查 API Server 与权限 |
| `QUOTA_EXCEEDED` | 配额不足 | 降低 replicas/资源或扩容配额 |
| `HOST_CONFLICT` | Ingress host 被占用 | 修改 ingress.host 或清理冲突 Ingress |
| `SELECTOR_IMMUTABLE` | 同名 Deployment selector 与当前 AppSpec 不一致 | 确认旧 Deployment 可删除后删除并由本次部署重建 |
| `NAMESPACE_NOT_FOUND` | namespace 不存在/不可见 | 确认 target 的 namespace 与凭证 |
| `RBAC_DENIED` | 缺少 verb | 按 `docs/security.md` 补齐 Role |
| `REGISTRY_UNREACHABLE` / `REGISTRY_AUTH` | 仓库不可达/凭证错误 | 检查 Harbor 地址、网络与 robot 账号 |
| `IMAGE_PULL_SECRET_FAILED` | 写 Secret 失败 | 检查 secrets 写权限与凭证内容 |
| `APPLY_FAILED` | server-side apply 被拒绝 | 查看 details 中的 API Server 报错 |
| `IMAGE_PULL_BACKOFF` | Pod `ImagePullBackOff`/`ErrImagePull` | 检查 `fast-cicd-registry` Secret、镜像地址与仓库权限 |
| `CRASH_LOOP_BACKOFF` | 容器反复崩溃 | 查看 Pod 日志与配置；允许自动回滚 |
| `CREATE_CONTAINER_ERROR` | `CreateContainerConfigError` | 检查引用的 ConfigMap/Secret 是否存在 |
| `READINESS_TIMEOUT` | readiness 在超时内未通过 | 检查探针路径/端口；允许自动回滚 |
| `ROLLOUT_TIMEOUT` | 超时未完成 rollout | 检查调度、资源与镜像；允许自动回滚 |
| `NO_PREVIOUS_REVISION` | 没有可回滚的上一成功 revision | 手动修复后重新部署 |
| `PVC_NOT_FOUND` | 引用的 PVC 不存在 | 先 `kubectl apply` PVC，确认与 target 同 namespace |
| `PVC_NOT_BOUND` | PVC 未绑定 PV | `kubectl get pvc` 查看 StorageClass/容量，`Bound` 后重试 |

存储卷支持引用已有 PVC 或受限 hostPath（宿主机目录），平台不创建、不扩容、不删除 PVC，也不管理宿主机目录或做备份；写法、校验与注意事项见 [storage.md](storage.md)。

自动回滚仅覆盖 `CRASH_LOOP_BACKOFF`、`READINESS_TIMEOUT`、`ROLLOUT_TIMEOUT`；其余失败保持 `FAILED`，由用户决定手动回滚或修复后重试。

## 故障诊断

`GET /api/v1/deployments/{did}/diagnostics` 面向单个部署汇总故障定位信息，返回总体结论 `overall`（`HEALTHY`/`WARNING`/`CRITICAL`/`UNKNOWN`）、摘要 `summary`、实时工作负载快照 `live`、诊断项 `findings` 与问题 Pod 日志 `logs`。

- 诊断项包含稳定 `code`、严重级别（`CRITICAL`/`WARNING`/`INFO`）、标题、详情、证据与可操作建议；覆盖部署记录错误码，以及镜像拉取失败、容器崩溃循环、容器配置错误、OOMKilled、Pod Pending/Failed、副本未就绪、调度失败、存储卷挂载失败、健康检查失败、驱逐等实时状态与 `Warning` 事件。
- 只对未就绪、重启或容器异常的最多 2 个 Pod、每 Pod 最多 2 个容器采集最近 100 行日志；容器有重启时优先读取上一次实例日志，失败或为空回退当前实例。单条日志最多 8KiB，采集失败记录在日志项的 `error` 中，不影响诊断返回。
- 接口只读，需要 `deployment.read` 权限；实时查询与日志采集共用 12 秒超时，单次诊断只访问目标集群，不写入集群或数据库。`dry-run` 模式不访问集群，仅返回部署记录错误与提示。
- 部署详情页「故障诊断」卡片可手动生成/重新诊断；部署记录为 `FAILED` 时进入详情页会自动生成一次。诊断次数按总体结论计入 `fast_cicd_deployment_diagnostics_total{overall}`（进程内计数）。

## 回滚语义

- **自动回滚**：读取上一成功 revision 的 `deployment_spec.app_spec_json`，把 `image.digest` 替换为该 revision 的历史 digest，重新走 `appspec.Render` 生成清单，创建新的 DeployPlan/Deployment 并执行；成功后原部署置为 `ROLLED_BACK`。
- **手动回滚**：`POST /api/v1/deployments/{did}/rollback`
  - `{"apply": false}`：只返回新的回滚 plan（含清单与 diff）、`previous_revision`、`previous_digest`，供确认。
  - `{"apply": true}`：占用该 plan 并立即执行，返回新 deployment。
- 回滚**不重新构建镜像**、不修改历史 spec，也不依赖 `kubectl rollout undo`；历史 revision 的 digest 是唯一镜像来源。
- 回滚同样经过完整预检；若期间配额、PVC 或 host 发生变化，回滚可能以预检错误中止。
- 回滚只替换工作负载，**不处理 PVC 数据**；数据备份与恢复需要自行负责。

## dry-run 与没有集群的环境

```bash
# 控制面 dry-run：不访问集群，部署直接 SUCCEEDED，health 中带 dry_run=true
helm upgrade fast-cicd deploy/helm/fast-cicd --reuse-values \
  --set config.deployDryRun=true
```

dry-run 适合演示 UI、revision 与回滚状态机，但不会写入任何集群资源。

## KUBECONFIG 与 deploy-check

控制面部署使用 target 中登记并加密的 `kube_deploy` 凭证，不读取全局 kubeconfig。需要在本机对**渲染清单**做验证时使用 CLI：

```bash
# 默认只做预检，不 apply
fast-cicd deploy-check \
  --kubeconfig "$HOME/.kube/config" \
  --manifest ./rendered.yaml \
  --namespace app-a

# 预检后 server-side apply 并等待 rollout
fast-cicd deploy-check \
  --kubeconfig "$HOME/.kube/config" \
  --manifest ./rendered.yaml \
  --namespace app-a \
  --apply --timeout 5m
```

- `--kubeconfig` 未传时读取 `FAST_CICD_KUBECONFIG`；仍未配置则使用 client-go 默认规则。
- 清单从 `GET /api/v1/deployments/{did}/manifest` 或 `GET /api/v1/plans/{plan_hash}/manifest` 获取。
- CLI 只读取 kubeconfig 文件（≤1MiB），不写入数据库、不打印内容；代码与文档中不保存任何真实 kubeconfig 或密钥。
- 输出为 JSON：`dry_run`、`preflight`、`app`、`namespace`，`--apply` 时附加 `rollout`。

## 真实 Kubernetes 验证清单（待用户提供 kubeconfig）

1. 在目标 namespace 创建 namespace 级 SA/Role（示例见 `docs/security.md`），登记为 target 并通过权限自检。
2. 构建并推送镜像，生成 AppSpec、确认得到 DeployPlan，点击部署。
3. 预期：`SUCCEEDED`，详情出现 Pod 与 `https://<host><path>` 访问地址；`kubectl -n <ns> get deploy,svc,ingress` 与渲染清单一致。
4. 连续部署 3 次，确认 revision 为 1/2/3；对 revision 3 手动回滚，确认新 revision 的 `image_digest` 等于 revision 2 的 digest，且没有新的构建记录。
5. 把镜像改为不存在的 tag 再部署，预期 `IMAGE_PULL_BACKOFF` 并提示检查 imagePullSecret。
6. 删除镜像中的启动入口或让探针必然失败，预期 `CRASH_LOOP_BACKOFF`/`READINESS_TIMEOUT`，自动回滚成功且原部署为 `ROLLED_BACK`。
7. 把 ResourceQuota 调到无法容纳新副本，预期 `QUOTA_EXCEEDED`，并确认集群内没有产生新的 ReplicaSet 变更。
8. 用仅对 namespace A 有权限的凭证部署到 namespace B，预期 `RBAC_DENIED` 或 `NAMESPACE_NOT_FOUND`。

## 测试覆盖

| 层 | 覆盖 |
|---|---|
| `internal/deploy` | 配额计算与旧占用抵扣、host 冲突、清单检查、PVC 读取与预检失败、rollout 成功/超时、Pod 致命原因映射、`AutoRollbackable`、`FakeCluster` |
| `internal/appspec` | 存储卷 schema/语义校验、渲染排序与确定性、旧 AppSpec 字节级回归、plan hash 覆盖 |
| `internal/api`（`m3_test.go`） | 3 次部署 + 手动回滚 digest 一致、readiness 失败自动回滚、ImagePullBackOff 提示、配额预检不 apply、过期/已用 plan、dry-run、事件与 SSE 日志 |
| `internal/store/postgres` | `UseDeployPlan` 单次占用、`NextRevision`、状态更新、部署列表、上一成功 revision、部署事件 |
| `internal/config` | `FAST_CICD_DEPLOY_TIMEOUT/POLL/DRY_RUN` 合法性与边界 |

真实 API Server、Ingress Controller 与资源配额的组合行为无法在沙箱内验证，按上节在目标集群执行。
