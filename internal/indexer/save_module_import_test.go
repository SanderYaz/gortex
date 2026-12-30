//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"context"
	"path/filepath"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser/languages"
	"github.com/zzet/gortex/internal/search"
)

// A save attributes Python and Dart imports of standard-library and
// third-party modules to module nodes, with their EdgeDependsOnModule edges,
// and links relative Dart imports and the res:// paths of Godot scenes and
// scripts to their files, as a fresh index does: on the in-memory and SQLite
// stores, for a single-file save and for a repository-level incremental reindex.
func TestSaveAttributesModuleImports(t *testing.T) {
	const (
		a1 = "import os\nimport requests\n\n\ndef run():\n    return os.getcwd(), requests\n"
		b1 = "def g():\n    return 1\n"
		c1 = "import 'dart:async';\nimport 'package:http/http.dart';\n\nvoid main() {}\n"
	)
	const (
		d1 = "import 'src/e.dart';\nimport '../c.dart';\n\nvoid use() {}\n"
		e1 = "void part() {}\n"
		g1 = "void fresh() {}\nclass Tester { void pump() {} }\n"
	)
	const (
		script = "const B = preload(\"res://src/b.gd\")\n\nfunc use():\n\tB.part()\n"
		scene  = "[gd_scene load_steps=2 format=3]\n[ext_resource type=\"Script\" path=\"res://src/a.gd\" id=\"1\"]\n[node name=\"Root\" type=\"Node\"]\nscript = ExtResource(\"1\")\n"
		more   = "static func more():\n\tpass\n"
	)
	files := []string{"a.py", "b.py", "c.dart", "lib/d.dart", "lib/src/f.dart", "game/s.tscn", "game/src/a.gd"}
	steps := []struct {
		name  string
		edits map[string]string
		want  map[string][]string // file -> expected module edges after the step
	}{
		{"comment-only save", map[string]string{"a.py": "# edited\n" + a1}, map[string][]string{"a.py": {
			"depends_on_module module::pypi:requests", "depends_on_module module::python:stdlib::os",
			"imports module::pypi:requests", "imports module::python:stdlib::os",
		}}},
		{"two files importing one module", map[string]string{
			"a.py": "import json\n# edited\n" + a1,
			"b.py": "import json\n" + b1,
		}, map[string][]string{"b.py": {"depends_on_module module::python:stdlib::json", "imports module::python:stdlib::json"}}},
		{"removed import", map[string]string{"a.py": "import json\nimport os\n"}, map[string][]string{"a.py": {
			"depends_on_module module::python:stdlib::json", "depends_on_module module::python:stdlib::os",
			"imports module::python:stdlib::json", "imports module::python:stdlib::os",
		}}},
		{"dart", map[string]string{"c.dart": "// edited\n" + c1}, map[string][]string{"c.dart": {
			"depends_on_module module::dart:stdlib::async", "depends_on_module module::pub:http",
			"imports module::dart:stdlib::async", "imports module::pub:http",
		}}},
		{"relative dart imports", map[string]string{"lib/d.dart": "// edited\n" + d1}, map[string][]string{"lib/d.dart": {
			"imports repo/c.dart", "imports repo/lib/src/e.dart",
		}}},
		{"other relative dart imports", map[string]string{"lib/d.dart": "import 'src/./f.dart';\nimport 'src/none.dart';\n", "lib/src/f.dart": "import 'e.dart';\n"}, map[string][]string{
			"lib/d.dart": {"imports external::src/none.dart", "imports repo/lib/src/f.dart"}, "lib/src/f.dart": {"imports repo/lib/src/e.dart"},
		}},
		{"dart call into a new import", map[string]string{"lib/d.dart": "import 'src/g.dart';\n\nvoid use(t) { fresh(); t.pump(); }\n", "lib/src/g.dart": g1}, map[string][]string{"lib/d.dart": {
			"calls repo/lib/src/g.dart::Tester.pump", "calls repo/lib/src/g.dart::fresh", "imports repo/lib/src/g.dart",
		}}},
		{"saved again", map[string]string{"lib/d.dart": "import 'src/f.dart';\n// edited\n"}, map[string][]string{"lib/d.dart": {"imports repo/lib/src/f.dart"}}},
		{"godot paths", map[string]string{"game/s.tscn": scene + "; edited\n", "game/src/a.gd": script + "# edited\n"}, map[string][]string{
			"game/s.tscn":   {"references repo/game/src/a.gd", "references repo/game/src/a.gd"},
			"game/src/a.gd": {"calls repo/game/src/b.gd::part", "imports repo/game/src/b.gd"},
		}},
		{"godot call into a new preload", map[string]string{
			"game/src/a.gd": "const C = preload(\"res://new.gd\")\n\nfunc use():\n\tC.more()\n", "game/new.gd": more,
		}, map[string][]string{"game/src/a.gd": {"calls repo/game/new.gd::more", "imports repo/game/new.gd"}}},
	}
	for _, storeKind := range []string{"memory", "sqlite"} {
		for _, saveKind := range []string{"file", "repo"} {
			t.Run(storeKind+"/"+saveKind, func(t *testing.T) {
				write := func(root string, contents map[string]string) {
					for rel, body := range contents {
						writeFileMk(t, filepath.Join(root, rel), body)
					}
				}
				index := func(root string) (graph.Store, func(...string)) {
					var store graph.Store = graph.New()
					if storeKind == "sqlite" {
						_, store = newSQLiteIndexer(t)
					}
					registry := newTestRegistry()
					registry.Register(languages.NewPythonExtractor())
					registry.Register(languages.NewDartExtractor())
					registry.Register(languages.NewGDScriptExtractor())
					registry.Register(languages.NewGodotSceneExtractor())
					registry.Register(languages.NewGodotProjectExtractor())
					if saveKind == "file" {
						idx := New(store, registry, config.Default().Index, zap.NewNop())
						idx.SetRepoPrefix("repo")
						_, err := idx.Index(root)
						require.NoError(t, err)
						idx.ResolveAll()
						return store, func(paths ...string) {
							for _, path := range paths {
								require.NoError(t, idx.IndexFile(path))
							}
						}
					}
					cfg := &config.GlobalConfig{Repos: []config.RepoEntry{{Name: "repo", Path: root}}}
					cfg.SetConfigPath(filepath.Join(t.TempDir(), "config.yaml"))
					require.NoError(t, cfg.Save())
					manager, err := config.NewConfigManager(cfg.ConfigPath())
					require.NoError(t, err)
					mi := NewMultiIndexer(store, registry, search.NewNull(), manager, zap.NewNop())
					t.Cleanup(func() { require.NoError(t, mi.Close(context.Background())) })
					_, err = mi.IndexAll()
					require.NoError(t, err)
					return store, func(paths ...string) {
						_, err := mi.IncrementalReindexRepo("repo", paths)
						require.NoError(t, err)
					}
				}

				tree := map[string]string{"a.py": a1, "b.py": b1, "c.dart": c1, "lib/d.dart": d1, "lib/src/e.dart": e1, "other/g.dart": g1,
					"game/project.godot": "[application]\nconfig/name=\"x\"\n", "game/s.tscn": scene, "game/src/a.gd": script,
					"game/src/b.gd": "static func part():\n\tpass\n", "game/other/d.gd": more}
				root := t.TempDir()
				write(root, tree)
				store, save := index(root)
				for _, step := range steps {
					var paths []string
					for rel, body := range step.edits {
						tree[rel] = body
						paths = append(paths, filepath.Join(root, rel))
					}
					sort.Strings(paths)
					write(root, step.edits)
					save(paths...)

					freshRoot := t.TempDir()
					write(freshRoot, tree)
					fresh, _ := index(freshRoot)
					for rel, want := range step.want {
						require.Equal(t, want, moduleEdges(fresh, "repo/"+rel), "%s: fresh index of %s", step.name, rel)
					}
					for _, rel := range files {
						require.Equal(t, moduleEdges(fresh, "repo/"+rel), moduleEdges(store, "repo/"+rel), "%s: save of %s", step.name, rel)
					}
				}
			})
		}
	}
}

func moduleEdges(g graph.Store, file string) []string {
	var out []string
	for _, e := range g.GetOutEdges(file) {
		if e.Kind == graph.EdgeImports || e.Kind == graph.EdgeDependsOnModule {
			out = append(out, string(e.Kind)+" "+e.To)
		}
	}
	kind := map[string]graph.EdgeKind{".dart": graph.EdgeCalls, ".gd": graph.EdgeCalls, ".tscn": graph.EdgeReferences}[filepath.Ext(file)]
	if kind != "" {
		for _, n := range g.GetFileNodes(file) {
			for _, e := range g.GetOutEdges(n.ID) {
				if e.Kind == kind {
					out = append(out, string(kind)+" "+e.To)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// A manifest and its imports must point at the same repository's module,
// both at startup and when a save rebuilds just the import nodes.
func TestManifestModuleTargetsAfterSave(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.test/web\n\ngo 1.24\n\nrequire example.test/dep v1.0.0\n")
	writeFile(t, filepath.Join(root, "package.json"), `{"dependencies":{"react":"19.0.0"}}`)
	files := map[string]string{
		"app.ts":  "import React from \"react\"\nexport const view = React\n",
		"main.go": "package web\n\nimport \"example.test/dep\"\n\nfunc Run() { dep.Run() }\n",
	}
	for name, body := range files {
		writeFile(t, filepath.Join(root, name), body)
	}

	reg := newTestRegistry()
	reg.Register(languages.NewTypeScriptExtractor())
	store := graph.New()
	idx := New(store, reg, config.Default().Index, zap.NewNop())
	t.Cleanup(idx.Close)
	idx.SetRepoPrefix("web")
	_, err := idx.Index(root)
	require.NoError(t, err)
	require.NoError(t, idx.resolveAll())

	check := func() {
		t.Helper()
		imports := make(map[string][]string)
		for e := range store.EdgesByKind(graph.EdgeDependsOnModule) {
			require.NotNil(t, store.GetNode(e.To), "dangling link %s -> %s", e.From, e.To)
			from := store.GetNode(e.From)
			require.NotNil(t, from, "missing source %s", e.From)
			if from.Kind == graph.KindImport {
				imports[e.From] = append(imports[e.From], e.To)
			}
		}
		require.Equal(t, map[string][]string{
			"web/app.ts::import::react":             {"web/module::npm:react@19.0.0"},
			"web/main.go::import::example.test/dep": {"web/module::go:example.test/dep@v1.0.0"},
		}, imports)
	}
	check()
	for name, body := range files {
		path := filepath.Join(root, name)
		writeFile(t, path, "// edit\n"+body)
		require.NoError(t, idx.IndexFile(path))
	}
	check()
}
