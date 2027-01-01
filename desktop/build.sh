#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
export CGO_ENABLED=0 GOARCH=amd64
mkdir -p dist
go test -buildvcs=false ./...
GOOS=linux go build -mod=readonly -buildvcs=false -trimpath -ldflags="-w -s" -o dist/shadow-agent .
GOOS=windows go build -mod=readonly -buildvcs=false -trimpath -ldflags="-w -s -H=windowsgui" -o dist/Shadow-Agent.exe .
