//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
	"github.com/zzet/gortex/internal/parser/languages"
	"github.com/zzet/gortex/internal/search"
)

// A call that an older version linked to the wrong method is linked again when
// a newer version opens the index, although no file changed. The versions are
// those of v0.64.15.
func TestUpgradeDecidesStoredCallsAgain(t *testing.T) {
	// The first run is the wrong target, start calls the second one.
	cases := map[string]struct {
		file, src string
		version   int
	}{
		"cpp":        {"a.cpp", "class Bad { public: void run() {} };\nclass Good { public:\n  void run() {}\n  void start() { this->run(); }\n};\n", 9},
		"csharp":     {"a.cs", "class Bad { public void run() {} }\nclass Good {\n  public void run() {}\n  public void start() { this.run(); }\n}\n", 30},
		"dart":       {"a.dart", "class Bad { static void run() {} }\nclass Good {\n  static void run() {}\n  void start() { Good.run(); }\n}\n", 3},
		"go":         {"a.go", "package a; type Bad struct{}; func (b Bad) run() {}\ntype Good struct{}\nfunc (g Good) run() {}\nfunc (g Good) start() { g.run() }\n", 23},
		"java":       {"a.java", "class Bad { void run() {} }\nclass Good {\n  void run() {}\n  void start() { this.run(); }\n}\n", 8},
		"javascript": {"a.js", "class Bad { run() {} }\nfunction run() {}\nfunction start() { run(); }\n", 14},
		"kotlin":     {"a.kt", "class Bad { fun run() {} }\nclass Good {\n  fun run() {}\n  fun start() { this.run() }\n}\n", 4},
		"python":     {"a.py", "class Bad:\n  def run(self): pass\nclass Good:\n  def run(self): pass\n  def start(self): self.run()\n", 16},
		"scala":      {"a.scala", "class Bad { def run(): Unit = {} }\nclass Good {\n  def run(): Unit = {}\n  def start(): Unit = { this.run() }\n}\n", 5},
		"swift":      {"a.swift", "class Bad { func run() {} }\nclass Good {\n  func run() {}\n  func start() { self.run() }\n}\n", 4},
		"typescript": {"a.ts", "class Bad { run() {} }\nclass Good {\n  run() {}\n  start() { this.run(); }\n}\n", 22},
	}
	for lang, tc := range cases {
		t.Run(lang, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, tc.file), tc.src)
			entry := config.RepoEntry{Path: root, Name: "repo"}
			cm := newTestConfigManager(t)
			cm.Global().ReplaceRepos([]config.RepoEntry{entry})
			store := openTestSqlite(t)
			start := func() *MultiIndexer {
				reg := parser.NewRegistry()
				languages.RegisterAll(reg)
				return NewMultiIndexer(graph.Store(store), reg, search.NewNull(), cm, zap.NewNop())
			}
			seed := start()
			_, err := seed.IndexAll()
			require.NoError(t, err)

			call := func() *graph.Edge {
				for _, e := range store.GetRepoEdges("repo") {
					if e.Kind == graph.EdgeCalls && strings.HasSuffix(e.From, "start") {
						return e
					}
				}
				t.Fatal("the call is missing")
				return nil
			}
			var runs []*graph.Node
			for _, n := range store.GetFileNodes("repo/" + tc.file) {
				if n.Name == "run" {
					runs = append(runs, n)
				}
			}
			require.Len(t, runs, 2)
			sort.Slice(runs, func(i, j int) bool { return runs[i].StartLine < runs[j].StartLine })
			bad, good := runs[0].ID, runs[1].ID
			e := call()
			require.Equal(t, good, e.To, "a new index links the call to the second one")
			e.To = bad
			store.ReindexEdge(e, good)
			require.Equal(t, bad, call().To)

			state, found, err := store.GetRepoIndexState("repo")
			require.NoError(t, err)
			require.True(t, found)
			stored := extractorVersionsSnapshot()
			stored[lang] = tc.version
			encoded, err := json.Marshal(stored)
			require.NoError(t, err)
			state.ExtractorVersions = string(encoded)
			require.NoError(t, store.SetRepoIndexState(state))

			_, err = start().ReconcileRepoCtx(t.Context(), entry, seed.GetIndexer("repo").FileMtimes())
			require.NoError(t, err)
			assert.Equal(t, good, call().To, "the stored link is decided again")
		})
	}
}
