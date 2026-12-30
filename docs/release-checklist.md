# 发布前检查清单

适用版本：v0.1.65。自动检查：`bash scripts/release-check.sh`；人工检查按下表逐项确认。

## 1. 版本与产物

- [ ] `VERSION`、`Makefile`、`deploy/helm/fast-cicd/Chart.yaml`、`cmd/*/main.go`、`Dockerfile*`、`deploy/kustomize/kustomization.yaml` 均为 `0.1.65`
- [ ] `CHANGELOG.md` 的 `0.1.65` 段落完整，日期正确
- [ ] `README.md`、`docs/*.md` 中的版本号、镜像 tag、chart 版本一致
- [ ] `helm lint`、`helm template`、`kubectl kustomize` 通过
- [ ] `go test ./...` 与 PostgreSQL 集成测试通过；CI 的 race 任务通过
- [ ] 前端 `node --check internal/api/web/app.js` 通过

## 2. 许可证与社区文件

- [ ] `LICENSE` 为 Apache-2.0 全文，`NOTICE` 存在
- [ ] `CONTRIBUTING.md` 含 DCO、分支模型、Conventional Commits、测试要求、新增 AppSpec 字段步骤
- [ ] `CODE_OF_CONDUCT.md`（Contributor Covenant 2.1）与 `SECURITY.md` 存在
- [ ] `ROADMAP.md` 与方案第 4 章的延后顺序一致
- [ ] `.github/ISSUE_TEMPLATE/`、`PULL_REQUEST_TEMPLATE.md` 可用；安全报告入口指向私密渠道
- [ ] 所有源文件带 `SPDX-License-Identifier: Apache-2.0`（`bash scripts/check-spdx.sh`）

## 3. 零密钥与去内部化

- [ ] `gitleaks detect --source . --redact` 零命中（本地与 CI）
- [ ] 示例仅使用 `example.com`、`192.0.2.0/24`、`198.51.100.0/24`、`203.0.113.0/24` 与 `<CHANGE_ME_...>`
- [ ] 仓库无私有网段、内部域名、内部路径、Agent/沙箱标识（`release-check.sh` 自动检查）
- [ ] 无 `.env`、`.devdb/`、`bin/`、`dist/`、日志、kubeconfig、临时文件进入版本库或发布包
- [ ] `deploy/kustomize/secret.yaml` 仍全部是 `<CHANGE_ME_...>` 占位符
- [ ] 演示项目不包含真实仓库地址、Harbor 项目或凭据

## 4. 文档

- [ ] README 的「5 分钟安装」在干净环境可执行，三条命令内可打开控制台，且安装后能**验证登录**
- [ ] 首次登录两条路径已写明：生产 TLS 保持 `config.cookieSecure=true`；本地 HTTP 调试显式 `--set config.cookieSecure=false`（标注仅调试）
- [ ] `docs/quickstart.md` 覆盖 Helm OCI、本地 chart、kustomize、升级、卸载
- [ ] `docs/demo.md` 的 15 分钟流程与示例项目一致
- [ ] `docs/install-k3s.md`、`docs/deploy.md`、`docs/ai-spec.md`、`docs/security.md` 与实现一致
- [ ] 已知限制（M3 与 MVP 边界）在 README 中如实列出
- [ ] 文档中的示例域名、网段、镜像地址均可替换，且不含真实凭据

## 5. 真实环境验证（沙箱内无法完成）

- [ ] 全新 K3s `helm install` 成功，Ingress 打开控制台并登录
- [ ] `scripts/install-check.sh` 在目标环境通过（K3s 版本、StorageClass、IngressClass、Harbor）
- [ ] 演示项目走完接入 → 构建 → AI 表单 → 确认 → 部署 → 回滚（`docs/demo.md`）
- [ ] 部署 3 次产生 3 个 revision；回滚后 digest 与上一 revision 一致且未重新构建
- [ ] readiness/CrashLoop 失败自动回滚为 `ROLLED_BACK`；错误 imagePullSecret 显示可操作提示
- [ ] 配额不足在预检中止；凭证无法操作其他 namespace
- [ ] 多架构镜像（amd64/arm64）在目标节点可拉取并运行

## 6. 供应链与发布流水线

- [ ] 自构建快路径 `bash scripts/ship.sh` 可用：登录部署在 K3s 的 fast-cicd 服务，通过平台 Build API 触发 `Dockerfile` + `Dockerfile.runner` 构建并推送自定义 `vX.Y.Z` tag 到 CCR，校验两个 artifact 的 registry/repository/tag/digest；升级前将在线 Runner 标记 draining 并等待活跃构建结束（`--no-drain` 可跳过，`SHIP_DRAIN_TIMEOUT_SECONDS` 默认 1800），再执行 `helm upgrade --atomic --wait --reuse-values`，校验 Helm 状态、Deployment 镜像、`/healthz`、`/readyz` 与 `/api/v1/version`（version/commit 与 tag 一致）后才推送 `v*` tag
- [ ] `scripts/ship.sh --dry-run` 可打印完整计划；构建由 K3s 内 `fast-cicd-runner`（rootless BuildKit + 持久缓存）执行，本机无需 Docker/buildx/buildctl
- [ ] 平台中存在 `fast-cicd` 项目（源码凭证 `git_read` + CCR `registry_push` 凭证）；首次可用 `FAST_CICD_GITHUB_TOKEN` 自动引导，或手动创建项目后由脚本自动发现
- [ ] 发布锁（`SHIP_LOCK_DIR`，默认 `${TMPDIR:-/tmp}/fast-cicd-ship.lock`）防止本机并发发布；同一 `vX.Y.Z` 只对应一个 git commit，版本不可变
- [ ] `v*` tag 不再自动触发 GitHub 重型发布；`.github/workflows/release.yml` 仅 `workflow_dispatch` 手动触发，输入 `tag` 与 `platforms`（默认 `linux/amd64,linux/arm64`）后执行完整兜底
- [ ] `.goreleaser.yaml` 可生成 linux/darwin/windows × amd64/arm64 二进制、`checksums.txt` 与 SBOM
- [ ] `.github/workflows/release.yml` 在测试 tag 上手动触发跑通（如 `gh workflow run release.yml -f tag=v0.1.65-rc.1`）
- [ ] `release.yml` 的 `verify` job（gofmt/vet/build/test、gitleaks、helm lint/template、`node --check`、`release-check.sh`）通过，且 `binaries` / `images` / `chart` 均 `needs: verify`
- [ ] 流水线同时构建 `Dockerfile` 与 `Dockerfile.runner`，Runner 二进制版本随 `VERSION` 注入（无需以旧镜像为基底手工追加层）
- [ ] Release 附件包含 `checksums.txt`、各平台二进制、`fast-cicd-0.1.65.tgz`
- [ ] 全量兜底时镜像 `ghcr.io/s-khaon/fast-cicd:v0.1.65` 与 `ghcr.io/s-khaon/fast-cicd-runner:v0.1.65` 为多架构，带 SBOM/Provenance
- [ ] 同版本镜像仍推送到腾讯云 CCR（`IMAGE_REPO` / `RUNNER_IMAGE_REPO`），自建仓库覆盖方式未被移除
- [ ] Helm chart 推送 `oci://ghcr.io/s-khaon/charts/fast-cicd`（即 `oci://ghcr.io/<owner>/charts/fast-cicd`，`<owner>` 为 `s-khaon`）
- [ ] **首次发布后**在 GitHub Packages / 组织设置把 `fast-cicd`、`fast-cicd-runner`、`charts` 三个 package 设为 **public**
- [ ] 匿名拉取验证（不登录 ghcr.io）：`helm pull oci://ghcr.io/s-khaon/charts/fast-cicd --version 0.1.65 -d /tmp` 成功；`docker manifest inspect ghcr.io/s-khaon/fast-cicd:v0.1.65` 无需凭证即可读取
- [ ] `sha256sum -c checksums.txt` 校验通过
- [ ] `scripts/release-check.sh` 通过（含 workflow 静态断言与 gitleaks 仅扫描受跟踪/未忽略文件）
- [ ] （建议，后续版本）cosign 签名与 attestation

## 7. GitHub 仓库设置（需 owner 权限）

- [ ] 创建仓库并推送 `main`，确认 LICENSE 被识别为 Apache-2.0
- [ ] 开启 **Secret scanning** 与 **Push protection**
- [ ] 开启 Dependabot alerts / security updates（`dependabot.yml` 已提供）
- [ ] 开启 **Private vulnerability reporting** / Security Advisories
- [ ] 保护 `main`：要求 PR、至少 1 个 review、CI 全绿、禁止 force push
- [ ] 配置 DCO 检查（GitHub DCO app 或等价 CI 检查）
- [ ] 启用 Discussions（issue 模板会引导使用）
- [ ] 确认 `SECURITY.md` 与 `CODE_OF_CONDUCT.md` 中的示例邮箱已替换为真实邮箱
- [ ] 若组织/镜像名不是 `s-khaon`/`fast-cicd`，同步更新 chart 默认 `image.repository`、`runner.image.repository`、kustomize `images`、README、release footer 与 OCI 路径（`release-check.sh` 会断言当前默认值）

## 8. 发布步骤

### 8.1 日常快路径（推荐，使用部署在 K3s 的 fast-cicd 服务自构建）

```bash
# 1. 更新版本引用（VERSION、Chart.yaml、cmd/*/main.go、Dockerfile*、kustomize、文档与 CHANGELOG）并提交推送到 main
# 2. 发布前检查（ship.sh 默认也会执行；紧急调试可 --skip-checks）
bash scripts/release-check.sh

# 3. （首次）在平台准备 fast-cicd 项目：UI/API 创建并绑定 GitHub 源码凭证与 CCR registry_push 凭证，
#    或提供 FAST_CICD_GITHUB_TOKEN 与 registry 凭证相关环境变量让脚本自动引导；
#    若平台尚未包含自定义 tags 能力，先用手动 release.yml 等旧路径把平台升级到支持版本。

# 4. 快速发布（平台账号默认从集群 ConfigMap/Secret 读取 bootstrap 账号，也可显式指定）：
#    export FAST_CICD_EMAIL='<邮箱>' FAST_CICD_PASSWORD='<密码>'
# 平台 Build API 触发 Dockerfile + Dockerfile.runner（tags: v0.1.65）-> 校验 artifact
# -> Helm 原子升级 -> 健康校验 -> 推送 v0.1.65 tag
bash scripts/ship.sh

# 仅演练/查看计划（不检查、不登录、不构建、不部署、不打 tag）
bash scripts/ship.sh --dry-run --allow-dirty
```

- 默认 `FAST_CICD_URL=https://cicd.petpat.top`、`SHIP_NAMESPACE=default`、`SHIP_RELEASE_NAME=fast-cicd`；其他环境用环境变量或 `--namespace`/`--release` 覆盖。
- `--skip-deploy` 只构建并校验 artifact；`--no-tag` 跳过 tag；`--ref=REF` 指定远端构建 ref（默认 `main`）。
- 构建由 K3s 内 `fast-cicd-runner`（rootless BuildKit + 持久缓存）完成，本机只需 curl/python3 与 helm/kubectl；脚本等待构建完成后再升级，不会打断构建。
- 快路径只推 CCR、默认 amd64，满足日常控制面与内网 Runner 升级；不生成 GitHub Release、二进制与 OCI chart。
- 自定义 `tags` 需要平台版本包含对应 Build API 能力；首次升级可先手动触发 `release.yml`。

### 8.2 完整兜底（GitHub Actions 手动触发）

```bash
# 1. 确保 main 已合并且 tag 已存在并指向发布提交（快路径成功后已自动推送）
git tag -a v0.1.65 -m "fast-cicd v0.1.65"
git push origin v0.1.65

# 2. 手动触发完整发布（默认双架构、GHCR+CCR、Goreleaser/SBOM、OCI chart、GitHub Release）
gh workflow run release.yml -f tag=v0.1.65 -f platforms=linux/amd64,linux/arm64
gh run watch

# 3. 检查 draft release 附件与镜像
gh release view v0.1.65 --json isDraft,assets
docker buildx imagetools inspect ghcr.io/s-khaon/fast-cicd:v0.1.65

# 4. 发布 draft release，更新 CHANGELOG 链接与公告
```

## 9. 发布后

- [ ] 在干净 K3s 上按 README 重新安装一次（使用 OCI chart 与发布镜像）
- [ ] 验证升级与卸载流程（`docs/quickstart.md`）
- [ ] 记录已知问题；必要时发布 `0.1.65`
- [ ] 观察 issue/security 渠道，按 `SECURITY.md` 响应

## 待用户提供/确认

以下项目在当前沙箱内无法完成，发布前必须由仓库 owner 补齐：

1. GitHub 仓库地址与组织名（决定镜像、chart OCI 与文档链接）。
2. `security@fast-cicd.example.com`、`conduct@fast-cicd.example.com` 的真实邮箱。
3. 可用的 K3s、Harbor 与域名，用于真实集群验证。
4. GitHub 仓库安全设置（secret scanning、push protection、Advisories、分支保护、DCO）。
5. 正式镜像与 chart 的发布权限（`packages: write` / GHCR）。
