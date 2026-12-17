#!/usr/bin/env bash
# Builds the release binaries into OUT: one archive per platform with the
# binary, LICENSE, NOTICE and README.md, plus SHA256SUMS.
#
#   scripts/release/build.sh VERSION OUT
set -euo pipefail

version="$1"
out="$2"
name=meadowboard-github
root="$(cd "$(dirname "$0")/../.." && pwd)"
platforms=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64)

mkdir -p "$out"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$root"
for platform in "${platforms[@]}"; do
  os="${platform%/*}"
  arch="${platform#*/}"
  dir="$work/${name}_${version}_${os}_${arch}"
  mkdir -p "$dir"
  exe="$name"
  [[ "$os" == windows ]] && exe="$name.exe"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$dir/$exe" "./cmd/$name"
  cp LICENSE NOTICE README.md "$dir/"
  if [[ "$os" == windows ]]; then
    (cd "$work" && zip -qr "$out/$(basename "$dir").zip" "$(basename "$dir")")
  else
    tar -C "$work" -czf "$out/$(basename "$dir").tar.gz" "$(basename "$dir")"
  fi
done
(cd "$out" && sha256sum -- *.tar.gz *.zip > SHA256SUMS)
