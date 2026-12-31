#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
head=cd33ef46f8bd7baa6ff3b4c1e1849e394333d1f5
git fetch -q origin +refs/pull/3627/head:refs/remotes/pr/3627
test "$(git rev-parse refs/remotes/pr/3627)" = "$head"
git worktree add -q --detach "$RUNNER_TEMP/exact" "$head"
cd "$RUNNER_TEMP/exact"
base=$(git merge-base HEAD refs/remotes/origin/main)
git diff --check "$base" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$base" HEAD -- '*.go')
test "${#gofiles[@]}" -gt 0
test -z "$(gofmt -l "${gofiles[@]}")"
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
tests='TestKotlin|TestJavaTypeFollowsItsImport|TestStaleLangsDetection'
case "$PART" in
  1) go test "${race[@]}" ./internal/parser/languages ./internal/resolver -count=1 -timeout 55m ;;
  2)
    for shard in shard1 shard2; do
      go test "${race[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer -run "$tests" -count=1 -timeout 45m -v
    done
    go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
    go vet ./internal/graph/store_sqlite/... ./internal/parser/languages/... ./internal/resolver/... ./internal/indexer/...
    "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/graph/store_sqlite/... ./internal/parser/languages/... ./internal/resolver/... ./internal/indexer/...
    ;;
  3) go test "${race[@]}" ./internal/graph/store_sqlite/... -count=1 -timeout 55m ;;
  *) exit 2 ;;
esac
