package resolver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zzet/gortex/internal/graph"
)

// A `res://` path of a scene or a preload is linked to the one file of its
// repository whose path ends with it, because the Godot project need not be the
// repository root. Two such files, or none, leave it open.
func TestGodotResPath(t *testing.T) {
	for _, tc := range []struct {
		name, from, res, want string
		kind                  graph.EdgeKind
		files                 []string
	}{
		{"scene to script", "scenes/Main.tscn", "res://src/ui/Main.gd", "src/ui/Main.gd", graph.EdgeReferences, []string{"src/ui/Main.gd", "src/ui/NotMain.gd"}},
		{"preload", "src/core/Setup.gd", "res://data/Techs.gd", "data/Techs.gd", graph.EdgeImports, []string{"data/Techs.gd"}},
		{"file in the project root", "scenes/Main.tscn", "res://Main.gd", "Main.gd", graph.EdgeReferences, []string{"Main.gd", "src/NotMain.gd"}},
		{"project below the repository root", "game/scenes/Main.tscn", "res://src/ui/Main.gd", "game/src/ui/Main.gd", graph.EdgeReferences, []string{"game/src/ui/Main.gd", "src/ui/Other.gd"}},
		{"root of a project below the repository root", "game/Main.tscn", "res://Main.gd", "game/Main.gd", graph.EdgeReferences, []string{"game/Main.gd"}},
		{"two projects", "a/Main.tscn", "res://src/Main.gd", "unresolved::import::res://src/Main.gd", graph.EdgeReferences, []string{"a/src/Main.gd", "b/src/Main.gd"}},
		{"file that is not indexed", "Main.tscn", "res://assets/huge.blend", "unresolved::import::res://assets/huge.blend", graph.EdgeReferences, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := graph.New()
			add := func(repo, file string) {
				g.AddNode(&graph.Node{ID: repo + "/" + file, Kind: graph.KindFile, Name: file, FilePath: repo + "/" + file, Language: "gdscript", RepoPrefix: repo})
			}
			for _, repo := range []string{"r", "other"} {
				for _, file := range tc.files {
					add(repo, file)
				}
			}
			add("r", tc.from)
			g.AddEdge(&graph.Edge{From: "r/" + tc.from, To: "unresolved::import::" + tc.res, Kind: tc.kind, FilePath: "r/" + tc.from})

			New(g).ResolveAll()

			out := g.GetOutEdges("r/" + tc.from)
			require.Len(t, out, 1)
			want := tc.want
			if !graph.IsUnresolvedTarget(want) {
				want = "r/" + want
				assert.Equal(t, graph.OriginASTResolved, out[0].Origin)
			}
			assert.Equal(t, want, out[0].To)
		})
	}
}
