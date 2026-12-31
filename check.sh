#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
base=59dac01f89f492b1c5be22ef3a1e0504fe8f1221
pin=9474320272baa47e9ea564358033f84e75adbf1e
root="$RUNNER_TEMP/hook-command-controls"
mkdir -p "$root"
git fetch -q origin +refs/pull/3675/head:refs/remotes/pr/3675
test "$(git rev-parse refs/remotes/pr/3675)" = "$pin"
for side in base trial; do git worktree add -q --detach "$root/$side" "$base"; done
git -C "$root/trial" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
test "$(git -C "$root/trial" rev-parse HEAD^{tree})" = ab4df48a6fc3f2bc28c7f3568bd53259862c4f03
race=(-race -trimpath -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false)
for side in base trial; do
  code=0
  (cd "$root/$side" && go test "${race[@]}" ./internal/agents/claudecode/... -run '^TestResolveHookCommand$' -count=1 -timeout 25m -v) > "$root/$side.log" 2>&1 || code=$?
  printf 'HOOK RESOLUTION %s exit %s\n' "$side" "$code"
  grep -E '^--- (PASS|FAIL):|^[[:space:]]+--- (PASS|FAIL):|^FAIL' "$root/$side.log"
  grep -Eq '^--- (PASS|FAIL): TestResolveHookCommand ' "$root/$side.log"
done
