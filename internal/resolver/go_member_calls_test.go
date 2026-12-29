package resolver

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zzet/gortex/internal/graph"
)

// What `x.name()` can't mean in Go is no target, whether it is in the caller's
// repository or in another one.
func TestGoMemberCallReachesOnlyWhatGoAllows(t *testing.T) {
	for _, tc := range []struct {
		name, file, pkg, id string // the declaration
		linked              bool
	}{
		{"a function of an imported package", "status/status.go", "status", "Errorf", false},
		{"a function of the module's own folder", "rpc.go", "lib", "Errorf", false},
		{"a function of a package with another name than its folder", "go-status/status.go", "status", "Errorf", true},
		{"a method", "status/status.go", "status", "Status.Errorf", true},
		{"a method of a type that is not exported", "status/status.go", "status", "status.Errorf", true},
		{"a method that is not exported", "status/status.go", "status", "Status.errorf", false},
		{"a method in a test file", "status/status_test.go", "status", "Status.Errorf", false},
		{"a function of the same package", "app/other.go", "app", "Errorf", false},
		{"a method of the same package that is not exported", "app/other.go", "app", "Status.errorf", true},
		{"a method in a test file of the same folder", "app/other_test.go", "app", "Status.Errorf", true},
	} {
		for _, repo := range []string{"app", "lib"} {
			if repo == "lib" && filePathDir(tc.file) == "app" {
				continue // the package of the caller
			}
			t.Run(tc.name+" in "+repo, func(t *testing.T) {
				g := graph.New()
				kind, name, receiver := graph.KindFunction, tc.id, ""
				if own, method, ok := strings.Cut(tc.id, "."); ok {
					kind, name, receiver = graph.KindMethod, method, own
				}
				caller, file := "app/app/a.go", repo+"/"+tc.file
				g.AddNode(&graph.Node{ID: caller + "::Use", Kind: graph.KindFunction, Name: "Use", FilePath: caller, Language: "go", RepoPrefix: "app",
					Meta: map[string]any{graph.MetaGoPackage: "app"}})
				g.AddNode(&graph.Node{ID: file + "::" + tc.id, Kind: kind, Name: name, FilePath: file, Language: "go", RepoPrefix: repo,
					Meta: map[string]any{graph.MetaGoPackage: tc.pkg, "receiver": receiver}})
				wireImport(g, caller, repo, file)
				edge := &graph.Edge{From: caller + "::Use", To: "unresolved::*." + name, Kind: graph.EdgeCalls, FilePath: caller, Line: 10}
				g.AddEdge(edge)

				modules := map[string]string{"app": "one.example/lib", "lib": "two.example/lib"}
				if repo == "app" {
					r := New(g)
					r.SetGoModules(modules)
					r.ResolveAll()
				} else {
					cr := NewCrossRepo(g)
					cr.SetGoModules(modules)
					cr.ResolveAll()
				}
				want := "unresolved::*." + name
				if tc.linked {
					want = file + "::" + tc.id
				}
				assert.Equal(t, want, edge.To)
			})
		}
	}
}
