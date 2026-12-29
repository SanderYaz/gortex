//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
	"github.com/zzet/gortex/internal/parser/languages"
	"github.com/zzet/gortex/internal/resolver"
)

// TestAddedDeclarationsLeavesSharedAnnotationsOut saves two files that use the same
// annotation. Its node is stored with one of them and is no new declaration of the other.
// An annotation that a file declares itself does count.
func TestAddedDeclarationsLeavesSharedAnnotationsOut(t *testing.T) {
	for _, tc := range []struct {
		one, two, text string // text has the name of the file's own type in it
		own, name      string // a new annotation, and its name
		extractor      parser.Extractor
	}{
		{"src/one.rs", "src/two.rs", "#[derive(Clone)]\npub struct %s;\n", "pub trait Audit {}\n", "Audit", languages.NewRustExtractor()},
		{"One.java", "Two.java", "class %s {\n    @Override public String toString() { return \"\"; }\n}\n", "@interface Audit {}\n", "Audit", languages.NewJavaExtractor()},
		{"one.py", "two.py", "class %s:\n    @property\n    def size(self):\n        return 1\n", "def audit(f):\n    return f\n", "audit", languages.NewPythonExtractor()},
	} {
		texts := map[string]string{"app/" + tc.one: fmt.Sprintf(tc.text, "One"), "app/" + tc.two: fmt.Sprintf(tc.text, "Two")}
		w := newStartWorkspace(t, texts, tc.extractor)
		for file, text := range texts {
			fresh, err := tc.extractor.Extract(file, []byte(text))
			require.NoError(t, err)
			added := newAddedDeclarations(w.store, "app", func() map[string]string { return nil })
			assert.Empty(t, added.addFile(file, w.store.GetFileNodes(file), fresh.Nodes, fresh.Edges), file)
			assert.Empty(t, added.owners, file)

			fresh, err = tc.extractor.Extract(file, []byte(text+tc.own))
			require.NoError(t, err)
			added.addFile(file, w.store.GetFileNodes(file), fresh.Nodes, fresh.Edges)
			assert.Equal(t, []string{tc.name}, slices.Sorted(maps.Keys(added.owners)), file)
		}
	}
}

// TestAddedDeclarationsReturnsWhatTheSaveAdded pins what addFile hands this
// step: a method added once comes back once, a declaration that stays is not
// returned, and one that only changes language comes back as added.
func TestAddedDeclarationsReturnsWhatTheSaveAdded(t *testing.T) {
	noModules := func() map[string]string { return nil }
	kept := introducedNameMethod("repo/a.py::State.keep", "repo/a.py", "keep", "python")
	helper := introducedNameMethod("repo/a.py::State.helper", "repo/a.py", "helper", "python")

	added := newAddedDeclarations(graph.New(), "repo", noModules)
	got := added.addFile("repo/a.py", []*graph.Node{kept}, []*graph.Node{kept, helper}, nil)
	assert.Equal(t, []declarationKey{{kind: graph.KindMethod, receiver: "State", name: "helper", language: "python"}}, got)

	asC := &graph.Node{ID: "repo/h.h::run", Kind: graph.KindFunction, Name: "run", FilePath: "repo/h.h", Language: "c"}
	asCpp := &graph.Node{ID: "repo/h.h::run", Kind: graph.KindFunction, Name: "run", FilePath: "repo/h.h", Language: "cpp"}
	added = newAddedDeclarations(graph.New(), "repo", noModules)
	got = added.addFile("repo/h.h", []*graph.Node{asC}, []*graph.Node{asCpp}, nil)
	assert.Equal(t, []declarationKey{{kind: graph.KindFunction, name: "run", language: "cpp"}}, got)
}

// introducedNameMethod is a method node of the unit tests: its receiver is read
// from the ID.
func introducedNameMethod(id, file, name, language string) *graph.Node {
	receiver := strings.TrimSuffix(id[strings.Index(id, "::")+2:], "."+name)
	return &graph.Node{ID: id, Kind: graph.KindMethod, Name: name, FilePath: file, Language: language, RepoPrefix: graph.RepoPrefixOfID(id), Meta: map[string]any{"receiver": receiver}}
}

// introducedNameCallEdge is `x.name()` in from's file, bound to to. The parser
// records such a call as `*.name` before it is bound.
func introducedNameCallEdge(g *graph.Graph, from, name, to string) *graph.Edge {
	file := from[:strings.Index(from, "::")]
	if g.GetNode(from) == nil {
		g.AddNode(&graph.Node{ID: from, Kind: graph.KindFunction, Name: "c", FilePath: file, RepoPrefix: graph.RepoPrefixOfID(from)})
	}
	e := &graph.Edge{From: from, To: graph.UnresolvedMarker + "*." + name, Kind: graph.EdgeCalls, FilePath: file, Line: 1}
	graph.RecordObjectCallForm([]*graph.Edge{e})
	e.To = to
	return e
}

// A method a save adds may take over the calls on an object other files bound
// to a same-named method elsewhere (#2948). The lookup finds exactly those:
// calls to a method of that name and language, outside the saved files, from
// this repository's files, bound and not confirmed by a language server, and
// not typed as the class they are bound to.
func TestIntroducedNameReferrersFindsOtherFilesBoundToTheName(t *testing.T) {
	g := graph.New()
	const state = "repo/svc/alpha.py::State.helper"
	g.AddNode(introducedNameMethod(state, "repo/svc/alpha.py", "helper", "python"))
	g.AddNode(introducedNameMethod("repo/svc/aaa.py::Other.helper", "repo/svc/aaa.py", "helper", "python")) // the added one
	g.AddNode(introducedNameMethod("repo/svc/alpha.go::State.helper", "repo/svc/alpha.go", "helper", "go"))
	g.AddNode(&graph.Node{ID: "repo/svc/beta.py::helper", Kind: graph.KindFunction, Name: "helper", FilePath: "repo/svc/beta.py", Language: "python", RepoPrefix: "repo"})
	g.AddNode(introducedNameMethod("other/svc/alpha.py::State.helper", "other/svc/alpha.py", "helper", "python"))
	call := func(from, to string) *graph.Edge { return introducedNameCallEdge(g, from, "helper", to) }
	g.AddEdge(call("repo/svc/gamma.py::f", state))
	g.AddEdge(call("repo/svc/delta.py::g", state))
	confirmed := call("repo/svc/lsp.py::h", state)
	confirmed.Origin = graph.OriginLSPResolved
	g.AddEdge(confirmed)
	g.AddEdge(call("repo/svc/aaa.py::k", state)) // the saved file re-resolves itself
	typed := call("repo/svc/typed.py::p", state)
	typed.Meta["receiver_type"] = "State" // Other.helper can't take it
	g.AddEdge(typed)
	crossRepo := call("other/svc/x.py::q", state) // another repository's call, and its cross-repo pass
	crossRepo.CrossRepo = true
	g.AddEdge(crossRepo)
	g.AddEdge(call("other/svc/y.py::r", state))                                                               // another repository's file
	g.AddEdge(call("repo/svc/go.go::s", "repo/svc/alpha.go::State.helper"))                                   // another language
	g.AddEdge(call("repo/svc/fn.py::m", "repo/svc/beta.py::helper"))                                          // another kind
	g.AddEdge(call("other/svc/x.py::n", "other/svc/alpha.py::State.helper"))                                  // another repository's method
	g.AddEdge(introducedNameCallEdge(g, "repo/svc/delta.py::g", "helper", graph.UnresolvedMarker+"*.helper")) // still open

	idx := New(g, parser.NewRegistry(), config.Default().Index, zap.NewNop())
	idx.SetRepoPrefix("repo")
	added := []declarationKey{{kind: graph.KindMethod, receiver: "Other", name: "helper", language: "python"}}
	batch := map[string]struct{}{"repo/svc/aaa.py": {}}
	got, cut := idx.introducedNameReferrers(added, batch, nil, 0)
	assert.Empty(t, cut)
	require.Len(t, got, 1)
	assert.Equal(t, "helper", got[0].name)
	assert.Equal(t, []string{"repo/svc/delta.py", "repo/svc/gamma.py"}, got[0].files)
	require.Len(t, got[0].edges, 2)
	for _, e := range got[0].edges {
		assert.Equal(t, state, e.To)
	}

	got, cut = idx.introducedNameReferrers(nil, nil, nil, 0)
	assert.Empty(t, got, "a save that adds nothing reads nothing")
	assert.Empty(t, cut)
	moved := []declarationKey{{kind: graph.KindMethod, receiver: "State", name: "helper", language: "python"}}
	got, _ = idx.introducedNameReferrers(moved, batch, nil, 0)
	assert.Empty(t, got, "a method added with the target's receiver may be that method moved: its calls follow it")
}

// Of the calls that are ast_resolved, only those are left alone that no receiver type and
// no scope explain. A Go call keeps its recorded type even when it goes to another one's
// method, by an embedding or by a constructor's name: the save may have declared a nearer one.
func TestIntroducedNameCallOfAResolvedLink(t *testing.T) {
	g := graph.New()
	target := introducedNameMethod("repo/svc/alpha.go::Inner.helper", "repo/svc/alpha.go", "helper", "go")
	g.AddNode(target)
	idx := New(g, parser.NewRegistry(), config.Default().Index, zap.NewNop())
	idx.SetRepoPrefix("repo")
	for _, tc := range []struct {
		name, origin, receiver string
		confidence             float64
		decided                bool
	}{
		{"decided from types that nothing records", graph.OriginASTResolved, "", 0.95, false},
		{"decided by the caller's scope", graph.OriginASTResolved, "", resolver.ScopeConfidence, true},
		{"on another recorded type", graph.OriginASTResolved, "Outer", 0.85, true},
		{"guessed", graph.OriginASTInferred, "", 0.7, true},
		{"guessed by the caller's own class", "", "", 0.9, true},
	} {
		e := introducedNameCallEdge(g, "repo/svc/gamma.go::f", "helper", target.ID)
		e.Origin, e.Confidence = tc.origin, tc.confidence
		if tc.receiver != "" {
			e.Meta["receiver_type"] = tc.receiver
		}
		assert.Equal(t, tc.decided, idx.introducedNameCall(e, target, map[string]struct{}{"Outer": {}}, nil), tc.name)
	}
}

// The step's own cap keeps or leaves whole names: a name whose referrers don't
// all fit is left alone, files the affected-by set already holds cost nothing,
// and the lookup stops reading a name once its files pass the cap.
func TestIntroducedNameReferrersCapKeepsWholeNames(t *testing.T) {
	g := graph.New()
	callers := map[string][]string{"get": {"a", "b", "c"}, "size": {"a", "d"}, "util": {"e"}}
	var added []declarationKey
	for name, files := range callers {
		target := "repo/svc/alpha.py::State." + name
		g.AddNode(introducedNameMethod(target, "repo/svc/alpha.py", name, "python"))
		for _, f := range files {
			g.AddEdge(introducedNameCallEdge(g, "repo/"+f+".py::f", name, target))
		}
		added = append(added, declarationKey{kind: graph.KindMethod, receiver: "Other", name: name, language: "python"})
	}
	// get needs b and c, more than the one free place, so none of its
	// callers move; size needs only d (a is already in the affected set).
	idx := New(g, parser.NewRegistry(), config.Default().Index, zap.NewNop())
	idx.SetRepoPrefix("repo")
	names := func(groups []introducedName) (out []string) {
		for _, g := range groups {
			out = append(out, g.name)
		}
		return out
	}
	kept, cut := idx.introducedNameReferrers(added, nil, map[string]struct{}{"repo/a.py": {}}, 1)
	assert.Equal(t, []string{"size"}, names(kept))
	assert.Equal(t, []string{"get", "util"}, names(cut))
	for _, group := range cut {
		assert.Empty(t, group.edges, "a name left alone is never parked")
	}

	kept, cut = idx.introducedNameReferrers(added, nil, nil, 0)
	assert.Len(t, kept, 3)
	assert.Empty(t, cut)
}

// A save that adds a method other files' calls could bind to must leave those
// files as a fresh index of the same tree does, once the catch-up has run; and
// again after the method is removed (#2948).
func TestIndexFile_IntroducedNameRebindsOtherFiles(t *testing.T) {
	pyBase := map[string]string{
		"svc/__init__.py": "",
		"svc/alpha.py":    "class State:\n    def helper(self):\n        return 1\n",
		"svc/gamma.py": "from .alpha import State\n\n\n" +
			"def f(s: State):\n    return s.helper()\n\n\ndef g(s):\n    return s.helper()\n",
		"svc/aaa.py": "x = 1\n",
	}
	goBase := map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.22\n",
		"svc/alpha.go": "package svc\n\ntype State struct{}\n\nfunc (State) Helper() int { return 1 }\n",
		"svc/gamma.go": "package svc\n\nfunc F(s State) int { return s.Helper() }\n\nfunc G(x interface{ Helper() int }) int { return x.Helper() }\n",
		"svc/aaa.go":   "package svc\n\nvar X = 1\n",
	}
	tsBase := map[string]string{
		"svc/alpha.ts": "export class State {\n  helper() { return 1 }\n}\n",
		"svc/gamma.ts": "import { State } from './alpha'\n\nexport function f(s: State) { return s.helper() }\n\nexport function g(s: any) { return s.helper() }\n",
		"svc/aaa.ts":   "export const x = 1\n",
	}
	cases := []struct {
		name, saved, caller, added string
		base                       map[string]string
		callers                    []string
		register                   func(*parser.Registry)
	}{
		{"python method", "svc/aaa.py", "svc/gamma.py", "class Other:\n    def helper(self):\n        return 2\n",
			pyBase, []string{"svc/gamma.py::f", "svc/gamma.py::g"}, registerPython},
		{"go interface call", "svc/aaa.go", "svc/gamma.go", "package svc\n\nvar X = 1\n\ntype Other struct{}\n\nfunc (Other) Helper() int { return 2 }\n",
			goBase, []string{"svc/gamma.go::F", "svc/gamma.go::G"}, registerGo},
		{"typescript method", "svc/aaa.ts", "svc/gamma.ts", "export class Other {\n  helper() { return 2 }\n}\n",
			tsBase, []string{"svc/gamma.ts::f", "svc/gamma.ts::g"}, registerTypeScript},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := maps.Clone(tc.base)
			for rel, src := range files {
				path := filepath.Join(dir, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				writeFile(t, path, src)
			}
			idx, g := introducedNameIndex(t, dir, tc.register)
			save := func(rel, src string) {
				t.Helper()
				writeFile(t, filepath.Join(dir, rel), src)
				require.NoError(t, idx.IndexFile(filepath.Join(dir, rel)))
				_, fresh := introducedNameIndex(t, dir, tc.register)
				require.Equal(t, introducedNameCalls(fresh, tc.callers), introducedNameCalls(g, tc.callers), "after saving %s", rel)
			}
			save(tc.saved, tc.added)
			save(tc.caller, files[tc.caller])
			save(tc.saved, files[tc.saved])
		})
	}
}

// A link a language server confirmed stays as it is when a same-named
// declaration appears elsewhere: it isn't doubtful, and once parked it could
// come back only as a guess (#3029).
func TestIndexFile_IntroducedNameKeepsConfirmedLinks(t *testing.T) {
	dir := t.TempDir()
	for rel, src := range map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.22\n",
		"svc/alpha.go": "package svc\n\ntype State struct{}\n\nfunc (State) Helper() int { return 1 }\n",
		"svc/gamma.go": "package svc\n\nfunc G(x interface{ Helper() int }) int { return x.Helper() }\n",
		"svc/aaa.go":   "package svc\n\nvar X = 1\n",
	} {
		path := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		writeFile(t, path, src)
	}
	idx, g := introducedNameIndex(t, dir, registerGo)
	var call *graph.Edge
	for _, e := range g.GetOutEdges("svc/gamma.go::G") {
		if e.Kind == graph.EdgeCalls && e.To == "svc/alpha.go::State.Helper" {
			call = e
		}
	}
	require.NotNil(t, call, "the call binds to the only Helper")
	call.Origin = graph.OriginLSPResolved

	writeFile(t, filepath.Join(dir, "svc/aaa.go"), "package svc\n\nvar X = 1\n\ntype Other struct{}\n\nfunc (Other) Helper() int { return 2 }\n")
	require.NoError(t, idx.IndexFile(filepath.Join(dir, "svc/aaa.go")))
	var kept bool
	for _, e := range g.GetOutEdges("svc/gamma.go::G") {
		if e.Kind == graph.EdgeCalls && e.To == "svc/alpha.go::State.Helper" && e.Origin == graph.OriginLSPResolved {
			kept = true
		}
	}
	assert.True(t, kept, "the confirmed link keeps its target and origin")
}

// A link the full index's type check decided carries semantic_source, and it
// stays when a same-named method appears elsewhere, even with no receiver
// type recorded: the catch-up has no type check to decide it again with.
// The test harness runs no type check, so the test makes the links itself.
func TestIndexFile_IntroducedNameKeepsTypedLinks(t *testing.T) {
	cases := []struct {
		name, source, method, saved, added string
		files                              map[string]string
		want                               map[string]string // caller -> its typed target
		register                           func(*parser.Registry)
	}{
		{
			name: "php", source: "php-types", method: "writeError", saved: "src/Other.php",
			added: "<?php\nclass Other {\n    public function writeError(string $m): void {}\n}\n",
			files: map[string]string{
				"src/IOInterface.php": "<?php\ninterface IOInterface { public function writeError(string $m): void; }\n",
				"src/Event.php":       "<?php\nclass Event { public function writeError(string $m): void {} }\n",
				"src/Command.php": "<?php\nclass Command\n{\n    private IOInterface $io;\n" +
					"    public function getIO(): IOInterface { return $this->io; }\n\n" +
					"    public function chain(): void { $this->getIO()->writeError(\"chain\"); }\n\n" +
					"    /** @param Event $event */\n    public function documented($event): void { $event->writeError(\"documented\"); }\n}\n",
				"src/Other.php": "<?php\nclass Other {}\n",
			},
			want: map[string]string{
				"src/Command.php::Command.chain":      "src/IOInterface.php::IOInterface.writeError",
				"src/Command.php::Command.documented": "src/Event.php::Event.writeError",
			},
			register: func(reg *parser.Registry) { reg.Register(languages.NewPHPExtractor()) },
		},
		{
			name: "java", source: "java-types", method: "label", saved: "src/shop/Other.java",
			added: "package shop;\n\npublic class Other {\n    public String label() { return \"other\"; }\n}\n",
			files: map[string]string{
				"src/shop/Box.java":    "package shop;\n\npublic class Box {\n    public Box(int n) {}\n    public String label() { return \"box\"; }\n}\n",
				"src/shop/Tag.java":    "package shop;\n\npublic class Tag {\n    public String label() { return \"tag\"; }\n}\n",
				"src/shop/Caller.java": "package shop;\n\npublic class Caller {\n    public String run() { return new Box(0).label(); }\n}\n",
				"src/shop/Other.java":  "package shop;\n\npublic class Other {}\n",
			},
			want:     map[string]string{"src/shop/Caller.java::Caller.run": "src/shop/Box.java::Box.label"},
			register: func(reg *parser.Registry) { reg.Register(languages.NewJavaExtractor()) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for rel, src := range tc.files {
				path := filepath.Join(dir, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				writeFile(t, path, src)
			}
			idx, g := introducedNameIndex(t, dir, tc.register)
			for from, to := range tc.want {
				var call *graph.Edge
				for _, e := range g.GetOutEdges(from) {
					if e.Kind == graph.EdgeCalls && strings.HasSuffix(e.To, "."+tc.method) {
						call = e
					}
				}
				require.NotNil(t, call, "%s calls %s", from, tc.method)
				// Without a type check the call may be open or bound by name:
				// link it the way the type check does.
				oldTo := call.To
				call.To = to
				if call.Meta == nil {
					call.Meta = map[string]any{}
				}
				call.Meta["semantic_source"] = tc.source
				graph.ApplyEdgeReindexes(g, []graph.EdgeReindex{{Edge: call, OldTo: oldTo}})
				require.Contains(t, introducedNameCalls(g, []string{from}), from+" -> "+to)
			}

			writeFile(t, filepath.Join(dir, tc.saved), tc.added)
			require.NoError(t, idx.IndexFile(filepath.Join(dir, tc.saved)))
			for from, to := range tc.want {
				assert.Contains(t, introducedNameCalls(g, []string{from}), from+" -> "+to, "the typed link stays")
			}
		})
	}
}

// A link decided from types stays when a method of its name appears elsewhere, also when
// nothing on it says so any more: a save keeps its target and origin, but not its
// semantic_source, and the rule for Rust's call chains never sets one. A guess is decided
// again, and so is a call that the new method is nearer to: by its caller's scope, or by
// its recorded receiver type. All as in a new index.
func TestIntroducedNameKeepsResolvedLinksOfUnknownReceivers(t *testing.T) {
	t.Setenv("GORTEX_ENRICH_MIN_NODES", "0") // the type check leaves out so small a project otherwise
	cases := []struct {
		name, caller, other, added string
		member                     string // what the save adds to the caller's class
		files                      map[string]string
		typed, guessed             string // the callers
		target, retarget           string // the typed link's, before and after the method appears
	}{
		{
			name: "csharp", caller: "Caller.cs", other: "Other.cs", member: "public void Saved() { }",
			added: "public class Other {\n    public string Label() { return \"other\"; }\n}\n",
			files: map[string]string{
				"Box.cs": "public class Box {\n    public string Label() { return \"box\"; }\n}\n",
				"Caller.cs": "public class Caller {\n    private Box Make() { return new Box(); }\n" +
					"    public string Typed() {\n        var box = Make();\n        return box.Label();\n    }\n" +
					"    public string Guess(dynamic any) { return any.Label(); }\n}\n",
				"Other.cs": "public class Other {}\n",
			},
			typed: "Caller.cs::Caller.Typed", guessed: "Caller.cs::Caller.Guess", target: "Box.cs::Box.Label", retarget: "Box.cs::Box.Label",
		},
		{
			name: "rust", caller: "src/state.rs", other: "src/other.rs", member: "fn saved(&self) {}",
			added: "pub struct Other;\nimpl Other {\n    pub fn label(&self) -> u8 { 2 }\n}\n",
			files: map[string]string{
				"src/lib.rs":      "mod snapshot;\nmod state;\nmod other;\n",
				"src/snapshot.rs": "pub struct Snapshot;\nimpl Snapshot {\n    pub fn label(&self) -> u8 { 1 }\n}\n",
				"src/state.rs": "use crate::snapshot::Snapshot;\npub struct State;\nimpl State {\n    fn load(&self) -> Snapshot { Snapshot }\n" +
					"    pub fn typed(&self) -> u8 {\n        let snapshot = self.load();\n        snapshot.label()\n    }\n}\n",
				"src/other.rs": "pub struct Other;\n",
			},
			typed: "src/state.rs::State.typed", target: "src/snapshot.rs::Snapshot.label", retarget: "src/snapshot.rs::Snapshot.label",
		},
		{ // saved, the call is known as its scope's only by resolver.ScopeConfidence
			name: "java, a class in between", caller: "Caller.java", other: "Middle.java", member: "void saved() { }",
			added: "class Middle extends Base {\n    int label() { return 2; }\n}\n",
			files: map[string]string{
				"Base.java":   "class Base {\n    int label() { return 1; }\n}\n",
				"Middle.java": "class Middle extends Base {\n}\n",
				"Caller.java": "class Caller extends Middle {\n    int typed() { return make().label(); }\n}\n",
			},
			typed: "Caller.java::Caller.typed", target: "Base.java::Base.label", retarget: "Middle.java::Middle.label",
		},
		{
			name: "java, the receiver's own class", caller: "Caller.java", other: "Middle.java", member: "void saved() { }",
			added: "class Middle extends Base {\n    int label() { return 2; }\n}\n",
			files: map[string]string{
				"Base.java":   "class Base {\n    int label() { return 1; }\n}\n",
				"Middle.java": "class Middle extends Base {\n}\n",
				"Caller.java": "class Caller {\n    int typed() {\n        Middle middle = new Middle();\n        return middle.label();\n    }\n}\n",
			},
			typed: "Caller.java::Caller.typed", target: "Base.java::Base.label", retarget: "Middle.java::Middle.label",
		},
		{
			name: "go, the receiver's own type", caller: "caller.go", other: "outer.go", member: "_ = 1",
			added: "package shop\n\ntype Outer struct{ Inner }\n\nfunc (Outer) Label() int { return 2 }\n",
			files: map[string]string{
				"inner.go":  "package shop\n\ntype Inner struct{}\n\nfunc (Inner) Label() int { return 1 }\n",
				"outer.go":  "package shop\n\ntype Outer struct{ Inner }\n",
				"caller.go": "package shop\n\nfunc Typed(o Outer) int {\n\treturn o.Label()\n}\n",
			},
			typed: "caller.go::Typed", target: "inner.go::Inner.Label", retarget: "outer.go::Outer.Label",
		},
	}
	for _, tc := range cases {
		for _, saved := range []bool{false, true} {
			for _, batch := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, saved %v, batch %v", tc.name, saved, batch), func(t *testing.T) {
					dir := t.TempDir()
					for rel, src := range tc.files {
						writeFileMk(t, filepath.Join(dir, rel), src)
					}
					links := func(idx *Indexer) (typed, guessed string) {
						for _, e := range idx.Graph().GetOutEdges(tc.typed) {
							if strings.HasSuffix(strings.ToLower(e.To), ".label") && e.Origin != graph.OriginSpeculative {
								typed += e.To + " " + e.Origin
							}
						}
						for _, e := range idx.Graph().GetOutEdges(tc.guessed) {
							if strings.HasSuffix(e.To, ".Label") {
								guessed += e.To + " " + e.Origin
							}
						}
						return typed, guessed
					}
					idx := typedIndex(t, dir)
					save := func(rel, src string) {
						path := filepath.Join(dir, rel)
						writeFile(t, path, src)
						if !batch {
							require.NoError(t, idx.IndexFile(path))
							return
						}
						_, err := idx.IncrementalReindexPaths(dir, []string{path})
						require.NoError(t, err)
					}
					if saved {
						save(tc.caller, strings.Replace(tc.files[tc.caller], "{\n", "{\n    "+tc.member+"\n", 1))
					}
					typed, guessed := links(idx)
					require.Equal(t, tc.target+" ast_resolved", typed)
					if tc.guessed != "" {
						require.Equal(t, tc.target+" ast_inferred", guessed)
					}

					save(tc.other, tc.added)
					typed, guessed = links(idx)
					freshTyped, freshGuessed := links(typedIndex(t, dir))
					assert.Equal(t, tc.retarget+" ast_resolved", freshTyped, "a new index")
					assert.Equal(t, freshTyped, typed)
					assert.Equal(t, freshGuessed, guessed)
					if tc.guessed != "" {
						assert.Equal(t, "unresolved::*.Label ", guessed)
					}
				})
			}
		}
	}
}

// Other rules bind a call without its receiver's type with the scope rule's confidence too:
// Rust's `self.label()` and `Self::label()`, and a member of a JavaScript or TypeScript object
// literal. A method of the name in another file leaves these links as they are, and one that
// the own type gains is found, as in a new index: from a saved caller and an untouched one.
func TestIntroducedNameAndCallsOnTheOwnObject(t *testing.T) {
	const (
		rustTrait  = "pub trait Label {\n    fn label(&self) -> u8 { 1 }\n}\n"
		rustState  = "use crate::label::Label;\npub struct State;\nimpl Label for State {}\n"
		rustCalls  = "impl State {\n    pub fn on(&self) -> u8 {\n        self.label()\n    }\n    pub fn path(&self) -> u8 {\n        Self::label(self)\n    }\n}\n"
		rustOther  = "pub struct Other;\nimpl Other {\n    pub fn label(&self) -> u8 { 2 }\n}\n"
		rustOwn    = "use crate::state::State;\nimpl State {\n    pub fn label(&self) -> u8 { 3 }\n}\n"
		script     = "const api = {\n  label() { return 1 },\n}\n\nexport function on() {\n  return api.label()\n}\n"
		otherClass = "export class Other {\n  label() { return 2 }\n}\n"
	)
	for _, tc := range []struct {
		name, caller, member, other, added string
		files                              map[string]string
		calls                              []string // the callers
		target, retarget                   string
	}{
		{
			name: "rust, own method", caller: "src/state.rs", member: "fn saved(&self) {}", other: "src/other.rs", added: rustOther,
			files: map[string]string{
				"src/lib.rs": "mod state;\nmod own;\nmod other;\n", "src/state.rs": "pub struct State;\n" + rustCalls, "src/own.rs": rustOwn, "src/other.rs": "pub struct Other;\n",
			},
			calls: []string{"src/state.rs::State.on", "src/state.rs::State.path"}, target: "src/own.rs::State.label", retarget: "src/own.rs::State.label",
		},
		{
			name: "rust, a method the own type gains", caller: "src/state.rs", member: "fn saved(&self) {}", other: "src/other.rs", added: rustOwn,
			files: map[string]string{
				"src/lib.rs": "mod label;\nmod state;\nmod other;\n", "src/label.rs": rustTrait, "src/state.rs": rustState + rustCalls, "src/other.rs": "use crate::state::State;\n",
			},
			calls: []string{"src/state.rs::State.path"}, target: "unresolved::label ", retarget: "src/other.rs::State.label",
		},
		{
			name: "typescript", caller: "src/api.ts", other: "src/other.ts", added: otherClass, member: "saved() { return 0 },",
			files: map[string]string{"src/api.ts": script, "src/other.ts": "export const x = 1\n"},
			calls: []string{"src/api.ts::on"}, target: "src/api.ts::api.label", retarget: "src/api.ts::api.label",
		},
		{
			name: "javascript", caller: "src/api.js", other: "src/other.js", added: otherClass, member: "saved() { return 0 },",
			files: map[string]string{"src/api.js": script, "src/other.js": "export const x = 1\n"},
			calls: []string{"src/api.js::on"}, target: "src/api.js::api.label", retarget: "src/api.js::api.label",
		},
	} {
		for _, saved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, saved %v", tc.name, saved), func(t *testing.T) {
				dir := t.TempDir()
				for rel, src := range tc.files {
					writeFileMk(t, filepath.Join(dir, rel), src)
				}
				indexed := func() *Indexer { // without the type check, whose confidence is another
					idx, _ := newSQLiteIndexer(t)
					idx.SetRootPath(dir)
					_, err := idx.Index(dir)
					require.NoError(t, err)
					return idx
				}
				links := func(idx *Indexer) (out []string) {
					for _, from := range tc.calls {
						for _, e := range idx.Graph().GetOutEdges(from) {
							if e.Kind == graph.EdgeCalls {
								out = append(out, fmt.Sprintf("%s %s %.2f", e.To, e.Origin, e.Confidence))
							}
						}
					}
					return out
				}
				idx := indexed()
				save := func(rel, src string) {
					writeFile(t, filepath.Join(dir, rel), src)
					_, err := idx.IncrementalReindexPaths(dir, []string{filepath.Join(dir, rel)})
					require.NoError(t, err)
				}
				if saved {
					save(tc.caller, strings.Replace(tc.files[tc.caller], "{\n", "{\n    "+tc.member+"\n", 1))
				}
				for _, link := range links(idx) {
					assert.True(t, strings.HasPrefix(link, tc.target), link)
				}
				save(tc.other, tc.added)
				got := links(idx)
				fresh := links(indexed())
				require.Len(t, fresh, len(tc.calls))
				for _, link := range fresh {
					assert.True(t, strings.HasPrefix(link, tc.retarget) && strings.HasSuffix(link, " ast_resolved 0.92"), "a new index: %s", link)
				}
				assert.Equal(t, fresh, got)
			})
		}
	}
}

func registerPython(reg *parser.Registry) { reg.Register(languages.NewPythonExtractor()) }

func registerGo(reg *parser.Registry) { reg.Register(languages.NewGoExtractor()) }

func registerTypeScript(reg *parser.Registry) { reg.Register(languages.NewTypeScriptExtractor()) }

func introducedNameIndex(t *testing.T, dir string, register func(*parser.Registry)) (*Indexer, *graph.Graph) {
	t.Helper()
	g := graph.New()
	reg := parser.NewRegistry()
	register(reg)
	idx := New(g, reg, config.Default().Index, zap.NewNop())
	_, err := idx.Index(dir)
	require.NoError(t, err)
	idx.ResolveAll()
	return idx, g
}

func introducedNameCalls(g *graph.Graph, callers []string) []string {
	var out []string
	for _, from := range callers {
		for _, e := range g.GetOutEdges(from) {
			if e.Kind == graph.EdgeCalls {
				out = append(out, fmt.Sprintf("%s -> %s", from, e.To))
			}
		}
	}
	sort.Strings(out)
	return out
}

// The watcher's catch-up decides, after the affected set, the references a
// saved declaration may take over, as a fresh index decides them (#2948).
func TestIncrementalReindex_IntroducedNameCatchup(t *testing.T) {
	r := newLinkRepo(t, introducedNameGoRepo())
	idx := r.mi.GetIndexer("repo")
	var stages []string
	idx.incrementalCatchupHook = func(kind string, _ []string) { stages = append(stages, kind) }
	r.files["svc/aaa.go"] = introducedNameGoOther
	r.write("svc/aaa.go")
	_, err := r.mi.IncrementalReindexRepo("repo", []string{filepath.Join(r.root, "svc/aaa.go")})
	idx.incrementalCatchupHook = nil
	require.NoError(t, err)
	require.Contains(t, stages, "introduced_names")
	assert.Less(t, slices.Index(stages, "resolve"), slices.Index(stages, "introduced_names"))
	assert.Equal(t, introducedNameStoreCalls(newLinkRepo(t, r.files).store), introducedNameStoreCalls(r.store))
}

// A catch-up whose resolver write is refused never reaches the step, and the
// reference keeps the target it had: no worse than before the save.
func TestIncrementalReindex_RefusedCatchupKeepsOldTarget(t *testing.T) {
	r := newLinkRepo(t, introducedNameGoRepo())
	idx := r.mi.GetIndexer("repo")
	before := introducedNameStoreCalls(r.store)
	require.Equal(t, []string{"repo/svc/gamma.go::G -> repo/svc/alpha.go::State.Helper"}, before)
	idx.incrementalResolveFilesHook = func([]string) *resolver.ResolveStats {
		return &resolver.ResolveStats{WriteRefused: true}
	}
	r.files["svc/aaa.go"] = introducedNameGoOther
	r.write("svc/aaa.go")
	failed, err := r.mi.IncrementalReindexRepo("repo", []string{filepath.Join(r.root, "svc/aaa.go")})
	idx.incrementalResolveFilesHook = nil
	require.NoError(t, err)
	require.True(t, failed.ResolutionWriteRefused)
	assert.Equal(t, before, introducedNameStoreCalls(r.store))
}

// A refusal of the step's own resolver write leaves the calls parked, with no
// provenance to restore, and hands their files to the retry, which decides
// them as a fresh index does.
func TestIncrementalReindex_RefusedIntroducedNameWriteIsRetried(t *testing.T) {
	r := newLinkRepo(t, introducedNameGoRepo())
	idx := r.mi.GetIndexer("repo")
	var refused []string
	idx.incrementalResolveFilesHook = func(frontier []string) *resolver.ResolveStats {
		if slices.Contains(frontier, "repo/svc/gamma.go") {
			refused = frontier
			return &resolver.ResolveStats{WriteRefused: true}
		}
		return idx.resolver.ResolveFilesAndIncoming(frontier)
	}
	r.files["svc/aaa.go"] = introducedNameGoOther
	r.write("svc/aaa.go")
	path := filepath.Join(r.root, "svc/aaa.go")
	failed, err := r.mi.IncrementalReindexRepo("repo", []string{path})
	idx.incrementalResolveFilesHook = nil
	require.NoError(t, err)
	require.Equal(t, []string{"repo/svc/gamma.go"}, refused, "only the step's write is refused")
	require.True(t, failed.ResolutionWriteRefused)
	require.True(t, idx.hasPendingResolutionRetry())
	calls := introducedNameStoreCalls(r.store)
	require.Len(t, calls, 1)
	assert.True(t, graph.IsUnresolvedTarget(strings.TrimPrefix(calls[0], "repo/svc/gamma.go::G -> ")), "parked until the retry: %v", calls)

	repaired, err := r.mi.IncrementalReindexRepo("repo", []string{path})
	require.NoError(t, err)
	require.False(t, repaired.ResolutionWriteRefused)
	require.False(t, idx.hasPendingResolutionRetry())
	assert.Equal(t, introducedNameStoreCalls(newLinkRepo(t, r.files).store), introducedNameStoreCalls(r.store))
}

const introducedNameGoOther = "package svc\n\nvar X = 1\n\ntype Other struct{}\n\nfunc (Other) Helper() int { return 2 }\n"

func introducedNameGoRepo() map[string]string {
	return map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.22\n",
		"svc/alpha.go": "package svc\n\ntype State struct{}\n\nfunc (State) Helper() int { return 1 }\n",
		"svc/gamma.go": "package svc\n\nfunc G(x interface{ Helper() int }) int { return x.Helper() }\n",
		"svc/aaa.go":   "package svc\n\nvar X = 1\n",
	}
}

func introducedNameStoreCalls(store graph.Store) []string {
	const caller = "repo/svc/gamma.go::G"
	var out []string
	for _, e := range store.GetOutEdgesByNodeIDs([]string{caller})[caller] {
		if e.Kind == graph.EdgeCalls {
			out = append(out, caller+" -> "+e.To)
		}
	}
	sort.Strings(out)
	return out
}

// A static call names its class (`SystemUtils.isAtLeast()`), a call through a
// subclass name binds to the method the subclass inherits, and a call through
// a PHP property to the method of the type its doc comment names. A save that
// adds an unrelated method of that name elsewhere leaves them all, as main
// does: the catch-up can't walk an inheritance chain or follow a property's
// type to decide them again (Flask's `SomeView.as_view(...)`).
func TestIndexFile_IntroducedNameLeavesCallsOnAKnownClass(t *testing.T) {
	cases := []struct {
		name, saved, added, caller, inherited string
		files                                 map[string]string
	}{
		{
			name: "python class method", saved: "other.py", caller: "pages.py", inherited: "views.py::View.as_view",
			added: "class Other:\n    def as_view(self):\n        return 2\n",
			files: map[string]string{
				"views.py": "class View:\n    @classmethod\n    def as_view(cls, name):\n        return name\n",
				"pages.py": "from views import View\n\n\nclass Index(View):\n    pass\n\n\n" +
					"def page():\n    return Index.as_view(\"index\")\n\n\n" +
					"def local_page():\n    class Local(View):\n        pass\n    return Local.as_view(\"local\")\n",
				"other.py": "x = 1\n",
			},
		},
		{
			name: "typescript static method", saved: "svc/other.ts", caller: "svc/pages.ts", inherited: "svc/views.ts::View.asView",
			added: "export class Other {\n  asView() { return 2 }\n}\n",
			files: map[string]string{
				"svc/views.ts": "export class View {\n  static asView(name: string) { return name }\n}\n",
				"svc/pages.ts": "import { View } from './views'\n\nexport class Index extends View {}\n\nexport function page() { return Index.asView('index') }\n",
				"svc/other.ts": "export const x = 1\n",
			},
		},
		{
			name: "java static method", saved: "src/shop/Other.java", caller: "src/shop/Pages.java", inherited: "src/shop/View.java::View.asView",
			added: "package shop;\n\npublic class Other {\n    public String asView() { return \"x\"; }\n}\n",
			files: map[string]string{
				"src/shop/View.java":  "package shop;\n\npublic class View {\n    public static String asView(String name) { return name; }\n}\n",
				"src/shop/Index.java": "package shop;\n\npublic class Index extends View {}\n",
				"src/shop/Pages.java": "package shop;\n\npublic class Pages {\n    public String page() { return Index.asView(\"index\"); }\n}\n",
				"src/shop/Other.java": "package shop;\n\npublic class Other {}\n",
			},
		},
		{
			name: "php static method", saved: "src/Other.php", caller: "src/pages.php", inherited: "src/View.php::View.asView",
			added: "<?php\nclass Other {\n    public function asView() { return 2; }\n}\n",
			files: map[string]string{
				"src/View.php":  "<?php\nclass View {\n    public static function asView($name) { return $name; }\n}\n",
				"src/Index.php": "<?php\nclass Index extends View {}\n",
				"src/pages.php": "<?php\nfunction page() { return Index::asView('index'); }\n",
				"src/Other.php": "<?php\nclass Other {}\n",
			},
		},
		{
			name: "php property typed in a doc comment", saved: "src/Other.php", caller: "src/Installer.php", inherited: "src/IOInterface.php::IOInterface.writeError",
			added: "<?php\nclass Other {\n    public function writeError(string $m): void {}\n}\n",
			files: map[string]string{
				"src/IOInterface.php": "<?php\ninterface IOInterface { public function writeError(string $m): void; }\n",
				"src/Installer.php": "<?php\nclass Installer\n{\n    /** @var IOInterface */\n    private $io;\n" +
					"    public function __construct(IOInterface $io) { $this->io = $io; }\n" +
					"    public function run(): void { $this->io->writeError(\"run\"); }\n}\n",
				"src/Other.php": "<?php\nclass Other {}\n",
			},
		},
		{
			name: "java static call on its own class", saved: "src/shop/Other.java", caller: "src/shop/Caller.java", inherited: "src/shop/SystemUtils.java::SystemUtils.isAtLeast",
			added: "package shop;\n\npublic class Other {\n    boolean isAtLeast(int v) { return false; }\n}\n",
			files: map[string]string{
				"src/shop/SystemUtils.java": "package shop;\n\npublic class SystemUtils {\n    static boolean isAtLeast(int v) { return v > 1; }\n}\n",
				"src/shop/Caller.java":      "package shop;\n\npublic class Caller {\n    boolean run() { return SystemUtils.isAtLeast(2); }\n}\n",
				"src/shop/Other.java":       "package shop;\n\npublic class Other {}\n",
			},
		},
		{
			name: "php static call on its own class", saved: "src/Other.php", caller: "src/use.php", inherited: "src/Utils.php::Utils.pick",
			added: "<?php\nclass Other {\n    public function pick($v) { return 0; }\n}\n",
			files: map[string]string{
				"src/Utils.php": "<?php\nclass Utils {\n    public static function pick($v) { return $v; }\n}\n",
				"src/use.php":   "<?php\nfunction use_it() { return Utils::pick(1); }\n",
				"src/Other.php": "<?php\nclass Other {}\n",
			},
		},
		{
			name: "python class method on its own class", saved: "other.py", caller: "utils.py", inherited: "utils.py::Utils.pick",
			added: "class Other:\n    def pick(self, v):\n        return 0\n",
			files: map[string]string{
				"utils.py": "class Utils:\n    @classmethod\n    def pick(cls, v):\n        return v\n\n\ndef use_it():\n    return Utils.pick(1)\n",
				"other.py": "x = 1\n",
			},
		},
		{
			name: "typescript static call on its own class", saved: "svc/other.ts", caller: "svc/use.ts", inherited: "svc/utils.ts::Utils.pick",
			added: "export class Other {\n  pick(v: number) { return 0 }\n}\n",
			files: map[string]string{
				"svc/utils.ts": "export class Utils {\n  static pick(v: number) { return v }\n}\n",
				"svc/use.ts":   "import { Utils } from './utils'\n\nexport function useIt() { return Utils.pick(1) }\n",
				"svc/other.ts": "export const x = 1\n",
			},
		},
		{
			name: "csharp static call on its own class", saved: "src/Other.cs", caller: "src/Use.cs", inherited: "src/Utils.cs::Utils.Pick",
			added: "namespace Shop {\n    public class Other {\n        public int Pick(int v) { return 0; }\n    }\n}\n",
			files: map[string]string{
				"src/Utils.cs": "namespace Shop {\n    public class Utils {\n        public static int Pick(int v) { return v; }\n    }\n}\n",
				"src/Use.cs":   "namespace Shop {\n    public class Use {\n        public int Run() { return Utils.Pick(1); }\n    }\n}\n",
				"src/Other.cs": "namespace Shop {\n    public class Other {}\n}\n",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newLinkRepo(t, tc.files)
			before := introducedNameFileCalls(r.store, tc.caller)
			require.NotEmpty(t, before)
			for _, call := range before {
				require.True(t, strings.HasSuffix(call, " -> repo/"+tc.inherited), "indexed: %v", before)
			}
			r.save(map[string]string{tc.saved: tc.added})
			assert.Equal(t, before, introducedNameFileCalls(r.store, tc.caller), "the save keeps the inherited links")
		})
	}
}

// introducedNameFileCalls lists the calls out of every node of a file of
// the repository "repo".
func introducedNameFileCalls(store graph.Store, file string) []string {
	var ids []string
	for _, n := range store.GetFileNodes("repo/" + file) {
		ids = append(ids, n.ID)
	}
	var out []string
	for id, edges := range store.GetOutEdgesByNodeIDs(ids) {
		for _, e := range edges {
			if e.Kind == graph.EdgeCalls {
				out = append(out, fmt.Sprintf("%s -> %s", id, e.To))
			}
		}
	}
	sort.Strings(out)
	return out
}
