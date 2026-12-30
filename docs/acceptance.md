# 验收对照（M0–M4）

本文件记录 MVP 方案第 6 章的验收项与本仓库实现/验证方式的对应关系。自动化可验证项由测试覆盖；依赖真实集群、Harbor 与浏览器的项目需在目标环境执行。

## M4 · 开源发布

| 方案 M4 验收项 | 本仓库实现 | 验证方式 |
|---|---|---|
| 全新 K3s 按 README 三条命令装好 | Helm chart、`examples/helm/values-quickstart.yaml`、README「5 分钟安装」；镜像发布后可用 OCI chart | `helm lint`、`helm template`、`kubectl kustomize`（本地已跑）；真实 K3s 安装与 OCI 拉取需发布后验证 |
| 演示项目 15 分钟内完成接入→构建→AI 表单→确认→部署→回滚 | `examples/demo-node`、`examples/demo-go`（含故意残缺清单）与 `docs/demo.md` 分步脚本 | 示例清单可被解析、Dockerfile 可离线构建；完整链路需真实集群与 Harbor |
| 全历史 gitleaks 零命中，无真实密钥/内网地址 | `.gitleaks.toml`、`scripts/release-check.sh` 私有网段与内部路径检查 | `gitleaks detect`、`bash scripts/release-check.sh`（本地已跑） |
| 外部贡献者按 CONTRIBUTING 本地跑起测试 | CONTRIBUTING、DCO、`scripts/dev-db.sh`、Makefile 目标 | `go test ./...`、`make test-integration`、文档步骤本地已跑 |
| 安全披露流程可用 | `SECURITY.md`（Security Advisories + 邮箱）、响应预期、范围与安全发布流程 | 流程文档审查；需在 GitHub 启用 Security Advisories 后模拟一次报告 |

## M3 · K3s 部署、日志与回滚

| 方案 M3 验收项 | 本仓库实现 | 验证方式 |
|---|---|---|
| 前端可完成部署并拿到 Ingress 地址 | 控制台「部署与回滚」区块驱动 `POST /plans/{hash}/deploy`，成功后 health 返回 `access_url` | `go test ./internal/api`（`TestM3DeployRevisionsAndManualRollback`）；浏览器验证需真实 K3s/Ingress |
| 部署 3 次产生 3 个 revision；回滚回到上一 revision、digest 一致且不重新构建 | `NextRevision` 递增；回滚重新渲染上一成功 revision 的 AppSpec+历史 digest，生成新 plan/deployment，不触发 build | `go test ./internal/api`（`TestM3DeployRevisionsAndManualRollback`）；`./internal/store/postgres` |
| readiness 失败自动回滚，状态 `ROLLED_BACK`，原始清单可查 | `WaitRollout` 返回 `READINESS_TIMEOUT`，`autoRollback` 渲染上一 revision 并 apply；失败清单保存在 `deployment.manifest_yaml` | `go test ./internal/api`（`TestM3ReadinessFailureAutoRollback`） |
| 错误 imagePullSecret 触发 ImagePullBackOff 并给可操作提示 | 等待 Pod 时识别 `ImagePullBackOff`/`ErrImagePull` → `IMAGE_PULL_BACKOFF` | `go test ./internal/api`、`./internal/deploy` |
| 配额不足时预检中止，不产生半部署 | 预检先查 ResourceQuota（抵扣同名 Deployment 旧占用），失败在 apply 前返回 `QUOTA_EXCEEDED` | `go test ./internal/api`、`./internal/deploy` |
| 凭证不能操作其他 namespace | 只使用 plan 指定 namespace 的 `kube_deploy` 凭证；SSAR 缺权限返回 `RBAC_DENIED`，跨空间统一 404 | `go test ./internal/kube ./internal/api` |

## M2 · AI AppSpec 与确认闸门

| 方案 M2 验收项 | 本仓库实现 | 验证方式 |
|---|---|---|
| 5 类仓库生成 AppSpec，必填自动填充率 ≥ 80%，错误值不被标为高置信度 | `ExtractFacts` + `BuildBaseline`；AI 仅补缺口且置信度 ≤ 0.65 | `go test ./internal/appspec`（`TestFiveRepoAutoFill`） |
| 每个字段可看到来源（文件 + 行号） | YAML/Dockerfile 解析记录行号，证据写入 `evidence_json` | `go test ./internal/appspec` |
| 6 类输入被语义校验拦截 | 端口 ⊆ EXPOSE、镜像 digest、privileged、非准入 hostPath 注入、hostNetwork、host 冲突 | `go test ./internal/appspec`（`TestValidateSemanticInterceptions`） |
| 同一 AppSpec 渲染两次字节一致 | 固定模板、固定 labels、无时间戳/随机数 | `go test ./internal/appspec`（`TestRenderDeterministic`） |
| 未确认 spec 无法部署；伪造/过期 plan 被拒绝 | deploy 入口只接受未过期、未使用、未失效且 hash 匹配的 plan | `go test ./internal/api`（`TestM3PlanExpiredAndUsedRejected`） |
| AI 服务没有 kubeconfig、没有 apply 调用 | 发送给模型的内容仅为 Facts + AppSpec 骨架；HTTP Provider 无 apply 路径 | `go test ./internal/ai` |

## M1 · 接入与构建

| 方案 M1 验收项 | 本仓库实现 | 验证方式 |
|---|---|---|
| GitHub / 自建 GitLab / SSH 路径接入，复用加密凭证 | `internal/source` 三个适配器 + `credentialPayload` 可见性/用途校验 | `go test ./internal/source ./internal/api` |
| SSH 只读快照，源码不落控制面 | `tar -C <path> -cf - .` 流式返回；控制面仅 `io.Copy` 转发 | 代码路径与 `handlers_runner.go`；真实 SSH 需目标环境 |
| rootless BuildKit 构建，上下文来自快照 | `internal/runner` 每任务启动 `buildkitd --oci-worker-no-process-sandbox` | `go test ./internal/runner`；真实构建需 K3s |
| 构建参数/secret 不进入镜像层 | `--opt build-arg` + `--secret id,src`；日志脱敏 | `go test ./internal/runner` |
| 依赖拉取走代理，推送 Harbor 走 NO_PROXY | Runner 继承代理环境变量，并向 buildkitd 追加 registry 到 NO_PROXY | `go test ./internal/runner`（`TestMergeNoProxy`） |
| Harbor digest 以回读为准，tag 仅引用 | `RegistryClient.ManifestDigest` + buildctl metadata 对比 | `go test ./internal/runner`（假 registry） |
| `allowed_uses` 校验 | 凭证创建默认用途 + 使用前逐项校验 | `go test ./internal/api` |
| SSE 日志、阶段时间线、失败分类 | `build_log` 回放 + SSE；`state_transition`；`Classify` | `go test ./internal/api ./internal/runner` |
| 重复触发不产生重复构建 | `idempotency_key` 唯一约束 + `ON CONFLICT` | `go test ./internal/api ./internal/store/postgres` |
| Helm/kustomize 集成 | runner-token、Runner Deployment、代理/mirrors、超时/快照上限 | `helm lint`、`helm template`、`kubectl kustomize` |

## M0 · 骨架、平台自举与安全基线

| 方案 M0 验收项 | 本仓库实现 | 验证方式 |
|---|---|---|
| 干净 K3s `helm install`，通过 Ingress 打开控制台，不需要 Docker | Helm chart + 内置控制台；安装契约只用 kubectl/helm | `helm lint`、`helm template`、`kubectl kustomize`；真实集群安装需在目标环境执行 |
| namespace 级 SA token 通过自检；cluster-admin 被拒绝并给指引 | `internal/kube` SSAR 自检与拒绝逻辑 | `go test ./internal/kube`（假 API Server） |
| 凭证只能操作目标 namespace，跨 namespace 403/404 | SSAR 仅按目标 namespace 校验；非本空间资源统一 404 | `go test ./internal/kube ./internal/api` |
| 数据库凭证为密文，日志无明文；A 空间用户访问 B 空间返回 404 | AES-GCM + 指纹；日志仅记录 ID/路径；跨空间 404 | `go test ./internal/api ./internal/crypto` |
| CI 全绿、gitleaks 零命中 | `.github/workflows/ci.yml`、`.gitleaks.toml` | `go test ./...`、gitleaks 本地扫描 |
