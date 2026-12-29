//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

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
