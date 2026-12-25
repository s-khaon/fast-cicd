# 运维基线：指标、告警、多副本与租约

本文覆盖控制面 Prometheus 指标、基础告警、多副本边界、Runner 探针、构建/部署租约回收，以及两套代理配置的区别。

> 验证范围：Go 测试、真实本地 PostgreSQL 集成测试、`helm lint/template`、`kubectl kustomize` 已执行；**真实 K3s、Prometheus Operator/Alertmanager、外部 HTTP 代理未在本仓库 CI 中验证**，上线前需在目标环境做一次抓取、告警与代理连通性演练。

## 1. Prometheus 指标

控制面在 HTTP 端口（默认 8080）暴露 `GET /metrics`，文本格式，无第三方框架依赖。Helm 会额外在 Service 上暴露 `metrics` 端口（默认 9090，targetPort 指向 HTTP）。

| 指标 | 类型 | 说明 |
| --- | --- | --- |
| `fast_cicd_build_queue_depth` | gauge | 当前 `QUEUED` 构建数 |
| `fast_cicd_builds{status}` | gauge | `QUEUED/BUILDING/PUSHING` 当前数量 |
| `fast_cicd_build_results_total{status}` | counter | `SUCCEEDED/FAILED/TIMEOUT` 累计数量（数据库聚合） |
| `fast_cicd_build_failures_total{error_code}` | counter | 最近 24 小时构建失败数（按稳定错误码） |
| `fast_cicd_deployments{status}` | gauge | `QUEUED/DEPLOYING` 当前数量 |
| `fast_cicd_deployment_results_total{status}` | counter | `SUCCEEDED/FAILED/ROLLED_BACK` 累计数量 |
| `fast_cicd_deployment_failures_total{error_code}` | counter | 最近 24 小时部署失败数（按错误码） |
| `fast_cicd_deployment_diagnostics_total{overall}` | counter | 故障诊断次数（按总体结论 `CRITICAL/WARNING/HEALTHY/UNKNOWN/OTHER`，进程内计数） |
| `fast_cicd_db_up` | gauge | PostgreSQL 可用性（1/0） |
| `fast_cicd_http_requests_total{route,method,status}` | counter | HTTP 请求数 |
| `fast_cicd_http_request_duration_seconds{route,method,status,le}` | histogram | HTTP 延迟 |

基数与脱敏约束：

- `route` 只使用 chi 路由模板（如 `/api/v1/spaces/{sid}/credentials`），未知路径统一为 `unmatched`；**不会**把项目 ID、邀请 token、邮箱写进标签。
- 错误码只允许 `[A-Z0-9_-]`，历史脏数据统一归入 `OTHER`。
- 业务计数从数据库聚合，多副本可直接 `sum`；HTTP 指标与 `fast_cicd_deployment_diagnostics_total` 是每副本进程内计数，多副本请按 `sum by (...)` 聚合。
- `/metrics` 不排除在安全响应头之外，但不经过登录鉴权；请只通过集群内 Service/NetworkPolicy 暴露给 Prometheus，不要直接暴露到公网。

### Helm 开关

```yaml
metrics:
  enabled: true
  port: 9090
  annotations: {}          # 例如 prometheus.io/scrape: "true"
  serviceMonitor:
    enabled: false          # 集群已安装 Prometheus Operator CRD 时才启用
    interval: 30s
    scrapeTimeout: 10s
    additionalLabels: {}
```

不启用 ServiceMonitor 时，可用注解抓取或静态配置：

```yaml
prometheus.io/scrape: "true"
prometheus.io/port: "8080"
prometheus.io/path: "/metrics"
```

### 3 条基础告警示例

```yaml
groups:
  - name: fast-cicd-baseline
    rules:
      - alert: FastCICDBuildFailureRateHigh
        expr: |
          sum(rate(fast_cicd_build_results_total{status="FAILED"}[15m]))
          /
          clamp_min(sum(rate(fast_cicd_build_results_total[15m])), 0.001)
          > 0.2
        for: 10m
        labels:
          severity: warning
        annotations:
          summary: "构建失败率超过 20%"
          description: "检查 Runner 日志、镜像仓库/代理连通性，以及 fast_cicd_build_failures_total 的错误码分布。"

      - alert: FastCICDDeploymentFailed
        expr: |
          sum(increase(fast_cicd_deployment_results_total{status="FAILED"}[10m])) > 0
        for: 0m
        labels:
          severity: critical
        annotations:
          summary: "最近 10 分钟出现部署失败"
          description: "查看 fast_cicd_deployment_failures_total 与部署事件；DEPLOY_INTERRUPTED 表示执行实例失联，可直接重试。"

      - alert: FastCICDBuildQueueBacklog
        expr: |
          sum(fast_cicd_build_queue_depth) > 5
        for: 10m
        labels:
          severity: warning
        annotations:
          summary: "构建队列积压"
          description: "队列持续大于 5 个，检查 Runner 副本数、readiness 与 fast_cicd_builds{status=\"BUILDING\"}。"
```

可选补充：`fast_cicd_db_up == 0` 持续 2 分钟应直接告警。

## 2. 多副本（HA）

生产建议 `replicaCount: 2`。Chart 在副本数大于 1 时自动渲染：

- `PodDisruptionBudget`：`minAvailable: 1`（`podDisruptionBudget.enabled=false` 可关闭；单副本不渲染，避免节点 drain 永久阻塞）。
- 软反亲和：优先分散到不同节点（`preferredDuringSchedulingIgnoredDuringExecution`），不阻塞调度。
- `topologySpreadConstraints`：hostname 维度 `maxSkew: 1`、`whenUnsatisfiable: ScheduleAnyway`，可用 `topologySpreadConstraints` 显式覆盖。

各组件边界：

| 能力 | 多副本行为 |
| --- | --- |
| 会话 | 签名 Cookie 无状态，任意副本可处理；不需要粘性会话。修改 `FAST_CICD_SESSION_SECRET` 会使全部会话失效。 |
| 登录/凭证测试/邀请限流 | PostgreSQL `rate_limit_bucket` / `login_attempt` 共享计数与锁定，跨副本阈值一致；进程内固定窗口为第一层快速拦截。数据库错误时退回本地计数；控制面每小时清理 48h 前状态。迁移 `0029_shared_rate_limit.sql`。 |
| SSE 构建日志/部署日志 | 每次连接从数据库回放，不依赖本副本内存；断开后可用 `Last-Event-ID` 重连，不需要粘性。Ingress 读超时应大于 SSE 心跳间隔。 |
| 自升级 reconciler | 使用 `coordination.k8s.io/v1 Lease`（`<release>-self-upgrade`）选主，只有 leader 轮询升级 Job；非 leader 每 5 秒尝试续约/接管。需要 RBAC 对 Lease 的 get/create/update。 |
| Bootstrap | 管理员按邮箱幂等；个人空间使用固定 slug + `0012` 的 `space_one_personal_per_owner` 唯一索引，多副本同时启动只会创建一个。 |
| 部署执行 | 每个部署由接收请求的副本执行并持有 2 分钟数据库租约（30 秒续约）；进程崩溃后租约过期，任一存活副本的 reconciliation 会标记 `DEPLOY_INTERRUPTED`。**不会自动续跑**，需用户重新部署。 |
| 构建执行 | Runner 拉取任务，租约默认 10 分钟、每 10 秒心跳；Runner 崩溃后任务可被重新领取。 |
| 审批过期扫描 | 每分钟扫描 `PENDING AND expires_at <= now()`，单条条件 UPDATE 原子转为 `EXPIRED`；同时用 `FOR UPDATE SKIP LOCKED` + `expiry_reminded_at` 领取即将过期的请求发一次 `approval.reminded` 提醒；多副本不会重复处理。 |

滚动升级注意：

- 控制面启动时会立即执行一次残留 `DEPLOYING` 回收，之后每分钟一次。升级前已在执行的旧版本部署没有租约，`0012` 会回填 2 分钟宽限，之后被收敛为失败。
- 升级前请确认没有正在进行的关键部署，或在维护窗口执行。

## 3. Runner 探针与租约回收

Runner 自带轻量探针端口（默认 `:8081`，`FAST_CICD_RUNNER_HEALTH_ADDR` 可改）：

- `GET /healthz`：liveness，只要进程能响应就 200，避免长构建被误杀。
- `GET /readyz`：readiness，启动完成为 200；**超过 2 分钟没有成功接触控制面**转为 503，提示网络/控制面异常。
- Helm/kustomize 已配置对应 liveness/readiness。readiness 不会阻止 Runner 主动 claim（拉模型），但能让异常 Pod 在 Service/监控中可见，便于告警与重启。

构建租约与回收：

- `ClaimBuild` 领取 `QUEUED`，或重新领取 `lease_expires_at < now()` 的 `BUILDING/PUSHING`。
- `claim_count` 记录领取次数；连续过期达到 3 次后收敛为 `FAILED`，`error_code=BUILD_LEASE_EXPIRED`，避免毒化任务无限重领。
- 控制面后台每 30 秒（启动时立即执行一次）调用 `RecoverExpiredBuilds`：已取消或重试耗尽的过期构建收敛为 `FAILED`（`CANCELED`/`BUILD_LEASE_EXPIRED`），其余过期构建放回 `QUEUED` 等待重新领取，避免没有 Runner 领取时构建长期停留在 `BUILDING`。
- 心跳返回 `cancel_requested=true` 时 Runner 取消当前构建；构建结果携带 `runner_id`，租约丢失或构建已回到 `QUEUED` 时旧 Runner 结果返回 409 `BUILD_LEASE_LOST`，不会覆盖新执行。
- 项目级并发限制：`project.max_concurrent_builds`（0-20，0 表示不限制，默认 0）。`ClaimBuild` 会跳过已达到并发上限的项目，其排队构建保持 `QUEUED`，释放活动构建后由后续 claim 按 `created_at` 顺序领取；活动构建按未过期的 `BUILDING/PUSHING` 计数。控制台「项目 → 设置 → 构建并发上限」与构建历史标题会展示该配置。

Runner 注册与排空：

- Runner 每次 `claim` 轮询与构建 `heartbeat`/结果上报都会刷新 `runner.last_seen_at`，首次上报自动注册并记录版本与主机名；`GET /api/v1/spaces/{sid}/runners` 返回在线状态（30 秒内有心跳为 `ONLINE`，否则 `OFFLINE`）与当前构建。
- `PATCH /api/v1/spaces/{sid}/runners/{rid}` 设置 `draining=true/false`（需要 `runner.manage`）；排空后该 Runner 的 `claim` 直接返回 204、不再领取新任务，正在执行的构建继续心跳并完成，审计写 `runner.drain` / `runner.undrain`。控制台「设置与审计 → 执行器」提供同能力展示与操作。
- 排空状态保存在数据库，多副本共享。Runner 认证同时支持部署级共享 Token 与平台管理员签发的单 Runner 独立 Token：控制台「设置与审计 → 执行器」可按 Runner ID 签发/轮换/吊销，明文只显示一次、数据库只存哈希与前缀；轮换或吊销后旧 Token 立即失效（下次轮询/心跳返回 401），签发/轮换/吊销写审计。独立 Token 绑定 Runner ID，`runner_id` 伪造返回 `RUNNER_IDENTITY_MISMATCH`。Helm 内置 Runner 默认继续使用共享 Token；如需单 Runner Token，可设置 `runner.id` 与 `runner.tokenSecretName` / `runner.tokenSecretKey` 引用外部 Secret。

部署租约：

- 部署开始即写入 `owner_id` 与 2 分钟租约，每 30 秒续约。
- 租约丢失时执行上下文被取消，避免与回收后的重试同时写集群。
- 回收后的部署错误码为 `DEPLOY_INTERRUPTED`，可通过正常部署流程重试。

## 4. 控制面出网代理 vs 构建代理

两套代理互不影响：

| | 控制面出网代理 | Runner 构建/拉取代理 |
| --- | --- | --- |
| 配置 | Helm `proxy.httpProxy/httpsProxy/noProxy` | Helm `runner.env.httpProxy/httpsProxy/noProxy` |
| 生效进程 | 控制面 | Runner / buildkitd |
| 覆盖流量 | GitHub、GitLab、AI、SMTP | 拉基础镜像、构建依赖、推送 Harbor |
| 注入方式 | ConfigMap 的 `HTTP_PROXY/HTTPS_PROXY/NO_PROXY`（仅控制面容器） | Runner Deployment 环境变量 |

`proxy.noProxy` 留空时默认：

```text
localhost,127.0.0.1,.svc,.cluster.local,kubernetes.default.svc,<release>,<release>-postgres
```

请按实际环境追加镜像仓库、外部 PostgreSQL、自建 GitLab 等内部地址；集群内 `.svc`/`.cluster.local` 的 Service（含集群内 registry）已被默认覆盖，集群外自建 registry 需显式追加。代理 URL 会进入 Helm 渲染的 ConfigMap，如含凭证请限制 ConfigMap 读权限或用同名 Secret 环境变量覆盖；平台不会把代理凭证写入日志、镜像层或 `/metrics`。`NO_PROXY` 命中时走直连，仍会经过源码出站白名单校验。

> 启用代理后，目标域名的最终解析由代理完成，netguard 的防 DNS rebinding 直连校验不再覆盖该段链路；请在代理侧限制可达目的地址，或把私网 GitLab/SSH 放入 `NO_PROXY` 走直连。

SMTP 使用 HTTP CONNECT 隧道（`HTTPS_PROXY` 优先，`NO_PROXY` 命中时直连）；不支持 SOCKS 代理。

## 5. 数据任务 Job 运维

- 每次数据任务执行会在目标 namespace 创建名为 `fc-data-<runID前12位>` 的一次性 Job（Pod 容器名 `task`，`/bin/sh -c <command>`），禁止重试；超时由 `activeDeadlineSeconds` 与 API 侧执行上下文共同约束，进入终态或超时后控制面删除 Job 并级联清理 Pod。
- 执行记录保存在 `data_task_run`，失败/超时错误码包括 `JOB_FAILED`、`JOB_TIMEOUT`、`JOB_CREATE_FAILED`、`RBAC_DENIED`；日志采集最多保留 64 KiB，可在控制台「数据任务」页查看。
- 同一数据任务同时只允许一个 `QUEUED`/`RUNNING` 执行（数据库部分唯一索引兜底），重复执行或删除进行中的任务返回 `409 DATA_TASK_IN_PROGRESS`。
- 若执行记录为 `RBAC_DENIED`，请在 target 对应 SA 的 Role 中补充 `batch/jobs` 的 `create/get/delete` 以及 `pods` 的 `list`、`pods/log` 的 `get`；其余权限要求与部署链路相同。
- 清理残留手动创建的 Job 时可执行 `kubectl -n <namespace> delete job -l app.kubernetes.io/managed-by=fast-cicd`，注意确认没有正在执行的数据任务。

## 6. 构建时源码 netguard

源码地址的所有控制面访问（项目创建校验、凭证测试、分支读取、构建快照）统一经过 `internal/netguard`：

- 默认只允许公网 HTTPS 443；私网、HTTP、非默认端口必须命中 `security.allowed_outbound_hosts`。
- 环回、链路本地、云元数据地址始终拒绝，白名单也不能放行。
- 建连时重新解析并校验，使用已校验 IP 直连，防 DNS rebinding；不跟随重定向。
- GitLab `http://` 只有在白名单显式包含 `host:80`（或对应端口）时放行；SSH 使用同一白名单与同一拨号校验。
- Runner 不直接访问 GitLab/SSH：控制面生成源码快照后经内部接口流式传给 Runner，因此无法绕过控制面策略。

新增项目或构建失败时，`OUTBOUND_DENIED` 表示地址未授权；按 `docs/security.md` 的白名单元组补充后重试。
