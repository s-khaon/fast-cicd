# Contributing to fast-cicd

感谢参与。本文说明如何搭建开发环境、提交改动、通过检查，以及新增 AppSpec 字段的完整步骤。

## 行为准则

参与本项目即表示同意遵守 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。安全问题请按 [SECURITY.md](SECURITY.md) 私密报告，不要开公开 issue。

## 开发环境

- Go 1.25+
- PostgreSQL 14+（本地开发与集成测试）
- 可选：Helm 3.14+、kubectl 1.27+（校验部署清单）
- 不需要 Docker 即可运行、测试与安装平台；只有构建镜像与多架构发布需要 Docker/BuildKit

```bash
# 1. 启动本地 PostgreSQL（使用本机 postgres 二进制，端口 55432）
eval "$(bash scripts/dev-db.sh | tail -2)"

# 2. 迁移并运行
make migrate
export FAST_CICD_MASTER_KEY="$(openssl rand -base64 32)"
export FAST_CICD_SESSION_SECRET="$(openssl rand -hex 32)"
export FAST_CICD_BOOTSTRAP_EMAIL="admin@example.com"
export FAST_CICD_BOOTSTRAP_PASSWORD="local-dev-password"
export FAST_CICD_COOKIE_SECURE="false"
make run

# 3. 冒烟
EMAIL=admin@example.com PASSWORD=local-dev-password bash scripts/smoke.sh
```

没有真实 K3s 时，用 dry-run 与 `FakeCluster` 覆盖部署链路：

```bash
export FAST_CICD_DEPLOY_DRY_RUN=true
go test ./internal/api ./internal/deploy
```

## 分支与提交

- `main` 受保护，禁止直接推送；请从 `main` 切出主题分支：`feat/<short-desc>`、`fix/<short-desc>`、`docs/<short-desc>`、`chore/<short-desc>`。
- 提交信息使用 [Conventional Commits](https://www.conventionalcommits.org/)：`feat:`、`fix:`、`docs:`、`test:`、`refactor:`、`chore:`。
- 本项目使用 **DCO**，不使用 CLA。每个提交必须带签名：

```bash
git commit -s -m "feat: add rollout timeout classification"
```

`-s` 会追加 `Signed-off-by: Your Name <you@example.com>`，表示你同意 [DCO 1.1](https://developercertificate.org/)。缺少签名的 PR 会被 CI 拒绝。

- 保持提交小而可运行；一个 PR 聚焦一件事。

## 本地检查

提交前至少运行：

```bash
gofmt -w .
go vet ./...
go test ./...
TEST_DATABASE_URL=postgres://fastcicd:fastcicd@127.0.0.1:5432/fastcicd?sslmode=disable \
  go test ./internal/store/postgres
helm lint deploy/helm/fast-cicd
helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd >/dev/null
kubectl kustomize deploy/kustomize >/dev/null
bash scripts/check-spdx.sh
```

有 gcc 时请再跑一次 `go test -race ./...`。完整发布前检查见 [docs/release-checklist.md](docs/release-checklist.md)，可执行 `bash scripts/release-check.sh`。

### 代码约定

- 所有 `.go`、`.sh`、`.sql`、`.yaml`、`.yml`、`.tpl`、`Dockerfile`、`Makefile` 首部必须有 `SPDX-License-Identifier: Apache-2.0`。
- 只用标准库或 `go.mod` 中已有依赖；新增依赖需在 PR 中说明理由与许可证。
- 日志使用 `slog` 结构化输出，只记录资源 ID、路径、状态码；禁止记录请求体、Cookie、token、密码、凭据密文。
- 数据库变更只允许新增迁移文件，禁止修改历史迁移；迁移需可重复执行（`IF NOT EXISTS`）。
- 新增 API 必须同时补：错误码、角色要求、handler 测试；涉及凭证时禁止打印 payload。
- 示例与文档只能使用保留域名（`example.com`、`example.org`）、文档网段（`192.0.2.0/24`、`198.51.100.0/24`、`203.0.113.0/24`）与 `<CHANGE_ME_...>` 占位符。

## 新增 AppSpec 字段

AppSpec 是平台与用户之间的契约，改动需要同时覆盖以下位置：

1. `internal/appspec/schema.go` / `types.go`：字段、JSON 标签、必填与置信度元数据。
2. `internal/appspec/facts.go`：证据抽取（Dockerfile、K8s 清单、`.env.example`），记录文件与行号。
3. `internal/appspec/validate.go`：语义校验（范围、枚举、与端口/digest/配额的关系）与危险值拒绝。
4. `internal/appspec/render.go`：确定性模板；同一输入渲染两次必须字节一致，禁止时间戳与随机数。
5. `internal/appspec/baseline.go` / `plan.go`：默认值、diff 与 `app_spec_hash` 参与字段。
6. `internal/ai/mock.go`：规则 Provider 的保守补全；云端 Provider 不感知具体字段。
7. 控制台 `internal/api/web/`：表单字段、证据展示与低置信度提示。
8. 文档 `docs/ai-spec.md`：字段含义、来源、校验规则与示例。
9. 测试：`internal/appspec/appspec_test.go` 增加双重渲染、校验拦截或证据断言；必要时补 `internal/api` 用例。

若字段需要持久化，新增 `internal/store/postgres/migrations/000N_*.sql`，并在 `internal/model` 与存储实现中同步。

## Pull Request

- 使用 PR 模板，填写变更说明、测试方式与风险。
- 关联 issue；行为变更需更新 README / `docs/` / `CHANGELOG.md` 的 Unreleased 段。
- CI 必须全绿：gofmt、vet、build、test（含 PostgreSQL）、race、SPDX、gitleaks、Helm、kustomize、镜像构建。
- 维护者会在合并前检查 DCO 签名与是否包含真实密钥/内网地址。

## 报告问题

- Bug 请用 issue 模板，附版本（`fast-cicd version`）、K3s 版本、复现步骤与脱敏日志。
- 不要粘贴 kubeconfig、token、密码、私有仓库地址；用 `<REDACTED>` 替代。
- 安全漏洞请走私密渠道，见 [SECURITY.md](SECURITY.md)。
