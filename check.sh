#!/bin/bash
# The exact-head tests already passed. Run the independent lint packages separately.
set -euo pipefail

case "$PART" in
  1) packages=(./cmd/gortex/... ./internal/daemon/... ./internal/graphview/...) ;;
  2) packages=(./internal/indexer/...) ;;
  3) packages=(./internal/mcp/...) ;;
  *) exit 2 ;;
esac

head=a161e7e349ba5d3f73c6846ed310281aff212a81
export GOMAXPROCS=2 GOMEMLIMIT=6GiB
root=$(git rev-parse --show-toplevel)
work=$RUNNER_TEMP/pr3601

git -C "$root" fetch -q origin +refs/pull/3601/head:refs/remotes/pr/3601
[[ "$(git -C "$root" rev-parse refs/remotes/pr/3601)" = "$head" ]]
git -C "$root" worktree add -q --detach "$work" "$head"
cd "$work"
printf 'PR 3601 %s; lint packages %s\n' "$(git rev-parse HEAD)" "${packages[*]}"
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
lint="$(go env GOPATH)/bin/golangci-lint"
"$lint" version
"$lint" run --allow-parallel-runners --concurrency=2 "${packages[@]}"
printf 'RESULT lint part %s passed\n' "$PART"
