#!/usr/bin/env bash
# Builds the six release binaries. Two builds of one commit are identical.
set -euo pipefail

version=${1:?usage: scripts/build.sh <version> [folder]}
cd "$(dirname "$0")/.."
folder=${2:-dist}

rm -rf "$folder"
# The folders have the names that Node.js uses, because npm/out/cli.js looks for them.
for target in darwin-x64 darwin-arm64 linux-x64 linux-arm64 win32-x64 win32-arm64; do
  os=${target%-*}
  arch=${target#*-}
  program=entraws
  if [ "$os" = win32 ]; then
    os=windows
    program=entraws.exe
  fi
  CGO_ENABLED=0 GOOS=$os GOARCH=${arch/x64/amd64} go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X github.com/itsthangtran/entraws/internal/cli.version=$version" \
    -o "$folder/$target/$program" .
done
