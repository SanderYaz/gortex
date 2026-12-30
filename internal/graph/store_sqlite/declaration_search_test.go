package store_sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
)

func TestSearchDeclarationsMatchesNameOrQualifyingID(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "store.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	node := func(id, name string, kind graph.NodeKind, file, repo string) *graph.Node {
		return &graph.Node{ID: id, Name: name, Kind: kind, FilePath: file, RepoPrefix: repo, Language: "go"}
	}
	store.AddBatch([]*graph.Node{
		node("r/box_a.go", "r/box_a.go", graph.KindFile, "r/box_a.go", "r"),
		node("r/box_a.go::Plain", "Plain", graph.KindFunction, "r/box_a.go", "r"),
		node("r/box_a.go::Plain#param:v", "v", graph.KindParam, "r/box_a.go", "r"),
		node("r/box_a.go::import::fmt", "fmt", graph.KindImport, "r/box_a.go", "r"),
		node("r/x.go::MyBOX_A.Open", "Open", graph.KindMethod, "r/x.go", "r"),
		node("r/x.go::use#param:box_a", "box_a", graph.KindParam, "r/x.go", "r"),
		node("r/x.go::boxXa", "boxXa", graph.KindFunction, "r/x.go", "r"),
		node("other/box_a.go::Else", "Else", graph.KindFunction, "other/box_a.go", "other"),
	}, nil)
	search := func(accept func(*graph.Node) bool) []string {
		nodes, err := store.SearchDeclarationsContext(context.Background(), "r", "box_a", accept)
		require.NoError(t, err)
		ids := []string{}
		for _, n := range nodes {
			ids = append(ids, n.ID)
		}
		return ids
	}
	require.Equal(t, []string{"r/box_a.go", "r/box_a.go::Plain", "r/x.go::MyBOX_A.Open", "r/x.go::use#param:box_a"},
		search(func(*graph.Node) bool { return true }))
	require.Equal(t, []string{"r/x.go::MyBOX_A.Open"},
		search(func(n *graph.Node) bool { return n.Kind == graph.KindMethod && n.FilePath == "r/x.go" }))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = store.SearchDeclarationsContext(ctx, "r", "box_a", func(*graph.Node) bool { return true })
	require.ErrorIs(t, err, context.Canceled)
}
