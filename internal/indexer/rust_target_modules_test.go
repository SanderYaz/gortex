//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/parser/languages"
)

// rustTargetProject has a bench, a test and an example with modules of their own. Each
// uses a type of the target, and the library has a type with methods of the same names.
func rustTargetProject() map[string]string {
	const builder = "use ecs::world::World;\n\npub struct Builder;\n\nimpl Builder {\n    pub fn new() -> Self {\n        Builder\n    }\n    pub fn build(self) -> World {\n        World::new()\n    }\n}\n"
	const user = "use ecs::near::Near;\n\nuse crate::helpers::Builder;\n\npub fn spawns(_: Near) {\n    let mut world = Builder::new().build();\n    world.spawn(1);\n}\n"
	return map[string]string{
		"app/Cargo.toml":                   "[package]\nname = \"ecs\"\nedition = \"2021\"\n\n[[bench]]\nname = \"speed\"\npath = \"benches/speed/main.rs\"\nharness = false\n",
		"app/src/lib.rs":                   "pub mod near;\npub mod other;\npub mod world;\n",
		"app/src/near.rs":                  "pub struct Near;\n",
		"app/src/world.rs":                 "pub struct World;\n\nimpl World {\n    pub fn new() -> Self {\n        World\n    }\n    pub fn spawn(&mut self, _: u8) {}\n}\n",
		"app/src/other.rs":                 "pub struct Builder;\n\nimpl Builder {\n    pub fn new() -> Self {\n        Builder\n    }\n    pub fn build(self) -> u8 {\n        1\n    }\n    pub fn spawn(&mut self, _: u8) {}\n}\n",
		"app/benches/speed/main.rs":        "mod spawn;\n\nmod helpers {\n    " + strings.ReplaceAll(strings.TrimSpace(builder), "\n", "\n    ") + "\n}\n\nfn main() {}\n",
		"app/benches/speed/spawn.rs":       user,
		"app/tests/api/main.rs":            "mod helpers;\nmod spawn;\n",
		"app/tests/api/helpers.rs":         builder,
		"app/tests/api/spawn.rs":           user,
		"app/examples/show/main.rs":        "mod helpers;\nmod spawn;\n\nfn main() {}\n",
		"app/examples/show/helpers/mod.rs": builder,
		"app/examples/show/spawn.rs":       user,
	}
}

// Outside src/ only the `mod` lines tell the crate of a file. A save of one file finds
// the types of its crate as a new index does.
func TestRustSaveKnowsTheCrateOfATestBenchOrExample(t *testing.T) {
	for _, target := range []string{"benches/speed", "tests/api", "examples/show"} {
		t.Run(target, func(t *testing.T) {
			files := rustTargetProject()
			w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
			before := rustLinks(w.store)
			save := func(file, text string) {
				path := filepath.Join(w.repos[0].Path, filepath.FromSlash(file))
				if text == "" {
					require.NoError(t, os.Remove(path))
				} else {
					bumpMtime(t, path, text)
				}
				_, err := w.mi.IncrementalReindexRepo("app", []string{path})
				require.NoError(t, err)
			}
			save("src/near.rs", "")
			save("src/near.rs", files["app/src/near.rs"])
			assert.Equal(t, before, rustLinks(w.store), "a used file was away")

			user := "app/" + target + "/spawn.rs"
			files[user] += "\npub fn more() {\n    let mut world = Builder::new().build();\n    world.spawn(2);\n}\n"
			save(target+"/spawn.rs", files[user])
			fresh := rustLinks(newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor()).store)
			require.Contains(t, strings.Join(fresh, "\n"), user+"::more -> app/src/world.rs::World.spawn")
			require.Equal(t, fresh, rustLinks(w.store), "a new function")
		})
	}
}
