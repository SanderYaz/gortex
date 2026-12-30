#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
unset AI_API_KEY
pin=f42f0f2fcfd4070f09ab0ca43235ffff379af734
git fetch -q origin +refs/pull/3660/head:refs/remotes/pr/3660
test "$(git rev-parse refs/remotes/pr/3660)" = "$pin"
git worktree add -q --detach "$RUNNER_TEMP/preset" "$pin"
cd "$RUNNER_TEMP/preset"
test -z "$(gofmt -l internal/llm/presets.go internal/llm/presets_test.go)"
go vet ./internal/llm/...
go test -trimpath -race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false ./internal/llm/... -count=1 -timeout 35m
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0
"$(go env GOPATH)/bin/golangci-lint" run --allow-parallel-runners ./internal/llm/...
printf 'RESULT exact gateway preset tests and lint passed\n'
