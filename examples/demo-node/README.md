# demo-node

fast-cicd 的 Node 演示项目，用于展示「AI 补全 + 人工确认」：`k8s/deployment.yaml` 是**故意残缺**的清单。

## 故意留下的缺口

| 位置 | 缺口 | 平台期望行为 |
|---|---|---|
| `image` | 只有 `demo-node:latest`，没有仓库地址与 digest | 使用构建产物的 digest，tag 仅作引用 |
| `resources` | 没有 requests/limits | 按基线建议补全并由用户确认 |
| `readinessProbe` / `livenessProbe` | 缺失 | 根据 Dockerfile 的 `EXPOSE 3000` 建议 HTTP 探针 |
| `env` | `APP_VERSION`、`GREETING` 值为空 | 从 `.env.example` 抽取候选值，低置信度字段需人工确认 |
| `replicas` | 未填写 | 默认 1，可修改 |

`k8s/service.yaml` 与 `k8s/ingress.yaml` 是完整示例，用于展示已有清单也会参与证据抽取（端口与 host）。

## 本地运行

```bash
node server.js
curl -s http://127.0.0.1:3000/healthz
curl -s http://127.0.0.1:3000/
```

## 在 fast-cicd 中使用

1. 把本目录推送到你的 GitHub / GitLab 仓库（或放到平台可访问的 SSH 路径）。
2. 在平台创建项目，Dockerfile 路径填 `Dockerfile`。
3. 构建成功后生成 AppSpec，确认 `k8s/deployment.yaml` 中的缺口被补齐。
4. 确认 DeployPlan 并部署，访问 `https://demo-node.example.com`（需把该 host 指向你的 Ingress）。

只使用保留域名 `example.com`，不要替换成真实生产域名后直接提交。
