#!/bin/bash
set -euo pipefail

root=$(git rev-parse --show-toplevel)
case "$PART" in
  1) number=3601; head=7de50e7ecce6cb967d03a9ebb2999c16310b5dbb ;;
  2) number=3647; head=da74947c382e61a862a5795bb065a283a9f8ef9a ;;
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
