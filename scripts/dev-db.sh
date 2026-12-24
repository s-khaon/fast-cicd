#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# 本地开发数据库：使用本机 PostgreSQL 二进制，不依赖 Docker。
set -euo pipefail
cd "$(dirname "$0")/.."

DIR="${PWD}/.devdb"
PORT="${DEV_DB_PORT:-55432}"

for bin in initdb pg_ctl createdb; do
  command -v "${bin}" >/dev/null 2>&1 || {
    echo "缺少 ${bin}，请安装 PostgreSQL 客户端/服务端，或直接设置 FAST_CICD_DATABASE_URL 指向已有实例。" >&2
    exit 1
  }
done

if [ ! -d "${DIR}/data" ]; then
  mkdir -p "${DIR}"
  initdb -D "${DIR}/data" -U fastcicd --auth=trust --locale=C.UTF-8 >/dev/null
fi

if ! pg_ctl -D "${DIR}/data" status >/dev/null 2>&1; then
  pg_ctl -D "${DIR}/data" -l "${DIR}/postgres.log" \
    -o "-p ${PORT} -k ${DIR}" start >/dev/null
  for _ in $(seq 1 30); do
    pg_ctl -D "${DIR}/data" status >/dev/null 2>&1 && break
    sleep 1
  done
fi

createdb -h "${DIR}" -p "${PORT}" -U fastcicd fastcicd 2>/dev/null || true
echo "export FAST_CICD_DATABASE_URL='postgres://fastcicd@localhost:${PORT}/fastcicd?sslmode=disable'"
echo "make migrate && make run"
