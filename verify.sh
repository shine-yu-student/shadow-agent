#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")"
export PYTHONDONTWRITEBYTECODE=1
unset SHADOW_RELAY_URL TEST_RELAY_URL
cmp work/text_tools.py skill/scripts/text_tools.py
for copy in server/LICENSE desktop/licenses/MITA-1.0.txt skill/assets/LICENSE.txt; do
    cmp LICENSE "$copy"
done
if command -v git >/dev/null; then
    python3 tests/test_audit.py
    if [[ -e .git ]]; then python3 tools/audit_tracked.py; fi
fi
node --test tests/*.test.mjs
python3 tests/test_work.py
python3 tests/test_text.py
python3 tests/test_pair.py
python3 tests/test_sender_compat.py
python3 tests/test_cf_transport.py
python3 tests/test_chain.py
python3 tests/test_instances.py
(cd desktop && bash test-integration.sh)
export SHADOW_V07_TEST_SERVER="$PWD/tests/server.mjs" SHADOW_EXPECT_CHECKS=1
cd desktop
go test -count=1 -buildvcs=false ./...
CGO_ENABLED=0 go vet -buildvcs=false ./...
GOOS=windows CGO_ENABLED=0 go vet -buildvcs=false ./...
