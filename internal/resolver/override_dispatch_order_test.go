package resolver

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
)

// orderedNameStore returns the nodes of a name in the order of names.
type orderedNameStore struct {
	graph.Store
	names []*graph.Node
}

func (s orderedNameStore) FindNodesByNameInRepo(name, _ string) []*graph.Node {
	var out []*graph.Node
	for _, n := range s.names {
		if n.Name == name {
			out = append(out, n)
		}
	}
	return out
}

// The link that takes over the details of a call must not depend on the order
// in which the graph returns the candidates.
func TestOverrideDispatchIgnoresTheOrderOfCandidates(t *testing.T) {
	// Base declares save, Middle and Other override it, Leaf inherits it from
	// Middle. By ID, Base comes last.
	parents := map[string]string{"Base": "", "Middle": "Base", "Leaf": "Middle", "Other": "Base"}
	files := map[string]string{"Base": "z", "Middle": "m", "Leaf": "l", "Other": "a"}
	for _, tc := range []struct{ name, language, receiver, want string }{
		{"java, unknown receiver", "java", "", "Other"},
		{"java, foreign receiver", "java", "AtomicLong", "Other"},
		{"java, own method", "java", "Base", "Base"},
		{"java, nearest ancestor", "java", "pkg.Leaf<String>", "Middle"},
		{"php, unknown receiver", "php", "", "Other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, reverse := range []bool{false, true} {
				store := orderedNameStore{Store: graph.New()}
				id := func(class string) string { return files[class] + "::" + class + ".save" }
				for _, class := range []string{"Base", "Middle", "Leaf", "Other"} {
					store.AddNode(&graph.Node{
						ID: files[class] + "::" + class, Kind: graph.KindType, Name: class, FilePath: files[class],
						Language: tc.language, Meta: map[string]any{MetaScopeParentClass: parents[class]},
					})
					if class == "Leaf" {
						continue
					}
					method := &graph.Node{
						ID: id(class), Kind: graph.KindMethod, Name: "save", FilePath: files[class],
						Language: tc.language, Meta: map[string]any{"receiver": class},
					}
					store.AddNode(method)
					store.names = append(store.names, method)
				}
				if reverse {
					slices.Reverse(store.names)
				}
				store.AddNode(&graph.Node{ID: "app::run", Kind: graph.KindMethod, Name: "run", FilePath: "app", Language: tc.language})
				meta := map[string]any{"return_usage": "argument"}
				if tc.receiver != "" {
					meta["receiver_type"] = tc.receiver
				}
				store.AddEdge(&graph.Edge{From: "app::run", To: "unresolved::*.save", Kind: graph.EdgeCalls, FilePath: "app", Line: 3, Meta: meta})

				r := New(store)
				if tc.language == "php" {
					r.resolvePHPOverrideDispatch()
				} else {
					r.resolveJavaOverrideDispatchCandidates(r.collectOverrideDispatchCandidates())
				}
				var targets, detailed []string
				for _, e := range store.GetOutEdges("app::run") {
					targets = append(targets, e.To)
					if e.Meta["return_usage"] == "argument" {
						detailed = append(detailed, e.To)
					}
				}
				require.ElementsMatch(t, []string{id("Base"), id("Middle"), id("Other")}, targets)
				require.Equal(t, []string{id(tc.want)}, detailed, "reverse %v", reverse)
			}
		})
	}
}
