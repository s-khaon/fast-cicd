#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# M1 冒烟：健康检查 + 登录 + 获取当前用户。不会回显密码或 token。
set -euo pipefail

BASE_URL="${BASE_URL:-${1:-http://127.0.0.1:8080}}"
EMAIL="${FAST_CICD_BOOTSTRAP_EMAIL:-${EMAIL:-}}"
PASSWORD="${FAST_CICD_BOOTSTRAP_PASSWORD:-${PASSWORD:-}}"

if [ -z "${EMAIL}" ] || [ -z "${PASSWORD}" ]; then
  echo "用法：EMAIL=... PASSWORD=... BASE_URL=http://... $0" >&2
  exit 2
fi

cookie="$(mktemp)"
trap 'rm -f "${cookie}"' EXIT

code="$(curl -s -o /dev/null -w '%{http_code}' "${BASE_URL%/}/healthz")"
[ "${code}" = "200" ] || { echo "healthz 返回 ${code}" >&2; exit 1; }
echo "[ok] healthz"

code="$(curl -s -o /dev/null -w '%{http_code}' "${BASE_URL%/}/readyz")"
[ "${code}" = "200" ] || { echo "readyz 返回 ${code}（数据库未就绪？）" >&2; exit 1; }
echo "[ok] readyz"

login_body="$(printf '{"email":"%s","password":"%s"}' "${EMAIL}" "${PASSWORD}")"
code="$(curl -s -o /tmp/fast-cicd-login.json -w '%{http_code}' -c "${cookie}" \
  -H 'Content-Type: application/json' -d "${login_body}" "${BASE_URL%/}/api/v1/auth/login")"
[ "${code}" = "200" ] || { echo "登录失败，HTTP ${code}" >&2; exit 1; }
echo "[ok] login"

code="$(curl -s -o /tmp/fast-cicd-me.json -w '%{http_code}' -b "${cookie}" "${BASE_URL%/}/api/v1/me")"
[ "${code}" = "200" ] || { echo "/me 返回 ${code}" >&2; exit 1; }
echo "[ok] /me"

code="$(curl -s -o /tmp/fast-cicd-spaces.json -w '%{http_code}' -b "${cookie}" "${BASE_URL%/}/api/v1/spaces")"
[ "${code}" = "200" ] || { echo "/spaces 返回 ${code}" >&2; exit 1; }
echo "[ok] /spaces"

echo "smoke passed"
