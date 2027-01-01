#!/usr/bin/env bash
# Offline Arch build. The launcher always points at the last successful build.
set -euo pipefail
cd "$(dirname "$0")/desktop"
export CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOTOOLCHAIN=local GOPROXY=off GOWORK=off
mkdir -p dist
dest="$(mktemp -d dist/build-XXXXXX)"
trap 'rm -rf -- "$dest"' EXIT
go build -p 4 -mod=vendor -trimpath -buildvcs=false -ldflags="-s -w" -o "$dest/shadow-agent" .
"$dest/shadow-agent" --version
"$dest/shadow-agent" --license | cmp - ../LICENSE
"$dest/shadow-agent" --self-test "$dest"
mv -Tf "$dest/shadow-agent" dist/shadow-agent
