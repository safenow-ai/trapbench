#!/bin/sh
# Install the latest trapbench release.
#   curl -fsSL https://raw.githubusercontent.com/safenow-ai/trapbench/main/install.sh | sh
# Env: TRAPBENCH_VERSION (e.g. 0.1.0), TRAPBENCH_INSTALL_DIR (default /usr/local/bin, else ~/.local/bin).
set -eu

REPO="safenow-ai/trapbench"
BASE="${TRAPBENCH_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in linux|darwin) ;; *) echo "unsupported OS: $os (trapbench runs on Linux and macOS; on Windows use WSL)" >&2; exit 1 ;; esac
arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) echo "unsupported architecture: $arch" >&2; exit 1 ;; esac

version="${TRAPBENCH_VERSION:-}"
if [ -z "$version" ]; then
  version=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" | sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' | head -1)
  [ -n "$version" ] || { echo "could not find the latest release" >&2; exit 1; }
fi
version="${version#v}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
archive="trapbench_${version}_${os}_${arch}.tar.gz"
echo "Downloading trapbench $version ($os/$arch)"
curl -fsSL "$BASE/v$version/$archive" -o "$tmp/$archive"
curl -fsSL "$BASE/v$version/checksums.txt" -o "$tmp/checksums.txt"

expected=$(grep " $archive\$" "$tmp/checksums.txt" | cut -d' ' -f1)
[ -n "$expected" ] || { echo "no checksum for $archive" >&2; exit 1; }
if command -v sha256sum >/dev/null 2>&1; then actual=$(sha256sum "$tmp/$archive" | cut -d' ' -f1)
else actual=$(shasum -a 256 "$tmp/$archive" | cut -d' ' -f1); fi
[ "$expected" = "$actual" ] || { echo "checksum mismatch for $archive" >&2; exit 1; }

tar -xzf "$tmp/$archive" -C "$tmp" trapbench
dir="${TRAPBENCH_INSTALL_DIR:-}"
if [ -z "$dir" ]; then
  if [ -w /usr/local/bin ]; then dir=/usr/local/bin; else dir="$HOME/.local/bin"; fi
fi
mkdir -p "$dir"
install -m 0755 "$tmp/trapbench" "$dir/trapbench"
echo "Installed $("$dir/trapbench" version) to $dir/trapbench"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add $dir to your PATH." ;; esac
echo "Next: trapbench list   (the Flytrap target also needs flytrap: https://github.com/safenow-ai/flytrap)"
