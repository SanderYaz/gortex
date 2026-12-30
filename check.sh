#!/bin/bash
# The pathguard tests of pull request 3613 at its head, on Windows.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)"
git fetch -q origin "+refs/pull/3613/head:refs/remotes/pr/3613" || { echo "FETCH FAILED"; exit 1; }
git checkout -q --detach 10016e2efd41e0d84f8f3a7f0c19720084f5b9b5 || { echo "CHECKOUT FAILED"; exit 1; }
echo "head $(git rev-parse HEAD)"
go test -trimpath -v -count=1 ./internal/pathguard/ 2>&1 | grep -E '^(=== RUN|--- |ok|FAIL|panic)|_test.go:' | grep -v '^=== RUN' | head -120
r=${PIPESTATUS[0]}
echo "RESULT pathguard windows exit $r after $((SECONDS / 60)) min"; exit $r
