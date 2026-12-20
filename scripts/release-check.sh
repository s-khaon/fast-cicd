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
  # 默认镜像 tag 必须与 release 推送的 vX.Y.Z 一致（appVersion 本身不带 v 前缀）。
  if [ "$(printf '%s' "${off_render}" | grep -c ":v${version}")" -ge 3 ]; then
    info "默认镜像 tag 为 v${version}（与 release 推送一致）"
  else
    err "默认镜像 tag 不是 v${version}"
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

# 6. 发布流水线：控制面与 Runner 必须同时推送 multi-arch 镜像
release_yml=".github/workflows/release.yml"
if grep -q 'file: Dockerfile$' "${release_yml}" && grep -q 'file: Dockerfile.runner$' "${release_yml}"; then
  info "release.yml 同时构建 Dockerfile 与 Dockerfile.runner"
else
  err "release.yml 未同时构建控制面与 Runner 镜像"
fi
if [ "$(grep -c 'platforms: linux/amd64,linux/arm64' "${release_yml}")" -ge 2 ]; then
  info "release.yml 两个镜像均为 multi-arch"
else
  err "release.yml 不是两个 multi-arch 构建"
fi
if grep -q 'RUNNER_IMAGE_REPO: ' "${release_yml}" \
  && grep -q 'RUNNER_IMAGE_REPO}:${GITHUB_REF_NAME}' "${release_yml}" \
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

# 7. SPDX 与密钥扫描
bash scripts/check-spdx.sh >/dev/null && info "SPDX 头通过" || err "SPDX 头缺失"
if command -v gitleaks >/dev/null 2>&1; then
  gitleaks detect --source . --no-git --config .gitleaks.toml --redact --no-banner \
    && info "gitleaks 零命中" || err "gitleaks 发现疑似密钥"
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
