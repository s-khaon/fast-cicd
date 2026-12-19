#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# 安装前置检查：只检查 kubectl / K3s / StorageClass / IngressClass / Harbor，不依赖 Docker。
set -euo pipefail

HARBOR_URL="${1:-${HARBOR_URL:-}}"
INGRESS_CLASS="${INGRESS_CLASS:-traefik}"
fail=0

info() { printf '[ok]   %s\n' "$*"; }
warn() { printf '[warn] %s\n' "$*"; }
err()  { printf '[fail] %s\n' "$*"; fail=1; }

command -v kubectl >/dev/null 2>&1 || { err "未找到 kubectl（平台安装只需要 kubectl，不需要 Docker）"; exit 1; }
info "kubectl 已安装"

version_json="$(mktemp)"
trap 'rm -f "${version_json}"' EXIT

if ! kubectl version -o json >"${version_json}" 2>/dev/null; then
  err "无法访问 Kubernetes 集群，请检查 kubeconfig"
else
  server_version="$(grep -o '"gitVersion"[^,]*' "${version_json}" | head -n1 | cut -d'"' -f4)"
  info "集群可访问，server ${server_version:-unknown}"
  major_minor="$(printf '%s' "${server_version}" | sed -E 's/^v([0-9]+)\.([0-9]+).*/\1 \2/')"
  set -- ${major_minor}
  if [ "${1:-0}" -lt 1 ] || { [ "${1:-0}" -eq 1 ] && [ "${2:-0}" -lt 27 ]; }; then
    warn "建议 K3s >= v1.27，当前 ${server_version}"
  fi
fi

if kubectl get storageclass >/dev/null 2>&1; then
  sc_count="$(kubectl get storageclass --no-headers 2>/dev/null | wc -l | tr -d ' ')"
  if [ "${sc_count}" = "0" ]; then
    err "集群没有 StorageClass，内置 PostgreSQL 将无法创建 PVC（K3s 默认应有 local-path）"
  else
    info "StorageClass 数量：${sc_count}"
  fi
else
  err "无法读取 StorageClass"
fi

if kubectl get ingressclass >/dev/null 2>&1; then
  if kubectl get ingressclass "${INGRESS_CLASS}" >/dev/null 2>&1; then
    info "IngressClass ${INGRESS_CLASS} 存在"
  else
    warn "未找到 IngressClass ${INGRESS_CLASS}，安装时请调整 ingress.className"
  fi
else
  warn "无法读取 IngressClass（可能没有安装 Ingress Controller）"
fi

if [ -n "${HARBOR_URL}" ]; then
  code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "${HARBOR_URL%/}/api/v2/" || true)"
  case "${code}" in
    200|401) info "Harbor 可达（HTTP ${code}）" ;;
    000) err "Harbor 不可达：${HARBOR_URL}" ;;
    *) warn "Harbor 返回 HTTP ${code}，请确认地址与网络策略" ;;
  esac
else
  warn "未提供 Harbor 地址（HARBOR_URL），跳过连通性检查"
fi

if [ "${fail}" -ne 0 ]; then
  exit 1
fi
info "前置检查通过；平台安装过程不需要 Docker"
