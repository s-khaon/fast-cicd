#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# fast-cicd CLI 安装 / 升级脚本。
# 用法：curl -fsSL <控制面>/install.sh | bash
# 可选参数：--version <x.y.z> --install-dir <dir> --force
set -euo pipefail

VERSION="{{VERSION}}"
VERSION="${VERSION#v}"
INSTALL_DIR="${FAST_CICD_INSTALL_DIR:-$HOME/.local/bin}"
REPO="s-khaon/fast-cicd"
FORCE=0

usage() {
  cat <<'EOF'
用法：install.sh [选项]
  --version <x.y.z>     安装指定版本（默认使用当前控制面版本）
  --install-dir <dir>   安装目录（默认 ~/.local/bin）
  --force               即使已安装相同版本也重新安装
  -h, --help            显示帮助
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      [ "$#" -ge 2 ] || { echo "--version 需要参数" >&2; exit 2; }
      VERSION="${2#v}"
      shift 2
      ;;
    --version=*)
      VERSION="${1#*=}"
      VERSION="${VERSION#v}"
      shift
      ;;
    --install-dir)
      [ "$#" -ge 2 ] || { echo "--install-dir 需要参数" >&2; exit 2; }
      INSTALL_DIR="$2"
      shift 2
      ;;
    --install-dir=*)
      INSTALL_DIR="${1#*=}"
      shift
      ;;
    --force)
      FORCE=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "未知参数：$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if ! printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
  echo "版本号非法：${VERSION}" >&2
  exit 2
fi

if [ "$FORCE" != "1" ] && command -v fast-cicd >/dev/null 2>&1; then
  current="$(fast-cicd version 2>/dev/null | awk 'NR==1{print $2}')"
  if [ "$current" = "$VERSION" ] && fast-cicd auth login --help >/dev/null 2>&1; then
    echo "fast-cicd ${current} 已安装且支持 auth login，跳过安装（如需重装请加 --force）。"
    exit 0
  fi
fi

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "不支持的 CPU 架构：${ARCH}" >&2; exit 1 ;;
esac
case "$OS" in
  linux|darwin) ;;
  *) echo "install.sh 仅支持 Linux / macOS；Windows 请使用 WSL 或手动下载 Release 资产。" >&2; exit 1 ;;
esac

ASSET="fast-cicd_${VERSION}_${OS}_${ARCH}.tar.gz"
DOWNLOAD_BASE="${FAST_CICD_DOWNLOAD_BASE:-https://github.com/${REPO}/releases/download/v${VERSION}}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

installed=0
if command -v curl >/dev/null 2>&1; then
  echo "下载 ${ASSET} ..."
  if curl -fsSL --retry 2 --connect-timeout 10 \
      "${DOWNLOAD_BASE}/${ASSET}" -o "${TMP}/${ASSET}" \
    && curl -fsSL --retry 2 --connect-timeout 10 \
      "${DOWNLOAD_BASE}/checksums.txt" -o "${TMP}/checksums.txt"; then
    expected="$(awk -v asset="$ASSET" '$2 == asset || $2 == "*" asset {print $1; exit}' "${TMP}/checksums.txt")"
    if [ -z "$expected" ]; then
      echo "checksums.txt 中未找到 ${ASSET}" >&2
      exit 1
    fi
    if command -v sha256sum >/dev/null 2>&1; then
      actual="$(sha256sum "${TMP}/${ASSET}" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
      actual="$(shasum -a 256 "${TMP}/${ASSET}" | awk '{print $1}')"
    else
      echo "缺少 sha256sum / shasum，无法校验下载文件" >&2
      exit 1
    fi
    if [ "$actual" != "$expected" ]; then
      echo "checksum 校验失败：${ASSET}" >&2
      exit 1
    fi
    tar -xzf "${TMP}/${ASSET}" -C "${TMP}" fast-cicd
    mkdir -p "$INSTALL_DIR"
    install -m 0755 "${TMP}/fast-cicd" "${INSTALL_DIR}/fast-cicd"
    installed=1
  fi
else
  echo "未找到 curl，跳过 Release 下载。" >&2
fi

if [ "$installed" != "1" ]; then
  if command -v git >/dev/null 2>&1 && command -v make >/dev/null 2>&1 && command -v go >/dev/null 2>&1; then
    echo "GitHub Release 资产不可用，回退到源码构建（需要 git / make / Go）..." >&2
    git clone --depth 1 --branch "v${VERSION}" "https://github.com/${REPO}.git" "${TMP}/src"
    make -C "${TMP}/src" build
    mkdir -p "$INSTALL_DIR"
    install -m 0755 "${TMP}/src/bin/fast-cicd" "${INSTALL_DIR}/fast-cicd"
    installed=1
  else
    echo "无法安装 fast-cicd：Release 下载失败，且本机缺少 git / make / go。" >&2
    echo "请检查网络后重试，或手动下载 https://github.com/${REPO}/releases/tag/v${VERSION} 中的 ${ASSET}。" >&2
    exit 1
  fi
fi

case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *) echo "提示：${INSTALL_DIR} 不在 PATH 中，请执行 export PATH=\"${INSTALL_DIR}:\$PATH\"（可写入 shell 配置）。" ;;
esac
"${INSTALL_DIR}/fast-cicd" version
