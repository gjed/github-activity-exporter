#!/usr/bin/env bash
# Install the OTel Weaver CLI for CI environments.
# Usage: ./scripts/install-weaver.sh <version>
# The version is required: `make install-weaver` passes WEAVER_VERSION, the single
# pin tracked by Renovate, so this script carries no default that could go stale.
set -euo pipefail

VERSION="${1:?usage: install-weaver.sh <version>}"
OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$ARCH" in
  x86_64)  ARCH="x86_64" ;;
  aarch64|arm64) ARCH="aarch64" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

case "$OS" in
  linux)  SUFFIX="unknown-linux-gnu" ;;
  darwin) SUFFIX="apple-darwin" ;;
  *) echo "Unsupported OS: $OS" >&2; exit 1 ;;
esac

ASSET="weaver-${ARCH}-${SUFFIX}"
TARBALL="${ASSET}.tar.xz"
URL="https://github.com/open-telemetry/weaver/releases/download/v${VERSION}/${TARBALL}"

DEST="${WEAVER_INSTALL_DIR:-/usr/local/bin}"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

fetch() {
  curl -fsSL "$1" -o "$2" || { echo "Failed to download $1" >&2; exit 1; }
}

echo "Downloading Weaver v${VERSION} from ${URL}..."
fetch "$URL" "$TMP/$TARBALL"
fetch "${URL}.sha256" "$TMP/$TARBALL.sha256"

# The .sha256 asset holds "<hash> *<file name>"; keep the hash only.
EXPECTED="$(awk '{print $1; exit}' "$TMP/$TARBALL.sha256")"
if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "$TMP/$TARBALL" | awk '{print $1}')"
else
  ACTUAL="$(shasum -a 256 "$TMP/$TARBALL" | awk '{print $1}')"
fi
if [ -z "$EXPECTED" ] || [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "Checksum did not match for ${TARBALL}: expected ${EXPECTED:-<none>}, got ${ACTUAL}" >&2
  exit 1
fi

tar -xJf "$TMP/$TARBALL" -C "$TMP"
install -m 755 "$TMP/$ASSET/weaver" "$DEST/weaver"
echo "Installed: $("$DEST/weaver" --version)"
