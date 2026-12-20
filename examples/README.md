# 示例与演示数据

本目录只使用保留域名（`example.com` / `example.org`）、文档网段（`192.0.2.0/24`、`198.51.100.0/24`、`203.0.113.0/24`）与 `<CHANGE_ME_...>` 占位符，**不包含任何真实凭据或内网地址**。

| 路径 | 用途 |
|---|---|
| `demo-node/` | Node 演示项目：零第三方依赖，`k8s/deployment.yaml` 故意残缺，用于展示 AI 补全 |
| `demo-go/` | Go 演示项目：静态二进制，同样包含残缺的 Deployment 线索 |
| `helm/values-quickstart.yaml` | 最小 Helm values：内置 PostgreSQL + 内置 Runner + Ingress |
| `helm/values-airgapped.yaml` | 离线/受限网络：代理、镜像源、镜像仓库替换、local-path 存储 |
| `helm/values-external-pg.yaml` | 使用外部托管 PostgreSQL 的 values 示例 |
| `k8s/` | 各示例的 K8s 清单（Service/Ingress 完整，Deployment 故意残缺） |

## 演示流程（约 15 分钟）

详细步骤见 [docs/demo.md](../docs/demo.md)，概要：

1. 安装平台（见 README「5 分钟安装」）。
2. 把 `demo-node/` 推送到你的仓库，在平台完成接入与构建。
3. 生成 AppSpec，查看 `k8s/deployment.yaml` 缺口如何被证据与 AI 建议补齐。
4. 修改并确认，部署，记录 Ingress 地址。
5. 再次构建并部署第二个 digest，然后回滚，观察 revision 与 digest 变化。

## 使用 Helm 示例

```bash
# 复制后按需替换 image.repository（默认公开 GHCR）/ ingress.host / 域名
cp examples/helm/values-quickstart.yaml /tmp/values.yaml
helm install fast-cicd ./deploy/helm/fast-cicd -n fast-cicd --create-namespace -f /tmp/values.yaml
```
