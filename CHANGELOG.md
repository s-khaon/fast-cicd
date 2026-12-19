# Changelog

本文件记录 fast-cicd 的所有重要变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

## [Unreleased]

## [0.1.2] - 2026-12-19

### Fixed

- 「接入 K3s」表单内联创建凭证时未写入 `allowed_uses`，凭证落成空数组：target 自检显示 `VERIFIED`，但部署时被 `CREDENTIAL_USE_NOT_ALLOWED` 拒绝。现在内联创建与 `POST /credentials` 使用同一套默认用途（`sa_token`/`kubeconfig` 为 `kube_deploy`）。
- 新增数据修复迁移 `0005`，为历史空 `allowed_uses` 的凭证按类型补齐默认用途，升级后已有 target 无需重新接入即可部署。

### Added

- `DELETE /api/v1/spaces/{sid}/targets/{tid}`：删除未被部署计划或部署记录引用的 target，并在控制台「K3s 目标」列表提供删除按钮，用于清理接入失败留下的 `DEGRADED` target；被引用的 target 返回 `409 CONFLICT`。

## [0.1.1] - 2026-12-19

### Fixed

- Helm chart 的 `master-key` 生成补齐 `Secret.data` 所需的 base64：此前直接把 base64 文本写进 `data`，容器内 `FAST_CICD_MASTER_KEY` 变成二进制，控制面启动即报“不是合法 base64”。现改为对值再编码一次，已有 Secret 中的密钥仍经 `lookup` 原样复用。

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

[Unreleased]: https://github.com/fast-cicd/fast-cicd/compare/v0.1.2...HEAD
[0.1.2]: https://github.com/fast-cicd/fast-cicd/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/fast-cicd/fast-cicd/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/fast-cicd/fast-cicd/releases/tag/v0.1.0
