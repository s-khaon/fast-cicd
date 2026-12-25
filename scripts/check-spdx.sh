#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# 校验源文件带 SPDX 头（方案第 7 章要求）。
set -euo pipefail
cd "$(dirname "$0")/.."

missing=0
while IFS= read -r -d '' file; do
  case "${file}" in
    ./go.sum|./LICENSE|./dist/*|./node_modules/*|./bin/*|./.git/*|./.devdb/*) continue ;;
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
