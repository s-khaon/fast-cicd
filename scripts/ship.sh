#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# 自构建快速发布（日常主路径）：使用部署在 K3s 的本服务构建 fast-cicd 自身镜像。
#   1. 前置检查（默认 scripts/release-check.sh）与远端 ref 同步校验
#   2. 登录部署在 K3s 的 fast-cicd API，定位（首次可自动创建）fast-cicd 项目
#   3. 通过平台 Build API 触发自身构建：Dockerfile -> 控制面仓库，Dockerfile.runner -> -runner 仓库
#      并推送自定义 tag（默认 vX.Y.Z）到项目的 registry 凭证对应仓库（CCR）
#   4. 轮询构建直到 SUCCEEDED，校验两个 artifact 的 registry/repository/tag/digest
#   5. 将在线 Runner 标记 draining 并等待活跃构建结束，避免滚动重启把构建标记为 CANCELED
#   6. helm upgrade --atomic --wait --reuse-values 更新控制面与 Runner，并校验健康与版本
#   7. 成功后创建并推送 vX.Y.Z tag（v* tag 不再触发 GitHub 重型发布）
# 完整多架构（amd64+arm64）、GHCR、Goreleaser 二进制/校验和/SBOM、OCI chart 与 GitHub Release
# 使用手动兜底：gh workflow run release.yml -f tag=vX.Y.Z
#
# 远程构建由 K3s 中的 fast-cicd-runner（rootless BuildKit + 持久缓存）完成，本机只需 curl/python3
# 与 helm/kubectl（部署与健康校验）；镜像构建完成后再执行 helm upgrade，不会打断本次构建。
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "${ROOT_DIR}"

VERSION="$(tr -d '[:space:]' < VERSION)"
TAG="v${VERSION}"
IMAGE_REPO="${SHIP_IMAGE_REPO:-ccr.ccs.tencentyun.com/skhaon/fast-cicd}"
RUNNER_IMAGE_REPO="${SHIP_RUNNER_IMAGE_REPO:-ccr.ccs.tencentyun.com/skhaon/fast-cicd-runner}"
REGISTRY="${IMAGE_REPO%%/*}"
IMAGE_PATH="${IMAGE_REPO#*/}"
RUNNER_PATH="${RUNNER_IMAGE_REPO#*/}"
RELEASE_NAME="${SHIP_RELEASE_NAME:-fast-cicd}"
NAMESPACE="${SHIP_NAMESPACE:-default}"
HELM_TIMEOUT="${SHIP_HELM_TIMEOUT:-10m}"
ROLLOUT_TIMEOUT="${SHIP_ROLLOUT_TIMEOUT:-5m}"
HTTP_PORT="${SHIP_PORT_FORWARD_PORT:-18080}"
SERVICE_PORT="${SHIP_SERVICE_PORT:-80}"
SOURCE_URL="${SHIP_SOURCE_URL:-https://github.com/s-khaon/fast-cicd}"

FAST_CICD_URL="${FAST_CICD_URL:-https://cicd.petpat.top}"
FAST_CICD_URL="${FAST_CICD_URL%/}"
FAST_CICD_EMAIL="${FAST_CICD_EMAIL:-}"
FAST_CICD_PASSWORD="${FAST_CICD_PASSWORD:-}"
FAST_CICD_SPACE_ID="${FAST_CICD_SPACE_ID:-}"
FAST_CICD_PROJECT_ID="${FAST_CICD_PROJECT_ID:-}"
FAST_CICD_REPO_REF="${FAST_CICD_REPO_REF:-s-khaon/fast-cicd}"
FAST_CICD_GITHUB_TOKEN="${FAST_CICD_GITHUB_TOKEN:-}"
FAST_CICD_SOURCE_CREDENTIAL_ID="${FAST_CICD_SOURCE_CREDENTIAL_ID:-}"
FAST_CICD_REGISTRY_CREDENTIAL_ID="${FAST_CICD_REGISTRY_CREDENTIAL_ID:-}"
FAST_CICD_REGISTRY_USERNAME="${FAST_CICD_REGISTRY_USERNAME:-}"
FAST_CICD_REGISTRY_PASSWORD="${FAST_CICD_REGISTRY_PASSWORD:-}"
PROJECT_NAME="${SHIP_PROJECT_NAME:-fast-cicd}"
SOURCE_REF="${SHIP_SOURCE_REF:-main}"
BUILD_TIMEOUT_SECONDS="${SHIP_BUILD_TIMEOUT:-1800}"
POLL_INTERVAL="${SHIP_POLL_INTERVAL:-5}"
EXPECT_RUNNER="${SHIP_EXPECT_RUNNER:-1}"
DRAIN_TIMEOUT_SECONDS="${SHIP_DRAIN_TIMEOUT_SECONDS:-1800}"
LOCK_DIR="${SHIP_LOCK_DIR:-${TMPDIR:-/tmp}/fast-cicd-ship.lock}"

SKIP_CHECKS=0
SKIP_DEPLOY=0
SKIP_DRAIN=0
PUSH_TAG=1
ALLOW_DIRTY=0
DRY_RUN=0
LOCK_HELD=0
DRAINED_RUNNER_IDS=""
TMP_DIR=""
COOKIE_JAR=""
PORT_FORWARD_PID=""

SPACE_ID=""
PROJECT_ID=""
REGISTRY_CREDENTIAL_ID=""
SOURCE_CREDENTIAL_ID=""
BUILD_ID=""
API_BODY=""
ARTIFACT_SUMMARY=""

usage() {
  cat <<'EOF'
用法: bash scripts/ship.sh [选项]

使用部署在 K3s 的 fast-cicd 服务构建自身镜像并发布当前 VERSION（例如 0.1.64 -> tag v0.1.64）：
  release-check -> 平台 Build API 触发自身多 Dockerfile 构建 -> 校验 artifact
  -> Runner 排空并等待活跃构建结束 -> Helm 原子升级 -> 健康校验 -> 推送 tag

选项:
  --skip-checks      跳过 scripts/release-check.sh（默认执行完整发布前检查）
  --skip-deploy      只触发构建并校验产物，不执行 Helm 升级/健康检查
  --no-drain         升级前不排空 Runner、不等待活跃构建（紧急升级用）
  --no-tag           成功后不创建/推送 git tag
  --allow-dirty      允许工作区有未提交改动（仅调试；平台从远端 ref 构建，未提交改动不会进入镜像）
  --ref=REF          平台构建的远端 ref，默认 main（需已推送到 origin 且指向当前 HEAD）
  --dry-run          只打印执行计划，不执行检查/登录/构建/部署/tag
  --namespace=NS     Helm release 所在 namespace，默认 default（或 SHIP_NAMESPACE）
  --release=NAME     Helm release 名，默认 fast-cicd（或 SHIP_RELEASE_NAME）
  --timeout=DUR      Helm --atomic --wait 超时，默认 10m（或 SHIP_HELM_TIMEOUT）
  -h, --help         显示帮助

环境变量:
  FAST_CICD_URL                     已部署的 fast-cicd 服务地址（默认 https://cicd.petpat.top）
  FAST_CICD_EMAIL / FAST_CICD_PASSWORD
                                    平台登录账号；未设置时尝试从集群 ConfigMap/Secret 读取 bootstrap 账号
  FAST_CICD_SPACE_ID / FAST_CICD_PROJECT_ID
                                    已有项目时可直接指定空间/项目 UUID；默认自动查找或创建 fast-cicd 项目
  FAST_CICD_REPO_REF                项目对应的仓库（默认 s-khaon/fast-cicd）
  FAST_CICD_GITHUB_TOKEN            首次自动创建 GitHub 源码凭证/项目时使用
  FAST_CICD_SOURCE_CREDENTIAL_ID    复用已有源码凭证（git_read）
  FAST_CICD_REGISTRY_CREDENTIAL_ID  指定 registry_push 凭证；未设置时优先用项目绑定凭证，其次自动发现唯一凭证
  FAST_CICD_REGISTRY_USERNAME / FAST_CICD_REGISTRY_PASSWORD
                                    无可用 registry_push 凭证时自动创建（registry 由 SHIP_IMAGE_REPO 推导）
  SHIP_IMAGE_REPO / SHIP_RUNNER_IMAGE_REPO
                                    目标镜像仓库（默认腾讯云 CCR 的 fast-cicd[-runner]；Runner 必须为控制面仓库加 -runner）
  SHIP_SOURCE_REF                   平台构建的远端 ref，默认 main
  SHIP_BUILD_TIMEOUT                平台构建 timeout_seconds，默认 1800
  SHIP_EXPECT_RUNNER=1|0            是否要求 Runner Deployment 镜像也升级到目标 tag
  SHIP_DRAIN_TIMEOUT_SECONDS        升级前等待活跃构建结束的超时秒数，默认 1800
EOF
}

log()  { printf '[ship] %s\n' "$*"; }
warn() { printf '[ship][warn] %s\n' "$*" >&2; }
die()  { printf '[ship][fail] %s\n' "$*" >&2; exit 1; }

cmd_str() {
  local out="" arg
  for arg in "$@"; do
    out="${out}$(printf '%q ' "${arg}")"
  done
  printf '%s' "${out% }"
}

run_cmd() {
  printf '+ %s\n' "$(cmd_str "$@")"
  if [ "${DRY_RUN}" != "1" ]; then
    "$@"
  fi
}

cleanup() {
  if [ -n "${DRAINED_RUNNER_IDS}" ]; then
    undrain_runners_best_effort
  fi
  if [ -n "${PORT_FORWARD_PID}" ]; then
    kill "${PORT_FORWARD_PID}" 2>/dev/null || true
    wait "${PORT_FORWARD_PID}" 2>/dev/null || true
  fi
  if [ -n "${TMP_DIR}" ]; then
    rm -rf "${TMP_DIR}"
  fi
  if [ "${LOCK_HELD}" = "1" ]; then
    rm -rf "${LOCK_DIR}"
  fi
}
trap cleanup EXIT INT TERM

while [ $# -gt 0 ]; do
  case "$1" in
    --skip-checks) SKIP_CHECKS=1 ;;
    --skip-deploy) SKIP_DEPLOY=1 ;;
    --no-drain) SKIP_DRAIN=1 ;;
    --no-tag) PUSH_TAG=0 ;;
    --allow-dirty) ALLOW_DIRTY=1 ;;
    --dry-run) DRY_RUN=1 ;;
    --ref=*) SOURCE_REF="${1#*=}" ;;
    --namespace=*) NAMESPACE="${1#*=}" ;;
    --release=*) RELEASE_NAME="${1#*=}" ;;
    --timeout=*) HELM_TIMEOUT="${1#*=}" ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "未知参数: $1" ;;
  esac
  shift
done

[ -n "${VERSION}" ] || die "VERSION 为空"
printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' \
  || die "VERSION=${VERSION} 不是合法的语义化版本"
printf '%s' "${DRAIN_TIMEOUT_SECONDS}" | grep -Eq '^[0-9]+$' \
  || die "SHIP_DRAIN_TIMEOUT_SECONDS=${DRAIN_TIMEOUT_SECONDS} 必须是非负整数秒数"
[ -n "${SOURCE_REF}" ] || die "构建 ref 不能为空"
[ -n "${REGISTRY}" ] && [ "${REGISTRY}" != "${IMAGE_REPO}" ] && [ -n "${IMAGE_PATH}" ] \
  || die "SHIP_IMAGE_REPO=${IMAGE_REPO} 需包含 registry 主机与仓库路径（如 ccr.ccs.tencentyun.com/skhaon/fast-cicd）"
[ "${RUNNER_IMAGE_REPO}" = "${REGISTRY}/${IMAGE_PATH}-runner" ] \
  || die "SHIP_RUNNER_IMAGE_REPO 必须为 ${REGISTRY}/${IMAGE_PATH}-runner（平台按 Dockerfile.runner 后缀自动派生 Runner 仓库）"
[ -n "${RUNNER_PATH}" ] || die "无法推导 Runner 仓库路径"

chart_version="$(awk -F'"' '/^appVersion:/{print $2}' deploy/helm/fast-cicd/Chart.yaml)"
[ "${chart_version}" = "${VERSION}" ] \
  || die "Chart.yaml appVersion=${chart_version} 与 VERSION=${VERSION} 不一致"

command -v git >/dev/null 2>&1 || die "缺少依赖命令: git"
COMMIT="$(git rev-parse HEAD)"
SHORT_COMMIT="$(git rev-parse --short HEAD)"

branch="$(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)"
if [ "${branch}" != "main" ]; then
  warn "当前分支为 ${branch}，建议从 main 发布后再打 tag"
fi
if [ -n "$(git status --porcelain)" ]; then
  if [ "${ALLOW_DIRTY}" = "1" ]; then
    warn "工作区不干净（--allow-dirty）：平台从远端 ref 构建，未提交改动不会进入镜像"
  else
    die "工作区不干净；平台从远端 ref 构建，请先提交并推送（或使用 --allow-dirty 仅调试）"
  fi
fi
if git rev-parse -q --verify "refs/tags/${TAG}" >/dev/null 2>&1; then
  tag_commit="$(git rev-list -n 1 "refs/tags/${TAG}")"
  [ "${tag_commit}" = "${COMMIT}" ] \
    || die "tag ${TAG} 已指向 ${tag_commit}，与 HEAD ${COMMIT} 不一致；版本不可变，请提升 VERSION"
fi

if [ "${DRY_RUN}" != "1" ]; then
  if mkdir "${LOCK_DIR}" 2>/dev/null; then
    printf '%s\n' "$$" > "${LOCK_DIR}/pid"
    LOCK_HELD=1
  else
    old_pid="$(cat "${LOCK_DIR}/pid" 2>/dev/null || true)"
    if [ -n "${old_pid}" ] && ! kill -0 "${old_pid}" 2>/dev/null; then
      rm -rf "${LOCK_DIR}"
      mkdir "${LOCK_DIR}" || die "无法获取发布锁 ${LOCK_DIR}"
      printf '%s\n' "$$" > "${LOCK_DIR}/pid"
      LOCK_HELD=1
    else
      die "已有发布进程持有锁 ${LOCK_DIR}（pid=${old_pid:-unknown}）；确认无并发发布后可删除该目录"
    fi
  fi
  TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/fast-cicd-ship.XXXXXX")"
  COOKIE_JAR="${TMP_DIR}/cookies.txt"
  : > "${COOKIE_JAR}"
  chmod 600 "${COOKIE_JAR}"
fi

log "发布 ${TAG}（commit ${SHORT_COMMIT}，release=${RELEASE_NAME}，namespace=${NAMESPACE}）"
log "构建服务：${FAST_CICD_URL}（ref=${SOURCE_REF}，ref 对应远端仓库 ${FAST_CICD_REPO_REF}）"

if [ "${DRY_RUN}" != "1" ]; then
  for cmd in curl python3; do
    command -v "${cmd}" >/dev/null 2>&1 || die "缺少依赖命令: ${cmd}"
  done
fi
if [ "${SKIP_DEPLOY}" = "0" ] && [ "${DRY_RUN}" != "1" ]; then
  for cmd in helm kubectl; do
    command -v "${cmd}" >/dev/null 2>&1 || die "缺少依赖命令: ${cmd}"
  done
fi

if [ "${SKIP_CHECKS}" = "0" ]; then
  if [ "${DRY_RUN}" = "1" ]; then
    log "dry-run: 将执行 bash scripts/release-check.sh"
  else
    log "执行发布前检查：bash scripts/release-check.sh"
    bash scripts/release-check.sh
  fi
else
  warn "已跳过 release-check（--skip-checks）；请确保 CI 或本地已完成完整检查"
fi

# 平台从远端 ref 构建（不是本地工作区），因此要求 origin 上该 ref 指向当前 HEAD。
verify_remote_ref() {
  if [ "${DRY_RUN}" = "1" ]; then
    log "dry-run: git ls-remote origin 校验 ref=${SOURCE_REF} 指向 HEAD ${COMMIT}"
    return 0
  fi
  local query remote_sha
  case "${SOURCE_REF}" in
    refs/*) query="${SOURCE_REF}" ;;
    *) query="refs/heads/${SOURCE_REF}" ;;
  esac
  remote_sha="$(git ls-remote origin "${query}" 2>/dev/null | awk 'NR==1{print $1}')"
  if [ -z "${remote_sha}" ] && [ "${query}" = "refs/heads/${SOURCE_REF}" ]; then
    remote_sha="$(git ls-remote origin "refs/tags/${SOURCE_REF}^{}" 2>/dev/null | awk 'NR==1{print $1}')"
  fi
  if [ -z "${remote_sha}" ]; then
    warn "无法从 origin 解析 ref=${SOURCE_REF}；触发构建后将用 build.commit_sha 与 HEAD 比对"
    return 0
  fi
  if [ "${remote_sha}" != "${COMMIT}" ]; then
    die "origin 上 ${SOURCE_REF} 指向 ${remote_sha}，与本地 HEAD ${COMMIT} 不一致；请先推送提交，或用 --ref= 指定正确 ref"
  fi
  log "远端 ref ${SOURCE_REF} 与本地 HEAD 一致（${SHORT_COMMIT}）"
}
verify_remote_ref

# ---------- fast-cicd API 调用 ----------

api_request() {
  local method="$1" path="$2" body="${3:-}"
  local resp http
  if [ -n "${body}" ]; then
    resp="$(curl -sS --max-time 60 -b "${COOKIE_JAR}" -c "${COOKIE_JAR}" \
      -X "${method}" -H 'Content-Type: application/json' -d "${body}" \
      -w $'\n%{http_code}' "${FAST_CICD_URL}${path}")" || die "请求失败: ${method} ${path}"
  else
    resp="$(curl -sS --max-time 60 -b "${COOKIE_JAR}" -c "${COOKIE_JAR}" \
      -X "${method}" -w $'\n%{http_code}' "${FAST_CICD_URL}${path}")" || die "请求失败: ${method} ${path}"
  fi
  http="${resp##*$'\n'}"
  API_BODY="${resp%$'\n'*}"
  case "${http}" in
    2??) ;;
    *) die "API ${method} ${path} 返回 HTTP ${http}: ${API_BODY}" ;;
  esac
}

# 从 API_BODY 中取字段：参数为 Python 表达式，d 为已解析的 JSON。
api_field() {
  printf '%s' "${API_BODY}" | python3 -c '
import json, sys
d = json.load(sys.stdin)
value = eval(sys.argv[1], {"__builtins__": {}}, {"d": d})
print("" if value is None else value)
' "$1"
}

# 未显式提供账号时，从集群内 ConfigMap/Secret 读取 bootstrap 账号（只读，不回显密码）。
resolve_credentials() {
  if [ -z "${FAST_CICD_EMAIL}" ] && command -v kubectl >/dev/null 2>&1; then
    FAST_CICD_EMAIL="$(kubectl -n "${NAMESPACE}" get configmap "${RELEASE_NAME}" \
      -o go-template='{{index .data "FAST_CICD_BOOTSTRAP_EMAIL"}}' 2>/dev/null || true)"
  fi
  if [ -z "${FAST_CICD_PASSWORD}" ] && command -v kubectl >/dev/null 2>&1; then
    local encoded
    encoded="$(kubectl -n "${NAMESPACE}" get secret "${RELEASE_NAME}-secrets" \
      -o go-template='{{index .data "bootstrap-password"}}' 2>/dev/null || true)"
    if [ -n "${encoded}" ]; then
      FAST_CICD_PASSWORD="$(python3 -c '
import base64, sys
sys.stdout.write(base64.b64decode(sys.argv[1]).decode())
' "${encoded}")"
    fi
  fi
  [ -n "${FAST_CICD_EMAIL}" ] || die "缺少 FAST_CICD_EMAIL（且无法从集群 ConfigMap ${RELEASE_NAME} 读取）"
  [ -n "${FAST_CICD_PASSWORD}" ] || die "缺少 FAST_CICD_PASSWORD（且无法从集群 Secret ${RELEASE_NAME}-secrets 读取）"
}

login_fast_cicd() {
  resolve_credentials
  local body
  body="$(
    FAST_CICD_EMAIL="${FAST_CICD_EMAIL}" FAST_CICD_PASSWORD="${FAST_CICD_PASSWORD}" python3 -c '
import json, os
print(json.dumps({"email": os.environ["FAST_CICD_EMAIL"], "password": os.environ["FAST_CICD_PASSWORD"]}))
'
  )"
  api_request POST /api/v1/auth/login "${body}"
  log "已登录 fast-cicd（${FAST_CICD_EMAIL}）"
}

resolve_project() {
  api_request GET /api/v1/spaces
  local spaces
  spaces="$(printf '%s' "${API_BODY}" | python3 -c '
import json, sys
for item in json.load(sys.stdin).get("items") or []:
    print(item["id"])
')"
  [ -n "${spaces}" ] || die "当前账号没有可用空间，请设置 FAST_CICD_SPACE_ID"
  if [ -n "${FAST_CICD_PROJECT_ID}" ]; then
    PROJECT_ID="${FAST_CICD_PROJECT_ID}"
    SPACE_ID="${FAST_CICD_SPACE_ID:-$(printf '%s\n' "${spaces}" | head -n 1)}"
    return 0
  fi
  local space_id project_id candidate_space=""
  while IFS= read -r space_id; do
    [ -n "${space_id}" ] || continue
    if [ -n "${FAST_CICD_SPACE_ID}" ] && [ "${space_id}" != "${FAST_CICD_SPACE_ID}" ]; then
      continue
    fi
    [ -n "${candidate_space}" ] || candidate_space="${space_id}"
    api_request GET "/api/v1/spaces/${space_id}/projects"
    project_id="$(printf '%s' "${API_BODY}" | python3 -c '
import json, sys
repo_ref, name = sys.argv[1], sys.argv[2]
for item in json.load(sys.stdin).get("items") or []:
    if item.get("repo_ref") == repo_ref or item.get("name") == name:
        print(item["id"])
        break
' "${FAST_CICD_REPO_REF}" "${PROJECT_NAME}")"
    if [ -n "${project_id}" ]; then
      SPACE_ID="${space_id}"
      PROJECT_ID="${project_id}"
      return 0
    fi
  done <<< "${spaces}"
  SPACE_ID="${FAST_CICD_SPACE_ID:-${candidate_space}}"
  PROJECT_ID=""
}

ensure_source_credential() {
  if [ -n "${FAST_CICD_SOURCE_CREDENTIAL_ID}" ]; then
    SOURCE_CREDENTIAL_ID="${FAST_CICD_SOURCE_CREDENTIAL_ID}"
    return 0
  fi
  [ -n "${FAST_CICD_GITHUB_TOKEN}" ] \
    || die "未找到项目 ${PROJECT_NAME}（${FAST_CICD_REPO_REF}），且未设置 FAST_CICD_GITHUB_TOKEN；请先在平台创建项目并绑定 GitHub 源码凭证，或提供 token 由脚本首次创建"
  local body
  body="$(
    GH_TOKEN="${FAST_CICD_GITHUB_TOKEN}" python3 -c '
import json, os
print(json.dumps({"type": "git", "visibility": "space", "payload": {"token": os.environ["GH_TOKEN"]}}))
'
  )"
  api_request POST "/api/v1/spaces/${SPACE_ID}/credentials" "${body}"
  SOURCE_CREDENTIAL_ID="$(api_field 'd["id"]')"
  log "已创建 GitHub 源码凭证 ${SOURCE_CREDENTIAL_ID}"
}

discover_registry_credential() {
  if [ -n "${REGISTRY_CREDENTIAL_ID}" ]; then
    return 0
  fi
  if [ -n "${FAST_CICD_REGISTRY_USERNAME}" ] && [ -n "${FAST_CICD_REGISTRY_PASSWORD}" ]; then
    local body
    body="$(
      REG_SERVER="${REGISTRY}" REG_USER="${FAST_CICD_REGISTRY_USERNAME}" REG_PASS="${FAST_CICD_REGISTRY_PASSWORD}" python3 -c '
import json, os
print(json.dumps({
    "type": "registry",
    "visibility": "space",
    "payload": {
        "registry": os.environ["REG_SERVER"],
        "username": os.environ["REG_USER"],
        "password": os.environ["REG_PASS"],
    },
}))
'
    )"
    api_request POST "/api/v1/spaces/${SPACE_ID}/credentials" "${body}"
    REGISTRY_CREDENTIAL_ID="$(api_field 'd["id"]')"
    log "已创建镜像仓库凭证 ${REGISTRY_CREDENTIAL_ID}（${REGISTRY}）"
    return 0
  fi
  api_request GET "/api/v1/spaces/${SPACE_ID}/credentials"
  REGISTRY_CREDENTIAL_ID="$(printf '%s' "${API_BODY}" | python3 -c '
import json, sys
ids = []
for item in json.load(sys.stdin).get("items") or []:
    if item.get("type") != "registry" or item.get("revoked_at"):
        continue
    if "registry_push" not in (item.get("allowed_uses") or []):
        continue
    ids.append(item["id"])
if len(ids) == 1:
    print(ids[0])
elif len(ids) > 1:
    sys.stderr.write("找到多个可用的 registry_push 凭证，请通过 FAST_CICD_REGISTRY_CREDENTIAL_ID 指定\n")
    for item_id in ids:
        sys.stderr.write("  " + item_id + "\n")
    sys.exit(2)
')" || die "无法自动确定镜像仓库凭证"
  [ -n "${REGISTRY_CREDENTIAL_ID}" ] \
    || die "未找到可用的 registry_push 凭证；请在平台创建，或提供 FAST_CICD_REGISTRY_CREDENTIAL_ID 或 FAST_CICD_REGISTRY_USERNAME/PASSWORD"
}

ensure_project() {
  resolve_project
  if [ -n "${PROJECT_ID}" ]; then
    api_request GET "/api/v1/spaces/${SPACE_ID}/projects/${PROJECT_ID}"
    local status
    status="$(api_field 'd["project"]["status"]')"
    [ "${status}" = "READY" ] || die "项目状态为 ${status}，需为 READY 才能构建"
    if [ -z "${REGISTRY_CREDENTIAL_ID}" ]; then
      REGISTRY_CREDENTIAL_ID="$(api_field '(d.get("project") or {}).get("registry_credential_id") or ""')"
    fi
    log "使用已有项目 ${PROJECT_ID}（space=${SPACE_ID}，仓库 ${FAST_CICD_REPO_REF}）"
    return 0
  fi

  log "未找到项目 ${PROJECT_NAME}（${FAST_CICD_REPO_REF}），开始自动创建"
  if [ -z "${FAST_CICD_SOURCE_CREDENTIAL_ID}" ] && [ -z "${FAST_CICD_GITHUB_TOKEN}" ]; then
    die "未找到项目 ${PROJECT_NAME}（${FAST_CICD_REPO_REF}），且未设置 FAST_CICD_GITHUB_TOKEN；请先在平台创建项目并绑定 GitHub 源码凭证，或提供 token 由脚本首次创建"
  fi
  discover_registry_credential
  ensure_source_credential
  local body
  body="$(
    python3 -c '
import json, sys
print(json.dumps({
    "name": sys.argv[1],
    "source_kind": "github",
    "repo_ref": sys.argv[2],
    "default_branch": "main",
    "dockerfile_path": "Dockerfile",
    "credential_id": sys.argv[3],
    "registry_credential_id": sys.argv[4],
    "image_repository": sys.argv[5],
}))
' "${PROJECT_NAME}" "${FAST_CICD_REPO_REF}" "${SOURCE_CREDENTIAL_ID}" "${REGISTRY_CREDENTIAL_ID}" "${IMAGE_PATH}"
  )"
  api_request POST "/api/v1/spaces/${SPACE_ID}/projects" "${body}"
  PROJECT_ID="$(api_field 'd["project"]["id"]')"
  log "已创建项目 ${PROJECT_ID}（space=${SPACE_ID}，image_repository=${IMAGE_PATH}）"
}

ensure_registry_credential() {
  if [ -z "${REGISTRY_CREDENTIAL_ID}" ]; then
    discover_registry_credential
  fi
}

trigger_build() {
  local body
  body="$(
    python3 -c '
import json, sys
print(json.dumps({
    "ref": sys.argv[1],
    "registry_credential_id": sys.argv[2],
    "image_repository": sys.argv[3],
    "dockerfile_paths": ["Dockerfile", "Dockerfile.runner"],
    "build_args": {"VERSION": sys.argv[4], "COMMIT": sys.argv[5]},
    "tags": [sys.argv[6]],
    "timeout_seconds": int(sys.argv[7]),
}))
' "${SOURCE_REF}" "${REGISTRY_CREDENTIAL_ID}" "${IMAGE_PATH}" "${VERSION}" "${COMMIT}" "${TAG}" "${BUILD_TIMEOUT_SECONDS}"
  )"
  api_request POST "/api/v1/spaces/${SPACE_ID}/projects/${PROJECT_ID}/builds" "${body}"
  BUILD_ID="$(api_field 'd["build"]["id"]')"
  local deduplicated build_commit
  deduplicated="$(api_field 'd.get("deduplicated")')"
  build_commit="$(api_field 'd["build"]["commit_sha"]')"
  if [ "${build_commit}" != "${COMMIT}" ]; then
    # 远端 ref 与本地不一致时取消刚创建/复用的构建（若仍可取消）并中止发布。
    curl -sS --max-time 12 -b "${COOKIE_JAR}" -X POST \
      "${FAST_CICD_URL}/api/v1/builds/${BUILD_ID}/cancel" >/dev/null 2>&1 || true
    die "远端 ${SOURCE_REF} 对应提交 ${build_commit}，与本地 HEAD ${COMMIT} 不一致；请先推送提交或改用 --ref="
  fi
  if [ "${deduplicated}" = "True" ]; then
    log "复用幂等构建 ${BUILD_ID}（同 ref/commit/build_args/tags）"
  else
    log "已触发平台构建 ${BUILD_ID}（tags=${TAG}，Dockerfile + Dockerfile.runner）"
  fi
}

show_build_logs() {
  warn "构建日志（最近输出）："
  curl -sS --max-time 15 -b "${COOKIE_JAR}" "${FAST_CICD_URL}/api/v1/builds/${BUILD_ID}/logs" 2>/dev/null \
    | python3 -c '
import sys
count = 0
for line in sys.stdin:
    if not line.startswith("data: "):
        continue
    data = line[6:].rstrip("\n")
    if not data or data == "{}" or data.startswith("{\"status\""):
        continue
    print("  " + data.replace("\\n", "\n"))
    count += 1
if count == 0:
    print("  （暂无日志）")
' >&2 || true
}

wait_for_build() {
  local start now elapsed status last_status="" error_code error_detail
  start="$(date +%s)"
  while :; do
    api_request GET "/api/v1/builds/${BUILD_ID}"
    status="$(api_field 'd["build"]["status"]')"
    if [ "${status}" != "${last_status}" ]; then
      log "构建 ${BUILD_ID} 状态: ${status}"
      last_status="${status}"
    fi
    case "${status}" in
      SUCCEEDED)
        return 0
        ;;
      FAILED|TIMEOUT)
        error_code="$(api_field 'd["build"].get("error_code") or ""')"
        error_detail="$(api_field 'd["build"].get("error_detail") or ""')"
        warn "构建失败（${error_code}）：${error_detail}"
        show_build_logs
        die "平台构建 ${BUILD_ID} 未成功（状态 ${status}）"
        ;;
    esac
    now="$(date +%s)"
    elapsed=$((now - start))
    if [ "${elapsed}" -gt "$((BUILD_TIMEOUT_SECONDS + 300))" ]; then
      show_build_logs
      die "等待平台构建 ${BUILD_ID} 超时（${elapsed}s）"
    fi
    sleep "${POLL_INTERVAL}"
  done
}

verify_artifacts() {
  # API_BODY 为 wait_for_build 最后一次查询到的构建详情（状态 SUCCEEDED）。
  ARTIFACT_SUMMARY="$(printf '%s' "${API_BODY}" | python3 -c '
import json, sys
registry, control_repo, runner_repo, tag = sys.argv[1:5]
data = json.load(sys.stdin)
artifacts = data.get("artifacts") or []
expect = {
    "Dockerfile": control_repo,
    "Dockerfile.runner": runner_repo,
}
found = {}
for item in artifacts:
    path = item.get("dockerfile_path") or ""
    if path not in expect:
        continue
    tags = item.get("tags") or []
    if (item.get("registry") == registry
            and item.get("repository") == expect[path]
            and tag in tags
            and (item.get("digest") or "").startswith("sha256:")):
        found[path] = item
missing = [path for path in expect if path not in found]
if missing:
    sys.stderr.write("artifact 校验失败，缺少满足条件的产物: " + ", ".join(missing) + "\n")
    for item in artifacts:
        sys.stderr.write("  %s -> %s/%s tags=%s digest=%s\n" % (
            item.get("dockerfile_path"), item.get("registry"), item.get("repository"),
            item.get("tags"), item.get("digest")))
    sys.exit(1)
for path in ("Dockerfile", "Dockerfile.runner"):
    item = found[path]
    print("%s\t%s\t%s\t%s" % (
        path, item.get("registry"), item.get("repository"), item.get("digest")))
' "${REGISTRY}" "${IMAGE_PATH}" "${RUNNER_PATH}" "${TAG}")" || die "构建产物校验失败"
  printf '%s\n' "${ARTIFACT_SUMMARY}" | while IFS= read -r line; do
    [ -n "${line}" ] || continue
    log "artifact: ${line}"
  done
}

if [ "${DRY_RUN}" = "1" ]; then
  log "dry-run: POST ${FAST_CICD_URL}/api/v1/auth/login（账号 ${FAST_CICD_EMAIL:-<从集群 ConfigMap/Secret 读取>}，不打印密码）"
  log "dry-run: GET /api/v1/spaces 并定位项目 ${PROJECT_NAME}（repo_ref=${FAST_CICD_REPO_REF}；不存在时首次自动创建）"
  log "dry-run: POST /api/v1/spaces/<sid>/projects/<pid>/builds ref=${SOURCE_REF} dockerfile_paths=[Dockerfile,Dockerfile.runner] tags=[${TAG}] build_args={VERSION:${VERSION}} timeout_seconds=${BUILD_TIMEOUT_SECONDS}"
  log "dry-run: 轮询 GET /api/v1/builds/<id> 直到 SUCCEEDED，校验 ${REGISTRY}/${IMAGE_PATH}:${TAG} 与 ${REGISTRY}/${RUNNER_PATH}:${TAG} 的 artifact/digest"
else
  login_fast_cicd
  ensure_project
  ensure_registry_credential
  trigger_build
  wait_for_build
  verify_artifacts
  log "平台构建完成：${REGISTRY}/${IMAGE_PATH}:${TAG} 与 ${REGISTRY}/${RUNNER_PATH}:${TAG}"
fi

undrain_runners_best_effort() {
  local runner_id
  while IFS= read -r runner_id; do
    [ -n "${runner_id}" ] || continue
    curl -sS --max-time 5 -b "${COOKIE_JAR}" -X PATCH \
      -H 'Content-Type: application/json' -d '{"draining":false}' \
      "${FAST_CICD_URL}/api/v1/spaces/${SPACE_ID}/runners/${runner_id}" >/dev/null 2>&1 || true
  done <<< "${DRAINED_RUNNER_IDS}"
  DRAINED_RUNNER_IDS=""
}

current_runner_ids() {
  local env_id pod_ids
  env_id="$(kubectl -n "${NAMESPACE}" get deploy \
    -l "app.kubernetes.io/instance=${RELEASE_NAME},app.kubernetes.io/component=runner" \
    -o jsonpath='{.items[0].spec.template.spec.containers[0].env[?(@.name=="FAST_CICD_RUNNER_ID")].value}' \
    2>/dev/null || true)"
  if [ -n "${env_id}" ]; then
    printf '%s\n' "${env_id}"
    return 0
  fi
  pod_ids="$(kubectl -n "${NAMESPACE}" get pods \
    -l "app.kubernetes.io/instance=${RELEASE_NAME},app.kubernetes.io/component=runner" \
    -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null || true)"
  printf '%s\n' "${pod_ids}" | sed '/^$/d' | sort -u
}

active_target_builds() {
  TARGET_RUNNER_IDS="$1" printf '%s' "${API_BODY}" | python3 -c '
import json, os, sys
targets = set(filter(None, os.environ.get("TARGET_RUNNER_IDS", "").splitlines()))
for item in json.load(sys.stdin).get("items") or []:
    runner_id = item.get("id") or ""
    build_id = item.get("active_build_id") or ""
    if build_id and (not targets or runner_id in targets):
        print("%s=%s" % (runner_id, build_id))
'
}

# drain_runners_for_upgrade 在 Helm 升级前停止 in-cluster Runner 领取新任务，并等待其当前构建结束，
# 避免滚动重启 Runner 时把用户正在执行的构建标记为 CANCELED。只处理本次 Helm 会重启的 Runner Pod，
# 不触碰历史 Runner 记录；升级后新 Pod 使用新的 Runner ID，不会继承 draining。
drain_runners_for_upgrade() {
  if [ "${SKIP_DRAIN}" = "1" ]; then
    warn "已跳过升级前排空 Runner（--no-drain），正在执行的构建可能被中断"
    return 0
  fi
  if [ "${DRY_RUN}" = "1" ]; then
    log "dry-run: 将本次升级涉及的 Runner 标记 draining，并等待其 active_build_id 清空（最多 ${DRAIN_TIMEOUT_SECONDS}s）"
    return 0
  fi

  local runner_ids runner_id marked=0
  runner_ids="$(current_runner_ids)"
  if [ -z "${runner_ids}" ]; then
    warn "未发现本次 Helm 管理的 in-cluster Runner Pod，跳过排空等待"
    return 0
  fi
  log "升级前排空 Runner：停止领取新构建并等待活跃构建结束（最多 ${DRAIN_TIMEOUT_SECONDS}s）"
  while IFS= read -r runner_id; do
    [ -n "${runner_id}" ] || continue
    api_request GET "/api/v1/spaces/${SPACE_ID}/runners"
    if printf '%s' "${API_BODY}" | RUNNER_ID="${runner_id}" python3 -c '
import json, os, sys
rid = os.environ["RUNNER_ID"]
for item in json.load(sys.stdin).get("items") or []:
    if item.get("id") == rid and item.get("draining"):
        sys.exit(0)
sys.exit(1)
'; then
      log "Runner ${runner_id} 已处于 draining"
      continue
    fi
    api_request PATCH "/api/v1/spaces/${SPACE_ID}/runners/${runner_id}" '{"draining":true}'
    marked=$((marked + 1))
    if [ -z "${DRAINED_RUNNER_IDS}" ]; then
      DRAINED_RUNNER_IDS="${runner_id}"
    else
      DRAINED_RUNNER_IDS="${DRAINED_RUNNER_IDS}"$'\n'"${runner_id}"
    fi
    log "Runner ${runner_id} 已标记为 draining"
  done <<< "${runner_ids}"
  if [ "${marked}" = "0" ]; then
    log "Runner 均已处于 draining，等待活跃构建结束"
  fi

  local deadline last_summary="" summary
  deadline=$(( $(date +%s) + DRAIN_TIMEOUT_SECONDS ))
  while :; do
    api_request GET "/api/v1/spaces/${SPACE_ID}/runners"
    summary="$(active_target_builds "${runner_ids}" | tr '\n' ' ')"
    summary="${summary% }"
    if [ -z "${summary}" ]; then
      log "活跃构建已结束，开始 Helm 升级"
      return 0
    fi
    if [ "${summary}" != "${last_summary}" ]; then
      log "等待活跃构建结束：${summary}"
      last_summary="${summary}"
    fi
    if [ "$(date +%s)" -ge "${deadline}" ]; then
      die "等待活跃构建结束超时（${DRAIN_TIMEOUT_SECONDS}s）：${summary}；可稍后重试，或使用 --no-drain 强制升级"
    fi
    sleep 3
  done
}

deploy_helm() {
  log "Helm 原子升级 ${RELEASE_NAME}（namespace=${NAMESPACE}，timeout=${HELM_TIMEOUT}）"
  run_cmd helm upgrade "${RELEASE_NAME}" "${ROOT_DIR}/deploy/helm/fast-cicd" \
    --namespace "${NAMESPACE}" \
    --reuse-values \
    --atomic \
    --wait \
    --timeout "${HELM_TIMEOUT}" \
    --set "image.repository=${IMAGE_REPO}" \
    --set "image.tag=${TAG}" \
    --set "runner.image.repository=${RUNNER_IMAGE_REPO}" \
    --set "runner.image.tag=${TAG}"
}

verify_deploy() {
  if [ "${DRY_RUN}" = "1" ]; then
    printf '[dry-run] helm status %s --namespace %s（断言 STATUS: deployed）\n' "${RELEASE_NAME}" "${NAMESPACE}"
    printf '[dry-run] kubectl -n %s rollout status deployment/<instance deployments>；断言镜像 :%s\n' "${NAMESPACE}" "${TAG}"
    printf '[dry-run] port-forward svc/%s %s:%s；curl /healthz、/readyz、/api/v1/version（version=%s commit=%s）\n' \
      "${RELEASE_NAME}" "${HTTP_PORT}" "${SERVICE_PORT}" "${VERSION}" "${COMMIT}"
    return 0
  fi

  log "校验 Helm 状态、Deployment rollout 与镜像 tag"
  helm status "${RELEASE_NAME}" --namespace "${NAMESPACE}" | grep -q 'STATUS: deployed' \
    || die "Helm release ${RELEASE_NAME} 状态不是 deployed"

  local deployments
  deployments="$(kubectl -n "${NAMESPACE}" get deploy \
    -l "app.kubernetes.io/instance=${RELEASE_NAME}" \
    -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}')"
  [ -n "${deployments}" ] || die "未找到 release ${RELEASE_NAME} 的 Deployment"

  local deployment
  while IFS= read -r deployment; do
    [ -n "${deployment}" ] || continue
    kubectl -n "${NAMESPACE}" rollout status "deployment/${deployment}" --timeout="${ROLLOUT_TIMEOUT}" >/dev/null
  done <<< "${deployments}"

  local images image control_ok=0 runner_ok=0
  images="$(kubectl -n "${NAMESPACE}" get deploy \
    -l "app.kubernetes.io/instance=${RELEASE_NAME}" \
    -o jsonpath='{range .items[*]}{range .spec.template.spec.containers[*]}{.image}{"\n"}{end}{end}')"
  while IFS= read -r image; do
    [ -n "${image}" ] || continue
    [ "${image}" = "${IMAGE_REPO}:${TAG}" ] && control_ok=1
    [ "${image}" = "${RUNNER_IMAGE_REPO}:${TAG}" ] && runner_ok=1
  done <<< "${images}"
  [ "${control_ok}" = "1" ] || die "控制面 Deployment 镜像未更新为 ${IMAGE_REPO}:${TAG}（当前：$(printf '%s' "${images}" | tr '\n' ' ')）"

  local runner_deploy
  runner_deploy="$(kubectl -n "${NAMESPACE}" get deploy \
    -l "app.kubernetes.io/instance=${RELEASE_NAME},app.kubernetes.io/component=runner" \
    -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [ -n "${runner_deploy}" ]; then
    [ "${runner_ok}" = "1" ] || die "Runner Deployment 镜像未更新为 ${RUNNER_IMAGE_REPO}:${TAG}"
  elif [ "${EXPECT_RUNNER}" = "1" ]; then
    die "未找到 Runner Deployment（如使用 external runner 请设置 SHIP_EXPECT_RUNNER=0）"
  fi

  local svc_name="${SHIP_SERVICE:-${RELEASE_NAME}}"
  if ! kubectl -n "${NAMESPACE}" get svc "${svc_name}" >/dev/null 2>&1; then
    svc_name="$(kubectl -n "${NAMESPACE}" get svc \
      -l "app.kubernetes.io/instance=${RELEASE_NAME}" \
      -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' \
      | grep -v -- '-postgres$' | head -n 1 || true)"
  fi
  [ -n "${svc_name}" ] || die "未找到控制面 Service"

  kubectl -n "${NAMESPACE}" port-forward "svc/${svc_name}" "${HTTP_PORT}:${SERVICE_PORT}" \
    > "${TMP_DIR}/port-forward.log" 2>&1 &
  PORT_FORWARD_PID=$!

  local endpoint ok i
  for endpoint in /healthz /readyz; do
    ok=0
    i=0
    while [ "${i}" -lt 15 ]; do
      if curl -fsS --max-time 3 "http://127.0.0.1:${HTTP_PORT}${endpoint}" >/dev/null 2>&1; then
        ok=1
        break
      fi
      if ! kill -0 "${PORT_FORWARD_PID}" 2>/dev/null; then
        break
      fi
      i=$((i + 1))
      sleep 1
    done
    if [ "${ok}" != "1" ]; then
      cat "${TMP_DIR}/port-forward.log" >&2 || true
      die "${endpoint} 健康检查失败（port-forward 127.0.0.1:${HTTP_PORT} -> svc/${svc_name}:${SERVICE_PORT}）"
    fi
  done

  local version_json compact
  version_json="$(curl -fsS --max-time 5 "http://127.0.0.1:${HTTP_PORT}/api/v1/version")"
  compact="$(printf '%s' "${version_json}" | tr -d '[:space:]')"
  printf '%s' "${compact}" | grep -q "\"version\":\"${VERSION}\"" \
    || die "/api/v1/version 版本不匹配：${compact}（期望 ${VERSION}）"
  printf '%s' "${compact}" | grep -q "\"commit\":\"${COMMIT}\"" \
    || die "/api/v1/version commit 不匹配：${compact}（期望 ${COMMIT}）"

  kill "${PORT_FORWARD_PID}" 2>/dev/null || true
  wait "${PORT_FORWARD_PID}" 2>/dev/null || true
  PORT_FORWARD_PID=""
  log "/healthz、/readyz、/api/v1/version 校验通过（${TAG}@${SHORT_COMMIT}）"
}

if [ "${SKIP_DEPLOY}" = "0" ]; then
  drain_runners_for_upgrade
  deploy_helm
  verify_deploy
else
  warn "已跳过 Helm 升级与健康检查（--skip-deploy）"
fi

finalize_git_tag() {
  if [ "${PUSH_TAG}" != "1" ]; then
    warn "已跳过 git tag 创建/推送（--no-tag）"
    return 0
  fi
  if [ "${DRY_RUN}" = "1" ]; then
    printf '[dry-run] git tag -a %s -m "fast-cicd %s" && git push origin refs/tags/%s\n' "${TAG}" "${TAG}" "${TAG}"
    return 0
  fi
  if git rev-parse -q --verify "refs/tags/${TAG}" >/dev/null 2>&1; then
    log "tag ${TAG} 已存在于当前 HEAD"
  else
    git tag -a "${TAG}" -m "fast-cicd ${TAG}"
  fi
  git push origin "refs/tags/${TAG}"
  log "已推送 tag ${TAG}（不会自动触发 GitHub 重型发布；需要完整产物时手动触发 workflow_dispatch）"
}
finalize_git_tag

log "完成：${TAG}"
