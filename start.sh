#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")"
if [[ ! -x desktop/dist/shadow-agent ]]; then bash build.sh; fi
exec ./desktop/dist/shadow-agent "$@"
