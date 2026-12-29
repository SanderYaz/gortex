package resolver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zzet/gortex/internal/graph"
)

// A call reaches the method of the parent that the class imports, also if the pass
// comes to the call before the edge to the parent and other classes have its name.
func TestInheritedMethodBeforeTheParentIsResolved(t *testing.T) {
	const base, user = "repo/lib/base.py", "repo/app/models.py"
	class := func(g *graph.Graph, file, name string) {
		g.AddNode(&graph.Node{ID: file + "::" + name, Kind: graph.KindType, Name: name, FilePath: file, Language: "python", RepoPrefix: "repo"})
	}
	for _, parent := range []string{graph.UnresolvedMarker + "Model", base + "::Model"} {
		g := graph.New()
		class(g, base, "Model")
		class(g, "repo/tests/one.py", "Model")
		class(g, "repo/tests/two.py", "Model")
		class(g, user, "Profile")
		save := &graph.Node{ID: base + "::Model.save", Kind: graph.KindMethod, Name: "save", FilePath: base, Language: "python", RepoPrefix: "repo", Meta: map[string]any{"receiver": "Model"}}
		g.AddNode(save)
		g.AddNode(&graph.Node{ID: "repo/tests/three.py::check", Kind: graph.KindFunction, Name: "check", FilePath: "repo/tests/three.py", Language: "python", RepoPrefix: "repo"})
		g.AddEdge(&graph.Edge{From: user + "::Profile", To: parent, Kind: graph.EdgeExtends, FilePath: user, Line: 3, Meta: map[string]any{"base_path": "base.Model", graph.ParentImportMeta: "lib.base"}})
		call := &graph.Edge{From: "repo/tests/three.py::check", To: graph.UnresolvedMarker + "*.save", Kind: graph.EdgeCalls, FilePath: "repo/tests/three.py", Line: 5, Meta: map[string]any{"receiver_type": "Profile"}}

		assert.Equal(t, save, New(g).inheritedMethod(call, "Profile", []*graph.Node{save}), "parent at %s", parent)
	}
}
