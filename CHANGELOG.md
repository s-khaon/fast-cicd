# Changelog

本文件记录 fast-cicd 的所有重要变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [0.1.66] - 2026-12-30

### Added

- CLI `deploy plan` 新增 `--set-env KEY=VALUE` 与 `--unset-env KEY`，按环境变量 `name` 增量合并并兼容 `@secret/<name>/<key>`、`@configmap/<name>/<key>` 引用，修改单个 env 时不再提交完整数组。
- `deploy plan` 的 `--build` 改为可选：未指定时按 `--artifact` 反查构建，或自动取项目最近一次成功构建。
- `confirmSpec` 响应新增 `plan_warnings`，在 apply 前提示 `HOST_CONFLICT`、`SELECTOR_IMMUTABLE`、`SERVICE_SELECTOR_MISMATCH`；CLI 输出 `plan_warning` 行，控制台部署向导同步展示警告，错误帮助补充 selector 迁移说明。
- 部署预检新增同名 Deployment selector 不可变检查（`SELECTOR_IMMUTABLE`），AppSpec 渲染统一复用 `appspec.SelectorLabels`。

## [0.1.65] - 2026-12-30

### Added

- AppSpec `volumes` 新增受限 `host_path` 来源（与 PVC 二选一），支持挂载宿主机目录并同步线上已有 hostPath 卷；仅允许安全绝对路径与 `DirectoryOrCreate`/`Directory`/`FileOrCreate`/`File` 类型，拒绝 `/`、`/etc`、`/proc`、`/sys`、`/dev`、`/var/run` 等系统路径及设备类型。
- 部署向导「存储卷」支持选择 PVC 或 hostPath（含类型选择），并同步更新校验、渲染、live 同步与 `docs/storage.md`。

## [0.1.64] - 2026-12-29

### Fixed

- `scripts/ship.sh` 排空范围收敛为本次 Helm 管理的 in-cluster Runner Pod，避免把历史 Runner 记录全部标记为 draining；Runner ID 仍兼容自定义 `FAST_CICD_RUNNER_ID`。

## [0.1.63] - 2026-12-29

### Fixed

- `scripts/ship.sh` 排空 Runner 时增加最近心跳兜底：刚结束构建导致状态短暂显示 OFFLINE 的 Runner 也会被标记 draining，确保升级前真正等待活跃构建结束。

## [0.1.62] - 2026-12-29

### Changed

- `scripts/ship.sh` 在 Helm 升级前将在线 Runner 标记为 draining，并等待活跃构建结束，避免平台自升级滚动重启 Runner 时把用户正在执行的构建标记为 `CANCELED`。
- 新增 `--no-drain` 与 `SHIP_DRAIN_TIMEOUT_SECONDS`（默认 1800 秒），超时会中止发布并自动恢复 Runner draining 状态。

## [0.1.61] - 2026-12-29

### Fixed

- 修复构建页「版本建议」高亮始终停留在第一条推荐升级的问题，改为按当前 VERSION 参数值匹配高亮对应的推荐项、Git tag 或历史版本。
- 手动编辑版本参数时实时刷新版本建议高亮。

## [0.1.60] - 2026-12-29

### Fixed

- 修复 readiness 超时触发自动回滚时继承原部署即将过期的 context，导致回滚部署 30 秒内被取消并最终误报 `DEPLOY_INTERRUPTED`（租约过期）的问题；自动回滚改用独立超时上下文。
- 新增自动回滚脱离已失效上下文的回归测试。

## [0.1.59] - 2026-12-29

### Changed

- 长字符完整内容由浏览器原生 title 提示升级为自定义悬浮框：支持选中文本、一键复制，移入悬浮框或点击后保持展开，点击外部或按 Esc 关闭。

## [0.1.58] - 2026-12-29

### Changed

- 控制台为截断显示的 Digest、提交 SHA、镜像/部署/构建 ID、凭证指纹等长字符增加悬浮标题，悬停即可查看完整值；侧栏用户/空间、面包屑与下拉选项等省略显示同步补齐完整提示。

## [0.1.57] - 2026-12-29

### Fixed

- 修复镜像产物证明验签失败：`attestation_payload` 以 JSONB 落库后键顺序和空白会被数据库重排，验签改为按结构比对载荷并对规范化字节验签；证明接口返回可直接离线验签的规范化载荷，历史已签名产物无需重建即可通过验签。

## [0.1.56] - 2026-12-29

### Changed

- 控制台完成首次使用的四步新手任务后，自动隐藏侧栏「快速开始」入口与帮助中的快捷入口；跳过引导时仍在侧栏保留进度提示。

## [0.1.55] - 2026-12-29

### Added

- 新增 tag 自动触发的 `cli-release.yml` 与 `.goreleaser.cli.yaml`：推送 `v*` 后自动构建并上传 Linux/macOS/Windows 多平台 CLI 资产、checksums，无需手动触发完整发布。
- 控制面新增公开的 `GET /install.sh` 与 `GET /cli.md`：安装脚本自动匹配服务端版本、校验 SHA-256、失败回退源码构建；文档覆盖安装、浏览器授权、Agent 两阶段登录、验证与排错。

### Changed

- 控制台 CLI 接入页改为一行安装命令与短提示词（让 AI Agent 读取 `/cli.md`），不再内嵌长安装脚本；普通完整发布改为构建后统一上传 Release 资产，避免与 CLI 自动发布冲突。

## [0.1.54] - 2026-12-29

### Fixed

- 控制台登录失败提示与接口响应一致：`401 INVALID_CREDENTIALS` 时展示服务端返回的“邮箱或密码错误”，不再误报“登录已过期，请重新登录”。

## [0.1.53] - 2026-12-29

### Fixed

- **一键提示词升级判断**：跳过安装的条件改为 `fast-cicd auth login --help` 可执行，避免检测到已有的旧版 `fast-cicd` 就跳过安装，导致缺少 `auth login` 命令。
- 控制台静态版本占位与提示词内回退版本更新为 0.1.53。

## [0.1.52] - 2026-12-29

### Added

- **CLI 自助授权（所有成员可用）**：新增浏览器设备授权流程 `fast-cicd auth login`（支持 `--no-wait` / `--wait --device-code` 两阶段），用户在控制台 `#/cli/authorize` 用自己账号确认空间后自动写入 CLI 配置，不再需要管理员手动创建 Token。签发 Token 绑定批准用户、继承其空间成员角色（owner 映射为系统 `admin`、不授予 `agent_token.*` 管理权限），默认 90 天有效。
- **控制台「CLI 接入」对所有登录成员开放**：移除 `agent_token.read` 页面门槛，提供可复制的一键安装与授权提示词、普通成员「我的 CLI 授权」列表与撤销；空间级 Agent Token 管理仍仅管理员可见。
- **个人 Token 自服务接口**：`GET /api/v1/me/agent-tokens`、`POST /api/v1/me/agent-tokens/{id}/revoke`。

### Changed

- **CLI 安装脚本**：按当前版本下载 GitHub Release 对应平台二进制包（`linux/darwin × amd64/arm64`），下载失败时回退到源码构建，并补充 PATH 指引。

## [0.1.51] - 2026-12-29

### Fixed

- **Rollout 立即误判超时**：等待 Deployment rollout 时忽略 controller 尚未观测到新 generation 的陈旧 `ProgressDeadlineExceeded` 条件，避免前一次失败部署的残留状态让新部署在数秒内直接失败。

## [0.1.50] - 2026-12-28

### Fixed

- **PATCH spec 清理已删除字段的陈旧证据**：当用户通过 PATCH 删除 `env` 或改用 `env_from` 等整组变更时，`MarkUserEdits` 会移除不再存在的字段证据，避免旧的 `env[*].value` 必填证据继续参与校验导致 `SPEC_NOT_CONFIRMABLE`。
- **CLI 接入页安装教程**：默认安装方式改为从源码构建，避免仓库尚未发布 GitHub Releases 资产时下载 404；同时保留预编译包下载命令并明确需对应版本已发布资产。

## [0.1.49] - 2026-12-28

### Changed

- **`deploy plan --spec-file` 支持局部合并补丁**：CLI 先读取刚生成的完整 AppSpec，再将 `--spec-file` 内容按“对象递归合并、数组/标量整体替换、`null` 删除字段”合并后提交 `patchSpec`。可直接只写 `config_maps` / `secrets` / `env_from` / `env` 等需要变更的字段，不会覆盖新构建镜像或丢失其他已生成配置；同时支持完整 AppSpec 与 `{"app_spec": {...}, "note": "..."}` 包装。
- 控制台「CLI 接入 → 常用命令速查」补充 `--spec-file` 用法与合并语义说明。

## [0.1.48] - 2026-12-28

### Added

- **控制台「CLI 接入」页面**：在「设置与审计 → CLI 接入」新增 Agent CLI 安装教程、连接当前平台的配置示例、常用命令速查与 OpenAPI 入口，并提供 Agent Token 授权管理（列表、创建、仅显示一次的明文复制、撤销）；创建 Token 时可配置绑定角色、Agent Scopes、项目/环境限制与过期时间。
- **Agent Token 角色权限组**：前端自定义角色编辑补充 `agent_token.read` / `agent_token.manage` 权限项，与后端权限定义保持一致。

### Fixed

- **部署环境「当前生效」重复标记**：项目概览与部署列表统一通过 `deploymentEnvName` 解析环境名，并在 `currentDeploymentsByEnv` 中归一 `default`/`默认` 别名；项目已配置环境时，无法归属的空 `environment` 历史记录不再被当作独立环境，避免同一环境出现两个「当前生效」标记。

## [0.1.47] - 2026-12-28

### Added

- **Agent Token 与最小权限认证**：新增 `fcag_<uuid>_<secret>` 机器身份（`agent_tokens` 表仅存加盐 SHA-256 哈希，明文仅创建时返回一次），支持 scope、绑定角色（禁止 owner）、`project_ids` / `environment_names` 资源约束、过期与撤销、`last_used_at`；人类会话可通过 `GET/POST /api/v1/spaces/{sid}/agent-tokens` 与 `POST .../{tid}/revoke` 管理，Agent Token 自身不可管理 Token。所有 Agent 请求按「scope ∩ 角色权限 ∩ 项目/环境约束」判定，越权或不存在的资源统一返回 404 不泄露存在性，审批接口返回 `403 AGENT_APPROVAL_FORBIDDEN`，撤销/过期分别返回 `401 AGENT_TOKEN_REVOKED` / `AGENT_TOKEN_EXPIRED`。
- **OpenAPI 3.1 契约**：新增 `api/openapi.yaml` 并通过 `GET /api/v1/openapi.yaml`（及 `/openapi.yaml`）公开，覆盖 P0 全部 32 个操作，声明 `x-agent`（scope / mutating / danger / approval / idempotent / cli）、Bearer 认证、错误 Envelope、分页与幂等参数；新增契约与 Agent 路由白名单一致性测试。
- **Idempotency-Key 与审计增强**：写请求支持 `Idempotency-Key`（按 token + method + path + key 存储 24 小时），同键同请求体回放原响应并标记 `Idempotency-Replayed: true`，同键不同请求体返回 `409 IDEMPOTENCY_CONFLICT`，处理中返回 `409 IDEMPOTENCY_IN_PROGRESS`；审计事件新增 `actor_type=agent_token`、`token_id`、`token_name`、`operation_id`、`idempotency_key`、`replayed`，幂等重放额外记录 `agent.idempotency.replay`。审批记录新增 `requested_by_token_id`，Agent 仅可查看/取消自身发起的审批。
- **Agent CLI**：复用 `fast-cicd` 二进制新增 `auth whoami`、`project list|get|envs|images`、`build list|trigger|get|wait|logs|cancel`、`deploy plan|show-plan|diff|apply|promote|list|get|status|wait|diagnostics|logs|pods|pod-logs|manifest|rollback|retry`、`approval list|cancel`；支持 flag > 环境变量 > `~/.config/fast-cicd/config.yaml` 配置优先级、`--json` 单文档稳定输出、`--quiet`、稳定退出码（2/3/4/5/6/7/8/9/10/11）、自动生成并复用 `Idempotency-Key`、SSE 日志归一化为 `{"logs":"..."}`、`--wait` 轮询终态；兼容各接口实体直出或以 `build` / `deployment` / `project` / `approval` 包裹的响应形态。
- **分页与列表**：新增 `GET /spaces/{sid}/projects/{pid}/builds`（`ref` / `status` 过滤与 `limit` / `cursor` 分页）；`deployments` 列表支持分页过滤并对 Agent 按环境约束过滤；响应头补充 `X-Request-Id` 与 `X-Server-Version`。

### Fixed

- **Agent 路由白名单匹配**：修复嵌套路由（`/spaces/{sid}/...`）在分组鉴权中间件中仅能拿到 chi 挂载通配 pattern 导致白名单误拒的问题，改为按预编译路径模板匹配请求路径，并在上下文中携带 `operationId` 供审计使用。
- **Agent CLI 响应解析与等待逻辑**：修复 `build trigger`、`build get/wait`、`deploy get/status/apply/promote/rollback/retry --wait` 等命令在真实 API 使用 `{build}` / `{deployment}` / `{project}` / `{approval}` 响应包裹时无法提取实体 ID 与终态的问题；`--quiet` 输出恢复正确 ID，`--wait` 不再因包裹状态为空而超时，并修复 `deploy list` 的数值 `revision` 与 `deploy pods` 的布尔 `ready` 人类可读输出。

## [0.1.46] - 2026-12-28

### Fixed

- **项目「构建」标签页无法加载**：修复 `projectBuildsTab` 将 `state.deps` 缓存对象误当作部署数组传给 `currentDeploymentsForBuild` 导致的渲染异常，页面不再停留在骨架屏。
- **控制面镜像基础层改为 Docker Hub Alpine**：避免 `gcr.io/distroless` 在受限网络/代理异常时无法拉取导致自构建失败，同时保留 CA 证书与内嵌时区数据。

## [0.1.46] - 2026-12-28

### Added

- **项目级「YAML / 日志」视图**：项目详情新增「YAML / 日志」标签页，按环境选择当前生效部署，展示集群实时 YAML（`GET /api/v1/deployments/{did}/live-manifest`，隐藏 `status` / `metadata.managedFields`，Secret 的 `data/stringData` 值脱敏为 `<redacted>`，缺失对象以注释标出）并可切换部署时保存的渲染清单，支持刷新、复制与新窗口打开；Pod 列表自动加载并突出「查看日志」按钮，支持最近 500 行日志、上次崩溃日志与复制。部署详情页同样内嵌「集群 YAML」与「Pod 与日志」卡片。
- **构建 ↔ 部署对应关系**：部署 API 补充来源构建信息（`build_id` / `build_commit` / `build_ref`，由 `DeploymentSpec → ImageArtifact → Build` 关联，不落库）；项目概览「部署环境与晋级链」明确标注每个环境的「当前生效」部署（最近一次 `SUCCEEDED`）与最近失败/进行中尝试，并展示来源构建、晋级/回滚/自动发布/手动部署来源；「最近构建」新增「当前部署」列；「最近部署」、项目镜像、项目构建/部署列表、部署详情与「YAML / 日志」页同步展示环境、当前生效标记与来源构建链接。
- **表单样式统一优化**：全局输入/下拉/文本域统一 40px 高与 10px 圆角，标签与帮助文案层级更清晰；触发构建等行内表单的镜像仓库凭证下拉展示为短指纹标签，按钮与控件对齐，构建参数面板改为网格布局并适配移动端。

## [0.1.44] - 2026-12-27

### Added

- **构建支持自定义镜像 tag**：`POST /api/v1/spaces/{sid}/projects/{pid}/builds` 新增可选 `tags`（最多 10 个，校验并去重，写入幂等键避免复用旧构建导致新 tag 缺失）；Runner 任务按自定义 tag 推送镜像，未传时沿用 `main-<short>` / `<short>` 默认规则。
- **源码快照下载优化**：GitHub/GitLab 快照客户端超时从 90s 调整为 5 分钟；`.gitattributes` 对 `docs/screenshots` 设置 `export-ignore`，显著缩小 tarball 快照体积。
- **构建依赖下载优化**：Dockerfile 显式声明 `ARG GOPROXY` 以生效平台就近源注入；Runner 自动将语言镜像源主机（如 `goproxy.cn` 等）合并进构建期 `NO_PROXY`，避免国内镜像站被通用代理二次转发。

### Changed

- **发布流程：K3s 本服务自构建为主、GitHub 手动兜底**：重写 `scripts/ship.sh`，登录部署在 K3s 的 fast-cicd 服务并定位（首次可按 `FAST_CICD_GITHUB_TOKEN` 自动创建）`fast-cicd` 项目，通过平台 Build API 触发 `Dockerfile` + `Dockerfile.runner` 构建并推送自定义 `vX.Y.Z` tag 到 CCR，轮询构建状态并校验两个 artifact 的 registry/repository/tag/digest，再执行 `helm upgrade --atomic --wait --reuse-values` 更新控制面与 Runner，校验 Helm 状态、Deployment 镜像、`/healthz`、`/readyz` 与 `/api/v1/version`，成功后创建并推送 `v*` tag；`v*` tag 推送不再自动触发 GitHub 重型发布，`.github/workflows/release.yml` 改为 `workflow_dispatch` 手动输入 tag/platforms 触发完整兜底（GHCR + CCR、可指定多架构、Goreleaser/SBOM、OCI chart、GitHub Release）；`scripts/release-check.sh` 同步更新 workflow 与 ship.sh 静态断言，并将 gitleaks 扫描范围限定为受跟踪/未忽略文件。

### Fixed

- **Runner 多 tag 推送**：修复一次构建推送多个镜像 tag 时仅最后一个生效的问题；`buildctl --output` 的多个 `name` 需合并为单个 CSV 字段并整体加引号。

## [0.1.43] - 2026-12-26

### Added

- **集群托管配置实时可见**：部署详情新增「ConfigMap / Secret（集群实时）」卡片，读取当前 namespace 中带有 `app.kubernetes.io/managed-by=fast-cicd` 与 `app.kubernetes.io/instance=<app>` 标签的平台托管对象，只返回名称、Secret 类型、键名与创建时间，绝不读取或回传 Secret 值；无 `list` 权限时给出明确提示，dry-run 模式不访问集群。`WorkloadStatus` 新增 `config_maps`、`secrets`、`config_map_error`、`secret_error`。
- **项目环境视图与关键列表筛选**：项目概览新增「部署环境与晋级链」卡片，展示每个环境的 target/namespace、主环境与发布策略、最近部署 revision 与直达部署/配置入口；项目构建历史修复未生效的搜索/状态筛选，并新增取消构建、错误码与分页；项目部署记录新增环境/状态/搜索筛选与分页；全局构建列表新增取消构建、错误码与筛选命中数；全局部署列表新增「环境 / Namespace」列与环境筛选。
- **部署可靠性状态完善**：构建详情展示 Runner、认领次数、取消请求与租约到期时间；部署详情目标展示 target 名称与 namespace；回滚按钮改为按实际 `rollback_candidates` 判断可用性；构建/镜像部署入口统一校验 READY、目标与权限。

## [0.1.42] - 2026-12-25

### Added

- **部署可靠性（v1.7 延续）**：手动回滚支持指定任意历史成功 revision（`target_revision`，必须小于当前 revision 且状态为 `SUCCEEDED`，未指定保持上一成功 revision 语义）；回滚预览返回目标 revision、digest 变化与 AppSpec unified diff（脱敏后比较，`diff` 字段含 `digest_changed`、`app_spec_changed`、`app_spec_diff`）；部署详情返回历史成功 `rollback_candidates`；控制台展示可回滚历史 revision 列表，并在确认弹窗显示 AppSpec 与镜像 digest 差异。`POST /deployments/{did}/rollback` 响应在保留 `previous_revision` 的同时补充 `target_revision`、`target_deployment_id`、`target_digest`。
- **构建可靠性（v1.7 起点）**：控制面新增构建租约后台回收（`RecoverExpiredBuilds`，启动时及每 30 秒执行）：已取消或连续过期 3 次的构建收敛为 `FAILED`（`CANCELED`/`BUILD_LEASE_EXPIRED`），其余过期构建回到 `QUEUED` 等待重新领取；旧 Runner 迟到的结果在构建已回到队列时返回 409 `BUILD_LEASE_LOST`。新增项目级 `max_concurrent_builds`（0-20，0 表示不限制），`ClaimBuild` 按项目并发上限跳过繁忙项目的排队构建，项目设置与构建页面展示并发上限与排队状态。新增迁移 `0035_build_reliability.sql`。

## [0.1.41] - 2026-12-25

### Added

- **数据任务编排与回滚（v1.6）**：新增项目级数据任务 CRUD 与执行/回滚 API（`data_task.read` / `data_task.run` / `data_task.manage` 权限，迁移为系统角色补齐默认授权），命令在目标环境 namespace 中以一次性 Kubernetes Job 执行：禁止重试（`backoffLimit: 0`）、超时终止（`activeDeadlineSeconds`）、`/bin/sh -c` 执行、`secret_name` 以 envFrom 引用已有 Secret、镜像留空复用最近一次成功构建产物、执行日志最多保留 64 KiB；支持对成功正向执行使用 `rollback_command` 回滚并沿用来源执行的镜像/环境/namespace，同一任务并发执行与删除互斥（`409 DATA_TASK_IN_PROGRESS`），审计 `data_task.create/update/delete/run.start/run.finish`。控制台项目页新增「数据任务」标签页，支持配置、执行、回滚与日志查看。target 的 ServiceAccount 需额外具备 `batch/jobs` 的 create/get/delete 与 `pods` 的 list、`pods/log` 的 get。新增迁移 `0034_data_tasks.sql`。
- **集群 API Server 按进程覆盖连接地址**：新增 `FAST_CICD_KUBE_SERVER_OVERRIDES`（逗号分隔 `from=to`），只在当前进程构造集群连接时替换 API Server 主机名，不改写数据库中的凭证与目标地址，便于本地与线上通过不同网络路径访问同一套数据；控制面启动日志输出生效映射，K8s 目标页在覆盖生效时展示「当前实际连接」地址。
- **项目级自动发布规则**：支持按分支/Tag 类型、通配符/精确/正则模式、优先级匹配构建 ref，并选择目标部署环境；新增规则 CRUD 与「测试匹配」API、项目设置配置界面、审计事件，命中的 ref 可放行 Webhook 精确白名单以触发构建，构建记录保存 `ref_kind` 以区分同名分支与 Tag。
- **PR 审批门禁与预览环境增强**：预览支持环境变量注入、副本数与 CPU/内存覆盖、到期前 30 分钟提醒及手动续期；项目可配置启用 PR 审批门禁与必需审批人数，按 GitHub/GitLab 有效审批数与预览状态写入 `fast-cicd/preview` 提交状态，审批事件自动刷新并支持手动刷新，配合代码平台分支保护阻断未达标合并。新增迁移 `0032_pr_preview_gate_and_enhancements.sql`。
- **故障诊断与可观测性**：新增 `GET /api/v1/deployments/{did}/diagnostics`，聚合部署记录、集群实时状态、namespace 事件与问题 Pod 日志（含上一次崩溃实例），输出总体结论、根因诊断项与排查建议；部署详情新增诊断卡片并在部署失败时自动生成；`/metrics` 新增 `fast_cicd_deployment_diagnostics_total{overall}`。
- **供应链安全（SBOM 与产物证明）**：Runner 从构建上下文依赖清单生成 CycloneDX 1.5 SBOM 并随构建结果上报，控制面校验格式/大小/组件数并计算摘要；每个镜像产物写入 Ed25519 签名证明（绑定 digest、tag、提交、SBOM 摘要等），构建详情展示签名状态与 SBOM 组件数并可查看证明弹窗；新增产物证明接口与公开验签公钥接口，支持篡改检测。新增迁移 `0033_supply_chain_security.sql`。

## [0.1.40] - 2026-12-26

### Added

- **PR/MR 预览环境（v1.5 起点，默认关闭）**：GitHub `pull_request` 与 GitLab `Merge Request Hook` 事件可触发预览构建与部署；每个 PR/MR 使用独立应用名 `<project-app>-pr-<number>` 与 `<app>.<target.base_domain>` 域名，部署到项目首个环境/主 target 的 namespace。
- 项目配置扩展 `preview_enabled` / `preview_ttl_minutes`（15-10080，默认 1440）；Webhook 设置 API/UI 支持预览开关与 TTL，关闭 Webhook 会同时关闭预览；PR/MR 事件不受 push ref 白名单过滤，草稿 PR 忽略 `preview_draft`。
- 新增迁移 `0030_pr_preview_environments.sql`：`project.preview_enabled` / `preview_ttl_minutes` 与 `project_preview` 表（唯一 `(project_id, pr_number)`，状态 `PENDING/DEPLOYING/ACTIVE/FAILED/CLOSED/EXPIRED`）。
- 预览构建成功后自动生成预览 spec/plan 并部署；`CLOSED`/`EXPIRED` 状态按部署清单清理 Deployment/Service/Ingress 与平台托管 ConfigMap/Secret；控制面每分钟扫描过期预览并原子领取清理（`StartPreviewExpiryScheduler`）。
- 新 API：`GET /projects/{pid}/previews`（`project.read`）、`POST /projects/{pid}/previews/{prid}/close`（`project.update`）；审计 `webhook.preview`、`preview.deploy`、`preview.active`、`preview.close`、`preview.expire`。
- 集群接口新增 `DeleteManifest`（真实集群按清单删除并忽略 NotFound，FakeCluster 记录清理调用）。

### Changed

- 预览构建不会触发主自动发布或定时发布窗口：`LatestSucceededBuild` 排除预览构建，自动发布链路显式跳过预览构建；预览 spec 生成不会 supersede 主流程待确认 spec。
- 相同 PR/MR 相同 commit 重复事件幂等返回 `preview_unchanged`；重开 PR 复用已完成构建时会直接触发预览部署。
- 控制台项目部署页新增「PR / MR 预览环境」卡片（状态、构建/部署链接、访问地址、有效期与关闭清理按钮），Webhook 设置页支持预览开关/TTL 与事件勾选提示。

### Fixed

- **OpenCode Go 网关兼容**：AI 补全请求访问 `opencode.ai` 及其子域名时自动附加 `x-opencode-session` 请求头，修复 `https://opencode.ai/inference/go/openai/v1` 返回 HTTP 400 `MissingSessionID` 导致「测试 AI 连接」失败与补全回退规则模式的问题。

## [0.1.39] - 2026-12-26

### Added

- **跨集群凭证治理**：新增 `GET /api/v1/spaces/{sid}/credentials/{cid}/references`，返回引用该凭证的 K8s target、项目源码凭证与项目镜像仓库凭证；`GET /credentials` 返回每个凭证的 `usage_count`。
- 控制台凭证页展示引用计数与「引用」弹窗（target 状态、项目链接），已撤销凭证标记状态并禁用轮换/测试/撤销；轮换抽屉提示受影响引用数量；K8s 目标页展示绑定凭证有效/已撤销/缺失状态。
- 撤销保护：`DELETE /credentials/{cid}` 在仍有 target/项目引用时返回 `409 CREDENTIAL_IN_USE` 并列出受影响资源；确认弹窗展示引用清单并支持显式 `?force=true` 强制撤销（响应带 `forced`，并写 `credential.revoke` 审计）。

### Changed

- 凭证明文、密文仍永不返回；引用关系只包含资源名称、ID、namespace 与状态。历史构建/部署记录不阻止撤销，但强制撤销后后续使用该凭证的操作会失败。

## [0.1.38] - 2026-12-26

### Added

- **配额与 LimitRange 展示**：target 权限自检快照新增 `limit_ranges`（默认 limits/requests、max/min）；K8s 目标页新增「配额 / LimitRange」列与详情弹窗，展示 ResourceQuota 的 hard、当前用量与使用率。
- 部署向导前置检查、部署摘要显示所选 target 的配额摘要；部署详情新增「部署预检快照」卡片，展示 namespace、ResourceQuota hard 与预检告警（含预检失败时保留的快照）。
- 部署向导/AppSpec 语义校验重新读取 ResourceQuota：修复 `normalizeQuota` 未解析 `items[].hard` 导致配额校验被跳过的问题；旧 `hard`/扁平快照格式仍兼容。
- target 所需权限文档与 UI 提示补可选 `resourcequotas` / `limitranges` 只读权限。

### Changed

- 部署预检失败时也会把已读取的预检结果写入 `health_result.preflight`，便于部署详情定位 `QUOTA_EXCEEDED` 等问题。

## [0.1.37] - 2026-12-26

### Added

- **多副本共享限流与登录锁定**：迁移 `0029_shared_rate_limit.sql` 新增 `rate_limit_bucket` / `login_attempt` 表；登录失败计数/锁定以及注册、邀请、找回密码、Webhook、凭证测试、系统测试等通用限流改为 PostgreSQL 原子共享状态，跨副本阈值一致。
- 进程内固定窗口保留为第一层快速拦截；数据库异常时记录 warn 并退回本地计数，避免限流存储故障导致登录/入口全阻断。
- 控制面每小时清理 48 小时前的共享限流与登录失败状态（`StartRateLimitCleanupScheduler`），避免 key 长期累积。

### Changed

- 登录成功/禁用账号会同时清除本地与 PostgreSQL 中的失败计数与锁定；`Retry-After` 取两个维度中最长锁定剩余时间。
- `forgot-password` 同邮箱 15 分钟 3 封的限额也纳入共享计数。

## [0.1.36] - 2026-12-26

### Added

- **单 Runner 独立 Token**：平台管理员可通过 `POST /api/v1/runners/{rid}/token` 为指定 Runner ID 签发/轮换独立 Token、`DELETE /api/v1/runners/{rid}/token` 吊销；明文 `fcr_<base64url>` 只在响应中返回一次，数据库只保存 SHA-256 哈希与 12 字符展示前缀（迁移 `0028_runner_tokens.sql`）。
- 独立 Token 认证自动绑定 Runner ID：领取/心跳/结果上报的 `runner_id` 必须与 Token 绑定 ID 一致，否则 `403 RUNNER_IDENTITY_MISMATCH`；轮换/吊销后旧 Token 立即失效（401）。审计记录 `runner.token.issue` / `runner.token.rotate` / `runner.token.revoke`。
- 控制台「设置与审计 → 执行器」展示独立 Token 前缀/最近使用/吊销时间，支持签发新 Token、轮换、吊销与明文一次性复制弹窗。
- Helm 新增可选 `runner.id`、`runner.tokenSecretName`、`runner.tokenSecretKey`，便于内置 Runner 使用外部 Secret 中的单 Runner Token；默认仍使用 Chart 生成共享 Token。

### Changed

- 保留部署级共享 `FAST_CICD_RUNNER_TOKEN` 作为兼容路径（常量时间比较）；`runner.token.last_used_at` 每请求最多每分钟刷新一次，避免轮询放大写入。

## [0.1.35] - 2026-12-26

### Added

- **数据清理策略扩展**：`fast-cicd maintenance` 新增清理已结束环境审批（`retention.approval_days`，默认 `0` 关闭）与自动发布尝试记录（`retention.auto_deploy_days`，默认 `0` 关闭）；已结束审批按 `COALESCE(decided_at, updated_at)` 判定，`PENDING` 请求永不清理，投票随外键级联删除；自动发布尝试只删除 `auto_deploy_attempt`，不影响构建与部署历史。
- CLI 新增 `--approval-days` / `--auto-deploy-days` 覆盖项，`--dry-run` 与 JSON 报告新增 `approval` / `auto_deploy_attempt` 统计；实际清理写审计 `environment_approval.retention.purge` / `auto_deploy_attempt.retention.purge`。
- 系统配置「数据保留」新增两个非 secret 设置项（仅平台管理员可改），环境变量兜底 `FAST_CICD_RETENTION_APPROVAL_DAYS` / `FAST_CICD_RETENTION_AUTO_DEPLOY_DAYS`。

### Changed

- 保留期清理仍通过显式运维命令执行，并继续使用同一 PostgreSQL advisory lock 串行化；新增两类清理失败会返回明确错误，不静默删除。

## [0.1.34] - 2026-12-26

### Added

- **审批催办与过期前自动提醒**：新增 `POST /api/v1/spaces/{sid}/projects/{pid}/approvals/{aid}/remind`（需 `deployment.create`），人工催办 PENDING 请求，同一请求 5 分钟冷却（超限 429 `APPROVAL_REMIND_COOLDOWN`）；记录 `reminder_count` / `last_reminded_at`，写审计 `deployment.approval.remind` 并推送 `approval.reminded`。
- 控制面每分钟扫描还会给即将过期的 PENDING 审批自动提醒一次（已过 TTL 一半且剩余不超过 TTL/4 与 1 小时较小值），写审计 `deployment.approval.remind_auto` 并推送 `approval.reminded`；多副本通过 `FOR UPDATE SKIP LOCKED` 与 `expiry_reminded_at` 保证只提醒一次。
- 迁移 `0027_approval_reminders.sql`：`environment_approval.last_reminded_at` / `reminder_count` / `expiry_reminded_at` 与待提醒索引。
- 通知渠道新增可订阅事件 `approval.reminded`；项目部署页审批卡片展示催办次数，PENDING 请求新增「催办」按钮。

### Changed

- 审批过期扫描 scheduler 同一轮同时处理过期收敛与过期前提醒；`NotifyEvents` 增加 `approval.reminded`。

## [0.1.33] - 2026-12-26

### Added

- **自助找回密码**：登录页新增「忘记密码？」与 `#/reset-password/<token>` 重置页；公开接口 `POST /api/v1/auth/forgot-password`（SMTP 发送 30 分钟一次性重置链接）与 `POST /api/v1/auth/reset-password`（消费令牌并更新密码）。
- 迁移 `0026_password_reset_tokens.sql` 新增 `password_reset_token` 表（仅保存令牌 SHA-256 哈希、过期/使用时间）；再次申请会使同用户旧令牌全部失效；未知邮箱/禁用账号仍返回 202 防枚举，SMTP 未启用返回 503 `SMTP_NOT_CONFIGURED`。
- 限流：忘记密码按 IP 10 次/分钟、同邮箱 15 分钟最多 3 封；重置接口按 IP 20 次/分钟。重置成功推进 `password_changed_at` 使旧会话全部失效，并审计 `auth.password_reset.request` / `auth.password_reset`。

### Changed

- 配置 `SMTP` 后普通用户无需管理员即可自行重置密码；未配置 SMTP 时仍由平台管理员在「设置与审计 → 用户」重置。

## [0.1.32] - 2026-12-23

### Added

- **平台管理员账号治理**：新增 `GET /api/v1/users`、`POST /api/v1/users/{uid}/reset-password`、`PATCH /api/v1/users/{uid}/status`（均仅平台管理员）。支持查看用户列表、为其他用户重置密码、禁用/启用账号；不能通过管理员接口重置自己或禁用当前管理员，禁用平台管理员需保留至少一个启用中的管理员（防御性校验）。
- 控制台「设置与审计 → 用户」页：搜索/状态筛选、重置密码弹窗（至少 8 字符）、禁用/启用确认；禁用与重置密码写审计 `admin.user.reset_password` / `admin.user.disable` / `admin.user.enable`。

### Changed

- 重置密码与禁用账号会推进 `password_changed_at`，目标用户此前签发的会话立即失效；启用不会恢复旧会话，仍需重新登录；禁用状态由 `requireAuth` 与登录返回 `ACCOUNT_DISABLED`。

## [0.1.31] - 2026-12-23

### Added

- **环境审批通知**：通知渠道新增可订阅事件 `approval.requested`、`approval.approved`、`approval.rejected`、`approval.expired`；创建待审批、最终审批通过（含部署创建/执行失败说明）、拒绝、过期时通过飞书/钉钉/邮件异步推送。
- **审批超时过期**：环境新增 `approval_ttl_minutes`（5-10080，默认 1440 分钟）；审批请求记录 `expires_at`，控制面每分钟扫描并把到期的 `PENDING` 请求原子转为 `EXPIRED`（新增审计 `deployment.approval.expire`），过期后不能再审批/取消。
- 迁移 `0025_approval_expiry_notifications.sql`：`project_environment.approval_ttl_minutes`、`environment_approval.expires_at`、状态约束补充 `EXPIRED`、到期索引。
- 控制台环境设置支持配置审批有效期；审批卡片显示 `EXPIRED` 状态与待审批有效期；通知渠道事件选择新增审批事件。

### Changed

- `VotePromotionApproval` / `CancelPromotionApproval` 对已到期但尚未被定时器收敛的请求也返回 `APPROVAL_NOT_PENDING`，避免过期请求被审批；`ListPromotionApprovals` 状态过滤与 UI 状态徽章支持 `EXPIRED`。
- 审批过期扫描在多副本下依靠条件 UPDATE 原子抢占，只会有一个副本处理并通知每条过期请求。

## [0.1.30] - 2026-12-23

### Added

- **环境级审批闸门（可配置、默认关闭）**：每个环境可配置 `approval_required`（默认 false）与 `approval_count`（1-5，默认 1）；开启后进入该环境的部署/晋级需要指定数量的**不同审批人**同意，发起人不能审批自己的请求。
- 审批覆盖全部进入受保护环境的入口：手动晋级、自动晋级（系统创建请求）、部署向导/`/plans/{hash}/deploy`、失败部署重试、构建成功自动发布与定时发布窗口；手动/自动回滚豁免。
- 新增审批 API：`GET /projects/{pid}/approvals?status=`、`POST .../approvals/{aid}/approve|reject|cancel|execute`；新增权限 `deployment.approve`（默认 owner/admin 拥有，自定义角色可勾选）。
- 迁移 `0024_environment_approvals.sql` 新增 `project_environment.approval_required` / `approval_count`、`environment_approval`、`environment_approval_vote` 表及系统角色 `deployment.approve` 权限同步。
- 控制台环境设置新增「需审批」与审批人数；项目部署页新增「环境审批」卡片（同意/拒绝/取消/重试执行、审批进度与投票人），项目页面显示待审批提示；自动发布尝试新增 `PENDING_APPROVAL` 状态。

### Changed

- 审批通过后按当前环境 target 重新生成 plan 并创建/执行部署；审批前目标环境被删除或 target 变更时返回 `TARGET_ENVIRONMENT_GONE` / `TARGET_ENVIRONMENT_CHANGED`，并记录 `execution_error`。
- 受审批保护的晋级/部署在 `apply=true` 时返回 `202 pending_approval`，不再立即创建部署；预览返回 `approval_required` 与 `required_approvals`。
- 权限目录、系统角色矩阵与文档补充 `deployment.approve` 及审批 API。

## [0.1.29] - 2026-12-23

### Added

- **环境自动晋级（opt-in）**：`project_environment.auto_promote` 默认关闭，非最后一个环境可在项目设置勾选「自动晋级」；该环境部署成功后异步自动晋级到下一环境（复用镜像 digest，不重新构建），最后环境禁止开启。手动/自动晋级部署记录 `promoted_from_deployment_id` 指向来源部署，详情页显示「晋级自」。
- 自动晋级通过 `deployment.auto_promote_claimed_at` 原子抢占保证同一成功部署只自动触发一次；回滚部署不触发；失败在来源部署事件 `AUTO_PROMOTE` 与审计 `deployment.auto_promote`（`FAILURE`）留痕。
- 迁移 `0023_environment_auto_promote.sql` 新增 `project_environment.auto_promote`、`deployment.promoted_from_deployment_id` 与 `deployment.auto_promote_claimed_at`。

### Changed

- 环境配置 API `PUT .../environments` 的条目支持 `auto_promote`；最后环境开启返回 400。
- 晋级核心逻辑抽出为可复用的 `promoteEnvironment`，手动接口与自动晋级共用同一生成/校验/确认/部署链路；晋级预览与直接执行返回一致字段。

## [0.1.28] - 2026-12-23

### Added

- **多环境部署与人工晋级链**：项目可配置最多 10 个有序部署环境（`name` + `target_id`），第一个环境为主环境并同步 `project.target_id`；部署向导步骤 1 新增环境选择，生成/确认/部署按环境解析 target 与 namespace，`deployment_spec` / `deploy_plan` / `deployment` 记录 `environment_name`。
- 新增 `GET/PUT /api/v1/spaces/{sid}/projects/{pid}/environments` 与 `POST .../environments/{name}/promote`：晋级复用上一环境成功部署的构建产物与镜像 digest，为目标环境重新生成 spec/plan 并可选直接部署（`apply=true` 需 `deployment.confirm`），不重新构建；支持 `from_deployment_id` 校验来源环境、`ingress_host` 覆盖与目标 `base_domain` 自动 host；审计 `project.environments.update`、`deployment.promote_plan`、`deployment.promote`。
- 迁移 `0022_project_environments.sql` 新增 `project_environment` 表与三个环境名列，并为旧项目/旧部署回填 `default` 环境名。
- 控制台项目设置新增「部署环境与晋级链」编辑卡片（增删、上下移动、选择 target），部署详情显示环境并提供「晋级到下一环境」预览/确认。

### Changed

- 部署详情返回 `environments` 与 `next_environment`；自动发布与定时发布窗口使用项目第一个环境（未配置环境时保持原 `project.target_id` 行为）。
- 手动 `PATCH` 项目绑定 target 时同步主环境；清空 target 会清空环境列表。

## [0.1.27] - 2026-12-23

### Added

- **Runner 注册、心跳与排空管理**：Runner 在 `claim` 轮询、构建 `heartbeat` 与结果上报时自动注册并刷新 `last_seen_at`，上报版本与主机名；新增 `GET /api/v1/spaces/{sid}/runners`（`runner.read`，返回在线/离线、最近心跳、当前构建）与 `PATCH /api/v1/spaces/{sid}/runners/{rid}`（`runner.manage`，`{"draining": true|false}`）；排空后 Runner 不再领取新构建，当前构建继续完成，审计记录 `runner.drain` / `runner.undrain`。Runner 进程启动配置补充版本与主机名上报。
- **账号安全：修改密码与会话失效**：新增 `POST /api/v1/me/password`（需登录，限流 5 次/分钟，校验当前密码，新密码 8-256 字符且不能与当前相同）；成功后写入 `password_changed_at` 使修改前签发的旧会话全部失效，并重新签发当前会话 Cookie；审计记录 `auth.password_change`（当前密码错误返回 400 `INVALID_CURRENT_PASSWORD`）。控制台顶栏新增「修改密码」入口。
- 迁移 `0020_runners.sql` 新增 `runner` 表；迁移 `0021_user_password_changed.sql` 为 `"user"` 增加 `password_changed_at`。

### Changed

- 控制台「设置与审计 → 执行器」由静态占位改为真实 Runner 列表，支持排空/恢复领取；会话令牌 `SessionToken` 增加签发时间 `iat`（兼容旧三段式令牌按 `exp - ttl` 推导），`requireAuth` 拒绝签发时间早于密码修改时间的旧 Cookie。
- `scripts/dev-db.sh` 使用 `--locale=C.UTF-8` 初始化本地 PostgreSQL，避免缺少中文 text search 配置时的警告。

## [0.1.26] - 2026-12-23

### Added

- **Webhook 自动构建（GitHub / 自建 GitLab）**：项目设置新增「Webhook 自动构建」，生成一次性显示的 Webhook 密钥并启用公开回调地址；GitHub `push` 校验 `X-Hub-Signature-256` HMAC-SHA256（`ping` 返回 pong），GitLab `Push Hook` / `Tag Push Hook` 校验 `X-Gitlab-Token`；仅接受 `refs/heads/*` 与 `refs/tags/*`，支持精确分支/tag 白名单、仓库路径校验、删除事件忽略与幂等去重，复用「生成 spec → 自动发布 / 定时发布窗口」链路。
- Webhook 配置 API：`GET/PUT/DELETE /api/v1/spaces/{sid}/projects/{pid}/webhook` 与 `POST .../webhook/rotate`；密钥 AES-256-GCM 加密保存（AAD 绑定空间与项目），仅在生成/轮换时返回一次明文，接口与日志不回显；`GET` 返回回调地址、启用状态、白名单与最近触发构建。
- 审计事件 `project.webhook.update` / `project.webhook.rotate` / `project.webhook.delete` / `webhook.build`；`webhook.build` 无登录 actor，记录系统触发结果。
- 迁移 `0019_project_webhooks.sql` 为 `project` 增加 `webhook_enabled`、`webhook_refs`、`webhook_secret_enc`、`webhook_last_triggered_at`、`webhook_last_build_id`。

### Changed

- 手动构建与 Webhook 触发共用 `triggerBuild` 核心流程，统一项目校验、凭证用途、目标 Dockerfile 解析、超时取值与幂等键计算；手动构建行为与错误码保持不变。

## [0.1.25] - 2026-12-23

### Added

- **AppSpec 生成同步集群线上部署**：生成时读取目标 namespace 中同名 `Deployment`、`Service`、`Ingress` 以及平台托管且被引用的 `ConfigMap` / `Secret`，以集群当前部署为最高优先级证据继承副本数、Service 端口、Ingress 访问地址/TLS、环境变量（含 `envFrom`、`secretRef`、`configMapKeyRef`）、资源配置、探针、更新策略、PVC 挂载与平台托管配置对象；镜像 digest 仍以本次构建产物为准。集群中尚无同名部署或读取失败（含 RBAC/网络）时自动降级为仓库规则生成，并在响应 `cluster_sync` 与 `evidence.cluster_sync` 中返回资源列表、同步字段数与警告；生成请求支持 `sync_cluster=false` 关闭同步，向导步骤 1 提供开关。
- **AppSpec env 支持 `config_map_ref`**：`env` 可引用目标 namespace 中已有 ConfigMap 的单个键，渲染为 `configMapKeyRef`，与 `value` / `secret_ref` 三选一。
- **AI 能力透明化**：新增 `GET /api/v1/ai/status`（登录用户可见当前为规则模式或 AI 模式、provider/model 与使用边界，不暴露 endpoint/API Key）；新增系统设置项 `ai.enabled`（默认开启，关闭后不发起任何外部 AI 请求）与 `POST /api/v1/system/settings/test-ai`（管理员测试 AI 连通性，每次最小补全验证并限流）；「系统配置 → AI」卡片补充使用位置说明与测试按钮。
- 生成 AppSpec 响应新增 `cluster_sync` 与更完整的 `ai` 摘要（`mode` / `configured` / `used` / `fallback` / `adopted_fields`）；未配置 AI 网关时明确返回规则模式，不再将内置 mock 结果标记为 AI。

### Changed

- 部署向导步骤 1 新增「同步与 AI」区域：可开关集群同步、选择跟随系统配置或仅规则、展示当前 AI 状态；生成后展示集群同步摘要（资源、字段数、警告）与本次 AI 使用/未使用原因；字段来源图例新增蓝色「集群同步」。
- AI 网关未配置时 `selectAIProvider` 返回纯规则模式；`ai_provider=rules/none/disabled` 明确禁用 AI 补全。

## [0.1.24] - 2026-12-23

### Added

- **AppSpec 支持 `env_from` 整组环境变量注入**：可引用 ConfigMap / Secret（支持可选 `prefix`），渲染为 Kubernetes `envFrom`；适合 influencer-hub 这类以 `.env` / 环境变量作为配置的服务。向导步骤 2 新增「环境变量注入（envFrom）」结构化编辑。
- **镜像拉取策略可选**：向导步骤 1 新增拉取策略下拉；新生成 AppSpec 默认 `Always`，避免单节点本地缓存掩盖镜像未推送或 pullSecret 缺失，多节点行为一致。
- **部署预检校验镜像 digest 存在性**：apply 前调用 registry manifest API 校验目标 digest；不存在返回 `IMAGE_NOT_FOUND` 并给出排查提示。
- 向导生成 AppSpec 的说明文案与待补全字段提示，明确展示空环境变量及 ConfigMap / Secret 处理方式。

### Fixed

- **生成 AppSpec 长请求返回 502**：拉取 GitHub 快照耗时超过 30s 时被 `http.Server.WriteTimeout` 中断连接；移除固定写超时（保留读超时与空闲超时），并兼容 SSE 日志流。
- **多节点部署依赖本地缓存**：项目未绑定 registry 凭证时部署回退到产出镜像的构建配置中的 registry 凭证，并确保创建 `fast-cicd-registry` imagePullSecret；预检校验镜像确实已推送到仓库。

## [0.1.23] - 2026-12-23

### Added

- **通知订阅**：飞书群、钉钉群与 SMTP 邮件三种渠道，支持空间级与项目级配置；构建结果（`build.succeeded` / `build.failed`）与发布结果（`deploy.succeeded` / `deploy.failed`）可分别订阅，异步推送失败重试并记录最近发送状态；webhook 加签密钥只写不读，接口不回显。新增「设置与审计 → 通知」页与项目设置「通知订阅」卡片、渠道测试发送。迁移 `0016_notifications.sql` 新增 `notification_channel` 表；`0018_sync_system_role_notifications.sql` 为升级实例的系统角色补齐 `notification.read` / `notification.manage`。
- **定时发布窗口**：项目级开关 `deploy_window_enabled`、每日起止时间 `deploy_window_start` / `deploy_window_end`（支持跨午夜）、限定星期 `deploy_window_days`（0-6，空为每天）与 IANA 时区 `deploy_window_tz`；控制面每分钟扫描，窗口内自动发布最近一次成功构建的产物，通过 `deploy_window_last_run` 原子抢占保证同一窗口只触发一次，已在运行的相同 digest 不重复发布。项目设置新增「发布自动化」分组。
- **部署向导结构化 ConfigMap / Secret 编辑**：替换 JSON textarea，支持名称、可选挂载路径与键值对增删，带 DNS-1123、名称归属、键名、重复与全局挂载路径查重校验。

### Changed

- 表单体验统一优化：原生校验失败时聚焦首个非法字段并阻止提交，隐藏区块/折叠项内的控件不参与校验；错误字段红色高亮并自动展开折叠面板；项目、凭证、K8s 目标等表单补齐分组、必填标识与默认值。

### Fixed

- **上一 revision 残留失败 Pod 导致新版本 rollout 误判失败**：waitRollout 只检查当前 revision 对应 ReplicaSet 的 Pod。
- **审计结果写入违反 `audit_event_result_check` 约束**：`deployment.finish` 与 `notification.send` 改为写 `SUCCESS` / `FAILURE`。
- **系统触发的部署计划外键失败**：自动/定时发布无登录用户时 `deploy_plan.confirmed_by` 改为归属空间 owner，修复真实 PostgreSQL 上 `PLAN_FAILED`。
- **升级后前端缺少通知入口**：同步系统角色通知权限（见迁移 0018）。

## [0.1.22] - 2026-12-22

### Added

- **AppSpec 支持声明 ConfigMap / Secret**：`config_maps` 与 `secrets` 可声明平台管理的配置对象，名称需等于应用名或以「应用名-」开头，避免与同 namespace 其他应用冲突；`mount_path` 非空时以只读目录挂载进容器。两者随 Deployment/Service/Ingress 一起 server-side apply，参与 spec hash、plan diff、revision 与自动/手工回滚；Secret 值在清单中编码为 base64，接口返回统一替换为 `******`，PATCH 时原样回传表示保留服务端已保存的值。
- **部署详情可读集群实时状态**：新增 `GET /api/v1/deployments/{id}/status`（Deployment 期望/已更新/就绪/可用副本、条件、Pod 列表与 namespace 事件）与 `GET /api/v1/deployments/{id}/pods/{pod}/logs`（单 Pod、可选容器、可看上一次崩溃日志）。部署详情页新增「运行状态」「Pod 与日志」「集群事件」三块，部署进行中随轮询同步刷新。

### Changed

- 部署详情页的 Pod 卡片改为按 Pod 展示容器状态并提供逐个 Pod 的日志入口，原「事件与 Pod 日志」快照卡片保留为「部署事件与日志快照」。
- 部署向导第 2 步新增「配置与密钥」高级 JSON 编辑区，确认页展示 ConfigMap / Secret 摘要；第 1、3 步的必填字段加「必填」标识，表单校验失败时自动展开折叠面板并把焦点与视口移到第一个出错字段。

## [0.1.21] - 2026-12-22

### Added

- **构建成功后自动发布**：项目级开关 `project.auto_deploy_enabled`（默认关闭，不影响手动部署），`project.auto_deploy_refs` 可限定只在指定分支或 tag 的构建成功时触发（空表示全部）。触发后复用「生成 spec → 渲染 plan → 执行部署」流程，`deployment.trigger_build_id` 记录来源构建，`auto_deploy_attempt` 记录开始/成功/失败/跳过及原因；构建详情页新增站内提醒条，部署详情页标注「构建成功后自动发布」。
- **失败部署重试**：新增 `POST /api/v1/deployments/{id}/retry`，沿用失败部署的同一 spec 重新生成 plan；`apply=false` 只返回 plan 供预览，`apply=true` 直接执行，部署详情页对应新增「重试部署」按钮。

### Changed

- 生成 AppSpec 的逻辑抽成 `Server.generateSpec`，手动生成与自动发布共用同一实现；`planForSpec` 改为接受 `context` 与 actor，支持后台任务（无 HTTP 请求）生成 plan。

## [0.1.20] - 2026-12-22

### Fixed

- **`.env.example` 里的 PATH 被打进 Pod 导致容器起不来**：`PATH=/opt/venv/bin:${PATH}` 在 Kubernetes 中不会展开，覆盖镜像默认 PATH 后连 `sh` 都找不到（`StartError`）；生成 spec 时跳过 `PATH/HOME/HOSTNAME/PWD/SHELL/USER/TMPDIR` 等运行时保留变量。
- **spec 校验新增 `${VAR}` 检查**：环境变量值含 `${` 时直接报 `ENV_VALUE_NOT_EXPANDED`，避免部署后才暴露为容器启动失败。

## [0.1.19] - 2026-12-22

### Fixed

- **部署清单镜像缺少 registry 主机名**：spec 只保存仓库路径，渲染出的 `image` 会退化成 `docker.io` 拉取；现按 `artifact.registry` 补全为 `<registry>/<repo>@<digest>`。
- **部署预检误判 `REGISTRY_AUTH`**：CCR 等仓库的 `/v2/` 只接受 Bearer challenge，Basic 直连被当成凭证错误；预检改为按 `WWW-Authenticate` 换令牌后重试。

### Changed

- **target 权限自检新增 `pods` get/list**：rollout 需要读 Pod 状态，之前缺失会在 apply 之后才失败；现在预检阶段直接给出 `RBAC_DENIED` 提示（共 38 项检查）。

## [0.1.18] - 2026-12-22

### Added

- **项目级构建超时**：`project.build_timeout_seconds`（60-14400，`0` 表示清除），创建构建时按「请求 > 项目 > 全局」取值；全局 `runtime.build_timeout` 默认由 20m 调大到 40m，范围放宽到 1m-4h。

### Changed

- `config.buildTimeout` 默认由 20m 调大到 40m；`runner.accelerate.registryCache.enabled` 默认改为开启（`mode=max`）。

## [0.1.17] - 2026-12-22

### Changed

- **构建产物 digest 以 buildctl metadata 为准**：推送成功后直接采用 BuildKit 输出的权威 digest，只有 metadata 为空时才回读仓库，避免多一次网络往返及其引发的误判。

## [0.1.16] - 2026-12-22

### Fixed

- **镜像 digest 回读直连仓库**：Runner 回读 manifest digest 时不再经过构建代理（代理对仓库 CONNECT 常返回 502，会被误判为 `REGISTRY_UNREACHABLE` 导致镜像已推送但构建判失败）。

## [0.1.15] - 2026-12-22

### Added

- **构建代理支持 `ALL_PROXY`**：`runner.env.allProxy` 渲染为 `ALL_PROXY/all_proxy`，并注入 buildkitd 与每个 `RUN` 步骤，覆盖需要 socks5 的下载场景；与 `httpProxy/httpsProxy` 互为补充，registry 主机仍自动加入 `NO_PROXY`。

## [0.1.14] - 2026-12-22

### Fixed

- **GitHub 快照下载**：GitHub 的 tarball 接口必然 302 跳转到 `codeload.github.com`，此前出站客户端为防 SSRF 不跟随重定向，导致快照请求被当成源不可达并上报 `SNAPSHOT_FAILED`（502）。现在按跳逐跳校验目标地址后跟随（最多 3 跳），且不把源码令牌转发给重定向目标。
- **镜像 digest 回读**：Runner 推送后回读 manifest digest 只支持 Basic Auth，遇到 Bearer challenge 的仓库会误报 `REGISTRY_AUTH`，现按仓库 challenge 换取令牌后重试。

### Added

- **构建加速（Helm values + Runner env 双可配）**：buildkit 缓存持久化（PVC 或 hostPath）、registry 级层缓存、npm/pip/go 语言就近源、构建期出网代理；与既有 `runner.mirrors`、代理配置互补，registry 主机始终写入 `NO_PROXY`。
- **Runner 运行形态可配**：新增 `runner.buildkitdBin`、`podSecurityContext`、`securityContext`、`extraEnv/extraVolumes/extraVolumeMounts`，便于在受限集群或用户命名空间不可用的环境运行 BuildKit。

## [0.1.12] - 2026-12-21

### Added

- **构建表单体验**：项目构建页自动读取仓库分支列表并默认选中项目分支，项目设置默认分支也从分支列表候选补全；构建参数改为可勾选行，自动带入最近构建参数并记住到当前浏览器；从已部署镜像、最近构建与 Git tag 识别版本候选，展示当前已部署版本并按 semver 给出可点击填入的推荐版本（稳定版推荐补丁/次版本/主版本，预发布版推荐下一预发布、下一补丁首个预发布与转正式版）；构建历史新增版本列，构建详情展示本次构建参数，部署向导镜像选项显示对应版本。
- **Git 标签候选**：`GET /projects/{pid}/refs` 增加 `tags`（GitHub / GitLab / SSH 路径 / 内置示例均支持），供构建版本候选使用；标签读取失败不影响分支列表。
- **Kubernetes 文案统一**：控制台与登录页将 target 统一称为 Kubernetes target，接入抽屉说明同时支持 K3s 与标准 K8s，IngressClass 默认 traefik 并可按集群修改；README 与文档补充标准 K8s 支持范围与前提。

### Fixed

- **操作前置提示**：项目构建、项目设置、重新构建与部署向导在缺少 registry 凭证、target 或项目未通过校验时提前提示，并提供创建凭证、添加并绑定集群、重新校验项目等直达入口，不再等到操作后才弹错。

## [0.1.11] - 2026-12-21

### Added

- **凭证轮换与项目编辑**：新增 `PATCH /api/v1/spaces/{sid}/credentials/{cid}` 全量轮换凭证内容（重新加密、刷新指纹、写 `credential.rotate` 审计，shared 需 `credential.update_shared`，private 仅 owner 且需 `credential.update_own`）；新增 `PATCH /api/v1/spaces/{sid}/projects/{pid}` 编辑项目名称、Dockerfile 路径、镜像仓库、默认分支、target 与镜像仓库凭证，Dockerfile/分支变化会重新校验源码并更新就绪状态，校验失败返回 422 且不落库。
- **Dockerfile 扫描与多选构建**：新增 `GET /api/v1/spaces/{sid}/projects/{pid}/dockerfiles?ref=` 列出仓库中的 Dockerfile；`POST .../builds` 支持 `dockerfile_paths` 一次构建最多 10 个 Dockerfile，首个使用项目基础镜像仓库，其余按路径派生仓库后缀；Runner 任务携带全部 `targets`，结果上报 `artifacts` 数组并分别落库 `dockerfile_path` 与仓库地址。
- **项目镜像列表与部署按镜像选择**：新增 `GET /api/v1/spaces/{sid}/projects/{pid}/images` 返回项目下按仓库与 Dockerfile 归并的最新镜像；生成 AppSpec 时支持传 `artifact_id`，按所选镜像的 digest、仓库与 Dockerfile 证据生成规格，`artifact_id` 与 `build_id` 不匹配返回 422。
- **控制台**：凭证页与项目页提供轮换/编辑入口；项目构建支持扫描并多选 Dockerfile；项目详情展示镜像列表，部署向导可按镜像选择并使用其 digest 生成 AppSpec。

## [0.1.10] - 2026-12-21

把默认安装链路、数据完整性约束与运维加固带上发布版。

### Added

- **默认安装链路对齐公开 GHCR**：chart `image.repository` / `runner.image.repository` 默认指向 `ghcr.io/s-khaon/fast-cicd` 与 `ghcr.io/s-khaon/fast-cicd-runner`，kustomize、README、quickstart、install-k3s、release-checklist 与 `examples/helm` 同步；自建仓库（如腾讯云 CCR）仍用 `--set image.repository` / `runner.image.repository` 覆盖。
- **发布门禁**：`release.yml` 新增 `verify` job（gofmt/vet/build/test、gitleaks、helm lint/template、node --check、kustomize、`scripts/release-check.sh`），所有发布 job 均 `needs: verify`；镜像同时推送公开 GHCR 与 CCR；`ci.yml` 覆盖 `main` 与 `feature` 的 push；`scripts/release-check.sh` 增加默认镜像、chart OCI 路径、门禁与 `cookieSecure` 的防漂移断言。
- **数据完整性**（`0011_data_integrity.sql`）：`membership` 的 owner 唯一索引改绑权威列 `role_id`，回填并修复历史多 owner、`role`/`role_id` 不一致与 `space.owner_user_id` 不一致；`project.app_name` 由项目决定并在空间内唯一；`audit_event`/`state_transition` 的空间与用户外键改为 `NO ACTION`；触发器保证 `role` 文本与 `role_id` 双写一致。
- **运维加固**（`0012_ops_hardening.sql`）：构建/部署租约过期重领与 claim 上限、残留 `DEPLOYING` 回收、自升级 reconciler 使用 Lease 选主、bootstrap 管理员与个人空间幂等并加唯一索引。
- **控制面出站代理**（`internal/netproxy`）：GitHub/GitLab/AI/SMTP 支持 `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`；源码项目创建、校验、构建快照与 SSH 统一走白名单。
- **出站安全**（`internal/netguard`）：默认只允许公网 HTTPS 默认端口，白名单 `host:port`/CIDR 才放宽私网、HTTP 与非默认端口，始终拒绝环回/链路本地/元数据/组播/未指定地址；解析后校验并在拨号时重新解析以防 DNS rebinding，不跟随重定向；已保存凭证只使用库内地址，凭证测试按用户 + IP 限流；`clientIP` 默认忽略 `X-Forwarded-For`，只有 `RemoteAddr` 命中可信代理时才从右向左解析；登录按 IP + 邮箱双维度失败计数与锁定（429 + `Retry-After`）。
- **指标**：新增 `/metrics`（队列、构建/部署状态与失败错误码、DB up、HTTP 路由模板），chart 增加可选 metrics 端口与 Prometheus 注解、默认关闭的 ServiceMonitor。
- **HA 基线**：`replicaCount>1` 自动渲染 PDB（`minAvailable: 1`）、软反亲和与 topologySpread；Runner Deployment 增加 `/healthz`、`/readyz` 探针与 health 端口；自升级 dispatch Role 增加 Lease `get/create/update`。
- **备份与保留**：chart 新增可选 `backup` CronJob 与 pre-upgrade hook（`pg_dump` 到独立 PVC，UTC 时间戳、sha256、`pg_restore --list` 校验、保留期清理）；新增 `GET /api/v1/spaces/{sid}/audit/export` CSV（`audit.read`、90 天/50000 行上限、转义与防公式注入）；新增 `fast-cicd maintenance` 清理 `audit_event`/`build_log`，系统配置新增 `retention.audit_days` / `retention.build_log_days`。
- **文档**：新增 `docs/upgrade-rollback.md`（备份校验、升级、停写 → 恢复数据库 → `helm rollback`、内外置 PG 与恢复演练）；补充指标告警、多副本边界、租约回收与两套代理说明。

### Fixed

- **应用名归属项目**：新建项目写入 `app_name`，AppSpec 生成强制使用项目应用名，PATCH/确认时拒绝改写（`APP_NAME_IMMUTABLE`），回滚清单同样以项目应用名为准。
- **部署串行与冲突语义**：改为 `CreateDeploymentFromPlan`，在 `(target_id, namespace)` 的 `pg_try_advisory_lock` 内原子占用 plan、拒绝进行中的部署、计算 revision 并落库；`DEPLOY_IN_PROGRESS` / `DEPLOY_BUSY` / `PLAN_USED` / `APP_NAME_MISMATCH` 返回 409 而非 500。
- **构建幂等键**：改为稳定 JSON hash，覆盖 `build_args`、registry、repository、registry 凭证与 build secret id；同 commit 参数变化会新建构建，参数相同才复用。
- **owner 转让**：先降旧 owner 为 `admin`、再升新 owner，并先行校验新 owner 是空间成员，同事务内更新 `space.owner_user_id`。
- **控制台首次部署**：`#/start` 与部署向导第 1 步展示 K3s target / registry 凭证状态，缺失时给出内联入口与可见原因并禁用「去部署」/构建入口；构建与部署错误按真实错误码补齐「这是什么 / 怎么解决」与下一步；邀请与添加成员默认选中 `member`，owner 不出现在可邀请角色中；资源页按 `credential.read` / `target.read` 过滤 Tab，跨项目列表缺 `project.read` 时给出降级说明。
- **UI 可读性**：权限提示改为自适应小药丸，`.toasts` 设 `pointer-events: none` 并上移，不再遮挡吸底「确认并部署」；表头只生成单个 `th[scope=col]`；390 顶栏收纳 health/version，弹层补焦点陷阱、`aria-current` 与焦点恢复，`--faint` 对比度提高到接近 AA。

### Notes

- 升级前请先备份数据库。`0011`/`0012` 为单向迁移，`helm rollback` 不会撤销已执行的数据修复；完整步骤见 `docs/upgrade-rollback.md`。
- `0011` 以 `space.owner_user_id` 为权威：同一空间其他 owner 成员会降为 `admin`，非成员的 `owner_user_id` 会补成 owner；`project.app_name` 存在重复或非法值时迁移显式失败，需人工确认后再升级。
- `0011` 之后删除仍有审计记录的空间或用户会被数据库拒绝（外键 `NO ACTION`）。
- 默认安装从公开 GHCR 拉取；若 `fast-cicd`、`fast-cicd-runner`、`charts` 三个 package 不是 public，匿名拉取会 401。
- 备份 CronJob 只备份数据库，不备份 `fast-cicd-app` Secret（含主密钥），Secret 需单独保存。

## [0.1.9] - 2026-12-20

把完整空间 RBAC、自定义角色、UI 权限门禁与已有 PVC 引用带上控制台。

### Added

- **完整空间 RBAC**（`0010_rbac_roles.sql`）：新增 `role` 表与系统角色全局种子 `owner` / `admin` / `member` / `viewer`；`membership.role_id`、`invitation.role_id` 成为权威来源，旧 `role` 文本保留用于回滚读取。权限目录静态定义在 `internal/authz`，所有写操作都落到具体权限，handler 不再按角色名判断。
- **新增 `admin` 系统角色**：可管理项目、构建、部署、共享凭证、target、runner 与审计，成员只读；不能管理成员、角色或转让/删除空间。
- **自定义角色**：owner 可在「设置与审计 → 角色」创建、编辑、删除空间级角色，按权限目录勾选；`role.manage`、`space.transfer`、`space.delete` 不能写入自定义角色，授予者也不能授予自己不具备的权限；成员改角色、邀请与添加成员均使用 `role_id`。
- **owner 唯一**：迁移保留最早创建的 owner，其余降级为 `admin`；`membership_one_owner` 唯一索引兜底。空间转让仍通过 `POST /spaces/{sid}/transfer`，原 owner 降为 `admin`。
- **403 契约**：统一返回 `FORBIDDEN_PERMISSION`，body 含 `required_permissions` 与 `action`；他人的 private 凭证仍返回 404，避免泄露存在性。
- **UI 权限门禁**：导航与二级 Tab 按 `*.read` 渲染，整组无权限时整组隐藏；「系统配置」「平台升级」仅平台管理员可见；手输 hash 到无权限页面渲染 403 且不发起该页 API 请求；行内操作无权限时禁用并带权限 tooltip；新增角色管理页与 private/shared 凭证说明。
- **AppSpec v1 引用已有 PVC**：`storage.volumes[].existingClaim` 指定已存在的 PVC，部署渲染保留 `claimName`，不新建 PVC。

### Fixed

- 邀请的 `member` 添加 GitHub/GitLab 仓库后点「测试连接」返回「当前角色无权执行该操作」：此前凭证创建与测试只允许 owner。现在凭证动作拆分为 private / shared 两组权限，member 可创建、测试、更新、撤销自己的 private 凭证，shared 仍由具备 `*_shared` 权限的角色管理。

### Notes

- 升级前请先备份数据库。`0007`–`0010` 为单向迁移，回滚应用版本不会撤销已执行的迁移；旧版本二进制不会读取 `role_id`，回滚前需把 admin/自定义角色成员改回 owner/member/viewer。
- `0010` 会为历史多 owner 数据保留最早一个 owner，其余降为 `admin`；升级后请检查成员列表，确认每个空间 owner 唯一。
- 使用 PVC 引用时，目标 namespace 需先创建对应 PVC；target 凭证需要 `get persistentvolumeclaims` 权限。
- SMTP 与 `publicURL` 可在「设置与审计 → 系统配置」页面维护，页面值优先于环境变量与 Helm seeds。

## [0.1.8] - 2026-12-20

把成员邀请、运行期系统配置与 v3 引导层带上控制台，并让 chart 默认镜像 tag 与本版本 release 对齐。

### Added

- **空间邀请**（`0007_invitations.sql`）：owner 输入邮箱即可邀请尚未注册的成员，生成 72 小时有效、单次使用的链接邀请；被邀请人打开链接登录或注册（邮箱须与邀请一致）后接受邀请成为 `member` / `viewer`。支持撤销与重发，列表展示待处理邀请；已启用 SMTP 时自动发信，未启用时只返回邀请链接供复制。数据库只保存 token 的 SHA-256 哈希。
- **系统配置页**（`0008_system_settings.sql`）：平台管理员在「设置与审计 → 系统配置」（`#/settings/system`）维护 `publicURL`、SMTP 邮件、AI 网关与运行限制（构建/部署超时等），保存后立即生效，无需重启控制面或修改 Helm values。读取顺序为 DB > 环境变量/Helm 种子 > 默认值；secret 类字段以 AES-GCM 加密落库且只写不读（API 仅返回是否已配置），并提供「发送测试邮件」。读写均写审计，只记录 key 与结果，不记录 value。
- **v3 引导 P0**（`0009_onboarding_demo.sql`）：控制台新增快速开始路径、GitHub / GitLab / SSH 三类凭证向导（含连通性探测与推荐值）、内置 `demo-node` 示例来源、可随时打开的帮助层，以及按目标环境推荐的表单默认值；引导进度由凭证/项目/构建/部署数据推导，仅显式跳过或完成写入 `onboarding_state`。
- `scripts/release-check.sh` 的默认镜像 tag 断言与文档：默认渲染的控制面/Runner 镜像必须为 `:v<version>`，显式 `image.tag` / `runner.image.tag` 仍可覆盖，显式写 `vX.Y.Z` 时不重复加 `v` 前缀。

### Notes

- 升级前请先备份数据库。`0007`–`0009` 迁移为单向变更（新增 `invitation`、`system_setting`、`onboarding_state` 及相关表），回滚应用版本不会撤销已执行的迁移。
- 升级后在「系统配置」页确认 SMTP 与 `publicURL`：页面值优先于环境变量/Helm seeds，未确认前可继续使用原有环境变量。
- chart 默认镜像 tag 现在是 `v0.1.8`（`image.tag` / `runner.image.tag` 留空时取 `v<appVersion>`）；使用自建仓库或固定版本时显式覆盖。

## [0.1.7] - 2026-12-20

修复 chart 默认镜像 tag 与 release 产物不一致，并让 release 流水线同时产出控制面与 Runner 的多架构镜像。

### Fixed

- chart 默认镜像 tag 与 release 推送的 tag 不一致：`image.tag` / `runner.image.tag` 留空时此前取 `.Chart.AppVersion`（`0.1.6`），而 release 推送的是 `vX.Y.Z`，不显式设置 tag 的安装会拉不到镜像。现在新增 `fast-cicd.imageTag` helper，默认渲染 `v<appVersion>`（`appVersion` 自带 `v` 前缀时原样使用），控制面与 Runner 共用。
- 示例 values、文档与 kustomize 清单中的镜像 tag 统一为 `vX.Y.Z`，与 release 输出一致。
- `self-lite-rbac.yaml` 对 `.Values.selfManagement` 补 nil 保护，此前用 `helm upgrade --reuse-values` 复用旧 values 会触发 nil pointer。

### Added

- release 流水线补齐 Runner 的 multi-arch 构建与推送：控制面与 Runner 使用同一 `vX.Y.Z` tag、独立仓库后缀 `-runner`，并校验 manifest 与 Runner 二进制版本，不再需要手工补层。
- `scripts/release-check.sh` 增加断言：chart 默认渲染的镜像 tag 必须是 `v<version>`。

## [0.1.6] - 2026-12-20

合并 `main` 分支上 0.1.1/0.1.2 两个修复（此前只存在于 `main`，从未发布 tag），并统一版本号。

### Fixed

- Helm chart 的 `master-key` 生成补齐 `Secret.data` 所需的 base64：此前直接把 base64 文本写进 `data`，容器内 `FAST_CICD_MASTER_KEY` 变成二进制，控制面启动即报“不是合法 base64”。现改为对值再编码一次，已有 Secret 中的密钥仍经 `lookup` 原样复用。
- 「接入 K3s」表单内联创建凭证时未写入 `allowed_uses`，凭证落成空数组：target 自检显示 `VERIFIED`，但部署时被 `CREDENTIAL_USE_NOT_ALLOWED` 拒绝。现在内联创建与 `POST /credentials` 使用同一套默认用途（`sa_token`/`kubeconfig` 为 `kube_deploy`）。
- 新增数据修复迁移，为历史空 `allowed_uses` 的凭证按类型补齐默认用途，升级后已有 target 无需重新接入即可部署。

### Added

- `DELETE /api/v1/spaces/{sid}/targets/{tid}`：删除未被部署计划或部署记录引用的 target，并在控制台「K3s 目标」列表提供删除按钮，用于清理接入失败留下的 `DEGRADED` target；被引用的 target 返回 `409 CONFLICT`。

### Changed

- 数据修复迁移由 `0005_credential_allowed_uses_repair.sql` 重命名为 `0006_credential_allowed_uses_repair.sql`，避免与 `0005_self_upgrade_lite.sql` 重号；迁移按文件名排序执行，0.1.5 及更早的环境升级后会自动补跑该修复。
- `main` 分支曾把上述两个修复分别记为 0.1.1 与 0.1.2，与已发布的 `feature` 线（控制台视觉重做、控制台 v2）版本号重号且从未打 tag；本版本统一在 0.1.6 记录，不修改任何已发布 tag 或历史提交。

## [0.1.5] - 2026-12-20

按 K3s 运维验证报告加固自升级护栏、超时、readyz 与锁恢复。

### Fixed

- `selfManagement.lite.namespace` 只允许留空或等于安装 namespace，其他值由 chart `fail`；RBAC 统一使用 `selfLiteNamespace`。
- `selfManagement.lite.deployment` 只允许留空或等于 chart Deployment 名；不再接受导致 404 的自定义目标。
- 文案明确：0.1.4 起可在页面自升级；0.1.3 及更早（尤其私有仓库）必须先 `helm upgrade` 到 0.1.4。
- 控制面主 SA Role 移除未使用的 `secrets` 读权限；文档承认 `create jobs` 的提权边界，并提供可选 `jobPolicy` ValidatingAdmissionPolicy。
- Job `activeDeadlineSeconds = timeout + 5m`（30m–60m），timeout 恢复 5m–45m。
- 新增 `FAST_CICD_SELF_LITE_READYZ_URL`，chart 注入 `http://<fullname>.<ns>.svc:<service.port>/readyz`；Plan 携带 `readyz_url`。
- 升级锁新增 `lite-upgrade-lock-until`，过期锁自动忽略，unlock/回滚同时清理两个注解。
- 幂等成功分支要求两个 image 仍等于目标镜像，避免 Helm 重置后重放旧 Job 误报成功。

### Notes

- 控制面仍使用 dispatcher SA 的默认挂载 token，不是独立 audience 的 projected token；权限集中在控制面进程。
- ValidatingAdmissionPolicy 需要 K8s 1.30+，K3s 不支持时保持 `selfManagement.lite.jobPolicy.enabled=false`。
- 真实 K3s 的私有镜像拉取、RBAC、rollout/回滚与锁过期仍需现场验证。

## [0.1.4] - 2026-12-20

修复真实 K3s 上私有镜像与默认仓库的两个问题。

### Fixed

- 自升级 Job 的 `imagePullSecrets`：upgrader ServiceAccount 继承 `.Values.imagePullSecrets`，`BuildJob` 同时复制当前 Deployment 的 `spec.template.spec.imagePullSecrets` 作为双保险。
- `selfManagement.lite.repository` 与 `FAST_CICD_SELF_LITE_REPOSITORY` 默认改为空；`GET /api/v1/self` 在未配置时从当前 `control-plane` 镜像推导仓库，plan 继续拒绝跨仓库。
- 新增 Helm 渲染断言：关闭时无自升级对象、开启时 upgrader SA 带 pull secrets、自定义 `deployment` 时 SA 名一致。

## [0.1.3] - 2026-12-20

平台自管理 P1-lite：只做镜像自升级，Helm 继续拥有全部结构。

### Added

- `selfManagement.lite.enabled`（默认 false）与 dispatcher/upgrader 两套最小权限 ServiceAccount/Role。
- `internal/selfmanage/lite`：plan/digest 校验、确定性 Job、只改两个 image 与 3 个注解的 JSON Patch、rollout/readyz/自动回滚。
- platform-admin-only API：`GET /api/v1/self`、plan/confirm/get/list/abort；`/me` 返回 `is_platform_admin`。
- `0005_self_upgrade_lite.sql`：`system_upgrade` 表、唯一 `plan_hash`、活动升级唯一索引、`user.is_platform_admin`。
- 控制台“设置与审计 → 平台升级”页面；bootstrap 管理员默认授权。
- `fast-cicd self-upgrade image|grant|revoke` 子命令。

### Notes

- 只替换 `migrate` 与 `control-plane` 的 image，不改副本/资源/Env/探针/Ingress、Service、ConfigMap、SA/RBAC、Secret、PG。
- 关闭开关时 Helm 渲染与 v0.1.2 字节级一致；旧 `fast-cicd` SA/Role 保留。
- 首次从 0.1.2 升级到 0.1.3 必须先执行一次 Helm 安装/升级；0.1.2 没有 `self-upgrade` 子命令。
- **Helm 升级会覆盖镜像**：每次 `helm upgrade` 后需在页面重新应用期望 digest，或直接把 chart `image.tag` 设为期望版本。
- 真实 K3s 的权限/Helm 覆盖/迁移失败回滚（L-3/L-4/L-5）需在 K3s 环境验证，本次未声称已验证。

## [0.1.2] - 2026-12-20

控制台 v2：常驻侧栏、hash 分区路由、部署确认四步向导与独立滚动内容区。

### Added

- 固定顶栏 + 常驻侧栏三态：≥1280 完整侧栏、900–1279 图标栏、<900 抽屉并带明显菜单按钮。
- 真 hash 路由：概览、项目（详情二级 Tab：概览/构建/部署/设置）、构建（独立详情页 + SSE 日志）、部署（四步确认 + 详情/回滚）、资源（凭证与仓库/K8s 目标）、设置与审计（成员/执行器/审计/空间设置）；未知路由回落概览，浏览器前进/后退可用。
- 部署确认拆为 4 步（基础/网络与存储/健康检查/确认），保留 AI 字段来源与置信度、语义校验、危险字段拦截、plan_hash 倒计时/过期/改动失效、manifest 与 diff、确认后才可部署；底部操作条 sticky。
- 列表分页、搜索、状态筛选与紧凑模式；构建日志与部署事件在容器内滚动。

### Changed

- 移除旧 `#output` 调试面板，错误改用字段错误、提示条与 toast。
- 移动端表格只保留关键列，操作列保持可见；1440/1024/390 无页面级横向滚动。
- 新增凭证、K8s 目标与项目创建抽屉，复用现有 API。

### Notes

- 未修改后端 API 契约与业务逻辑；成员邀请、Runner 管理、项目/空间编辑保留入口并标注“未开放”。
- CSP 保持 `style-src 'self'`、`script-src 'self'`；无 CDN、外部字体、内联脚本/样式，图标为内联 SVG。
- 版本升级为 `0.1.2`（`VERSION`、二进制、Chart、kustomize、Dockerfile 与文档示例）。

## [0.1.1] - 2026-12-19

控制台视觉重做，对齐交互原型；API 契约、元素 ID 与业务逻辑保持不变。

### Changed

- 新增应用外壳：深色侧栏分区导航、56–58px 顶栏、空间切换、移动端横向导航。
- 重做登录页：左侧品牌与能力说明、右侧登录卡片，桌面与移动端分别适配。
- 统一设计语言：卡片、表格、表单、按钮、状态徽章、证据/校验列表、日志与代码块、空状态与错误态。
- 响应式适配 1440 桌面、平板折叠侧栏与 390 手机，表格横向滚动、表单单列、日志自适应。
- 部署状态改为语义徽章（成功/失败/回滚/进行中），构建与 AppSpec 状态同步徽章化。
- 版本升级为 `0.1.1`（`VERSION`、二进制、Chart、kustomize、Dockerfile 与文档示例）。

### Notes

- 未引入 CDN、外部字体或内联脚本/样式，继续满足 `style-src 'self'` 与 `script-src 'self'`。
- 图标全部为内联 SVG；无新增图片资源。
- 未修改任何 API、数据模型、迁移或部署/回滚逻辑。

[Unreleased]: https://github.com/s-khaon/fast-cicd/compare/v0.1.12...HEAD
[0.1.12]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.12
[0.1.11]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.11
[0.1.10]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.10
[0.1.9]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.9
[0.1.8]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.8
[0.1.7]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.7
[0.1.6]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.6
[0.1.5]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.5
[0.1.4]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.4
[0.1.3]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.3
[0.1.2]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.2
[0.1.1]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.1

## [0.1.0] - 2026-12-18

首个开源版本（MVP），覆盖 M0–M3 的完整链路：接入 → 构建 → AI AppSpec → 人工确认 → K3s 部署 → 回滚。

### Added

- **接入与构建**
  - GitHub（PAT / App 私钥）、自建 GitLab（PAT）、SSH 服务器路径三种源码来源。
  - 只读源码快照流式转发给 Runner，控制面不落盘；分支与 Dockerfile 在线校验。
  - rootless BuildKit Runner（pull 模型），不挂 `docker.sock`，不使用 `privileged`/`hostPath`。
  - 构建参数与 `--secret` 注入、代理与镜像源、Harbor digest 回读、SSE 构建日志与失败分类。
  - 幂等构建键，同一 commit 重复触发返回已有构建。
- **AI AppSpec 与确认闸门**
  - 从 Dockerfile、已有 K8s 清单与 `.env.example` 抽取证据（文件 + 行号）。
  - 固定 AppSpec v1 Schema，逐字段 `source`/`confidence`/`required`。
  - 可插拔 AI 网关：默认内置规则 Provider（离线可用），可配置 OpenAI 兼容 HTTP 网关。
  - 语义校验拦截端口、digest、privileged、hostPath、hostNetwork、Ingress host 冲突等危险输入。
  - 确定性渲染 Deployment/Service/Ingress，清单预览与 diff，不可变 DeployPlan。
- **K3s 部署与回滚**
  - 部署预检：namespace/RBAC、ResourceQuota、Ingress host 冲突、仓库可达性、imagePullSecret。
  - server-side apply（`FieldManager=fast-cicd`），rollout/readiness 等待，Pod 状态与日志采集。
  - deployment revision、部署详情、事件时间线与 SSE 日志。
  - 失败自动回滚（`CRASH_LOOP_BACKOFF`/`READINESS_TIMEOUT`/`ROLLOUT_TIMEOUT`）。
  - 手动回滚：重新渲染上一成功 revision 并 apply，不重新构建，不依赖 `kubectl rollout undo`。
  - `fast-cicd deploy-check` 支持本地 kubeconfig 预检与 `--apply` 验证；`FAST_CICD_DEPLOY_DRY_RUN` 支持无集群演示。
- **平台与安全**
  - Helm chart（控制面 + PostgreSQL + Runner + Ingress + PVC + SA/Role）与 kustomize 离线清单。
  - Argon2id 密码、HMAC 会话、owner/member/viewer 三角色、AES-256-GCM 凭证加密。
  - kubeconfig / namespace 级 SA token 权限自检，拒绝 cluster-admin 与危险认证插件。
  - append-only 审计表与状态迁移记录。
- **开源与发布**
  - Apache-2.0 LICENSE、NOTICE、CONTRIBUTING（DCO）、CODE_OF_CONDUCT、SECURITY、CHANGELOG、ROADMAP。
  - issue/PR 模板、Dependabot、CI（lint/test/race/gitleaks/SPDX/Helm/kustomize/镜像构建）。
  - 发布流水线：多架构二进制与镜像、Helm chart OCI、SBOM、checksums。
  - 演示项目 `examples/demo-node`、`examples/demo-go` 与 15 分钟演示脚本。

### Security

- 仓库不含真实密钥、内网地址或 kubeconfig；示例统一使用 `example.com`、`198.51.100.0/24` 与 `<CHANGE_ME_...>`。
- 全历史 gitleaks 零命中；CI 持续校验。

[0.1.0]: https://github.com/s-khaon/fast-cicd/releases/tag/v0.1.0
