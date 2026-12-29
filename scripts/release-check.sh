#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# 发布前检查：版本一致性、许可证/社区文件、格式、静态检查、测试、清单、SPDX 与密钥扫描。
# 用法：bash scripts/release-check.sh
set -euo pipefail
cd "$(dirname "$0")/.."

fail=0
info() { printf '[ok]   %s\n' "$*"; }
warn() { printf '[warn] %s\n' "$*"; }
err()  { printf '[fail] %s\n' "$*"; fail=1; }

version="$(tr -d '[:space:]' < VERSION)"
info "VERSION=${version}"

# 1. 版本一致性
check_contains() {
  local file="$1" needle="$2"
  if grep -q -- "${needle}" "${file}"; then
    info "${file} 包含 ${needle}"
  else
    err "${file} 缺少 ${needle}"
  fi
}
check_contains Makefile 'VERSION ?= $(shell cat VERSION)'
check_contains deploy/helm/fast-cicd/Chart.yaml "version: ${version}"
check_contains deploy/helm/fast-cicd/Chart.yaml "appVersion: \"${version}\""
check_contains cmd/fast-cicd/main.go "version = \"${version}\""
check_contains cmd/runner/main.go "version = \"${version}\""
check_contains Dockerfile "ARG VERSION=${version}"
check_contains Dockerfile.runner "ARG VERSION=${version}"
check_contains deploy/kustomize/kustomization.yaml "newTag: v${version}"
if grep -rn '0\.1\.0-m[0-9]' --include='*.go' --include='*.yaml' --include='*.yml' \
  --include='*.md' --include='Makefile' --include='Dockerfile*' . | grep -v '^./bin/' >/dev/null; then
  err "发现里程碑版本号残留（0.1.0-mN）"
fi

# 2. 许可证与社区文件
for file in LICENSE NOTICE CONTRIBUTING.md CODE_OF_CONDUCT.md SECURITY.md CHANGELOG.md ROADMAP.md; do
  [ -s "${file}" ] && info "${file} 存在" || err "${file} 缺失"
done
grep -q "Apache License" LICENSE && info "LICENSE 为 Apache-2.0" || err "LICENSE 不是 Apache-2.0"
grep -q "Signed-off-by" CONTRIBUTING.md && info "CONTRIBUTING 含 DCO 说明" || err "CONTRIBUTING 缺少 DCO 说明"

# 3. 演示与示例
for dir in examples/demo-node examples/demo-go examples/helm; do
  [ -d "${dir}" ] && info "${dir} 存在" || err "${dir} 缺失"
done

# 4. 格式与静态检查
if [ -n "$(gofmt -l .)" ]; then
  err "gofmt 未通过：$(gofmt -l . | tr '\n' ' ')"
else
  info "gofmt 通过"
fi
go vet ./... && info "go vet 通过" || err "go vet 失败"
go build ./... && info "go build 通过" || err "go build 失败"
go test ./... >/dev/null && info "go test 通过" || err "go test 失败"
if command -v node >/dev/null 2>&1; then
  node --check internal/api/web/app.js && info "前端语法通过" || err "前端语法失败"
  node --check examples/demo-node/server.js && info "demo-node 语法通过" || err "demo-node 语法失败"
else
  warn "未安装 node，跳过前端语法检查"
fi

# 演示项目可独立构建（examples/demo-go 是独立 module）
if (cd examples/demo-go && go vet ./...) 2>/dev/null; then
  info "demo-go 可构建"
else
  err "demo-go 构建失败"
fi

# 5. 清单
if command -v helm >/dev/null 2>&1; then
  helm lint deploy/helm/fast-cicd >/dev/null && info "helm lint 通过" || err "helm lint 失败"
  helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 >/dev/null \
    && info "helm template 通过" || err "helm template 失败"

  # P1-lite 渲染断言：关闭时零残留；开启时 upgrader SA 继承 imagePullSecrets；
  # namespace/deployment 只允许留空或等于实际值，其他值必须 fail。
  off_render="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0)"
  # 镜像行取值：兼容带引号的 image: 行（只渲染控制面/Runner 模板，不含 postgres）。
  images_of() { printf '%s\n' "$1" | awk '/^[[:space:]]*image:[[:space:]]/{gsub(/"/, "", $2); print $2}'; }

  # 默认镜像 tag 必须与 release 推送的 vX.Y.Z 一致（appVersion 本身不带 v 前缀）。
  ctl_images="$(images_of "$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd \
    --kube-version 1.30.0 --show-only templates/deployment.yaml)")"
  if [ -n "${ctl_images}" ] && [ -z "$(printf '%s\n' "${ctl_images}" | grep -v ":v${version}\$" || true)" ]; then
    info "默认控制面镜像以 :v${version} 结尾"
  else
    err "默认控制面镜像未以 :v${version} 结尾：$(printf '%s' "${ctl_images}" | tr '\n' ' ')"
  fi
  if [ -n "${ctl_images}" ] && [ -z "$(printf '%s\n' "${ctl_images}" | grep -v '^ghcr\.io/s-khaon/fast-cicd:' || true)" ]; then
    info "默认控制面镜像来自公开 GHCR"
  else
    err "默认控制面镜像不是 ghcr.io/s-khaon/fast-cicd：$(printf '%s' "${ctl_images}" | tr '\n' ' ')"
  fi
  runner_images="$(images_of "$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd \
    --kube-version 1.30.0 --show-only templates/runner.yaml)")"
  if [ -n "${runner_images}" ] && [ -z "$(printf '%s\n' "${runner_images}" | grep -v ":v${version}\$" || true)" ]; then
    info "默认 Runner 镜像以 :v${version} 结尾"
  else
    err "默认 Runner 镜像未以 :v${version} 结尾：$(printf '%s' "${runner_images}" | tr '\n' ' ')"
  fi
  if [ -n "${runner_images}" ] && [ -z "$(printf '%s\n' "${runner_images}" | grep -v '^ghcr\.io/s-khaon/fast-cicd-runner:' || true)" ]; then
    info "默认 Runner 镜像来自公开 GHCR"
  else
    err "默认 Runner 镜像不是 ghcr.io/s-khaon/fast-cicd-runner：$(printf '%s' "${runner_images}" | tr '\n' ' ')"
  fi

  # 显式 image.tag / runner.image.tag 仍然优先于默认值。
  override_ctl="$(images_of "$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd \
    --kube-version 1.30.0 --show-only templates/deployment.yaml --set image.tag=custom)")"
  if [ -n "${override_ctl}" ] && [ -z "$(printf '%s\n' "${override_ctl}" | grep -v ':custom$' || true)" ]; then
    info "显式 image.tag=custom 覆盖默认控制面 tag"
  else
    err "显式 image.tag=custom 未生效：$(printf '%s' "${override_ctl}" | tr '\n' ' ')"
  fi
  override_runner="$(images_of "$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd \
    --kube-version 1.30.0 --show-only templates/runner.yaml --set runner.image.tag=custom)")"
  if [ -n "${override_runner}" ] && [ -z "$(printf '%s\n' "${override_runner}" | grep -v ':custom$' || true)" ]; then
    info "显式 runner.image.tag=custom 覆盖默认 Runner tag"
  else
    err "显式 runner.image.tag=custom 未生效：$(printf '%s' "${override_runner}" | tr '\n' ' ')"
  fi
  # 显式写成带 v 的 tag（vX.Y.Z）时不得重复加 v。
  explicit_v="$(images_of "$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd \
    --kube-version 1.30.0 --show-only templates/deployment.yaml --set image.tag=v${version})")"
  if [ -n "${explicit_v}" ] && [ -z "$(printf '%s\n' "${explicit_v}" | grep -v ":v${version}\$" || true)" ]; then
    info "显式 image.tag=v${version} 不重复加 v 前缀"
  else
    err "显式 image.tag=v${version} 渲染异常：$(printf '%s' "${explicit_v}" | tr '\n' ' ')"
  fi
  if printf '%s' "${off_render}" | grep -q 'self-dispatch\|self-upgrader'; then
    err "selfManagement.lite=false 仍渲染了自升级对象"
  else
    info "selfManagement.lite=false 无自升级对象"
  fi
  self_render="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set selfManagement.lite.enabled=true \
    --set imagePullSecrets[0].name=private-registry)"
  if printf '%s' "${self_render}" | grep -q 'name: fast-cicd-self-upgrader'; then
    info "selfManagement.lite=true 渲染 upgrader SA"
  else
    err "selfManagement.lite=true 缺少 upgrader SA"
  fi
  self_sa="$(printf '%s' "${self_render}" | awk '/^kind: ServiceAccount/{sa=1} sa&&/name: fast-cicd-self-upgrader/{found=1} found&&/imagePullSecrets:/{print "ok"; exit}')"
  if [ "${self_sa}" = "ok" ]; then
    info "upgrader SA 继承 imagePullSecrets"
  else
    err "upgrader SA 未继承 imagePullSecrets"
  fi
  if helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set selfManagement.lite.enabled=true \
    --set selfManagement.lite.namespace=fast-cicd >/dev/null 2>&1; then
    info "lite.namespace 等于安装 namespace 时允许"
  else
    err "lite.namespace 等于安装 namespace 时不应失败"
  fi
  if ns_out="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set selfManagement.lite.enabled=true \
    --set selfManagement.lite.namespace=other-ns 2>&1)"; then
    err "lite.namespace 与安装 namespace 不同时必须失败"
  elif printf '%s' "${ns_out}" | grep -q 'must be empty or equal'; then
    info "lite.namespace 不同时 chart fail"
  else
    err "lite.namespace fail 信息不明确"
  fi
  if helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set selfManagement.lite.enabled=true \
    --set selfManagement.lite.deployment=fast-cicd >/dev/null 2>&1; then
    info "lite.deployment 等于 fullname 时允许"
  else
    err "lite.deployment 等于 fullname 时不应失败"
  fi
  if dep_out="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set selfManagement.lite.enabled=true \
    --set selfManagement.lite.deployment=custom-fast-cicd 2>&1)"; then
    err "lite.deployment 不等于 fullname 时必须失败"
  elif printf '%s' "${dep_out}" | grep -q 'must be empty or equal'; then
    info "lite.deployment 不同时 chart fail"
  else
    err "lite.deployment fail 信息不明确"
  fi

  # nil 保护：模拟 `helm upgrade --reuse-values` 复用旧 values（不含 0.1.6 新增的
  # selfManagement / lite / jobPolicy）时必须正常渲染，而不是 nil pointer。
  for null_case in \
    "selfManagement=null" \
    "selfManagement.lite=null" \
    "selfManagement.lite.jobPolicy=null"; do
    if helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
      --set "${null_case}" >/dev/null 2>&1; then
      info "--set ${null_case} 渲染成功"
    else
      err "--set ${null_case} 触发 nil pointer"
    fi
  done
  if helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set selfManagement.lite.enabled=true --set selfManagement.lite.jobPolicy=null 2>/dev/null \
    | grep -q 'name: fast-cicd-self-upgrader'; then
    info "jobPolicy 缺失时开启态仍渲染 upgrader SA/Role"
  else
    err "jobPolicy 缺失时开启态渲染不完整"
  fi
  legacy_values="$(mktemp)"
  printf 'ingress:\n  host: fast-cicd.example.com\n' > "${legacy_values}"
  if helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    -f "${legacy_values}" >/dev/null 2>&1; then
    info "不含 selfManagement 的旧 values 文件渲染成功"
  else
    err "不含 selfManagement 的旧 values 文件渲染失败"
  fi
  rm -f "${legacy_values}"

  # 数据备份：默认零对象；开启时创建独立 PVC+CronJob；preUpgrade 复用同一脚本并渲染 hook Job。
  backup_off="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0)"
  if printf '%s' "${backup_off}" | grep -q 'app.kubernetes.io/component: backup'; then
    err "backup 默认关闭时仍渲染了备份对象"
  else
    info "backup 默认关闭时无备份对象"
  fi
  backup_on="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set backup.enabled=true)"
  if printf '%s' "${backup_on}" | grep -q 'kind: CronJob' \
    && printf '%s' "${backup_on}" | grep -q 'kind: PersistentVolumeClaim' \
    && printf '%s' "${backup_on}" | grep -q 'pg_restore --list'; then
    info "backup.enabled=true 渲染 PVC/CronJob 且包含可恢复性校验"
  else
    err "backup.enabled=true 渲染不完整"
  fi
  backup_pre="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set backup.enabled=true --set backup.preUpgrade.enabled=true)"
  if printf '%s' "${backup_pre}" | grep -q '"helm.sh/hook": pre-upgrade' \
    && printf '%s' "${backup_pre}" | grep -q 'name: fast-cicd-pre-upgrade'; then
    info "backup.preUpgrade.enabled=true 渲染 pre-upgrade hook Job"
  else
    err "backup.preUpgrade.enabled=true 缺少 hook Job"
  fi
  backup_pre_only="$(helm template fast-cicd deploy/helm/fast-cicd --namespace fast-cicd --kube-version 1.30.0 \
    --set backup.preUpgrade.enabled=true)"
  if printf '%s' "${backup_pre_only}" | grep -q 'kind: PersistentVolumeClaim' \
    && printf '%s' "${backup_pre_only}" | grep -q '"helm.sh/hook": pre-upgrade'; then
    info "仅开启 preUpgrade 时仍创建 PVC 与 hook Job"
  else
    err "仅开启 preUpgrade 时缺少 PVC 或 hook Job"
  fi
else
  warn "未安装 helm，跳过 chart 校验"
fi
if command -v kubectl >/dev/null 2>&1; then
  kubectl kustomize deploy/kustomize >/dev/null && info "kustomize 通过（kubectl）" || err "kustomize 失败"
elif command -v kustomize >/dev/null 2>&1; then
  kustomize build deploy/kustomize >/dev/null && info "kustomize 通过（kustomize）" || err "kustomize 失败"
else
  warn "未安装 kubectl/kustomize，跳过 kustomize 校验"
fi

# 6. 发布流水线：v* tag 不再自动触发；release.yml 仅手动 workflow_dispatch 兜底完整发布
release_yml=".github/workflows/release.yml"
if grep -q '^  workflow_dispatch:' "${release_yml}" \
  && ! grep -q '^  push:' "${release_yml}" \
  && grep -qF 'ref: ${{ inputs.tag }}' "${release_yml}"; then
  info "release.yml 仅支持手动 workflow_dispatch，并 checkout 输入 tag"
else
  err "release.yml 必须仅手动 workflow_dispatch 触发并 checkout 输入 tag"
fi
if grep -q 'file: Dockerfile$' "${release_yml}" && grep -q 'file: Dockerfile.runner$' "${release_yml}"; then
  info "release.yml 同时构建 Dockerfile 与 Dockerfile.runner"
else
  err "release.yml 未同时构建控制面与 Runner 镜像"
fi
if [ "$(grep -cF 'platforms: ${{ inputs.platforms }}' "${release_yml}")" -ge 2 ] \
  && grep -qF 'default: "linux/amd64,linux/arm64"' "${release_yml}"; then
  info "release.yml 两个镜像均由 platforms 输入驱动，默认 multi-arch"
else
  err "release.yml 不是两个受 platforms 输入控制的 multi-arch 构建"
fi
if grep -q 'RUNNER_IMAGE_REPO: ' "${release_yml}" \
  && grep -qF 'RUNNER_IMAGE_REPO}:${tag}' "${release_yml}" \
  && grep -qF 'RUNNER_IMAGE_REPO}:${RELEASE_TAG}' "${release_yml}" \
  && grep -q 'file: Dockerfile.runner' "${release_yml}"; then
  info "Runner 使用独立仓库并复用同一版本 tag"
else
  err "Runner 镜像仓库或 tag 规则未配置"
fi
if [ "$(grep -c 'VERSION=${{ steps.meta.outputs.version }}' "${release_yml}")" -ge 2 ] \
  && grep -q 'X main.version=${VERSION}' Dockerfile.runner; then
  info "两个镜像都注入同一 VERSION，Runner 二进制版本随 tag"
else
  err "Runner 镜像未注入 VERSION 或 Dockerfile.runner 未写入版本"
fi
# tag 规则必须仍是 vX.Y.Z：手动输入已存在 tag 并 checkout，镜像 tag 与 chart 默认值一致。
app_version="$(awk -F'"' '/^appVersion:/{print $2}' deploy/helm/fast-cicd/Chart.yaml)"
if grep -qF 'RELEASE_TAG: ${{ inputs.tag }}' "${release_yml}" \
  && grep -qF 'tag="${RELEASE_TAG}"' "${release_yml}" \
  && grep -qF 'version="${tag#v}"' "${release_yml}" \
  && grep -qF 'IMAGE_REPO}:${tag}' "${release_yml}" \
  && grep -qF 'RUNNER_IMAGE_REPO}:${tag}' "${release_yml}" \
  && [ "v${app_version}" = "v${version}" ]; then
  info "release.yml tag 输入规则为 vX.Y.Z，与 chart 默认 v${app_version} 一致"
else
  err "release.yml tag 输入或规则与 chart 默认（v${app_version}）不一致"
fi

# 6.1 默认安装链路防漂移：chart/kustomize/文档/发布流水线必须指向公开 GHCR，同时保留 CCR 覆盖能力。
chart_values="deploy/helm/fast-cicd/values.yaml"
if grep -q '^  repository: ghcr\.io/s-khaon/fast-cicd$' "${chart_values}" \
  && grep -q '^    repository: ghcr\.io/s-khaon/fast-cicd-runner$' "${chart_values}"; then
  info "chart 默认控制面/Runner 镜像指向公开 GHCR"
else
  err "chart 默认镜像不是 ghcr.io/s-khaon/{fast-cicd,fast-cicd-runner}"
fi
if grep -q '^  cookieSecure: true$' "${chart_values}"; then
  info "config.cookieSecure 默认保持 true"
else
  err "config.cookieSecure 默认必须是 true（HTTP 调试用 --set config.cookieSecure=false 覆盖）"
fi
if grep -q 'name: ghcr\.io/s-khaon/fast-cicd$' deploy/kustomize/kustomization.yaml \
  && grep -q 'name: ghcr\.io/s-khaon/fast-cicd-runner$' deploy/kustomize/kustomization.yaml \
  && grep -q 'image: ghcr\.io/s-khaon/fast-cicd:v' deploy/kustomize/deployment.yaml \
  && grep -q 'image: ghcr\.io/s-khaon/fast-cicd-runner:v' deploy/kustomize/runner.yaml; then
  info "kustomize 默认镜像指向公开 GHCR"
else
  err "kustomize 默认镜像未指向 ghcr.io/s-khaon"
fi
chart_oci='oci://ghcr.io/s-khaon/charts/fast-cicd'
for doc in README.md docs/quickstart.md docs/demo.md docs/development.md docs/release-checklist.md .goreleaser.yaml; do
  if grep -qF "${chart_oci}" "${doc}"; then
    info "${doc} 使用实际 chart OCI 路径"
  else
    err "${doc} 缺少 ${chart_oci}"
  fi
done
if grep -rn 'ghcr\.io/fast-cicd/' --include='*.md' --include='*.yaml' --include='*.yml' \
  --include='*.toml' . 2>/dev/null | grep -v '^./bin/' >/dev/null; then
  err "存在不存在的 ghcr.io/fast-cicd/* 路径（应为 ghcr.io/s-khaon/*）"
else
  info "未发现不存在的 ghcr.io/fast-cicd/* 路径"
fi
if grep -qF -- '--set config.cookieSecure=false' README.md \
  && grep -qF -- '--set config.cookieSecure=false' docs/quickstart.md; then
  info "README/quickstart 写明本地 HTTP 调试需关闭 cookieSecure"
else
  err "README/quickstart 缺少 --set config.cookieSecure=false 的调试路径"
fi
if grep -qE '^  verify:' "${release_yml}" \
  && [ "$(grep -cE '^    needs: .*verify' "${release_yml}")" -ge 4 ]; then
  info "release.yml 有 verify 门禁，所有发布 job 均 needs verify"
else
  err "release.yml 缺少 verify 门禁或发布 job 未 needs verify"
fi
if grep -q 'name: login ghcr' "${release_yml}" \
  && grep -qF 'GHCR_IMAGE_REPO: ghcr.io/${{ github.repository_owner }}/fast-cicd' "${release_yml}" \
  && grep -qF 'GHCR_RUNNER_IMAGE_REPO: ghcr.io/${{ github.repository_owner }}/fast-cicd-runner' "${release_yml}" \
  && grep -qF '${GHCR_IMAGE_REPO}:${tag}' "${release_yml}" \
  && grep -qF '${GHCR_RUNNER_IMAGE_REPO}:${tag}' "${release_yml}" \
  && grep -qF '${GHCR_IMAGE_REPO}:${RELEASE_TAG}' "${release_yml}" \
  && grep -qF '${GHCR_RUNNER_IMAGE_REPO}:${RELEASE_TAG}' "${release_yml}"; then
  info "release.yml 推送控制面与 Runner 到 GHCR"
else
  err "release.yml 未同时推送控制面与 Runner 到 GHCR"
fi
if grep -qE '^  IMAGE_REPO: ccr\.ccs\.tencentyun\.com/skhaon/fast-cicd$' "${release_yml}" \
  && grep -qE '^  RUNNER_IMAGE_REPO: ccr\.ccs\.tencentyun\.com/skhaon/fast-cicd-runner$' "${release_yml}"; then
  info "release.yml 保留 CCR 推送"
else
  err "release.yml 丢失 CCR 推送（自建仓库覆盖能力不得删除）"
fi
if grep -qF 'oci://ghcr.io/${{ github.repository_owner }}/charts' "${release_yml}" \
  && grep -qE '^  packages: write$' "${release_yml}"; then
  info "release.yml 推送 chart 到 ghcr.io/<owner>/charts 且具备 packages: write"
else
  err "release.yml chart OCI 路径或 packages: write 缺失"
fi
if grep -q 'gitleaks detect' "${release_yml}" \
  && grep -q 'scripts/release-check.sh' "${release_yml}" \
  && grep -q 'node --check' "${release_yml}" \
  && grep -q 'helm lint' "${release_yml}"; then
  info "verify 门禁包含 gitleaks/helm lint/node --check/release-check"
else
  err "verify 门禁缺少必要检查"
fi
if grep -q 'branches: \[main, feature\]' .github/workflows/ci.yml; then
  info "ci.yml 覆盖 main 与 feature push"
else
  err "ci.yml 未覆盖 feature push"
fi

# 6.2 日常快路径：通过部署在 K3s 的 fast-cicd 服务构建自身镜像 -> 校验 artifact -> Helm 原子升级 -> 健康校验 -> tag
ship_script="scripts/ship.sh"
if [ -f "${ship_script}" ] \
  && grep -qF 'FAST_CICD_URL' "${ship_script}" \
  && grep -qF '/api/v1/auth/login' "${ship_script}" \
  && grep -qF '/api/v1/spaces' "${ship_script}" \
  && grep -qF 'dockerfile_paths": ["Dockerfile", "Dockerfile.runner"]' "${ship_script}" \
  && grep -qF '"tags": [sys.argv[6]]' "${ship_script}" \
  && grep -qF 'verify_artifacts' "${ship_script}" \
  && grep -qF 'ccr.ccs.tencentyun.com/skhaon/fast-cicd' "${ship_script}" \
  && grep -qF 'run_cmd helm upgrade' "${ship_script}" \
  && grep -qF -- '--atomic' "${ship_script}" \
  && grep -qF '/healthz' "${ship_script}" \
  && grep -qF '/readyz' "${ship_script}" \
  && grep -qF '/api/v1/version' "${ship_script}" \
  && ! grep -qE 'docker buildx|buildctl|SHIP_BUILDKIT_ADDR' "${ship_script}"; then
  info "ship.sh 自构建快路径（K3s fast-cicd 构建 API、自定义 tag、artifact 校验、CCR、Helm 原子升级、健康检查）存在"
else
  err "ship.sh 缺失或自构建快路径关键步骤不完整"
fi

# 6.3 CLI 轻量发布：tag 推送后自动构建并上传 CLI Release 资产，供 /install.sh 使用
cli_release_yml=".github/workflows/cli-release.yml"
cli_goreleaser=".goreleaser.cli.yaml"
if [ -f "${cli_release_yml}" ] \
  && [ -f "${cli_goreleaser}" ] \
  && grep -qE '^  push:' "${cli_release_yml}" \
  && grep -qF -- '- "v*"' "${cli_release_yml}" \
  && grep -qF -- '--config .goreleaser.cli.yaml' "${cli_release_yml}" \
  && grep -qF 'gh release upload' "${cli_release_yml}" \
  && grep -qF 'contents: write' "${cli_release_yml}" \
  && grep -qF 'dist/fast-cicd_"${version}"_*.tar.gz' "${cli_release_yml}" \
  && grep -qF 'name_template' "${cli_goreleaser}" \
  && grep -qF 'checksums.txt' "${cli_goreleaser}"; then
  info "cli-release.yml tag 自动构建并上传 CLI 资产（goreleaser.cli.yaml）存在"
else
  err "cli-release.yml 缺失或 CLI 自动发布流程不完整"
fi

# 7. SPDX 与密钥扫描
bash scripts/check-spdx.sh >/dev/null && info "SPDX 头通过" || err "SPDX 头缺失"
if command -v gitleaks >/dev/null 2>&1; then
  # 仅扫描版本控制内文件（已跟踪 + 未忽略的新文件），避免本地被忽略的 .env.local 等误报。
  gitleaks_dir="$(mktemp -d)"
  if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    while IFS= read -r -d '' gitleaks_file; do
      [ -f "${gitleaks_file}" ] || continue
      mkdir -p "${gitleaks_dir}/$(dirname "${gitleaks_file}")"
      cp "${gitleaks_file}" "${gitleaks_dir}/${gitleaks_file}"
    done < <(git ls-files -z --cached --others --exclude-standard 2>/dev/null)
  else
    cp -R . "${gitleaks_dir}/repo"
    gitleaks_dir="${gitleaks_dir}/repo"
  fi
  if gitleaks detect --source "${gitleaks_dir}" --no-git --config .gitleaks.toml --redact --no-banner; then
    info "gitleaks 零命中"
  else
    err "gitleaks 发现疑似密钥"
  fi
  rm -rf "${gitleaks_dir}"
else
  warn "未安装 gitleaks，发布前必须在 CI 或本地补跑"
fi

# 8. 禁止出现的内部地址与占位符
# 仅检查文档/配置/源码文本，允许 localhost 与 RFC 5737 文档网段。
bad_patterns='(^|[^0-9])(10\.[0-9]+\.[0-9]+\.[0-9]+|192\.168\.[0-9]+\.[0-9]+|172\.(1[6-9]|2[0-9]|3[01])\.[0-9]+\.[0-9]+)'
if grep -rEn "${bad_patterns}" --include='*.go' --include='*.md' --include='*.yaml' --include='*.yml' \
  --include='*.sh' --include='*.tpl' --include='Dockerfile*' . 2>/dev/null | grep -v '^./bin/' >/dev/null; then
  err "发现私有网段地址（应使用 192.0.2.0/24、198.51.100.0/24、203.0.113.0/24）"
else
  info "未发现私有网段地址"
fi
if grep -rn 'agv2_\|/trae/shared\|trae\.internal' --include='*.go' --include='*.md' \
  --include='*.yaml' --include='*.yml' --include='*.sh' . 2>/dev/null \
  | grep -v '^./bin/' | grep -v '^./scripts/release-check.sh' >/dev/null; then
  err "发现内部路径或标识"
else
  info "未发现内部路径或标识"
fi

# 9. 联系邮箱占位符提醒（发布前必须替换）
if grep -q 'security@fast-cicd.example.com' SECURITY.md; then
  warn "SECURITY.md 仍使用示例邮箱 security@fast-cicd.example.com，发布前替换"
fi
if grep -q 'conduct@fast-cicd.example.com' CODE_OF_CONDUCT.md; then
  warn "CODE_OF_CONDUCT.md 仍使用示例邮箱 conduct@fast-cicd.example.com，发布前替换"
fi

if [ "${fail}" -ne 0 ]; then
  echo
  echo "发布前检查未通过，请修复 [fail] 项。"
  exit 1
fi
echo
echo "发布前自动检查通过；仍需人工核对 docs/release-checklist.md 中的仓库设置与真实集群验证。"
