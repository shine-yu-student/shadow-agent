#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
node --test tests/*.test.mjs
python3 tests/test_work.py
python3 tests/test_text.py
python3 tests/test_pair.py
python3 tests/test_chain.py
(cd desktop && bash test-integration.sh)
export SHADOW_V07_TEST_SERVER="$PWD/tests/server.mjs" SHADOW_EXPECT_CHECKS=1
cd desktop
go test -count=1 -buildvcs=false ./...
CGO_ENABLED=0 go vet -buildvcs=false ./...
GOOS=windows CGO_ENABLED=0 go vet -buildvcs=false ./...
