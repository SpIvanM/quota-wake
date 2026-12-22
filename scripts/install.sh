#!/bin/sh
set -eu

REPO="${QUOTA_WAKE_REPO:-SpIvanM/quota-wake}"
VERSION="${QUOTA_WAKE_VERSION:-}"
INSTALL_DIR="${QUOTA_WAKE_INSTALL_DIR:-$HOME/.local/bin}"
NO_SETUP="${QUOTA_WAKE_NO_SETUP:-0}"

fail() {
  printf 'install.sh: %s\n' "$1" >&2
  exit 1
}

detect_os() {
  os_raw="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$os_raw" in
    linux*) echo "linux" ;;
    darwin*) echo "darwin" ;;
    *) fail "unsupported OS: $os_raw" ;;
  esac
}

detect_arch() {
  arch_raw="$(uname -m)"
  case "$arch_raw" in
    x86_64|amd64) echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) fail "unsupported architecture: $arch_raw" ;;
  esac
}

download() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --proto '=https' --tlsv1.2 "$url" -o "$out"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$out" "$url"
  else
    fail "curl or wget is required"
  fi
}

sha256_file() {
  file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  else
    fail "sha256sum or shasum is required for checksum verification"
  fi
}

OS="$(detect_os)"
ARCH="$(detect_arch)"
ASSET="quota-wake_${OS}_${ARCH}.tar.gz"

if [ -n "$VERSION" ]; then
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
else
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
fi

TMPDIR="$(mktemp -d)"
trap 'rm -rf "$TMPDIR"' EXIT INT TERM

printf 'Downloading %s from %s...\n' "$ASSET" "$REPO"
download "${BASE_URL}/${ASSET}" "${TMPDIR}/${ASSET}"
download "${BASE_URL}/checksums.txt" "${TMPDIR}/checksums.txt"

EXPECTED="$(awk -v asset="$ASSET" '{f=$2; sub(/^\*/, "", f); if (f==asset) {print tolower($1); exit}}' "${TMPDIR}/checksums.txt")"
[ -n "$EXPECTED" ] || fail "checksum entry not found for ${ASSET}"

ACTUAL="$(sha256_file "${TMPDIR}/${ASSET}" | tr '[:upper:]' '[:lower:]')"
[ "$ACTUAL" = "$EXPECTED" ] || fail "checksum mismatch for ${ASSET} (got ${ACTUAL}, want ${EXPECTED})"

tar -xzf "${TMPDIR}/${ASSET}" -C "$TMPDIR"
[ -f "${TMPDIR}/quota-wake" ] || fail "archive did not contain quota-wake binary"

mkdir -p "$INSTALL_DIR"
mv "${TMPDIR}/quota-wake" "${INSTALL_DIR}/quota-wake"
chmod 0755 "${INSTALL_DIR}/quota-wake"

printf 'Installed quota-wake to %s/quota-wake\n' "$INSTALL_DIR"

case ":${PATH}:" in
  *":${INSTALL_DIR}:"*) ;;
  *)
    printf 'Note: add %s to your PATH, e.g.:\n  export PATH="%s:$PATH"\n' "$INSTALL_DIR" "$INSTALL_DIR"
    ;;
esac

if [ "$NO_SETUP" != "1" ]; then
  "${INSTALL_DIR}/quota-wake" setup
fi
