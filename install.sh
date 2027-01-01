#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")"
if [[ ! -x desktop/dist/shadow-agent ]]; then bash build.sh; fi
exec python3 -B desktop/install.py
