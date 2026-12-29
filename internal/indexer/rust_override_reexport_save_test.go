//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
)

// An impl block can name its trait through the re-exports of modules and
// libraries that the save does not touch. The methods keep their links to the
// trait, and no open link stays beside them.
func TestRustSaveKeepsOverridesThroughReexports(t *testing.T) {
	files := map[string]string{
		"app/Cargo.toml":                "[package]\nname = \"facade\"\nedition = \"2021\"\n\n[dependencies]\ninner = { path = \"inner\" }\n",
		"app/src/lib.rs":                "pub use inner::*;\n",
		"app/examples/run.rs":           "struct Square;\n\nimpl facade::shapes::Draw for Square {\n    fn draw(&self) {}\n}\n\nfn main() {}\n",
		"app/examples/used.rs":          "use facade::shapes::Draw;\n\nstruct Circle;\n\nimpl Draw for Circle {\n    fn draw(&self) {}\n}\n\nfn main() {}\n",
		"app/inner/Cargo.toml":          "[package]\nname = \"inner\"\nedition = \"2021\"\n",
		"app/inner/src/lib.rs":          "mod info;\nmod own;\npub mod shapes;\npub use info::*;\n",
		"app/inner/src/own.rs":          "use crate::Typed;\n\npub struct Own;\n\nimpl Typed for Own {\n    fn info(&self) {}\n}\n",
		"app/inner/src/info/mod.rs":     "mod typed;\npub use typed::*;\n",
		"app/inner/src/info/typed.rs":   "pub trait Typed {\n    fn info(&self);\n}\n",
		"app/inner/src/shapes/mod.rs":   "mod draw;\nmod paint;\npub use draw::Draw;\npub use paint::Paint;\n",
		"app/inner/src/shapes/draw.rs":  "pub trait Draw {\n    fn draw(&self);\n}\n",
		"app/inner/src/shapes/paint.rs": "pub struct Paint;\n",
	}
	links := map[string]string{
		"app/examples/run.rs::Square.draw":  "app/inner/src/shapes/draw.rs::Draw.draw",
		"app/examples/used.rs::Circle.draw": "app/inner/src/shapes/draw.rs::Draw.draw",
		"app/inner/src/own.rs::Own.info":    "app/inner/src/info/typed.rs::Typed.info",
	}
	check := func(t *testing.T, g graph.Store, when string) {
		for from, to := range links {
			var got []string
			for _, e := range g.GetOutEdges(from) {
				if e.Kind == graph.EdgeOverrides {
					got = append(got, e.To)
				}
			}
			require.Equal(t, []string{to}, got, "%s: %s", when, from)
		}
	}
	for name, changed := range map[string]map[string]string{
		"library path":       {"app/examples/run.rs": "// note\n" + files["app/examples/run.rs"]},
		"library import":     {"app/examples/used.rs": "// note\n" + files["app/examples/used.rs"]},
		"globs of the crate": {"app/inner/src/own.rs": "// note\n" + files["app/inner/src/own.rs"]},
		"with a module gone": {"app/examples/run.rs": "// note\n" + files["app/examples/run.rs"], "app/inner/src/shapes/paint.rs": ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
			check(t, w.store, "index")
			save := func(when string, content func(string) string) {
				var paths []string
				for file := range changed {
					path := filepath.Join(w.repos[0].Path, filepath.FromSlash(strings.TrimPrefix(file, "app/")))
					if text := content(file); text != "" {
						bumpMtime(t, path, text)
					} else {
						require.NoError(t, os.Remove(path))
					}
					paths = append(paths, path)
				}
				_, err := w.mi.IncrementalReindexRepo("app", paths)
				require.NoError(t, err)
				check(t, w.store, when)
			}
			save("save", func(file string) string { return changed[file] })
			save("first text again", func(file string) string { return files[file] })
		})
	}
}
