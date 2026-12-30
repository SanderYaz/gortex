#!/bin/bash
# Tests of contributor pull requests at their heads, split over parts.
# Small changed packages run whole with race; indexer and mcp run the Test
# functions each pull request adds or changes, in both halves. Then lint.
set -uo pipefail
cd "$(git rev-parse --show-toplevel)"
PRS="3622:c90896f2523078e7c5910b683c3f4b769ce7c964 3623:2f160f7a2123f0920460e4b365d6e3f447f44f0f 3624:40b6149cb843630e144329ed46a3e849be7457fb 3625:6414681ca9a0dcd456cbcbe83cfbe22360921cce 3626:e9c833d7b148c1a06eef77500b4bd28167adad56 3628:0c216d5b6fefb7c4dbe033a05abdc589bd39a229 3577:7459edc40eab2035b2580366db04139c1f133edc 3608:f214f4f407de0ea732382cbbd0437c03ca023c2f 3609:3dd7fcd19da88a20632f7a44bf793a88d7b65f66 3601:9d41464cf4d5715afe1b4f06aa1b053ca951dc07 3591:284696600d4a8512f16a527014b3a777c20e6f71"
RACE='-race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false'
NPARTS=6
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 >/dev/null 2>&1 || echo "lint install failed"
LINT=$(go env GOPATH)/bin/golangci-lint
ROOT=$PWD; i=0; rc=0
for p in $PRS; do
  i=$((i + 1)); [ $(( (i - 1) % NPARTS + 1 )) = "$PART" ] || continue
  n=${p%%:*}; h=${p#*:}; w=$RUNNER_TEMP/pr$n
  cd "$ROOT"
  git fetch -q origin "+refs/pull/$n/head:refs/remotes/pr/$n" || { echo "## #$n FETCH FAILED"; rc=1; continue; }
  git worktree add -q --detach "$w" "$h" || { echo "## #$n CHECKOUT FAILED $h"; rc=1; continue; }
  cd "$w"; echo "## #$n $(git rev-parse HEAD) $(date -u +%H:%M)"
  mb=$(git merge-base HEAD refs/remotes/origin/main)
  pkgs=$(git diff --name-only "$mb" HEAD -- '*.go' | xargs -n1 dirname 2>/dev/null | sort -u | while read -r d; do [ -d "$d" ] && ls "$d"/*.go >/dev/null 2>&1 && echo "./$d/"; done)
  [ -z "$pkgs" ] && { echo "no go packages"; continue; }
  echo "pkgs: $(echo $pkgs | tr '\n' ' ')"
  for d in $pkgs; do
    case $d in
      ./internal/indexer/|./internal/mcp/)
        k=$(basename "$d")
        names=$(git diff -U0 "$mb" HEAD -- "${d}*_test.go" | grep -E '^\+func Test[A-Za-z0-9_]+\(' | sed -E 's/^\+func (Test[A-Za-z0-9_]+)\(.*/\1/' | sort -u | tr '\n' '|' | sed 's/|$//')
        if [ -z "$names" ]; then echo "[$k] no added/changed tests; compile only"; go vet -tags "gortex_${k}_sharded,gortex_${k}_shard1" "$d" >/dev/null 2>&1 && echo "[$k] vet ok" || { echo "[$k] VET FAIL"; rc=1; }; continue; fi
        echo "[$k] -run ^($names)\$"
        for s in shard1 shard2; do
          out=$(go test -trimpath $RACE -tags "gortex_${k}_sharded,gortex_${k}_$s" "$d" -run "^($names)\$" -count=1 -timeout 45m 2>&1); r=$?
          echo "$out" | grep -E '^(ok|FAIL|--- FAIL|panic)' | sed "s/^/[$s] /"
          [ $r = 0 ] || { rc=1; echo "$out" | grep -nE -A20 '^ *--- FAIL|^panic' | cut -c1-300 | head -80; }
        done;;
      *)
        out=$(go test -trimpath $RACE "$d" -count=1 -timeout 45m 2>&1); r=$?
        echo "$out" | grep -E '^(ok|FAIL|--- FAIL|panic)'
        [ $r = 0 ] || { rc=1; echo "$out" | grep -nE -A20 '^ *--- FAIL|^panic' | cut -c1-300 | head -80; };;
    esac
  done
  echo "lint: $("$LINT" run $pkgs 2>&1 | tail -1)"
done
echo "RESULT part $PART exit $rc after $((SECONDS / 60)) min"; exit $rc
