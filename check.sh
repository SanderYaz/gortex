# part 1: vet and the resolver, parser and semantic packages; part 2: the linter; part 3: store and graph packages; part 4: cmd and the rest
set -o pipefail; export CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'; O=$RUNNER_TEMP/rest.txt
say() { echo "RESULT $1 exit $2 after $((SECONDS / 60)) min"; }
case $PART in
1) go vet ./... > "$O" 2>&1; v=$?; tail -20 "$O"; say vet $v; go test -trimpath -timeout 30m ./internal/resolver/... ./internal/parser/... ./internal/semantic/... > "$O" 2>&1; r=$?; grep -E '^(--- FAIL|FAIL|panic)' "$O" | head -40; say 'resolver, parser, semantic' $r; exit $((v + r)) ;;
2) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 || { say 'installing the linter' 1; exit 1; }; "$(go env GOPATH)/bin/golangci-lint" run --timeout 40m ./... > "$O" 2>&1; r=$?; tail -40 "$O"; say lint $r; exit $r ;;
3) go test -trimpath -timeout 40m ./internal/graph/... > "$O" 2>&1; r=$?; grep -E '^(--- FAIL|FAIL|panic)' "$O" | head -40; say 'graph and store' $r; exit $r ;;
4) go test -trimpath -timeout 40m $(go list ./... | grep -vE '/internal/(indexer|mcp|resolver|parser|semantic|graph|citest)(/|$)') > "$O" 2>&1; r=$?; grep -E '^(--- FAIL|FAIL|panic)' "$O" | head -40; say 'all other packages' $r; exit $r ;;
esac
