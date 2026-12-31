#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
base=59dac01f89f492b1c5be22ef3a1e0504fe8f1221
pin=aa20b46d60ad2359175719a2544ae4955625aac0
root="$RUNNER_TEMP/parser-query-ci-suites"
mkdir -p "$root/bin"
git fetch -q origin +refs/pull/3505/head:refs/remotes/pr/3505
test "$(git rev-parse refs/remotes/pr/3505)" = "$pin"
for side in base trial; do git worktree add -q --detach "$root/$side" "$base"; done
git -C "$root/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$root/trial" rev-parse HEAD^{tree})" = 909d860b5bc1f2bb932038e10db4b6cf064d97c1

case "$PART" in 1|2|3|4) partition="indexer:$PART/4" ;; *) exit 2 ;; esac
export TEST_RACE=true TEST_WINDOWS=false TEST_WORKERS=4 TEST_TARGET=ubuntu-24.04 GORTEX_TEST_DEEP=0
for side in base trial; do
  (cd "$root/$side" && go build -trimpath -o "$root/bin/$side" ./scripts/ci-test)
done
seq=0
for side in base trial trial base; do
  seq=$((seq+1))
  label="$PART-$seq-$side"
  printf 'INDEXER_PARTITION %s arm %s side %s\n' "$partition" "$seq" "$side"
  if ! (cd "$root/$side" && /usr/bin/time -f '%e %M' -o "$root/$label.time" "$root/bin/$side" --target ubuntu-24.04 --partition "$partition") >"$root/$label.log" 2>&1; then
    tail -60 "$root/$label.log"
    exit 1
  fi
  tail -15 "$root/$label.log"
  printf 'CI_PARTITION_RESULT %s %s %s ' "$partition" "$seq" "$side"
  cat "$root/$label.time"
  grep -Ei 'flaky|rerun|retr(y|ied)' "$root/$label.log" || true
done
