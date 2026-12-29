package query

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zzet/gortex/internal/graph"
)

// A use of an annotation is its `annotated` edge, and a derive counts once. An
// open edge of the same name is a possible use only where none is bound.
func TestFindUsagesOfAnnotation(t *testing.T) {
	g := graph.New()
	const anno = "repo/annotation::rust::Default"
	g.AddNode(&graph.Node{ID: anno, Kind: graph.KindType, Name: "Default", FilePath: "repo/a.rs", Language: "rust"})
	g.AddNode(&graph.Node{ID: "repo/a.rs::A", Kind: graph.KindType, Name: "A", FilePath: "repo/a.rs", Language: "rust"})
	g.AddEdge(&graph.Edge{From: "repo/a.rs::A", To: anno, Kind: graph.EdgeAnnotated, FilePath: "repo/a.rs", Line: 1})
	g.AddEdge(&graph.Edge{From: "repo/a.rs::A", To: anno, Kind: graph.EdgeImplements, FilePath: "repo/a.rs", Line: 1, Meta: map[string]any{"via": "derive"}})
	g.AddEdge(&graph.Edge{From: "repo/a.rs", To: "unresolved::Default", Kind: graph.EdgeReferences, FilePath: "repo/a.rs", Line: 1})
	g.AddEdge(&graph.Edge{From: "repo/a.rs", To: "unresolved::Default", Kind: graph.EdgeReferences, FilePath: "repo/a.rs", Line: 9})

	e := NewEngine(g)
	uses := e.FindUsages(anno).Edges
	require.Len(t, uses, 1)
	require.Equal(t, graph.EdgeAnnotated, uses[0].Kind)
	require.Equal(t, 1, e.FindNameOnlyCandidates(g.GetNode(anno), uses, QueryOptions{}).Total)
	require.Equal(t, uses, e.GetCallers(anno, QueryOptions{Depth: 1}).Edges)
	require.Equal(t, graph.ZeroEdgeNone, graph.ClassifyZeroEdge(g, anno))

	// Without an `annotated` edge the derive's own edge is no use.
	const other = "repo/annotation::rust::Clone"
	g.AddNode(&graph.Node{ID: other, Kind: graph.KindType, Name: "Clone", FilePath: "repo/a.rs", Language: "rust"})
	g.AddEdge(&graph.Edge{From: "repo/a.rs::A", To: other, Kind: graph.EdgeImplements, FilePath: "repo/a.rs", Line: 2, Meta: map[string]any{"via": "derive"}})
	require.Empty(t, e.FindUsages(other).Edges)
}
