#!/bin/bash
set -euo pipefail

root=$(git rev-parse --show-toplevel)
head=a161e7e349ba5d3f73c6846ed310281aff212a81
work=$(cygpath -u "$RUNNER_TEMP")/pr3601
flags=(-trimpath -race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
git -C "$root" fetch -q origin +refs/pull/3601/head:refs/remotes/pr/3601
[[ "$(git -C "$root" rev-parse refs/remotes/pr/3601)" = "$head" ]]
git -C "$root" worktree add -q --detach "$work" "$head"
cd "$work"
printf 'CASE #3601 %s\n' "$(git rev-parse HEAD)"

mcp_pattern='^TestDedicatedFresh(NativeCertificate|NativeFilteredSourceChange|ExternalHardLink|ExternalJunction)$'
indexer_pattern='^Test(Relation|NativeRelation)'
tests=$(go test "${flags[@]}" -tags gortex_mcp_sharded,gortex_mcp_shard2 ./internal/mcp -list "$mcp_pattern")
for name in TestDedicatedFreshNativeCertificate TestDedicatedFreshNativeFilteredSourceChange TestDedicatedFreshExternalHardLink TestDedicatedFreshExternalJunction; do
  printf '%s\n' "$tests" | grep -Fx "$name" >/dev/null
done
go test "${flags[@]}" -tags gortex_mcp_sharded,gortex_mcp_shard2 ./internal/mcp -run "$mcp_pattern" -count=3 -timeout 20m
for shard in shard1 shard2; do
  go test "${flags[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer -run "$indexer_pattern" -count=2 -timeout 20m
done
printf 'RESULT Windows dedicated relation regression checks passed\n'
