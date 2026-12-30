#!/bin/bash
set -euo pipefail
export CGO_ENABLED=1 CGO_CFLAGS='-O2 -g -fno-strict-aliasing' CGO_CXXFLAGS='-O2 -g -fno-strict-aliasing'
base=31b705ccfa9dd4ec315c31896d2ccd52262695fb
head=7c450f7de3aa9a2ef2d28ed7760f34d78fb3637d
w="$RUNNER_TEMP/lua-fallback"
git fetch -q origin +refs/pull/3648/head:refs/remotes/pr/3648
test "$(git rev-parse refs/remotes/pr/3648)" = "$head"
git worktree add -q --detach "$w" "$base"
cd "$w"
if [[ "$PART" = 2 ]]; then
  git -c user.name=Validation -c user.email=validation@example.invalid -c commit.gpgsign=false merge -q --no-ff --no-edit "$head"
fi
fixture=internal/indexer/lua_fallback_ambiguity_test.go
printf '%s' 'package indexer

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
	"github.com/zzet/gortex/internal/search"
)

func TestCommunityLuaFallbackAmbiguity(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"app/passthrough.lua": "return {}\n",
		"app/one.lua":         "local One = {}\nfunction One:normalize(x) return x end\nreturn One\n",
		"app/two.lua":         "local Two = {}\nfunction Two:normalize(x) return x end\nreturn Two\n",
		"app/plain.lua":       "function normalize(x) return x end\nreturn {}\n",
		"fs/client.lua":       "local M = {}\nlocal passthrough = require(\"app.passthrough\")\nfunction M.run() return passthrough.normalize(1) end\nreturn M\n",
	}
	for name, body := range files {
		writeFileMk(t, filepath.Join(root, name), body)
	}
	_, store := newSQLiteIndexer(t)
	registry := newTestRegistry()
	registry.Register(languages.NewLuaExtractor())
	cfg := &config.GlobalConfig{Repos: []config.RepoEntry{{Name: "repo", Path: root}}}
	cfg.SetConfigPath(filepath.Join(t.TempDir(), "config.yaml"))
	require.NoError(t, cfg.Save())
	manager, err := config.NewConfigManager(cfg.ConfigPath())
	require.NoError(t, err)
	mi := NewMultiIndexer(store, registry, search.NewNull(), manager, zap.NewNop())
	t.Cleanup(func() { require.NoError(t, mi.Close(context.Background())) })
	_, err = mi.IndexAll()
	require.NoError(t, err)

	for id, expected := range map[string]graph.NodeKind{
		"app/one.lua::One.normalize": graph.KindMethod,
		"app/two.lua::Two.normalize": graph.KindMethod,
		"app/plain.lua::normalize":   graph.KindFunction,
	} {
		node := store.GetNode(builderGraphPath("repo", id))
		require.NotNil(t, node, id)
		require.Equal(t, expected, node.Kind, id)
	}
	var calls []string
	for _, edge := range store.GetOutEdges(builderGraphPath("repo", "fs/client.lua::M.run")) {
		if edge.Kind == graph.EdgeCalls {
			fmt.Printf("call witness: from=%s target=%s origin=%s\n", edge.From, edge.To, edge.Origin)
			calls = append(calls, edge.To)
		}
	}
	require.Len(t, calls, 1)
	require.True(t, graph.IsUnresolvedTarget(calls[0]), "a module without the named member picked an unrelated declaration")
}
' > "$fixture"

test -z "$(gofmt -l "$fixture")"
go test -trimpath ./internal/indexer/ -run '^TestCommunityLuaFallbackAmbiguity$' -count=1 -v -timeout 8m
