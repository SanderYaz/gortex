#!/bin/bash
set -uo pipefail

root=$(git rev-parse --show-toplevel)
base=d75d78b9be7d674ec1f88b0b7ffc6dc9d03300c7
head=7de50e7ecce6cb967d03a9ebb2999c16310b5dbb
runner_tmp=$(cygpath -u "$RUNNER_TEMP")
flags='-race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false'
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 || exit 1
lint=$(cygpath -u "$(go env GOPATH)")/bin/golangci-lint.exe
git -C "$root" fetch -q origin +refs/pull/3601/head:refs/remotes/pr/3601 || exit 1
[[ "$(git -C "$root" rev-parse refs/remotes/pr/3601)" = "$head" ]] || exit 1
cli=TestCLIAndMCPResolveTheSameViewForTheSamePath
cli="$cli|TestCLIAndMCPAdmitTheSamePaths|TestDispatcher_LoadingLinkedCheckoutFacadeCatalog"
cli="$cli|TestEmbeddedMCPPrivateNotebookServesLinkedCheckout|TestRunMCPMismatchNeverCreatesEmbeddedStore"
cli="$cli|TestRunMCPObservedMismatchSurvivesReadyThenUnavailableProxy|TestRunMCPHandoffMismatchSurvivesUnavailableProxy"
cli="$cli|TestProbeViewRouteWithdrawnAfterTheBindingIsNotExact|TestRunTrackConfiguredCollisionReachesDaemonAuthority"
for side in base pr; do
  revision=$base
  if [[ "$side" = pr ]]; then revision=$head; fi
  work="$runner_tmp/side-$side"
  git -C "$root" worktree add -q --detach "$work" "$revision" || exit 1
  cd "$work" || exit 1
  printf 'CASE %s %s\n' "$side" "$(git rev-parse HEAD)"
  go test -trimpath $flags ./cmd/gortex -run "^($cli)$" -count=2 -timeout 15m > "$runner_tmp/$side-cli.log" 2>&1
  printf 'RESULT %s CLI %s\n' "$side" "$?"
  grep -E '^ok|^FAIL|--- FAIL|Should be|expected:|actual' "$runner_tmp/$side-cli.log" | head -65
  if [[ "$side" = pr ]]; then
    go test -trimpath $flags -tags gortex_mcp_sharded,gortex_mcp_shard2 ./internal/mcp -run '^TestDedicatedFreshNativeCertificate$' -count=2 -timeout 15m > "$runner_tmp/$side-mcp.log" 2>&1
    printf 'RESULT %s MCP %s\n' "$side" "$?"
    grep -E '^ok|^FAIL|--- FAIL|Should be|Error:|Messages:' "$runner_tmp/$side-mcp.log" | head -25
  fi
  "$lint" run --allow-parallel-runners ./cmd/gortex/... > "$runner_tmp/$side-lint.log" 2>&1
  printf 'RESULT %s lint %s\n' "$side" "$?"
  grep -E '\bSA4023\b|^0 issues\.' "$runner_tmp/$side-lint.log" | head -25
done
printf 'RESULT diagnostic completed\n'
