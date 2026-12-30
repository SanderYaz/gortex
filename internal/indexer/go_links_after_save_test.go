//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/semantic"
	"github.com/zzet/gortex/internal/semantic/goanalysis"
)

func goLinksTree(app string) map[string]string {
	return map[string]string{
		"go.mod": "module example.com/shop\n\ngo 1.22\n",
		"lib/lib.go": `package lib

type Config struct {
	Name string
	Size int
}

const Max = 10

var Default = Config{Name: "x"}

func (c Config) Label() string { return c.Name }
`,
		"app/peer.go": "package app\n\ntype state struct{ hits int }\n\nvar total int\n",
		"app/app.go":  app,
	}
}

const goLinksApp = `package app

import (
	"net/http"
	"strings"

	"example.com/shop/lib"
)

type page struct {
	head  http.Header
	files interface{ Get(name string) string }
}

// The second Get has no node, and a save takes it for the first.
func Find(p *page) string {
	name := p.head.Get("name")
	return p.files.Get(name)
}

func Run(c lib.Config, s *state) string {
	s.hits++
	total += s.hits
	if c.Size > lib.Max {
		c = lib.Default
	}
	label := c.Label()
	return strings.ToUpper(label + c.Name)
}
`

// goTypesLinksOf returns the compiler's links of the nodes of one file.
func goTypesLinksOf(store graph.Store, file string) []string {
	var links []string
	for _, node := range store.GetFileNodes(file) {
		for _, e := range store.GetOutEdges(node.ID) {
			if source, _ := e.Meta["semantic_source"].(string); source == "go-types" {
				links = append(links, goLink(e))
			}
		}
	}
	return links
}

// assertLinksOfNewIndex compares one file's compiler links with a new index.
// Either store may hold a link in another form: a re-parse can prove a call
// itself, and then the compiler has nothing to add.
func assertLinksOfNewIndex(t *testing.T, store, fresh graph.Store, file string) {
	t.Helper()
	proven := func(g graph.Store, of func(*graph.Edge) bool) []string {
		var links []string
		for _, node := range g.GetFileNodes(file) {
			for _, e := range g.GetOutEdges(node.ID) {
				if e.Confidence >= 1 && of(e) {
					links = append(links, goLink(e))
				}
			}
		}
		return links
	}
	every := func(*graph.Edge) bool { return true }
	compiler := func(e *graph.Edge) bool { return e.Origin == graph.OriginLSPResolved }
	assert.Subset(t, proven(store, every), goTypesLinksOf(fresh, file), "%s: a link is missing", file)
	assert.Subset(t, proven(fresh, every), goTypesLinksOf(store, file), "%s: a link is wrong", file)
	assert.Subset(t, proven(fresh, every), proven(store, compiler), "%s: a link is wrong", file)
	assert.ElementsMatch(t, openCallsOf(fresh, file), openCallsOf(store, file), "%s: open calls", file)
}

func openCallsOf(store graph.Store, file string) []string {
	var calls []string
	for _, node := range store.GetFileNodes(file) {
		for _, e := range store.GetOutEdges(node.ID) {
			if e.Kind == graph.EdgeCalls && graph.IsUnresolvedTarget(e.To) {
				calls = append(calls, goLink(e))
			}
		}
	}
	return calls
}

func goLink(e *graph.Edge) string {
	return fmt.Sprintf("%s %s -> %s @%d", e.Kind, e.From, e.To, e.Line)
}

// Given a Go file saved while the daemon does not type-check on save, when
// the daemon starts again, then the file has every compiler link a new index
// has: uses of types, fields, constants, variables, locals and outside
// functions, at their new lines, and the file is off the ledger.
func TestStartBringsBackTheCompilerLinksOfASavedFile(t *testing.T) {
	t.Setenv("GORTEX_ENRICH_MIN_NODES", "0")
	builderIsolateGit(t)
	repo := builderTempDir(t, "saved")
	builderWriteTree(t, repo, goLinksTree(goLinksApp))
	store := builderOpenStore(t, "saved")
	idx := newGoDeletionTestIndexer(t, store)
	_, err := idx.Index(repo)
	require.NoError(t, err)

	const file = builderRepoPrefix + "/app/app.go"
	saved := filepath.Join(repo, "app", "app.go")
	require.NoError(t, os.WriteFile(saved, []byte(goLinksApp+"\nfunc Added() int { return total }\n"), 0o644))
	require.NoError(t, idx.IndexFile(saved))
	require.Equal(t, []string{file}, pendingLedger(t, idx))

	fresh := builderOpenStore(t, "fresh")
	_, err = newGoDeletionTestIndexer(t, fresh).Index(repo)
	require.NoError(t, err)
	require.Greater(t, len(goTypesLinksOf(fresh, file)), 10)

	restarted := newGoDeletionTestIndexer(t, store)
	restarted.SetRootPath(repo)
	require.True(t, restarted.MaybeSeedPendingEnrich())
	require.NoError(t, restarted.runDeferredEnrichErr(t.Context(), true))
	assertLinksOfNewIndex(t, store, fresh, file)
	assert.Empty(t, pendingLedger(t, restarted))
}

// Given a saved file whose package does not compile, when the pass runs, then
// the file stays on the ledger for the next one, also when the pass covers the
// whole repository, and leaves it with every link once the package compiles.
func TestAFileOfABrokenPackageStaysOnTheLedger(t *testing.T) {
	t.Setenv("GORTEX_ENRICH_MIN_NODES", "0")
	builderIsolateGit(t)
	repo := builderTempDir(t, "broken")
	builderWriteTree(t, repo, goLinksTree(goLinksApp))
	store := builderOpenStore(t, "broken")
	idx := newGoDeletionTestIndexer(t, store)
	_, err := idx.Index(repo)
	require.NoError(t, err)

	const file = builderRepoPrefix + "/app/app.go"
	saved := filepath.Join(repo, "app", "app.go")
	require.NoError(t, os.WriteFile(saved, []byte(goLinksApp+"\nfunc Added() int { return nowhere }\n"), 0o644))
	require.NoError(t, idx.IndexFile(saved))

	idx.markPendingEnrichFiles([]string{file})
	require.NoError(t, idx.runDeferredEnrichErr(t.Context(), false))
	assert.Equal(t, []string{file}, pendingLedger(t, idx))
	assert.False(t, idx.pendingEnrich.Load(), "without a change the same pass gives the same answer")

	idx.markPendingEnrichFull()
	require.NoError(t, idx.runDeferredEnrichErr(t.Context(), false))
	assert.Equal(t, []string{file}, pendingLedger(t, idx))

	peer := filepath.Join(repo, "app", "peer.go")
	require.NoError(t, os.WriteFile(peer, []byte("package app\n\ntype state struct{ hits int }\n\nvar total, nowhere int\n"), 0o644))
	require.NoError(t, idx.IndexFile(peer))
	idx.markPendingEnrichFiles([]string{file, builderRepoPrefix + "/app/peer.go"})
	require.NoError(t, idx.runDeferredEnrichErr(t.Context(), false))
	assert.Empty(t, pendingLedger(t, idx))

	fresh := builderOpenStore(t, "fresh")
	_, err = newGoDeletionTestIndexer(t, fresh).Index(repo)
	require.NoError(t, err)
	assertLinksOfNewIndex(t, store, fresh, file)
}

// Given a saved file whose package does not compile, when the daemon starts
// again and again without a change, then only the first start checks it. A
// change in another package, a save of the file itself, a change of go.sum or
// a day makes the next start check it again, and it leaves the ledger once the
// package compiles.
func TestAStartChecksABrokenPackageOnlyAfterAChange(t *testing.T) {
	t.Setenv("GORTEX_ENRICH_MIN_NODES", "0")
	builderIsolateGit(t)
	repo := builderTempDir(t, "again")
	builderWriteTree(t, repo, goLinksTree(goLinksApp))
	store := builderOpenStore(t, "again")
	idx := newGoDeletionTestIndexer(t, store)
	_, err := idx.Index(repo)
	require.NoError(t, err)

	const file = builderRepoPrefix + "/app/app.go"
	save := func(idx *Indexer, name, text string) {
		path := filepath.Join(repo, filepath.FromSlash(name))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
		// Two saves within one tick of the file system's clock look alike.
		idx.mtimeMu.RLock()
		last := idx.fileMtimes[name]
		idx.mtimeMu.RUnlock()
		require.NoError(t, os.Chtimes(path, time.Time{}, time.Unix(0, last).Add(time.Second)))
		require.NoError(t, idx.IndexFile(path))
	}
	// start restarts the indexer over the store and reports whether it checked.
	start := func() (*Indexer, bool) {
		restarted := newGoDeletionTestIndexer(t, store)
		restarted.SetRootPath(repo)
		restarted.SetFileMtimes(store.LoadFileMtimes(builderRepoPrefix))
		checks := restarted.MaybeSeedPendingEnrich()
		if checks {
			require.NoError(t, restarted.runDeferredEnrichErr(t.Context(), true))
		}
		return restarted, checks
	}
	assertStarts := func(after string) *Indexer {
		t.Helper()
		_, checks := start()
		assert.True(t, checks, "the first start after %s", after)
		restarted, checks := start()
		assert.False(t, checks, "the second start after %s", after)
		assert.Contains(t, pendingLedger(t, restarted), file, "the file still counts as unchecked")
		return restarted
	}

	broken := goLinksApp + "\nfunc Added() int { return lib.Nowhere }\n"
	save(idx, "app/app.go", broken)
	idx = assertStarts("the save")

	lib := goLinksTree("")["lib/lib.go"]
	save(idx, "lib/lib.go", lib+"\nfunc Other() {}\n")
	idx = assertStarts("a change in another package")

	save(idx, "app/app.go", broken+"\nfunc More() {}\n")
	for _, node := range store.GetFileNodes(file) {
		assert.NotContains(t, node.Meta, graph.MetaReparseUncheckable, "a save drops the note")
	}
	assertStarts("a save of the file")

	require.NoError(t, os.WriteFile(filepath.Join(repo, "go.sum"), nil, 0o644))
	assertStarts("a change of go.sum")

	for _, node := range store.GetFileNodes(file) {
		if note, ok := node.Meta[graph.MetaReparseUncheckable].(string); ok {
			state, _, _ := strings.Cut(note, " ")
			node.Meta[graph.MetaReparseUncheckable] = fmt.Sprintf("%s %d", state, time.Now().Add(-uncheckableRetry).Unix())
			store.AddBatch([]*graph.Node{node}, nil)
		}
	}
	idx = assertStarts("a day")

	save(idx, "lib/lib.go", lib+"\nvar Nowhere int\n")
	restarted, checks := start()
	assert.True(t, checks)
	assert.Empty(t, pendingLedger(t, restarted))
	fresh := builderOpenStore(t, "fresh")
	_, err = newGoDeletionTestIndexer(t, fresh).Index(repo)
	require.NoError(t, err)
	assertLinksOfNewIndex(t, store, fresh, file)
}

// Given semantic.enrich_on_watch, when a Go file is saved, then the save
// itself leaves the compiler links of a new index.
func TestSaveWithEnrichOnWatchKeepsTheCompilerLinks(t *testing.T) {
	t.Setenv("GORTEX_ENRICH_MIN_NODES", "0")
	builderIsolateGit(t)
	repo := builderTempDir(t, "watch")
	builderWriteTree(t, repo, goLinksTree(goLinksApp))
	store := builderOpenStore(t, "watch")
	idx := newGoDeletionTestIndexer(t, store)
	mgr := semantic.NewManager(semantic.Config{Enabled: true, EnrichOnWatch: true}, zap.NewNop())
	mgr.RegisterProvider(goanalysis.NewProvider(goanalysis.ModeTypeCheck, false, zap.NewNop()))
	t.Cleanup(func() { _ = mgr.Close() })
	idx.SetSemanticManager(mgr)
	_, err := idx.Index(repo)
	require.NoError(t, err)

	const file = builderRepoPrefix + "/app/app.go"
	saved := filepath.Join(repo, "app", "app.go")
	require.NoError(t, os.WriteFile(saved, []byte("// Package app.\n"+goLinksApp), 0o644))
	require.NoError(t, idx.IndexFile(saved))

	fresh := builderOpenStore(t, "fresh")
	_, err = newGoDeletionTestIndexer(t, fresh).Index(repo)
	require.NoError(t, err)
	assertLinksOfNewIndex(t, store, fresh, file)
	assert.Empty(t, pendingLedger(t, idx))
}

// Packages that a listing of their files alone does not describe: with cgo,
// with a file per system, imported by its own external test, and with
// generated files that name another source. Given a save of every Go file of
// one, when the pass runs, then each file has the compiler links of a new
// index and is off the ledger.
func TestSavedFilesOfUnusualPackagesGetTheLinksOfANewIndex(t *testing.T) {
	const user = "package app\n\nimport \"example.com/shop/lib\"\n\nfunc Run() int { return lib.Size() + lib.Max }\n"
	const goMod = "module example.com/shop\n\ngo 1.22\n"
	system := func(name string) string {
		return "package lib\n\nimport \"strings\"\n\nfunc size() int { return Max + strings.Count(\"" + name + "\", \"a\") }\n"
	}
	for name, tree := range map[string]map[string]string{
		"cgo": {
			"lib/c.go": "package lib\n\n// static int two(void) { return 2; }\nimport \"C\"\n\nfunc size() int { return int(C.two()) + Max }\n",
			"lib/a.go": "package lib\n\nimport \"strings\"\n\nconst Max = 1\n\nfunc Size() int { return size() + strings.Count(\"a\", \"a\") }\n",
		},
		"one file per system": {
			"lib/a.go":         "package lib\n\nconst Max = 1\n\nfunc Size() int { return size() }\n",
			"lib/s_linux.go":   system("linux"),
			"lib/s_darwin.go":  system("darwin"),
			"lib/s_windows.go": system("windows"),
			"lib/s_other.go":   "//go:build !linux && !darwin && !windows\n\n" + system("other"),
		},
		"external test": {
			"lib/a.go":        "package lib\n\nconst Max = 1\n\nfunc Size() int { return size() }\n\nfunc size() int { return Max }\n",
			"lib/in_test.go":  "package lib\n\nvar Inner = size()\n",
			"lib/out_test.go": "package lib_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/shop/app\"\n\t\"example.com/shop/lib\"\n)\n\nfunc TestSize(t *testing.T) { t.Log(app.Run(), lib.Size(), lib.Inner) }\n",
		},
		"line comments": {
			"lib/a.go": "// Code generated by yacc. DO NOT EDIT.\n\n//line grammar.y:1\npackage lib\n\n//line grammar.y:20\nconst Max = 1\n\nfunc Size() int {\n//line grammar.y:7\n\treturn size()\n}\n",
			"lib/b.go": "package lib\n\n//line /elsewhere/other.y:3\nfunc size() int { return Max }\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "cgo" && os.Getenv("CGO_ENABLED") == "0" {
				t.Skip("cgo is disabled")
			}
			t.Setenv("GORTEX_ENRICH_MIN_NODES", "0")
			builderIsolateGit(t)
			tree["go.mod"], tree["app/app.go"] = goMod, user
			repo := builderTempDir(t, "unusual")
			builderWriteTree(t, repo, tree)
			store := builderOpenStore(t, "unusual")
			idx := newGoDeletionTestIndexer(t, store)
			_, err := idx.Index(repo)
			require.NoError(t, err)

			var files []string
			for file, text := range tree {
				if filepath.Ext(file) != ".go" {
					continue
				}
				path := filepath.Join(repo, filepath.FromSlash(file))
				require.NoError(t, os.WriteFile(path, []byte(text+"\n// saved\n"), 0o644))
				require.NoError(t, idx.IndexFile(path))
				files = append(files, builderRepoPrefix+"/"+file)
			}
			idx.markPendingEnrichFiles(files)
			require.NoError(t, idx.runDeferredEnrichErr(t.Context(), false))

			fresh := builderOpenStore(t, "fresh")
			_, err = newGoDeletionTestIndexer(t, fresh).Index(repo)
			require.NoError(t, err)
			total := 0
			for _, file := range files {
				total += len(goTypesLinksOf(fresh, file))
				assertLinksOfNewIndex(t, store, fresh, file)
			}
			// A line comment names another file, and no pass links those.
			assert.Equal(t, name != "line comments", total > 0)
			assert.Empty(t, pendingLedger(t, idx))
		})
	}
}
