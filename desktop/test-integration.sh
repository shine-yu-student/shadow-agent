#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")"
command -v node >/dev/null || { echo 'Please install Node.js 22 or newer.'; exit 1; }
export SHADOW_V07_TEST_SERVER="$PWD/tests/v07/server.mjs"
go test -buildvcs=false -count=1 -v ./...
