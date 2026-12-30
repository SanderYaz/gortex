#!/bin/bash
# All tests of internal/indexer (parts 1 to 4) and internal/mcp (parts 5 and 6), split and run as the CI does on Linux.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)"
case $PART in [1-4]) P=indexer:$PART/4 ;; 5) P=mcp:1/2 ;; 6) P=mcp:2/2 ;; esac
export TEST_RACE=true TEST_PARTITION=$P; O=$RUNNER_TEMP/whole.txt
go run ./scripts/ci-test --partition "$P" > "$O" 2>&1; r=$?
grep -E '^ *--- FAIL|^FAIL|^panic|DATA RACE|^ok ' "$O" | sort | uniq -c | head -60
[ $r = 0 ] || { echo "--- first failures"; grep -nE -A25 '^ *--- FAIL' "$O" | cut -c1-400 | head -300; echo "--- end"; tail -40 "$O" | cut -c1-300; }
echo "RESULT $P exit $r after $((SECONDS / 60)) min"; exit $r
