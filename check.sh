#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
base=59dac01f89f492b1c5be22ef3a1e0504fe8f1221
pin=aa20b46d60ad2359175719a2544ae4955625aac0
root="$RUNNER_TEMP/parser-query-indexer"
mkdir -p "$root/bin"
git fetch -q origin +refs/pull/3505/head:refs/remotes/pr/3505
test "$(git rev-parse refs/remotes/pr/3505)" = "$pin"
for side in base trial; do git worktree add -q --detach "$root/$side" "$base"; done
git -C "$root/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$root/trial" rev-parse HEAD^{tree})" = 909d860b5bc1f2bb932038e10db4b6cf064d97c1
case "$PART" in
  1) shard=1; arms=(base trial) ;;
  2) shard=1; arms=(trial base) ;;
  3) shard=2; arms=(base trial) ;;
  4) shard=2; arms=(trial base) ;;
  *) exit 2 ;;
esac
tags=gortex_indexer_sharded,gortex_indexer_shard$shard
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
export GOMAXPROCS=4
for side in base trial; do
  (cd "$root/$side" && go test "${race[@]}" -tags "$tags" ./internal/indexer -c -o "$root/bin/$side")
done
seq=0
for side in "${arms[@]}"; do
  seq=$((seq+1))
  printf 'INDEXER shard=%s arm=%s side=%s\n' "$shard" "$seq" "$side"
  (cd "$root/$side/internal/indexer" && /usr/bin/time -f '%e %M' -o "$root/receipt" "$root/bin/$side" -test.parallel=4 -test.timeout=105m) >"$root/last.log" 2>&1 || {
    grep -m 18 -E '^(--- FAIL|panic:|fatal error:|FAIL)' "$root/last.log" || true
    tail -120 "$root/last.log"
    exit 1
  }
  tail -4 "$root/last.log"
  grep -Fxq PASS "$root/last.log"
  printf 'RESULT shard=%s arm=%s side=%s ' "$shard" "$seq" "$side"
  cat "$root/receipt"
done
