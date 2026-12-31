#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
head=e797a812963c081ce8e070aff2305127fa67bf93
git fetch -q origin +refs/pull/2682/head:refs/remotes/pr/2682
test "$(git rev-parse refs/remotes/pr/2682)" = "$head"
git worktree add -q --detach "$RUNNER_TEMP/exact" "$head"
cd "$RUNNER_TEMP/exact"
base=$(git merge-base HEAD refs/remotes/origin/main)
git diff --check "$base" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$base" HEAD -- '*.go')
test "${#gofiles[@]}" -gt 0
test -z "$(gofmt -l "${gofiles[@]}")"
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
case "$PART" in
  1)
    go test "${race[@]}" ./internal/sqliteconn/... -count=1 -timeout 35m -v
    go test "${race[@]}" ./internal/graph/store_sqlite/... -count=1 -timeout 60m
    ;;
  2)
    go vet ./internal/sqliteconn/... ./internal/graph/store_sqlite/...
    go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
    "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/sqliteconn/... ./internal/graph/store_sqlite/...
    ;;
  *) exit 2 ;;
esac
