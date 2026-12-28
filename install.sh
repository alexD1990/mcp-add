#!/bin/sh
# Install mcp from the latest GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | sh
#
# Environment:
#   MCP_VERSION       release tag to install (default: latest), e.g. v0.1.0
#   MCP_INSTALL_DIR   where to put the binary (default: ~/.local/bin)
#   MCP_BIN_NAME      name of the installed command (default: mcp)
set -eu

REPO="alexD1990/mcp-add"
VERSION="${MCP_VERSION:-latest}"
BIN_DIR="${MCP_INSTALL_DIR:-$HOME/.local/bin}"
BIN_NAME="${MCP_BIN_NAME:-mcp}"

fail() { echo "error: $*" >&2; exit 1; }

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux | darwin) ;;
  *) fail "unsupported OS '$os'. On Windows, run this inside WSL." ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) fail "unsupported architecture '$arch'" ;;
esac

if [ "$VERSION" = latest ]; then
  effective=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" 2>/dev/null || true)
  case "$effective" in
    */releases/tag/v*) VERSION=${effective##*/} ;;
  esac
  if [ "$VERSION" = latest ]; then
    VERSION=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" |
      sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)
  fi
  [ -n "$VERSION" ] && [ "$VERSION" != latest ] || fail "could not find the latest release of $REPO"
fi
case "$VERSION" in
  [0-9]*) VERSION="v$VERSION" ;;
esac

archive="mcp_${VERSION#v}_${os}_${arch}.tar.gz"
base="https://github.com/$REPO/releases/download/$VERSION"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading mcp $VERSION ($os/$arch)..."
curl -fsSL "$base/$archive" -o "$tmp/$archive" || fail "download failed: $base/$archive"
curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt" || fail "download failed: $base/checksums.txt"

if command -v gh >/dev/null 2>&1; then
  if ! gh attestation verify --help >/dev/null 2>&1; then
    echo "note: gh CLI is too old for attestation verify; skipping release attestation verification"
  elif ! gh auth status >/dev/null 2>&1; then
    echo "note: gh CLI is not logged in; skipping release attestation verification"
  else
    echo "Verifying release attestation..."
    gh attestation verify "$tmp/checksums.txt" --repo "$REPO" >/dev/null ||
      fail "release attestation verification failed for checksums.txt"
    echo "Attestation OK"
  fi
else
  echo "note: gh CLI not found; skipping release attestation verification"
fi

expected=$(awk -v f="$archive" '$2 == f || $2 == "*"f { print $1; exit }' "$tmp/checksums.txt")
[ -n "$expected" ] || fail "$archive is not in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$archive" | cut -d ' ' -f 1)
else
  actual=$(shasum -a 256 "$tmp/$archive" | cut -d ' ' -f 1)
fi
[ "$expected" = "$actual" ] || fail "checksum mismatch for $archive"
echo "Checksum OK"

tar -xzf "$tmp/$archive" -C "$tmp" mcp
mkdir -p "$BIN_DIR"
mv "$tmp/mcp" "$BIN_DIR/$BIN_NAME"
chmod 755 "$BIN_DIR/$BIN_NAME"
echo "Installed mcp $VERSION to $BIN_DIR/$BIN_NAME"

# Warn if another command with the same name comes first on PATH.
first=$(command -v "$BIN_NAME" 2>/dev/null || true)
if [ -n "$first" ] && [ "$first" != "$BIN_DIR/$BIN_NAME" ]; then
  echo
  echo "warning: '$BIN_NAME' on your PATH is $first, not the one just installed."
  echo "See https://github.com/$REPO#troubleshooting"
fi

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *)
    rc="~/.bashrc"
    case "${SHELL:-}:$os" in
      *zsh* | *:darwin) rc="~/.zshrc" ;;
    esac
    echo
    echo "$BIN_DIR is not on your PATH. Add it with:"
    echo "  echo 'export PATH=\"$BIN_DIR:\$PATH\"' >> $rc && source $rc"
    ;;
esac
