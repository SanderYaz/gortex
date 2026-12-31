#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
case "$PART" in
  1|2) number=3595; head=bfa2f81ef6be6838ddc547980c68597b58ffde51 ;;
  3|4) number=3597; head=b9cd67273e13473b299ee524ea54c3d416653fdf ;;
  *) exit 2 ;;
esac
git fetch -q origin "+refs/pull/$number/head:refs/remotes/pr/$number"
test "$(git rev-parse "refs/remotes/pr/$number")" = "$head"
git worktree add -q --detach "$RUNNER_TEMP/exact" "$head"
cd "$RUNNER_TEMP/exact"
base=$(git merge-base HEAD refs/remotes/origin/main)
git diff --check "$base" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$base" HEAD -- '*.go')
test "${#gofiles[@]}" -gt 0
unformatted=$(gofmt -l "${gofiles[@]}")
test -z "$unformatted" || { printf '%s\n' "$unformatted"; exit 1; }
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
check_index() {
  local pattern=$1
  shift
  for shard in shard1 shard2; do
    go test "${race[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer -run "$pattern" -count=1 -timeout 45m -v
  done
  go vet ./internal/indexer/... "$@"
  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
  "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/indexer/... "$@"
}
case "$PART" in
  1) go test "${race[@]}" ./internal/parser/forest ./internal/parser/languages ./internal/resolver -count=1 -timeout 55m ;;
  2) check_index 'TestErlang|TestExtractorVersion|TestStaleLangsDetection' ./internal/parser/forest/... ./internal/parser/languages/... ./internal/resolver/... ;;
  3) go test "${race[@]}" ./internal/parser/languages -count=1 -timeout 55m ;;
  4) check_index 'TestElixir|TestExtractorVersion|TestStaleLangsDetection' ./internal/parser/languages/... ;;
esac
