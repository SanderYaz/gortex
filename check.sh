# the command package alone, with everything that says why it failed
set -o pipefail; export CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'; O=$RUNNER_TEMP/cmd.txt
go test -trimpath -timeout 40m ./cmd/gortex/ > "$O" 2>&1; r=$?; wc -l "$O"; grep -nE '^ *--- FAIL|^FAIL|^panic|wrote through|DATA RACE|fatal error|signal:' "$O" | head -60; echo '--- last lines'; tail -60 "$O" | cut -c1-400
n=$(grep -nE '^ *--- FAIL|^panic|wrote through|fatal error' "$O" | head -1 | cut -d: -f1); [ -n "$n" ] && { echo '--- around the first'; sed -n "$((n > 60 ? n - 60 : 1)),$((n + 40))p" "$O" | cut -c1-400; }
echo "RESULT cmd/gortex exit $r after $((SECONDS / 60)) min"; exit $r
