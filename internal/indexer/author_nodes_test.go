//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/blame"
	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
	"github.com/zzet/gortex/internal/search"
)

// An author belongs to the repository, not to one of its files: when a file is
// read again, the author and the links to the symbols of other files stay.
func TestAuthorOutlivesAChangedFile(t *testing.T) {
	for _, way := range []string{"save", "start"} {
		t.Run(way, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"a", "b", "c", "d", "e"} {
				writeFile(t, filepath.Join(dir, name+".go"), "package p\n\nfunc In"+name+"() {}\n")
			}
			runGit(t, dir, "init", "-q")
			runGit(t, dir, "add", ".")
			runGit(t, dir, "-c", "user.name=A", "-c", "user.email=a@example.com", "commit", "-q", "-m", "first")

			entry := config.RepoEntry{Path: dir, Name: "repo"}
			cm := newTestConfigManager(t)
			cm.Global().ReplaceRepos([]config.RepoEntry{entry})
			store, err := store_sqlite.Open(filepath.Join(t.TempDir(), "store.sqlite"))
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
			mtimes := mi.FileMtimes("repo")
			_, err = blame.EnrichGraph(store, dir, "repo")
			require.NoError(t, err)

			id := "repo/" + blame.PersonNodeID("a@example.com")
			author := store.GetNode(id)
			require.NotNil(t, author)
			require.Len(t, store.GetOutEdges(id), 5)
			changed, other := "a", "b"
			if author.FilePath != "" { // the file it was removed with
				changed = strings.TrimSuffix(filepath.Base(author.FilePath), ".go")
			}
			if changed == other {
				other = "a"
			}
			path := filepath.Join(dir, changed+".go")
			bumpMtime(t, path, "package p\n\nfunc In"+changed+"() {}\n\nfunc Added() {}\n")
			if way == "save" {
				require.NoError(t, mi.GetIndexer("repo").IndexFile(path))
			} else {
				res, err := newMulti().ReconcileRepoCtx(context.Background(), entry, mtimes)
				require.NoError(t, err)
				require.False(t, res.FullRetrack, "one file of five is no complete re-track")
			}
			require.NotNil(t, store.GetNode("repo/"+changed+".go::Added"))

			require.NotNil(t, store.GetNode(id), "the author is gone")
			var authored []string
			for _, e := range store.GetOutEdges(id) {
				authored = append(authored, e.To)
			}
			t.Log("links of the author after the change:", authored)
			require.Contains(t, authored, "repo/"+other+".go::In"+other)

			mi.UntrackRepo("repo")
			require.Nil(t, store.GetNode(id), "the author outlives their repository")
			require.Empty(t, store.GetOutEdges(id))
		})
	}
}
