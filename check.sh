#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
head=4e64408a96aef402a745757969c010764b5fad43
git fetch -q origin +refs/pull/3372/head:refs/remotes/pr/3372
test "$(git rev-parse refs/remotes/pr/3372)" = "$head"
git worktree add -q --detach "$RUNNER_TEMP/exact" "$head"
cd "$RUNNER_TEMP/exact"
mb=$(git merge-base HEAD refs/remotes/origin/main)
git diff --check "$mb" HEAD
mapfile -d '' -t gofiles < <(git diff --name-only --diff-filter=ACMRT -z "$mb" HEAD -- '*.go')
test -z "$(gofmt -l "${gofiles[@]}")"
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
case "$PART" in
  1)
    go test "${race[@]}" ./internal/semantic/goanalysis/ -count=1 -timeout 45m
    GORTEX_GOTYPES_NEEDDEPS=1 go test -trimpath ./internal/semantic/goanalysis/ -run 'SplitLoadParity|WholeModuleLoadClassifies' -count=1 -timeout 30m
    ;;
  2)
    go vet ./internal/semantic/... ./internal/indexer/...
    for shard in shard1 shard2; do
      go test "${race[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer/ -run 'TestDirtyChainSemanticScope|TestGenerationWorkCounters' -count=1 -timeout 45m
    done
    go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
    "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/semantic/... ./internal/indexer/...
    ;;
  *) exit 2 ;;
esac
