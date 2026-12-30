package goanalysis

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/semantic"
)

// filePassFixture is nestedBuildFixture with a file node per file, which
// carries the re-parse epoch.
func filePassFixture(t *testing.T) (string, *graph.Graph) {
	t.Helper()
	root, g := nestedBuildFixture(t, true)
	for _, file := range []string{"alpha/a.go", "repl/r.go", "wmem/w.go", "stray/s.go"} {
		g.AddNode(&graph.Node{ID: file, Kind: graph.KindFile, Name: file, FilePath: file, Language: "go",
			Meta: map[string]any{graph.MetaReparseEpoch: "1"}})
	}
	return root, g
}

func goTypesLinks(g *graph.Graph) []string {
	var out []string
	for _, e := range g.AllEdges() {
		if source, _ := e.Meta["semantic_source"].(string); source == "go-types" {
			out = append(out, string(e.Kind)+" "+e.From+" -> "+e.To)
		}
	}
	return out
}

// Given files of the main module, of a replace target and of a go.work
// member, when a file pass runs for all of them, then it writes the links a
// pass over the repository writes, and a second one changes nothing.
func TestFilePassWritesTheLinksOfARepositoryPass(t *testing.T) {
	root, whole := filePassFixture(t)
	p := newTestProvider(t)
	_, err := p.Enrich(whole, root)
	require.NoError(t, err)
	want := goTypesLinks(whole)
	require.Contains(t, want, "calls alpha/a.go::Caller -> wmem/w.go::W")

	files := []string{"alpha/a.go", "repl/r.go", "wmem/w.go", "stray/s.go"}
	_, g := filePassFixture(t)
	res, err := p.EnrichFiles(g, "", root, files)
	require.NoError(t, err)
	assert.Empty(t, res.UncheckedFiles, "a file outside the build has nothing to check")
	assert.ElementsMatch(t, want, goTypesLinks(g))

	res, err = p.EnrichFiles(whole, "", root, files)
	require.NoError(t, err)
	assert.Zero(t, res.EdgesAdded+res.EdgesConfirmed+res.EdgesRefuted, "the links of a repository pass stand")
	assert.ElementsMatch(t, want, goTypesLinks(whole))
}

// Given one saved file, when its pass runs, then the uses of declarations in
// files the pass does not carry bind to their nodes, and no other file gains
// a link.
func TestFilePassLinksOnlyTheGivenFiles(t *testing.T) {
	root, g := filePassFixture(t)
	res, err := newTestProvider(t).EnrichFiles(g, "", root, []string{"alpha/a.go"})
	require.NoError(t, err)
	assert.Empty(t, res.UncheckedFiles)
	assert.ElementsMatch(t, []string{
		"calls alpha/a.go::Caller -> repl/r.go::Hello",
		"calls alpha/a.go::Caller -> wmem/w.go::W",
	}, goTypesLinks(g))
}

// Given a save that re-parses the file while its package loads, when the pass
// comes to write, then it writes nothing for the file, leaves the links of the
// new text, and names it unchecked.
func TestFilePassLeavesAFileSavedMeanwhile(t *testing.T) {
	root, g := filePassFixture(t)
	p := newTestProvider(t)
	// The old text has repl.Hello() on this line.
	carried := semantic.NewSemanticEdge("alpha/a.go::Caller", "stray/s.go::Hello", graph.EdgeCalls, "alpha/a.go", 9, "go-types")
	p.packagesLoad = func(cfg *packages.Config, patterns ...string) ([]*packages.Package, error) {
		node := *g.GetNode("alpha/a.go")
		node.Meta = map[string]any{graph.MetaReparseEpoch: "2"}
		g.AddNode(&node)
		g.AddNode(&graph.Node{ID: "stray/s.go::Hello", Kind: graph.KindFunction, Name: "Hello", FilePath: "stray/s.go", Language: "go"})
		g.AddEdge(carried)
		return packages.Load(cfg, patterns...)
	}
	res, err := p.EnrichFiles(g, "", root, []string{"alpha/a.go", "wmem/w.go"})
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha/a.go"}, res.UncheckedFiles)
	assert.Empty(t, res.UncheckableFiles, "the next pass can check a file saved meanwhile")
	assert.ElementsMatch(t, []string{
		"calls alpha/a.go::Caller -> stray/s.go::Hello",
		"calls wmem/w.go::W -> wmem/w.go::helper",
	}, goTypesLinks(g))
}

// Given a target that is gone from the store, when the pass writes, then no
// link into nothing is written and the file stays unchecked.
func TestFilePassWritesNoLinkToARemovedTarget(t *testing.T) {
	root, g := filePassFixture(t)
	p := newTestProvider(t)
	_, err := p.EnrichFiles(&withoutNode{Store: g, id: "wmem/w.go::W"}, "", root, []string{"alpha/a.go"})
	require.NoError(t, err)
	assert.Equal(t, []string{"calls alpha/a.go::Caller -> repl/r.go::Hello"}, goTypesLinks(g))
}

// withoutNode serves a node among its file's and no longer by its ID: it is
// removed between the two reads.
type withoutNode struct {
	graph.Store
	id string
}

func (s *withoutNode) GetNodesByIDs(ids []string) map[string]*graph.Node {
	nodes := s.Store.GetNodesByIDs(ids)
	delete(nodes, s.id)
	return nodes
}

// Given a package that does not compile, when a file pass runs, then the
// file stays unchecked, the links the compiler still knows are written, and
// none is removed.
func TestFilePassOfABrokenPackageLeavesItUnchecked(t *testing.T) {
	root, g := filePassFixture(t)
	writeFile(t, root, "wmem/w.go", "package wmem\n\nfunc helper() int { return 1 }\n\nfunc W() int { return helper() + missing }\n")
	carried := semantic.NewSemanticEdge("wmem/w.go::W", "repl/r.go::Hello", graph.EdgeCalls, "wmem/w.go", 5, "go-types")
	g.AddEdge(carried)
	res, err := newTestProvider(t).EnrichFiles(g, "", root, []string{"wmem/w.go"})
	require.NoError(t, err)
	assert.Equal(t, []string{"wmem/w.go"}, res.UncheckedFiles)
	assert.Equal(t, []string{"wmem/w.go"}, res.UncheckableFiles)
	assert.ElementsMatch(t, []string{
		"calls wmem/w.go::W -> repl/r.go::Hello",
		"calls wmem/w.go::W -> wmem/w.go::helper",
	}, goTypesLinks(g))
}

// Given links the re-parse carried over, when the compiler binds the same
// name on the same line to another declaration, then the pass removes the
// carried one; it leaves a link no use of that name speaks against, and one
// from another source.
func TestFilePassRemovesACarriedLinkTheCompilerBindsElsewhere(t *testing.T) {
	root, g := filePassFixture(t)
	g.AddNode(&graph.Node{ID: "wmem/other.go::helper", Kind: graph.KindFunction, Name: "helper", FilePath: "wmem/other.go", StartLine: 3, EndLine: 3, Language: "go"})
	carry := func(to, source string) {
		g.AddEdge(semantic.NewSemanticEdge("wmem/w.go::W", to, graph.EdgeCalls, "wmem/w.go", 5, source))
	}
	carry("wmem/other.go::helper", "go-types")
	carry("repl/r.go::Hello", "go-types")
	carry("repl/r.go::Inner", "lsp")
	changes := g.BeginMutationReceipt()
	res, err := newTestProvider(t).EnrichFiles(g, "", root, []string{"wmem/w.go"})
	require.NoError(t, err)
	assert.True(t, g.EndMutationReceipt(changes).Complete, "the whole repository would be resolved again")
	assert.Equal(t, 1, res.EdgesRefuted)
	var targets []string
	for _, e := range g.GetOutEdges("wmem/w.go::W") {
		targets = append(targets, e.To)
	}
	assert.ElementsMatch(t, []string{"wmem/w.go::helper", "repl/r.go::Hello", "repl/r.go::Inner"}, targets)
}

// Given a call whose target has no node (a method of an interface, a method of
// the builtin error), when the re-parse gave it the link of another call of
// that name, then the pass makes the call open again; a target in the file that
// declares the method is left alone.
func TestFilePassRemovesALinkOfATargetWithoutANode(t *testing.T) {
	root, g := filePassFixture(t)
	writeFile(t, root, "wmem/w.go", `package wmem

type getter interface{ Get() int }

func helper(err error) string { return err.Error() }

func W(g getter) int { return g.Get() }
`)
	target := func(id, file, name string, kind graph.NodeKind) {
		g.AddNode(&graph.Node{ID: id, Kind: kind, Name: name, FilePath: file, Language: "go"})
	}
	target("repl/r.go::T.Get", "repl/r.go", "Get", graph.KindMethod)
	target("repl/r.go::T.Error", "repl/r.go", "Error", graph.KindMethod)
	target("wmem/w.go::getter.Get", "wmem/w.go", "Get", graph.KindMethod)
	link := func(from, to string, line int) {
		edge := semantic.NewSemanticEdge(from, to, graph.EdgeCalls, "wmem/w.go", line, "go-types")
		delete(edge.Meta, "semantic_source") // as a re-parse hands it on
		g.AddEdge(edge)
	}
	g.AddNode(&graph.Node{ID: "wmem/w.go::helper", Kind: graph.KindFunction, Name: "helper", FilePath: "wmem/w.go", StartLine: 5, EndLine: 5, Language: "go"})
	g.AddNode(&graph.Node{ID: "wmem/w.go::W", Kind: graph.KindFunction, Name: "W", FilePath: "wmem/w.go", StartLine: 7, EndLine: 7, Language: "go"})
	link("wmem/w.go::helper", "repl/r.go::T.Error", 5)
	link("wmem/w.go::W", "repl/r.go::T.Get", 7)
	link("wmem/w.go::W", "wmem/w.go::getter.Get", 7)
	changes := g.BeginMutationReceipt()
	res, err := newTestProvider(t).EnrichFiles(g, "", root, []string{"wmem/w.go"})
	require.NoError(t, err)
	receipt := g.EndMutationReceipt(changes)
	assert.True(t, receipt.Complete, "the whole repository would be resolved again")
	assert.Equal(t, []string{"wmem/w.go"}, receipt.UnresolvedFiles)
	assert.Empty(t, res.UncheckedFiles)
	assert.Equal(t, 2, res.EdgesRefuted)
	var calls []string
	for _, from := range []string{"wmem/w.go::helper", "wmem/w.go::W"} {
		for _, e := range g.GetOutEdges(from) {
			if e.Kind == graph.EdgeCalls {
				calls = append(calls, e.To)
				assert.Equal(t, graph.IsUnresolvedTarget(e.To), graph.RecordedOnObject(e))
			}
		}
	}
	assert.ElementsMatch(t, []string{"unresolved::*.Error", "unresolved::*.Get", "wmem/w.go::getter.Get"}, calls)
}

// Given a file the build constraints exclude, a test file and a file of a
// directory the go command ignores, when a file pass runs, then none of them
// stays unchecked: no later pass would link them either.
func TestFilePassHasNothingToCheckOutsideTheBuild(t *testing.T) {
	root, g := filePassFixture(t)
	src := "package alpha\n\nfunc Off() {}\n"
	files := []string{"alpha/off.go", "tagged/t.go", "alpha/a_test.go", "alpha/testdata/d.go"}
	writeFile(t, root, files[0], "//go:build never\n\n"+src)
	writeFile(t, root, files[1], "//go:build never\n\n"+src)
	writeFile(t, root, files[2], src)
	writeFile(t, root, files[3], src)
	for _, file := range files {
		g.AddNode(&graph.Node{ID: file, Kind: graph.KindFile, Name: file, FilePath: file, Language: "go"})
	}
	res, err := newTestProvider(t).EnrichFiles(g, "", root, files)
	require.NoError(t, err)
	assert.Empty(t, res.UncheckedFiles)
	assert.Empty(t, goTypesLinks(g))
}

// Given a package that does not compile, when a pass over the repository
// runs, then it names that package's files unchecked and no others.
func TestRepositoryPassNamesTheFilesOfABrokenPackage(t *testing.T) {
	root, g := filePassFixture(t)
	writeFile(t, root, "wmem/w.go", "package wmem\n\nfunc W() int { return missing }\n")
	res, err := newTestProvider(t).Enrich(g, root)
	require.NoError(t, err)
	assert.Contains(t, res.UncheckedFiles, "wmem/w.go")
	assert.NotContains(t, res.UncheckedFiles, "repl/r.go")
}
