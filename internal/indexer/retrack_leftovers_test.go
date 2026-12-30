//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/blame"
	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
	"github.com/zzet/gortex/internal/releases"
	"github.com/zzet/gortex/internal/search"
)

// retrackRepo is a repository of five files that was indexed once. start and
// reindex read the files as they are then: a new daemon, and index_repository in
// the running one.
func retrackRepo(t *testing.T) (dir string, store *store_sqlite.Store, start func() *IndexResult, reindex func() error) {
	t.Helper()
	root := t.TempDir()
	dir = filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, body := range map[string]string{
		"a.go":    "package p\n\nfunc Old() {}\n",
		"b.go":    "package p\n\nfunc CallsOld() { Old() }\n",
		"c.go":    "package p\n\nfunc CallsGone() { Gone() }\n",
		"gone.go": "package p\n\nfunc Gone() { Keep() }\n",
		"keep.go": "package p\n\nfunc Keep() {}\n",
	} {
		writeFile(t, filepath.Join(dir, name), body)
	}

	entry := config.RepoEntry{Path: dir, Name: "repo"}
	gc := &config.GlobalConfig{Repos: []config.RepoEntry{entry}}
	cfgPath := filepath.Join(root, "config.yaml")
	gc.SetConfigPath(cfgPath)
	require.NoError(t, gc.Save())
	cm, err := config.NewConfigManager(cfgPath)
	require.NoError(t, err)
	store, err = store_sqlite.Open(filepath.Join(root, "store.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	newMulti := func() *MultiIndexer {
		mi := NewMultiIndexer(graph.Store(store), newTestRegistry(), search.NewNull(), cm, zap.NewNop())
		t.Cleanup(func() { _ = mi.Close(context.Background()) })
		return mi
	}
	mi := newMulti()
	_, err = mi.IndexAll()
	require.NoError(t, err)
	mi.ResetBatch()
	mtimes := mi.FileMtimes("repo")
	reindex = func() error {
		_, err := mi.IndexRepo("repo")
		mtimes = mi.FileMtimes("repo")
		return err
	}
	start = func() *IndexResult {
		mi := newMulti()
		res, err := mi.ReconcileRepoCtx(context.Background(), entry, mtimes)
		require.NoError(t, err)
		require.NotNil(t, res)
		mtimes = mi.FileMtimes("repo")
		return res
	}
	return dir, store, start, reindex
}

func changeMostFiles(t *testing.T, dir string) {
	t.Helper()
	bumpMtime(t, filepath.Join(dir, "a.go"), "package p\n\nfunc New() {}\n")
	bumpMtime(t, filepath.Join(dir, "b.go"), "package p\n\nfunc CallsOld() { New() }\n")
	bumpMtime(t, filepath.Join(dir, "c.go"), "package p\n\nfunc CallsGone() {}\n")
	require.NoError(t, os.Remove(filepath.Join(dir, "gone.go")))
}

// A start that reads a whole repository again leaves nothing of the files as
// they were, whether it builds the rows in memory or writes them directly.
func TestFullRetrackLeavesNoOldRows(t *testing.T) {
	for name, maxFiles := range map[string]string{"in memory": "1000000", "direct": "0"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GORTEX_SHADOW_MAX_FILES", maxFiles)
			dir, store, start, _ := retrackRepo(t)
			require.NotNil(t, store.GetNode("repo/a.go::Old"))
			require.NotNil(t, store.GetNode("repo/gone.go::Gone"))
			other := &graph.Node{ID: "other/X.java::X", Name: "X", Kind: graph.KindFunction, RepoPrefix: "other", FilePath: "other/X.java", Language: "java"}
			store.AddBatch([]*graph.Node{other}, []*graph.Edge{{From: other.ID, To: "repo/keep.go::Keep", Kind: graph.EdgeCalls, FilePath: other.FilePath, Line: 1,
				CrossRepo: true, Origin: graph.OriginASTInferred, Confidence: 0.7, ConfidenceLabel: "INFERRED"}})

			changeMostFiles(t, dir)

			check := func(when string) {
				t.Helper()
				assert.NotNil(t, store.GetNode("repo/a.go::New"), "%s: the new function is missing", when)
				assert.Nil(t, store.GetNode("repo/a.go::Old"), "%s: the renamed function is still there", when)
				assert.Empty(t, store.GetFileNodes("repo/gone.go"), "%s: the deleted file is still there", when)
				var called []string
				for _, e := range store.GetOutEdges(other.ID) {
					if e.Kind == graph.EdgeCalls {
						called = append(called, e.To)
					}
				}
				assert.Equal(t, []string{"repo/keep.go::Keep"}, called, "%s: the call of the other repository", when)
				for _, e := range store.AllEdges() {
					if strings.HasSuffix(e.From, "::Gone") || strings.HasSuffix(e.To, "::Gone") || strings.HasSuffix(e.To, "::Old") {
						t.Errorf("%s: old link %s %s %s", when, e.From, e.Kind, e.To)
					}
				}
			}
			require.True(t, start().FullRetrack)
			check("after the start")
			start()
			check("after one more start")
		})
	}
}

// An index does not make the results of `gortex enrich` again. A start that reads
// a whole repository again and index_repository keep them, except the links of
// removed functions.
func TestFullRetrackKeepsEnrichResults(t *testing.T) {
	for name, maxFiles := range map[string]string{
		"in memory": "1000000", "direct": "0", "index_repository in memory": "1000000", "index_repository direct": "0",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GORTEX_SHADOW_MAX_FILES", maxFiles)
			dir, store, start, reindex := retrackRepo(t)
			runGit(t, dir, "init", "-q")
			runGit(t, dir, "add", ".")
			runGit(t, dir, "-c", "user.name=A", "-c", "user.email=a@example.com", "commit", "-q", "-m", "first")
			runGit(t, dir, "tag", "v1.0.0")
			_, err := releases.EnrichGraphForBranch(store, dir, "repo", "")
			require.NoError(t, err)
			_, err = blame.EnrichGraph(store, dir, "repo")
			require.NoError(t, err)
			store.AddBatch(nil, []*graph.Edge{
				{From: "repo/keep.go::Keep", To: "repo/b.go::CallsOld", Kind: graph.EdgeCoveredBy, FilePath: "repo/keep.go", Line: 3, Origin: graph.OriginASTInferred},
				{From: "repo/gone.go::Gone", To: "repo/b.go::CallsOld", Kind: graph.EdgeCoveredBy, FilePath: "repo/gone.go", Line: 3, Origin: graph.OriginASTInferred},
			})
			author := "repo/" + blame.PersonNodeID("a@example.com")
			links := func(kind graph.EdgeKind) (out []string) {
				for _, e := range store.AllEdges() {
					if e.Kind == kind {
						out = append(out, e.From+" "+e.To)
					}
				}
				return out
			}
			require.Contains(t, links(graph.EdgeAuthored), author+" repo/gone.go::Gone")

			changeMostFiles(t, dir)
			for _, when := range []string{"after the new index", "after one more start"} {
				if when == "after the new index" && strings.HasPrefix(name, "index_repository") {
					require.NoError(t, reindex())
				} else {
					require.Equal(t, when == "after the new index", start().FullRetrack)
				}
				assert.NotNil(t, store.GetNode("repo/a.go::New"), "%s: the new function is missing", when)
				assert.Nil(t, store.GetNode("repo/a.go::Old"), "%s: the renamed function is still there", when)
				assert.NotNil(t, store.GetNode(releases.ReleaseNodeID("repo", "v1.0.0")), "%s: no release node", when)
				assert.NotNil(t, store.GetNode(author), "%s: no author node", when)
				assert.Equal(t, []string{"repo/keep.go::Keep repo/b.go::CallsOld"}, links(graph.EdgeCoveredBy), when)
				authored := links(graph.EdgeAuthored)
				assert.Contains(t, authored, author+" repo/keep.go::Keep", when)
				for _, l := range authored {
					assert.NotNil(t, store.GetNode(strings.TrimPrefix(l, author+" ")), "%s: author link without its symbol: %s", when, l)
				}
			}
		})
	}
}

// When index_repository cannot remove the old entries, all of them stay, the
// error says what to do, and the next call works.
func TestIndexRepoKeepsTheIndexItCannotRemove(t *testing.T) {
	dir, store, _, reindex := retrackRepo(t)
	rows := func() (out []string) {
		for _, n := range store.AllNodes() {
			out = append(out, string(n.Kind)+" "+n.ID)
		}
		for _, e := range store.AllEdges() {
			out = append(out, string(e.Kind)+" "+e.From+" "+e.To)
		}
		return out
	}
	before := rows()
	changeMostFiles(t, dir)

	refused := errors.New("refused")
	restore := store.SetEvictWriteHookForTest(func(bool) error { return refused })
	err := reindex()
	restore()
	require.ErrorIs(t, err, refused)
	require.ErrorContains(t, err, "the index is unchanged, run the command again")
	require.ElementsMatch(t, before, rows())

	require.NoError(t, reindex())
	require.NotNil(t, store.GetNode("repo/a.go::New"))
	require.Nil(t, store.GetNode("repo/a.go::Old"))
}
