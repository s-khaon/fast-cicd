# Roadmap

本文件描述 fast-cicd 的公开路线图。范围与顺序来自 MVP 方案，**不是交付承诺**；优先级会根据真实使用反馈调整。

## 当前：v0.1.10（MVP）

已完成：接入（GitHub / GitLab / SSH 路径）、rootless BuildKit 构建、Harbor 推送、AI AppSpec 与确认闸门、K3s 部署、revision、Pod 日志、手动/自动回滚、Helm/kustomize 安装。

## 下一步

| 版本 | 主题 | 主要内容 |
|---|---|---|
| v1.4 | 多集群与环境链 | 一个项目绑定多个 target；dev/staging/prod 晋级；按环境隔离凭证与配额展示 |
| v1.5 | 触发与自动发布 | Tag/分支规则；Webhook 触发构建与自动部署；先补齐熔断、冻结与审批能力 |
| v1.6 | 数据变更与回滚 | 数据任务编排与回滚；与工作负载发布解耦 |
| v1.7 | 更广的 K8s 支持与供应链 | 其他 K8s 发行版适配；镜像签名（cosign）与更完整的 SBOM/证明 |
| v2.0 | 团队与治理 | SSO、双人审批、计费与配额管理 |

## 明确不做（MVP 边界）

多集群调度、环境晋级链、数据迁移与回滚、SSH 作为部署通道、其他 K8s 发行版的官方支持、SSO、计费、break-glass、Tag 规则引擎、自动发布、集群安装与升级。

## 参与

- 功能建议请使用 issue 模板，并说明使用场景与当前手工流程。
- 路线图调整会在 issue 与 CHANGELOG 中同步。
