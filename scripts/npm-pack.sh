#!/usr/bin/env bash
# Packs the binaries of scripts/build.sh into entraws-<version>.tgz.
# Windows cannot store the mode of the Unix binaries, so run it on macOS or Linux.
set -euo pipefail

version=${1:?usage: scripts/npm-pack.sh <version> [folder]}
cd "$(dirname "$0")/.."
folder=${2:-dist}
staging=$(mktemp -d)
trap 'rm -rf "$staging"' EXIT

cp -R npm/. "$staging"
cp -R "$folder" "$staging/bin"
cp README.md LICENSE "$staging"
chmod 755 "$staging"/bin/*/entraws* "$staging/out/cli.js"
(cd "$staging" && npm pkg set "version=$version")
tarball=$(npm pack "$staging" --ignore-scripts --silent)

files=$(tar -tzf "$tarball" | wc -l)
if [ "$files" -ne 10 ]; then
  echo "$tarball has $files files instead of 10:" >&2
  tar -tzf "$tarball" >&2
  exit 1
fi
echo "$tarball"
