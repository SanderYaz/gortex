//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
	"github.com/zzet/gortex/internal/parser/languages"
)

// The node of an annotation is no declaration. Only an annotation and a derive
// name it; a type or a function of the same name in the code does not.
func TestOnlyAnnotationsLinkToAnnotationNodes(t *testing.T) {
	files := map[string]string{
		"app/Cargo.toml":     "[package]\nname = \"app\"\nedition = \"2021\"\n",
		"app/src/lib.rs":     "pub mod plain;\npub mod derived;\n",
		"app/src/derived.rs": "#[derive(Default, Clone)]\npub struct Derived;\n",
		"app/src/plain.rs":   "pub struct Plain;\n\nimpl Default for Plain {\n    fn default() -> Self {\n        Plain\n    }\n}\n\npub trait Copied: Clone {}\n\npub fn make<T: Default>() -> T {\n    Default::default()\n}\n",
		"app/shape.py":       "class Shape:\n    @property\n    def area(self):\n        return 1\n\n\ndef wrap(f):\n    return property(f)\n",
		"app/AreaTest.java":  "import org.junit.Test;\n\nclass AreaTest {\n    @Test\n    public void area() {}\n\n    Class<?> kind() {\n        return Test.class;\n    }\n}\n",
		"app/part.ts":        "import { Component } from 'lib';\n\n@Component({})\nexport class Part {}\n\nexport class Other extends Component {}\n",
	}
	links := func(g graph.Store) []string {
		var out []string
		for _, n := range g.AllNodes() {
			if !strings.Contains(n.ID, "annotation::") {
				continue
			}
			for _, e := range g.GetInEdges(n.ID) {
				out = append(out, fmt.Sprintf("%s %s %s", e.From, e.Kind, n.ID[strings.Index(n.ID, "annotation::"):]))
			}
		}
		slices.Sort(out)
		return out
	}
	want := []string{
		"app/AreaTest.java::AreaTest.area annotated annotation::java::Test",
		"app/part.ts::Part annotated annotation::typescript::Component",
		"app/shape.py::Shape.area annotated annotation::python::property",
		"app/src/derived.rs::Derived annotated annotation::rust::Clone",
		"app/src/derived.rs::Derived annotated annotation::rust::Default",
		"app/src/derived.rs::Derived implements annotation::rust::Clone",
		"app/src/derived.rs::Derived implements annotation::rust::Default",
	}
	w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor(), languages.NewPythonExtractor(), languages.NewJavaExtractor(), languages.NewTypeScriptExtractor())
	require.Equal(t, want, links(w.store), "index")
	for _, file := range []string{"app/src/plain.rs", "app/src/derived.rs", "app/shape.py", "app/AreaTest.java", "app/part.ts"} {
		path := filepath.Join(w.repos[0].Path, filepath.FromSlash(strings.TrimPrefix(file, "app/")))
		index := func() {
			_, err := w.mi.IncrementalReindexRepo("app", []string{path})
			require.NoError(t, err)
		}
		note := "// note\n"
		if strings.HasSuffix(file, ".py") {
			note = "# note\n"
		}
		bumpMtime(t, path, note+files[file])
		index()
		require.Equal(t, want, links(w.store), "save of %s", file)
		require.NoError(t, os.Remove(path))
		index()
		bumpMtime(t, path, files[file])
		index()
		require.Equal(t, want, links(w.store), "%s deleted and restored", file)
	}
}

// Where the attribute sits, the name can also be that of a declared type. If
// the project declares the annotation, that is what it means. An ordinary type
// that only shares the name is no use of it.
func TestAnnotationLinksToDeclaredTypes(t *testing.T) {
	extractors := []parser.Extractor{languages.NewRustExtractor(), languages.NewTOMLExtractor(), languages.NewPythonExtractor(), languages.NewJavaExtractor(), languages.NewTypeScriptExtractor(), languages.NewCSharpExtractor()}
	targets := func(t *testing.T, files map[string]string, from string) []string {
		var out []string
		for _, e := range newStartWorkspace(t, files, extractors...).store.GetOutEdges(from) {
			if !graph.IsUnresolvedTarget(e.To) && (e.Kind == graph.EdgeReferences || e.Kind == graph.EdgeImplements || e.Kind == graph.EdgeCalls) {
				out = append(out, fmt.Sprintf("%s %s", e.Kind, e.To))
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	const javaUse = "package app;\n\nclass Use {\n    @Checked\n    public void run() {}\n}\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		from  string
		want  []string
	}{
		{"annotation of the project", map[string]string{"app/Use.java": javaUse, "app/Checked.java": "package app;\n\npublic @interface Checked {}\n"}, "app/Use.java::Use.run", []string{"references app/Checked.java::Checked"}},
		{"decorator of the project", map[string]string{"app/use.py": "from checks import Checked\n\n\n@Checked\ndef run():\n    return 1\n", "app/checks.py": "class Checked:\n    def __init__(self, fn):\n        self.fn = fn\n"}, "app/use.py", []string{"calls app/checks.py::Checked", "references app/checks.py::Checked"}},
		{"function as a decorator", map[string]string{"app/use.py": "from checks import checked\n\n\n@checked\ndef run():\n    return 1\n", "app/checks.py": "def checked(fn):\n    return fn\n"}, "app/use.py", []string{"calls app/checks.py::checked"}},
		{"struct named as a test", map[string]string{"app/Cargo.toml": "[package]\nname = \"app\"\n", "app/src/lib.rs": "pub struct test;\n\n#[test]\nfn run() {}\n"}, "app/src/lib.rs::run", nil},
		{"method named as an attribute", map[string]string{"app/Use.cs": "class Use {\n    [OnSaved]\n    public void Run() {}\n}\n", "app/Other.cs": "class Other {\n    public void OnSaved() {}\n}\n"}, "app/Use.cs::Use.Run", nil},
		{"class named as a decorator", map[string]string{"app/use.py": "class Use:\n    @property\n    def run(self):\n        return 1\n", "app/other.py": "class property:\n    pass\n"}, "app/use.py::Use.run", nil},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, targets(t, tc.files, tc.from)) })
	}
}
