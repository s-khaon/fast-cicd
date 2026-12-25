#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# 校验源文件带 SPDX 头（方案第 7 章要求）。
set -euo pipefail
cd "$(dirname "$0")/.."

missing=0
while IFS= read -r -d '' file; do
  case "${file}" in
    ./go.sum|./LICENSE|./dist/*|./node_modules/*|./bin/*|./.git/*|./.devdb/*) continue ;;
    # 已发布迁移不可改写（修改会改变校验和，导致已升级实例迁移失败），保留原样
    ./internal/store/postgres/migrations/0032_pr_preview_gate_and_enhancements.sql) continue ;;
  esac
  if ! head -n 5 "${file}" | grep -q "SPDX-License-Identifier: Apache-2.0"; then
    echo "缺少 SPDX 头: ${file}" >&2
    missing=1
  fi
done < <(find . -type f \
  \( -name '*.go' -o -name '*.sh' -o -name '*.sql' -o -name '*.yaml' -o -name '*.yml' \
     -o -name '*.tpl' -o -name 'Dockerfile' -o -name 'Makefile' \) -print0)

if [ "${missing}" -ne 0 ]; then
  exit 1
fi
echo "SPDX headers ok"
