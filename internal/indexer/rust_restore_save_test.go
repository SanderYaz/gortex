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
	"github.com/zzet/gortex/internal/parser/languages"
)

const rustRestoredFile = "app/proto/src/errors/shell_error/mod.rs"

// rustReexportProject has types in one crate that the others reach through
// re-exports, a prelude and globs.
func rustReexportProject() map[string]string {
	return map[string]string{
		"app/Cargo.toml":                              "[workspace]\nmembers = [\"proto\", \"engine\", \"cli\"]\n",
		"app/proto/Cargo.toml":                        "[package]\nname = \"nu-proto\"\nedition = \"2021\"\n",
		"app/proto/src/lib.rs":                        "mod errors;\nmod value;\npub use errors::*;\npub use value::*;\n",
		"app/proto/src/value.rs":                      "use crate::ShellError;\n\npub struct Value;\n\nimpl Value {\n    pub fn check(&self) -> Result<u8, ShellError> {\n        Err(ShellError::Missing { name: 1 })\n    }\n}\n",
		"app/proto/src/errors/mod.rs":                 "pub mod shell_error;\npub use shell_error::ShellError;\n",
		rustRestoredFile:                              "use generic::GenericError;\n\npub mod generic;\npub mod io;\n\npub enum ShellError {\n    Generic(GenericError),\n    Missing { name: u8 },\n}\n\nimpl ShellError {\n    pub fn explain(&self) -> u8 {\n        1\n    }\n}\n",
		"app/proto/src/errors/shell_error/generic.rs": "pub struct GenericError {\n    pub code: u8,\n}\n\nimpl GenericError {\n    pub fn fresh(code: u8) -> Self {\n        GenericError { code }\n    }\n    pub fn with_code(self) -> Self {\n        self\n    }\n}\n",
		"app/proto/src/errors/shell_error/io.rs":      "pub struct IoError;\n\nimpl IoError {\n    pub fn opened(&self) -> u8 {\n        2\n    }\n}\n",
		"app/engine/Cargo.toml":                       "[package]\nname = \"nu-engine\"\nedition = \"2021\"\n\n[dependencies]\nnu-proto = { path = \"../proto\" }\n",
		"app/engine/src/lib.rs":                       "pub mod prelude;\n",
		"app/engine/src/prelude.rs":                   "pub use nu_proto::{\n    ShellError, Value,\n    shell_error::io::*,\n};\n",
		"app/cli/Cargo.toml":                          "[package]\nname = \"nu-cli\"\nedition = \"2021\"\n\n[dependencies]\nnu-proto = { path = \"../proto\" }\nnu-engine = { path = \"../engine\" }\n",
		"app/cli/src/lib.rs":                          "mod direct;\nmod run;\n",
		"app/cli/src/run.rs":                          "use nu_engine::prelude::*;\nuse nu_proto::shell_error::generic::GenericError;\n\npub fn fails() -> Result<u8, ShellError> {\n    Err(ShellError::Missing { name: 1 })\n}\n\npub fn wraps() -> ShellError {\n    ShellError::Generic(GenericError::fresh(1).with_code())\n}\n\npub fn tells(err: ShellError) -> u8 {\n    err.explain()\n}\n\npub fn opens(err: IoError) -> u8 {\n    err.opened()\n}\n",
		"app/cli/src/direct.rs":                       "use nu_proto::{ShellError, Value, shell_error::generic::GenericError};\n\npub fn tells(err: &ShellError, more: GenericError) -> u8 {\n    more.with_code();\n    err.explain()\n}\n\npub fn checks(value: Value) -> Result<u8, ShellError> {\n    value.check()\n}\n",
	}
}

func rustLinks(g graph.Store) []string {
	var out []string
	for _, kind := range []graph.EdgeKind{graph.EdgeCalls, graph.EdgeReferences, graph.EdgeInstantiates, graph.EdgeImports, graph.EdgeReads} {
		for e := range g.EdgesByKind(kind) {
			out = append(out, fmt.Sprintf("%s:%d %s %s -> %s", e.FilePath, e.Line, kind, e.From, e.To))
		}
	}
	slices.Sort(out)
	return out
}

// A file with the modules and types that other crates reach through
// re-exports goes away and comes back. Every link comes back with it, also
// those to declarations in the files below it, which were there all the time.
func TestRustRestoreBringsBackLinksThroughReexports(t *testing.T) {
	files := rustReexportProject()
	w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
	before := rustLinks(w.store)
	path := filepath.Join(w.repos[0].Path, filepath.FromSlash(strings.TrimPrefix(rustRestoredFile, "app/")))
	require.NoError(t, os.Remove(path))
	_, err := w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	require.NotEqual(t, before, rustLinks(w.store))
	bumpMtime(t, path, files[rustRestoredFile])
	_, err = w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	require.Equal(t, before, rustLinks(w.store))
}

// Types and a constant are declared after the files that use them were saved. Each file
// reaches them in another way, and links to them as in a new index.
func TestRustUsesFindWhatIsDeclaredLater(t *testing.T) {
	const declaring = "app/proto/src/shapes.rs"
	files := map[string]string{
		"app/Cargo.toml":       "[workspace]\nmembers = [\"proto\", \"cli\"]\n",
		"app/proto/Cargo.toml": "[package]\nname = \"nu-proto\"\nedition = \"2021\"\n",
		"app/proto/src/lib.rs": "pub mod near;\npub mod shapes;\npub use shapes::*;\n",
		declaring:              "pub struct Value;\n\nimpl Value {\n    pub fn check(&self) -> u8 {\n        1\n    }\n}\n\npub enum Kind {\n    Small,\n    Wide { of: u8 },\n}\n\npub const LIMIT: u8 = 3;\n\npub enum Open {\n    One,\n    Two,\n}\n\nimpl Open {\n    pub const TOP: u8 = 4;\n}\n",
		"app/cli/Cargo.toml":   "[package]\nname = \"nu-cli\"\nedition = \"2021\"\n\n[dependencies]\nnu-proto = { path = \"../proto\" }\n",
		"app/cli/src/lib.rs":   "mod bare;\nmod limit;\nmod top;\nmod two;\nmod variant;\n",
	}
	cases := []struct{ name, file, uses string }{
		{"a use line of the same package", "app/proto/src/near.rs", "use crate::shapes::Value;\n\npub fn near(v: &Value) -> u8 {\n    v.check()\n}\n"},
		{"a type by its name", "app/cli/src/bare.rs", "use nu_proto::Value;\n\npub fn takes(v: &Value) -> u8 {\n    v.check()\n}\n"},
		{"a constant by its path", "app/cli/src/limit.rs", "pub fn most() -> u8 {\n    nu_proto::shapes::LIMIT\n}\n"},
		{"an enum and its variants", "app/cli/src/variant.rs", "use nu_proto::Kind;\n\npub fn wide() -> nu_proto::Kind {\n    nu_proto::Kind::Wide { of: 1 }\n}\n\npub fn of(k: &Kind) -> u8 {\n    match k {\n        Kind::Small => 0,\n        Kind::Wide { of } => *of,\n    }\n}\n"},
		{"a variant of an enum that was there", "app/cli/src/two.rs", "pub fn two() -> nu_proto::Open {\n    nu_proto::Open::Two\n}\n"},
		{"a constant of a type that was there", "app/cli/src/top.rs", "use nu_proto::Open;\n\npub fn top() -> u8 {\n    Open::TOP + nu_proto::shapes::Open::TOP\n}\n"},
	}
	for _, tc := range cases {
		files[tc.file] = tc.uses
	}
	fresh := rustLinks(newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor()).store)
	complete := files[declaring]
	files[declaring] = "pub struct Other;\n\npub enum Open {\n    One,\n}\n"
	w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
	path := filepath.Join(w.repos[0].Path, "proto/src/shapes.rs")
	bumpMtime(t, path, complete)
	_, err := w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	later := rustLinks(w.store)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			of := func(links []string) (own []string) {
				for _, link := range links {
					if strings.HasPrefix(link, tc.file+":") {
						own = append(own, link)
					}
				}
				return own
			}
			require.NotEmpty(t, of(fresh))
			require.Equal(t, of(fresh), of(later))
		})
	}
}
