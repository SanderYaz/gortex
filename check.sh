#!/bin/bash
set -euo pipefail

root=$(git rev-parse --show-toplevel)
head=1065648a18409534148a4c5def7166cbbf0d9b6b
work=$(cygpath -u "$RUNNER_TEMP")/pr3601
flags=(-trimpath -race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
git -C "$root" fetch -q origin +refs/pull/3601/head:refs/remotes/pr/3601
[[ "$(git -C "$root" rev-parse refs/remotes/pr/3601)" = "$head" ]]
git -C "$root" worktree add -q --detach "$work" "$head"
cd "$work"
printf 'CASE #3601 %s\n' "$(git rev-parse HEAD)"

mcp_pattern='^TestDedicatedFreshNativeCertificate'
indexer_pattern='^Test.*(RelationCertificate|RelationReconcile|RelationInventory|RelationJournal)'
go test "${flags[@]}" -tags gortex_mcp_sharded,gortex_mcp_shard2 ./internal/mcp -list "$mcp_pattern" | grep -q '^TestDedicatedFreshNativeCertificate$'
go test "${flags[@]}" -tags gortex_mcp_sharded,gortex_mcp_shard2 ./internal/mcp -run "$mcp_pattern" -count=3 -timeout 20m
for shard in shard1 shard2; do
  go test "${flags[@]}" -tags "gortex_indexer_sharded,gortex_indexer_$shard" ./internal/indexer -run "$indexer_pattern" -count=2 -timeout 20m
done
printf 'RESULT Windows dedicated relation regression checks passed\n'
