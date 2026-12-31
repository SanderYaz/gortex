#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
if [[ "${RUNNER_OS:-}" = Windows ]]; then
  export WINDOWS_CHECKS=true
  case "$PART" in
    1|2) pr=3667; head=59e111ad8a403788935e4b2bd1150b201d9c79be ;;
    *) exit 2 ;;
  esac
else
  export WINDOWS_CHECKS=false
  case "$PART" in
    1|2) pr=3638; head=f9a4b7e748330b2ea4d20e206d41f0ef2378e3fc ;;
    3|4) pr=3667; head=59e111ad8a403788935e4b2bd1150b201d9c79be ;;
    *) exit 2 ;;
  esac
fi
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
check_indexer() {
  local pattern=$1 shard
  for shard in shard1 shard2; do
    go test "${race[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer -run "$pattern" -count=1 -timeout 45m -v
  done
}
lint() {
  go vet "$@"
  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
  "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners "$@"
}
ruby_tests='Test.*Ruby|Test.*ImportPlacement|TestStaleLangsDetection'
go_tests='TestGoCallsAndArgumentsReachTheVersionOfTheirBuild|TestGoVersionsAgreeAfterSaveStartAndUpgrade|TestGoVersionFileDeleted|TestGoVersionAddedForThisSystem|TestUpgradeDropsLinksToOtherGoVersions|TestStaleLangsDetection'
if [[ "$WINDOWS_CHECKS" = true ]]; then
  case "$PART" in
    1) go test "${race[@]}" ./internal/goarity ./internal/resolver -run 'Test.*Constraint|TestBuiltHere|TestNameLimitsBuild|TestGoModuleExternBindingBoundaries|TestGoVersion' -count=1 -timeout 45m -v ;;
    2) check_indexer "$go_tests" ;;
  esac
else
  case "$PART" in
    1) go test "${race[@]}" ./internal/graph ./internal/parser/languages ./internal/resolver -count=1 -timeout 55m ;;
    2)
      check_indexer "$ruby_tests"
      lint ./internal/graph/... ./internal/parser/languages/... ./internal/resolver/... ./internal/indexer/...
      ;;
    3) go test "${race[@]}" ./internal/goarity ./internal/graph ./internal/parser/languages ./internal/resolver ./internal/semantic/tstypes -count=1 -timeout 55m ;;
    4)
      check_indexer "$go_tests"
      lint ./internal/goarity/... ./internal/graph/... ./internal/parser/languages/... ./internal/resolver/... ./internal/indexer/...
      ;;
  esac
fi
