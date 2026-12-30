//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
)

const rustDerivedTrait = "app/ecs/src/component/mod.rs"

// rustDeriveProject has a trait that files of two crates derive and use as a bound, and
// a file of tests, whose text is given.
func rustDeriveProject(tests string) map[string]string {
	return map[string]string{
		"app/Cargo.toml":              "[workspace]\nmembers = [\"ecs\", \"game\"]\n",
		"app/ecs/Cargo.toml":          "[package]\nname = \"ecs\"\nedition = \"2021\"\n",
		"app/ecs/src/lib.rs":          "pub mod component;\npub mod near;\npub mod observer;\npub mod prelude {\n    pub use crate::component::Component;\n}\n",
		rustDerivedTrait:              "pub trait Component {\n    fn id(&self) -> u8;\n}\n",
		"app/ecs/src/observer/mod.rs": tests,
		"app/ecs/src/near.rs":         "use crate::component::Component;\n\n#[derive(Component)]\npub struct Near;\n\npub fn near<T: Component>(_: T) {}\n",
		"app/game/Cargo.toml":         "[package]\nname = \"game\"\nedition = \"2021\"\n\n[dependencies]\necs = { path = \"../ecs\" }\n",
		"app/game/src/lib.rs":         "mod direct;\nmod glob;\n",
		"app/game/src/direct.rs":      "use ecs::component::Component;\n\n#[derive(Component)]\npub struct Direct;\n\npub fn direct<T: Component>(_: T) {}\n",
		"app/game/src/glob.rs":        "use ecs::prelude::*;\n\n#[derive(Component)]\npub struct Globbed;\n\npub fn globbed<T: Component>(_: T) {}\n",
	}
}

// rustTraitUses returns the uses of types outside the file of tests, with their origins.
func rustTraitUses(g graph.Store) (out []string) {
	for _, kind := range []graph.EdgeKind{graph.EdgeImplements, graph.EdgeReferences} {
		for e := range g.EdgesByKind(kind) {
			if !strings.HasPrefix(e.FilePath, "app/ecs/src/observer/") {
				out = append(out, fmt.Sprintf("%s:%d %s %s -> %s %s", e.FilePath, e.Line, kind, e.From, e.To, e.EffectiveOrigin()))
			}
		}
	}
	slices.Sort(out)
	return out
}

// restoreRustFile indexes the project, deletes this file and brings it back. It
// returns the uses at each of the three times.
func restoreRustFile(t *testing.T, files map[string]string, file string) (before, without, after []string) {
	t.Helper()
	w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
	before = rustTraitUses(w.store)
	path := filepath.Join(w.repos[0].Path, filepath.FromSlash(strings.TrimPrefix(file, "app/")))
	require.NoError(t, os.Remove(path))
	_, err := w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	without = rustTraitUses(w.store)
	bumpMtime(t, path, files[file])
	_, err = w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	return before, without, rustTraitUses(w.store)
}

// A test function declares a type with the name of a trait. No use in another file means
// it, neither while the file of the trait is deleted nor in a new index without that file,
// and every use has its link again when the file is back.
func TestRustUsesNeverMeanATypeInsideAFunction(t *testing.T) {
	files := rustDeriveProject("pub struct Observer;\n\n#[cfg(test)]\nmod tests {\n    #[test]\n    fn moves() {\n        struct Component;\n    }\n}\n")
	before, without, after := restoreRustFile(t, files, rustDerivedTrait)
	require.Contains(t, strings.Join(before, "\n"), "Globbed -> "+rustDerivedTrait+"::Component")
	delete(files, rustDerivedTrait)
	fresh := rustTraitUses(newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor()).store)
	for _, uses := range [][]string{without, fresh} {
		require.NotEmpty(t, uses)
		require.NotContains(t, strings.Join(uses, "\n"), "observer/mod.rs::Component")
	}
	require.Equal(t, before, after)
}

// saveRustTrait saves the file of the trait with this text and returns the uses after it.
func saveRustTrait(t *testing.T, w *startWorkspace, text string) []string {
	t.Helper()
	path := filepath.Join(w.repos[0].Path, "ecs/src/component/mod.rs")
	bumpMtime(t, path, text)
	_, err := w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	return rustTraitUses(w.store)
}

// Types derive a trait that the repository does not have yet, so they end at the attribute.
// The save that adds the trait gives them their link.
func TestRustDeriveFindsATraitThatComesLater(t *testing.T) {
	files := rustDeriveProject("pub struct Observer;\n")
	var complete []string
	t.Run("a deleted file with the trait comes back", func(t *testing.T) {
		before, without, after := restoreRustFile(t, files, rustDerivedTrait)
		require.Contains(t, strings.Join(without, "\n"), "Globbed -> app/annotation::rust::Component")
		require.Equal(t, before, after)
		complete = before
	})
	t.Run("a file that was there declares it newly", func(t *testing.T) {
		later := maps.Clone(files)
		later[rustDerivedTrait] = "pub struct Other;\n"
		w := newStartWorkspace(t, later, languages.NewRustExtractor(), languages.NewTOMLExtractor())
		require.Equal(t, complete, saveRustTrait(t, w, files[rustDerivedTrait]))
	})
	t.Run("a file that declares it already is saved again", func(t *testing.T) {
		w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
		var derive *graph.Edge
		for e := range w.store.EdgesByKind(graph.EdgeImplements) {
			if e.FilePath == "app/game/src/glob.rs" {
				derive = e
			}
		}
		// A link at the attribute shows whether the save reads it: this one must not.
		trait := derive.To
		derive.To = "app/annotation::rust::Component"
		w.store.ReindexEdge(derive, trait)
		after := saveRustTrait(t, w, strings.Replace(files[rustDerivedTrait], "fn id(&self) -> u8;", "fn id(&self) -> u8 {\n        1\n    }", 1))
		require.Contains(t, strings.Join(after, "\n"), "Globbed -> app/annotation::rust::Component")
	})
}

// A repository gets a trait with the name of one of the standard library. Only a file
// whose `use` leads to it means it with a derive.
func TestRustDeriveStaysAtTheAttributeWithoutAUse(t *testing.T) {
	files := rustDeriveProject("pub struct Observer;\n")
	files["app/game/src/lib.rs"] += "mod foreign;\nmod named;\nmod plain;\n"
	files["app/game/src/plain.rs"] = "use ecs::observer::Observer;\n\n#[derive(Debug)]\npub struct Plain(Observer);\n"
	files["app/game/src/foreign.rs"] = "use other::Debug;\n\n#[derive(Debug)]\npub struct Foreign;\n"
	files["app/game/src/named.rs"] = "use ecs::component::Debug;\n\n#[derive(Debug)]\npub struct Named;\n"
	w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
	after := strings.Join(saveRustTrait(t, w, files[rustDerivedTrait]+"\npub trait Debug {}\n"), "\n")
	require.Contains(t, after, "Named -> "+rustDerivedTrait+"::Debug")
	require.Contains(t, after, "Plain -> app/annotation::rust::Debug")
	require.Contains(t, after, "Foreign -> app/annotation::rust::Debug")
}

// A trait moves to another file, with one save that takes it away and one that brings it.
// The uses in another crate name no file, so the guard against guesses from a name lets
// them go to the new place only if they still have the origin that a use of a type has.
func TestRustUsesFollowATypeIntoAnotherFile(t *testing.T) {
	files := rustDeriveProject("pub struct Observer;\n")
	const moved = "app/ecs/src/component/base.rs"
	declared := files[rustDerivedTrait]
	files[moved] = "pub struct Base;\n"
	files[rustDerivedTrait] = "pub mod base;\npub use base::*;\n\n" + declared
	w := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
	require.Contains(t, strings.Join(rustTraitUses(w.store), "\n"), "globbed -> "+rustDerivedTrait+"::Component")
	files[rustDerivedTrait] = "pub mod base;\npub use base::*;\n"
	saveRustTrait(t, w, files[rustDerivedTrait])
	files[moved] += "\n" + declared
	path := filepath.Join(w.repos[0].Path, "ecs/src/component/base.rs")
	bumpMtime(t, path, files[moved])
	_, err := w.mi.IncrementalReindexRepo("app", []string{path})
	require.NoError(t, err)
	fresh := newStartWorkspace(t, files, languages.NewRustExtractor(), languages.NewTOMLExtractor())
	require.Equal(t, rustTraitUses(fresh.store), rustTraitUses(w.store))
}

// An enum in another crate is used through its variants, whose uses find their own origin.
// After its file was away they say what a new index says, and no more.
func TestRustEnumUsesKeepTheOriginOfANewIndex(t *testing.T) {
	files := rustDeriveProject("pub struct Observer;\n")
	const enum = "app/ecs/src/kind.rs"
	files[enum] = "pub enum Kind {\n    Round,\n    Sized(u8),\n}\n"
	files["app/ecs/src/lib.rs"] += "pub mod kind;\npub use kind::Kind;\n"
	files["app/game/src/lib.rs"] += "mod named;\nmod star;\n"
	const body = "pub fn tells(kind: &Kind) -> Kind {\n    match kind {\n        Kind::Sized(_) => Kind::Round,\n        _ => ecs::Kind::Sized(1),\n    }\n}\n"
	files["app/game/src/named.rs"] = "use ecs::kind::Kind;\n\n" + body
	files["app/game/src/star.rs"] = "use ecs::*;\n\n" + body
	before, without, after := restoreRustFile(t, files, enum)
	require.Contains(t, strings.Join(before, "\n"), "star.rs::tells -> "+enum+"::Kind ")
	require.NotContains(t, strings.Join(without, "\n"), enum+"::")
	require.Equal(t, before, after)
}
