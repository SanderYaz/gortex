#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
case "$PART" in
  1) number=2913; head=00624d57010373a33d1344f52e31f1ed65ffdeb8
     focus='^(TestChainFold|TestFollowupWithout|TestEnrichmentFollowup|TestDirtyChain|TestBuilderGeneration)' ;;
  2) number=3387; head=9553676c2ba201c12da55f819d2bcd0d5df5ed0b
     focus='^(TestEnrichmentFollowup|TestCheckoutCoordinator|TestCheckoutMutation|TestRearmedLaneYield|TestStarvedCycle)' ;;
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
pkgs=(./internal/indexer/...)
if [ "$number" = 2913 ]; then
  pkgs+=(./internal/graphview/...)
  go test "${race[@]}" ./internal/graphview/... -count=1 -timeout 50m
fi
for shard in shard1 shard2; do
  go test "${race[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer -run "$focus" -count=1 -timeout 50m -v
done
if [ "$RUNNER_OS" = Linux ]; then
  go vet "${pkgs[@]}"
  go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
  "$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners "${pkgs[@]}"
fi
