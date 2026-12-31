#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
case "$PART" in
  1|2) pr=3577; head=2a381d0234ad574b6e1e1a8f09c0d49e9cdf0644 ;;
  3|4) pr=3642; head=2a3c7da43f84b9e0b822257f75b8c49859747638 ;;
  5|6) pr=3652; head=f6d6291fef95c385ea5e2d65b3034b59a3a35430 ;;
  *) exit 2 ;;
esac
git fetch -q origin "+refs/pull/$pr/head:refs/remotes/pr/$pr"
test "$(git rev-parse "refs/remotes/pr/$pr")" = "$head"
git worktree add -q --detach "$RUNNER_TEMP/exact" "$head"
cd "$RUNNER_TEMP/exact"
base=$(git merge-base HEAD refs/remotes/origin/main)
git diff --check "$base" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$base" HEAD -- '*.go')
test "${#gofiles[@]}" -gt 0
test -z "$(gofmt -l "${gofiles[@]}")"
printf 'PR %s exact %s part %s\n' "$pr" "$head" "$PART"
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
check_shards() {
  local pack=$1 pattern=$2 shard
  for shard in shard1 shard2; do
    go test "${race[@]}" -tags "gortex_${pack}_sharded,gortex_${pack}_$shard" "./internal/$pack/" -run "$pattern" -count=1 -timeout 45m -v
  done
}
lint() {
  go vet "$@"
  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
  "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners "$@"
}
case "$PART" in
  1) go test "${race[@]}" ./internal/graph/store_sqlite/... -count=1 -timeout 55m ;;
  2)
    check_shards indexer 'TestManifest|TestSaveManifest'
    lint ./internal/graph/store_sqlite/... ./internal/indexer/...
    ;;
  3) go test "${race[@]}" ./internal/graph/ ./internal/parser/languages/ ./internal/resolver/ -count=1 -timeout 55m ;;
  4)
    check_shards indexer 'TestFnValue|TestFunctionValuesKeepTheirTargetWhenSavesJoin|TestStaleLangsDetection|TestExtractorVersion'
    lint ./internal/graph/ ./internal/parser/languages/ ./internal/resolver/ ./internal/indexer/...
    ;;
  5)
    node --version
    check_shards mcp 'TestMoveSymbol|TestMoveMeasurement|TestAcknowledgementParserPreservesErrorAndRawAllocationBehaviour'
    ;;
  6) lint ./internal/mcp/... ;;
esac
