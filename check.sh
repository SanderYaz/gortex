#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
base=39ee5ecfaed91200dd9fc1113c1b347d1ccded24
pin=f76d14a7d9abf900efc17cb8ef58999126a34049
git fetch -q origin +refs/pull/3662/head:refs/remotes/pr/3662
test "$(git rev-parse refs/remotes/pr/3662)" = "$pin"
export SAS_WITNESS="$RUNNER_TEMP/sas-source"
mkdir -p "$SAS_WITNESS"
for f in mp_ds2ddl.sas mp_getpk.sas mp_createconstraints.sas; do
  curl -fsSL --retry 2 "https://raw.githubusercontent.com/sasjs/core/06cc3fbe7deec759bbcd368c98e10067a939645e/base/$f" > "$SAS_WITNESS/$f"
done
printf '%s' 'package languages

import (
    "fmt"
    "os"
    "path/filepath"
    "testing"

    "github.com/zzet/gortex/internal/graph"
)

func TestReviewSASMacroSites(t *testing.T) {
    root := os.Getenv("SAS_WITNESS")
    controls := map[string][]int{
        "mp_ds2ddl.sas": {96},
        "mp_getpk.sas": {22, 66, 67, 69, 70},
        "mp_createconstraints.sas": {17, 18, 19},
    }
    for name, lines := range controls {
        raw, err := os.ReadFile(filepath.Join(root, name))
        if err != nil { t.Fatal(err) }
        reviewSASCallSites(t, name, raw, lines)
    }
    text := `%macro helper;
%mend;
proc print data=sashelp.class;
  title '"'"'literal %helper;'"'"';
  %helper;
  title "expanded %helper;";
run;
`
    reviewSASCallSites(t, "quoted.sas", []byte(text), []int{4, 5, 6})
}

func reviewSASCallSites(t *testing.T, name string, raw []byte, lines []int) {
    t.Helper()
    extracted, err := NewSASExtractor().Extract(name, raw)
    if err != nil { t.Fatal(err) }
    for _, line := range lines {
        edges := []string{}
        for _, ed := range extracted.Edges {
            if ed.Line == line && ed.Kind == graph.EdgeCalls { edges = append(edges, fmt.Sprintf("%s -> %s", ed.From, ed.To)) }
        }
        t.Logf("CALL SITE %s:%d %v", name, line, edges)
    }
}
' >"$SAS_WITNESS/witness.go"
gofmt -w "$SAS_WITNESS/witness.go"
git worktree add -q --detach "$RUNNER_TEMP/baseline" "$base"
git worktree add -q --detach "$RUNNER_TEMP/candidate" "$base"
git -C "$RUNNER_TEMP/candidate" -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$pin"
for side in baseline candidate; do
  printf '%s\n' "$side"
  cd "$RUNNER_TEMP/$side"
  cp "$SAS_WITNESS/witness.go" internal/parser/languages/review_sas_site_test.go
  go test -trimpath ./internal/parser/languages/ -run '^TestReviewSASMacroSites$' -v -count=1 -timeout 10m
  rm internal/parser/languages/review_sas_site_test.go
done
