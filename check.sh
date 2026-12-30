#!/bin/bash
set -euo pipefail

root=$(git rev-parse --show-toplevel)
case "$PART" in
  1) number=3601; head=a161e7e349ba5d3f73c6846ed310281aff212a81 ;;
  *) exit 2 ;;
esac
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
lint="$(go env GOPATH)/bin/golangci-lint"
git fetch -q origin "+refs/pull/$number/head:refs/remotes/pr/$number"
[[ "$(git rev-parse refs/remotes/pr/$number)" = "$head" ]]
git worktree add -q --detach "$RUNNER_TEMP/pr$number" "$head"
cd "$RUNNER_TEMP/pr$number"
merge_base=$(git merge-base HEAD refs/remotes/origin/main)
mapfile -t packages < <(git diff --name-only "$merge_base" HEAD -- '*.go' | xargs -n1 dirname | sort -u | while read -r dir; do
  if [[ -d "$dir" ]] && compgen -G "$dir/*.go" >/dev/null; then
    printf './%s/...\n' "$dir"
  fi
done)
[[ "${#packages[@]}" -gt 0 ]]
printf 'PR %s %s\n' "$number" "$(git rev-parse HEAD)"
"$lint" run --allow-parallel-runners "${packages[@]}"
printf 'RESULT lint passed\n'
