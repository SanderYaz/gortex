#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
head=4526ef6451502abfff7a0c423c82ac1badeb5619
git fetch -q origin +refs/pull/3668/head:refs/remotes/pr/3668
test "$(git rev-parse refs/remotes/pr/3668)" = "$head"
git worktree add -q --detach "$RUNNER_TEMP/exact" "$head"
cd "$RUNNER_TEMP/exact"
base=$(git merge-base HEAD refs/remotes/origin/main)
git diff --check "$base" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$base" HEAD -- '*.go')
test "$(git rev-parse HEAD)" = "$head"
test "${#gofiles[@]}" -gt 0
unformatted=$(gofmt -l "${gofiles[@]}")
test -z "$unformatted" || { printf '%s\n' "$unformatted"; exit 1; }
tests='^(TestAtomicBatch|TestBatch(Create|Edit|Lifecycle)|TestFacade(CapabilitiesRequestShapes|CompactDescriptions|EditBatch|EditChanges)|TestParseBatchEdits|TestValidateBatchCreate|TestWorktreeBatchFacade|TestAgentMutationsRefuseGitMetadata|TestAgentWritesRefuseLanguageServerBuildConfig)'
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
case "$PART" in
  1|2) go test "${race[@]}" -tags "gortex_mcp_sharded,gortex_mcp_shard$PART" ./internal/mcp -run "$tests" -count=1 -timeout 45m -v ;;
  3)
    go vet ./internal/mcp/...
    go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
    "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/mcp/...
    ;;
  *) exit 2 ;;
esac
