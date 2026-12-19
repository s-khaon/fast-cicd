# demo-go

fast-cicd 的 Go 演示项目，用于展示「AI 补全 + 人工确认」：`k8s/deployment.yaml` 是**故意残缺**的清单。

## 故意留下的缺口

| 位置 | 缺口 | 平台期望行为 |
|---|---|---|
| `image` | 只有 `demo-go:latest`，没有仓库地址与 digest | 使用构建产物的 digest |
| `resources` | 没有 requests/limits | 按基线建议补全 |
| `readinessProbe` / `livenessProbe` | 缺失 | 根据 `EXPOSE 8080` 建议 HTTP 探针 |
| `env` | `APP_VERSION` 值为空 | 从 `.env.example` 抽取候选值 |
| `replicas` | 未填写 | 默认 1 |

## 本地运行

```bash
go run .
curl -s http://127.0.0.1:8080/healthz
curl -s http://127.0.0.1:8080/
```

## 在 fast-cicd 中使用

1. 把本目录推送到你的 GitHub / GitLab 仓库（或放到平台可访问的 SSH 路径）。
2. 在平台创建项目，Dockerfile 路径填 `Dockerfile`。
3. 构建成功后生成 AppSpec，确认残缺字段被补齐。
4. 确认 DeployPlan 并部署，访问 `https://demo-go.example.com`。

只使用保留域名 `example.com`，不要替换成真实生产域名后直接提交。
