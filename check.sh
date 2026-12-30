#!/bin/bash
set -euo pipefail
export CGO_CFLAGS="-O2 -g -fno-strict-aliasing" CGO_CXXFLAGS="-O2 -g -fno-strict-aliasing"
export GOMAXPROCS=2
base=31b705ccfa9dd4ec315c31896d2ccd52262695fb
head=41f06367df95f67819fdc207212add9b430ca29f
repo=$(git rev-parse --show-toplevel)
job=$(mktemp -d "$RUNNER_TEMP/detached-bench.XXXXXXXX")
case "$PART" in
  1)
    project=swift
    remote=https://github.com/apple/swift-nio.git
    commit=1c30f0f2053b654e3d1302492124aa6d242cdba7
    file=Sources/NIOCore/IOData.swift
    ;;
  2)
    project=cpp
    remote=https://github.com/fmtlib/fmt.git
    commit=e424e3f2e607da02742f73db84873b8084fc714c
    file=include/fmt/format.h
    ;;
  *) exit 2 ;;
esac
git fetch -q origin +refs/pull/3488/head:refs/remotes/pr/3488
test "$(git rev-parse refs/remotes/pr/3488)" = "$head"
git worktree add -q --detach "$job/base" "$base"
git worktree add -q --detach "$job/pr" "$base"
git -C "$job/pr" -c user.name=Timing -c user.email=timing@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$head"
git init -q "$job/source"
git -C "$job/source" fetch -q --depth=1 "$remote" "$commit"
git -C "$job/source" checkout -q --detach FETCH_HEAD
test "$(git -C "$job/source" rev-parse HEAD)" = "$commit"
test -f "$job/source/$file"
cat > "$job/bench.go" <<'GO'
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zzet/gortex/pkg/gortex"
)

func checked(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	project, source, relative, store, arm := os.Args[1], os.Args[2], os.Args[3], os.Args[4], os.Args[5]
	path := filepath.Join(source, relative)
	input, err := os.ReadFile(path)
	checked(err)
	marker := "return 731"
	body := "\nprivate func graphTimingFixture() -> Int { return 731 }\n"
	if project == "cpp" {
		body = "\n#ifndef GORTEX_TIMING_FIXTURE\n#define GORTEX_TIMING_FIXTURE\nstatic inline int graphTimingFixture() { return 731; }\n#endif\n"
	}
	original := string(input) + body
	if strings.Count(original, marker) != 1 {
		log.Fatal("fixture marker is ambiguous")
	}
	write := func(content string) {
		checked(os.WriteFile(path, []byte(content), 0o644))
	}
	write(original)
	engine, err := gortex.New(gortex.WithWorkers(1), gortex.WithStorePath(store))
	checked(err)
	defer func() { checked(engine.Close()) }()
	_, err = engine.Index(source)
	checked(err)
	for _, kind := range []string{"body", "line_shift"} {
		for i := 0; i < 10; i++ {
			write(original)
			checked(engine.IndexFile(path))
			changed := strings.Replace(original, marker, fmt.Sprintf("return %d", 800+i), 1)
			if kind == "line_shift" {
				changed = "// timing line shift\n" + original
			}
			write(changed)
			t := time.Now()
			err := engine.IndexFile(path)
			ms := float64(time.Since(t)) / float64(time.Millisecond)
			checked(err)
			fmt.Printf("sample %s %s %d %.6f\n", arm, kind, i, ms)
		}
	}
}
GO
test -z "$(gofmt -l "$job/bench.go")"
for arm in base pr; do
  cd "$job/$arm"
  go build -trimpath -o "$job/bench-$arm" "$job/bench.go"
done
printf 'project %s fixture %s main %s change %s\n' "$project" "$commit" "$base" "$head"
cd "$repo"
for arm in base-1 pr-1 base-2 pr-2; do
  code=${arm%-*}
  work="$job/run-$arm"
  git clone -q --shared "$job/source" "$work"
  "$job/bench-$code" "$project" "$work" "$file" "$job/store-$arm.sqlite" "$arm" \
    > "$job/$arm.samples" 2> "$job/$arm.stderr" || { tail -15 "$job/$arm.stderr"; exit 1; }
  cat "$job/$arm.samples"
done
