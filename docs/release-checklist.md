# 发布前检查清单

适用版本：v0.1.40。自动检查：`bash scripts/release-check.sh`；人工检查按下表逐项确认。

## 1. 版本与产物

- [ ] `VERSION`、`Makefile`、`deploy/helm/fast-cicd/Chart.yaml`、`cmd/*/main.go`、`Dockerfile*`、`deploy/kustomize/kustomization.yaml` 均为 `0.1.40`
- [ ] `CHANGELOG.md` 的 `0.1.40` 段落完整，日期正确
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

- [ ] `.goreleaser.yaml` 可生成 linux/darwin/windows × amd64/arm64 二进制、`checksums.txt` 与 SBOM
- [ ] `.github/workflows/release.yml` 在测试 tag 上跑通（建议先 `v0.1.40-rc.1`）
- [ ] `release.yml` 的 `verify` job（gofmt/vet/build/test、gitleaks、helm lint/template、`node --check`、`release-check.sh`）通过，且 `binaries` / `images` / `chart` 均 `needs: verify`
- [ ] 流水线同时构建 `Dockerfile` 与 `Dockerfile.runner`，Runner 二进制版本随 `VERSION` 注入（无需以旧镜像为基底手工追加层）
- [ ] Release 附件包含 `checksums.txt`、各平台二进制、`fast-cicd-0.1.40.tgz`
- [ ] 镜像 `ghcr.io/s-khaon/fast-cicd:v0.1.40` 与 `ghcr.io/s-khaon/fast-cicd-runner:v0.1.40` 为多架构，带 SBOM/Provenance
- [ ] 同版本镜像仍推送到腾讯云 CCR（`IMAGE_REPO` / `RUNNER_IMAGE_REPO`），自建仓库覆盖方式未被移除
- [ ] Helm chart 推送 `oci://ghcr.io/s-khaon/charts/fast-cicd`（即 `oci://ghcr.io/<owner>/charts/fast-cicd`，`<owner>` 为 `s-khaon`）
- [ ] **首次发布后**在 GitHub Packages / 组织设置把 `fast-cicd`、`fast-cicd-runner`、`charts` 三个 package 设为 **public**
- [ ] 匿名拉取验证（不登录 ghcr.io）：`helm pull oci://ghcr.io/s-khaon/charts/fast-cicd --version 0.1.40 -d /tmp` 成功；`docker manifest inspect ghcr.io/s-khaon/fast-cicd:v0.1.40` 无需凭证即可读取
- [ ] `sha256sum -c checksums.txt` 校验通过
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

```bash
# 1. 最终检查
bash scripts/release-check.sh

# 2. 打标签（DCO 不适用于 tag；确保 main 已合并）
git tag -a v0.1.40 -m "fast-cicd v0.1.40"
git push origin v0.1.40

# 3. 等待 release workflow 完成，检查 draft release 附件与镜像
gh release view v0.1.40 --json assets
docker buildx imagetools inspect ghcr.io/s-khaon/fast-cicd:v0.1.40

# 4. 发布 draft release，更新 CHANGELOG 链接与公告
```

## 9. 发布后

- [ ] 在干净 K3s 上按 README 重新安装一次（使用 OCI chart 与发布镜像）
- [ ] 验证升级与卸载流程（`docs/quickstart.md`）
- [ ] 记录已知问题；必要时发布 `0.1.40`
- [ ] 观察 issue/security 渠道，按 `SECURITY.md` 响应

## 待用户提供/确认

以下项目在当前沙箱内无法完成，发布前必须由仓库 owner 补齐：

1. GitHub 仓库地址与组织名（决定镜像、chart OCI 与文档链接）。
2. `security@fast-cicd.example.com`、`conduct@fast-cicd.example.com` 的真实邮箱。
3. 可用的 K3s、Harbor 与域名，用于真实集群验证。
4. GitHub 仓库安全设置（secret scanning、push protection、Advisories、分支保护、DCO）。
5. 正式镜像与 chart 的发布权限（`packages: write` / GHCR）。
