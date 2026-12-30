# AppSpec 与确认闸门（M2）

M2 的目标是让不了解 K8s 的用户也能得到一份可审查、可确认、可复现的部署规格。
核心原则：

1. **AI 只产出结构化 AppSpec**，平台用固定模板渲染 YAML；模型永远不生成/修改 YAML，也不执行任何命令。
2. **逐字段证据**：每个字段都有 `source`（文件 + 行号或规则名）、`confidence`、`required`、`origin`。
3. **确定性**：同一 AppSpec 两次渲染字节一致；渲染结果不含时间戳、随机数或 map 遍历顺序。
4. **确认闸门**：未通过语义校验或存在低置信度必填字段时，不能生成 DeployPlan。

## 1. 数据流

```
成功构建(image_artifact.digest)
        │
        ├─ 只读快照（tar/tar.gz，内存解析，不落盘）
        │     ├─ Dockerfile: EXPOSE / ENV / 行号
        │     ├─ 已有 Deployment / Ingress: replicas、ports、resources、probes、host
        │     ├─ .env.example: 非敏感默认值；敏感值留空
        │     └─ 项目类型: go.mod / package.json / requirements.txt / pom.xml / index.html
        │
        ├─ 规则 Baseline（高置信度优先使用已有清单与 Dockerfile）
        ├─ AI 只补缺口（置信度上限 0.65；ingress host 0.55，需人工确认）
        ├─ 语义校验（阻断/需确认/警告）
        ├─ 持久化 deployment_spec(revision, app_spec_hash, evidence_json, validation_json)
        │
        └─ 确认 → 固定模板渲染 → diff → 不可变 DeployPlan(plan_hash, expires_at)
```

## 2. AppSpec v1

Schema 常量在 `internal/appspec/schema.go`，可用字段：

| 字段 | 说明 |
|---|---|
| `schema_version` | 固定 `v1` |
| `app.name` | DNS label，作为 Deployment/Service/Ingress 名称 |
| `image.repository` / `image.digest` | 镜像必须以已推送的 `sha256` digest 引用；tag 不进入 AppSpec |
| `replicas` | 1–50 |
| `ports[]` | `name`、`container_port`、`service_port`、`protocol` |
| `env[]` | `value` 与 `secret_ref{name,key}` 互斥；敏感值不会从示例文件回填 |
| `resources` | requests/limits 仅支持 CPU 与内存 |
| `probes.readiness` / `probes.liveness` | 固定 HTTP GET；端口必须属于容器端口 |
| `ingress` | enabled/host/path/path_type/tls/tls_secret |
| `strategy` | RollingUpdate（可带 maxSurge/maxUnavailable）或 Recreate |

证据示例：

```json
{
  "fields": {
    "ports[0].container_port": {
      "source": "Dockerfile:3",
      "confidence": 0.95,
      "required": true,
      "origin": "dockerfile"
    },
    "ingress.host": {
      "source": "rule:base-domain",
      "confidence": 0.55,
      "required": true,
      "origin": "rule",
      "note": "host 由规则拼接，需用户确认"
    }
  }
}
```

## 3. AI 网关

| 配置 | 行为 |
|---|---|
| 未设置 `FAST_CICD_AI_ENDPOINT` | 使用内置 `MockProvider`（确定性规则补全），不发任何网络请求 |
| 设置 endpoint + model | 使用 OpenAI 兼容 `/chat/completions`，`temperature=0`、`response_format=json_object` |
| 设置 `FAST_CICD_AI_API_KEY` | 仅通过 `Authorization` 头发送；不写入请求体、日志或数据库 |

安全边界：

- 发送内容只有 `Facts`、AppSpec 骨架与缺失字段列表；**不包含 kubeconfig、凭证、集群 token**。
- 模型输出使用 `DisallowUnknownFields` 严格反序列化；出现 `hostPath`、`privileged` 等未知字段直接判定输出非法。
- 严格反序列化前会把模型常见的 Kubernetes 探针写法（`httpGet`/`http_get` 包裹、`initialDelaySeconds` 等 camelCase 字段）归一化为扁平探针结构，其余字段名前不做猜测。
- AI 失败/超时降级为规则结果，并在 `evidence.warnings` 与响应 `ai.fallback` 中明示。
- 代码、测试、文档与 values 中没有真实密钥；gitleaks 必须零命中。

## 4. 语义校验

| 规则 | 错误码 |
|---|---|
| 端口必须 ⊆ Dockerfile EXPOSE | `PORT_NOT_EXPOSED` |
| 镜像必须是已推送 digest | `IMAGE_INVALID_DIGEST` / `IMAGE_NOT_PUSHED` |
| 探针端口必须 ⊆ 容器端口 | `PROBE_PORT_NOT_IN_CONTAINER` |
| host 合法且不与同 namespace 已有 host 冲突 | `HOST_INVALID` / `HOST_CONFLICT` |
| 资源不超过 target quota snapshot | `QUOTA_EXCEEDED` |
| 禁止 privileged/hostPath/hostNetwork/hostPID/hostIPC/hostPort/docker.sock/runAsUser:0 | `FORBIDDEN_FIELD` |
| volumes 允许 PVC 或受限 hostPath 来源（二选一）；卷名/claimName 必须 DNS-1123 且卷名唯一；hostPath 禁止系统路径与设备类型 | `VOLUME_INVALID` |
| 挂载必须引用本 AppSpec 的卷且唯一；mountPath 绝对、唯一、不覆盖 /、/proc、/sys、/dev；subPath 非绝对且无 `..` | `VOLUME_MOUNT_INVALID` |
| 必填为空 / 低置信度 | `REQUIRED_EMPTY` / `LOW_CONFIDENCE` / `NO_EVIDENCE` |

校验结果直接写入 `deployment_spec.status`：

- 有 `error` 或 `needs_input` → `NEEDS_INPUT`，确认接口返回 422 与字段定位；
- 全部通过 → `PENDING_CONFIRM`，可生成 DeployPlan。

## 5. 渲染与 diff

- 渲染顺序固定：Deployment → Service → Ingress。
- labels 固定为 `app.kubernetes.io/name|instance|managed-by`；注解固定为 `fast-cicd.io/app-spec-hash` 与 `fast-cicd.io/managed-by`。
- 禁止出现任何用户不可控字段（无 securityContext 透传）；`volumes` 支持引用已有 PVC 或受限 hostPath（`host_path`），挂载路径与 subPath 由平台校验，AI 不生成 volumes 字段，见 [storage.md](storage.md)。
- 容器安全基线固定：`runAsNonRoot: true`、`allowPrivilegeEscalation: false`、Pod `seccompProfile: RuntimeDefault`。
- diff 为 unified diff，对比对象是同项目、同 target、同 namespace 的上一份未失效 plan。

## 6. DeployPlan 生命周期

- `plan_hash = sha256(app_spec_hash | target_id | namespace | image_digest | issued_at)`。
- `expires_at = 确认时间 + FAST_CICD_PLAN_TTL`（默认 30m）。
- 以下任一情况旧 plan 不可用：
  - 字段改动（PATCH）→ `invalidated_at` 写入；
  - 重新确认 → 同一 spec 之前未使用的 plan 作废；
  - 生成新 revision / 修改已确认 spec → 旧 spec 变为 `SUPERSEDED`，其 plan 作废；
  - 超过 `expires_at`。
- M2 不提供 deploy 接口；plan 是否可用可以通过 `GET /api/v1/plans/{plan_hash}` 的 `state` 查看。

## 7. 本地验证

```bash
go test ./internal/appspec ./internal/ai ./internal/api
TEST_DATABASE_URL='postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable' \
  go test ./internal/store/postgres
```

覆盖点：5 类仓库自动填充、逐字段行号证据、6 类语义拦截、双重渲染一致、plan 失效/过期、AI 请求不含密钥、API 全链路。
