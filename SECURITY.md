# Security Policy

## Supported versions

| 版本 | 支持状态 |
|---|---|
| 0.1.x | 当前版本，接收安全修复 |
| < 0.1 | 不支持 |

安全修复会以 patch 版本发布，并在 [CHANGELOG.md](CHANGELOG.md) 与 GitHub Security Advisory 中说明。

## 报告漏洞

**请不要开公开 issue、PR 或讨论区帖子。**

首选 [GitHub Security Advisories](https://github.com/fast-cicd/fast-cicd/security/advisories/new) 私密报告
（发布前需确保仓库已启用 Security Advisories）。

备用邮箱：`security@fast-cicd.example.com`（发布前必须替换为维护者的真实邮箱，见
[docs/release-checklist.md](docs/release-checklist.md)）。

报告请包含：

- 受影响版本、组件（控制面 / Runner / Helm chart / kustomize）与部署方式
- 复现步骤或 PoC（可用 `<REDACTED>` 替代真实凭据）
- 影响评估（读取/写入/越权/拒绝服务）与可能的攻击前提
- 你希望的处理方式与可公开时间

**禁止**在报告中附带真实 kubeconfig、ServiceAccount token、密码或 Harbor 凭据；如必须提供，请先脱敏。

## 响应预期

| 阶段 | 目标 |
|---|---|
| 确认收到 | 72 小时内 |
| 初步评估与严重级别 | 7 天内 |
| 修复或缓解方案 | 30 天内（严重问题优先） |
| 公开披露 | 修复发布后，与报告者协商；默认 90 天 |

我们会通过 Security Advisory 持续同步进展，并在修复版本中致谢报告者（除非要求匿名）。

## 范围

**在范围内**

- 控制面 API、认证/会话、角色与跨空间隔离
- 凭证加密、日志与审计中的敏感信息泄露
- Runner 隔离、快照解压、镜像推送与日志脱敏
- Helm chart / kustomize 默认配置导致的权限过大或不安全默认值
- 部署执行中的越权（使用平台凭证访问目标 namespace 之外）
- 依赖供应链与构建/发布流水线

**不在范围内**

- 用户集群自身的配置错误（如公开暴露 API Server、未配置 NetworkPolicy）
- 用户 Dockerfile 中恶意 `RUN` 指令造成的影响（应只接入可信仓库）
- 需要用户集群管理员权限才能利用的问题
- 缺少限流、MFA、SSO 等已在 README「已知限制」中声明的产品缺口
- 社会工程、物理访问与第三方服务（Harbor、GitHub、GitLab）自身漏洞

## 安全设计要点

- 平台只使用用户提供的 namespace 级凭证，拒绝 cluster-admin、节点权限与 namespace 写权限。
- 凭证以 AES-256-GCM 加密存储，AAD 绑定 `space_id:credential_id`；API 与日志不返回明文。
- Runner rootless、无 `docker.sock`、无 `privileged`/`hostPath`/`hostNetwork`。
- 部署只 apply 渲染器生成的清单，不接受用户直接提交 YAML；回滚重新渲染历史 revision。
- 默认 dry-run 关闭；dry-run 只用于演示，不写入集群。
- 示例与仓库不含真实密钥、内网地址或 kubeconfig；CI 使用 gitleaks 全历史扫描。

更多信任边界与最小权限 Role 示例见 [docs/security.md](docs/security.md)。

## 安全发布流程

1. 私密复现与影响评估。
2. 在受限分支修复，补充回归测试。
3. 通过 Security Advisory 预告与分配 CVE（如适用）。
4. 发布 patch 版本、镜像、chart 与 checksums/SBOM。
5. 公开 Advisory，更新 CHANGELOG 的 Security 段。
