package resolver

import (
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// godotResScheme is the Godot resource scheme. A `res://` path is
// absolute from the Godot project root — the directory holding
// project.godot — which is not necessarily the repository root, so the
// path cannot be joined at extraction time.
const godotResScheme = "res://"

// resolveGodotResPath returns the ID of the file in the importing repository
// that a `res://` path names: a script, scene or asset of a scene's
// ext_resource, or a GDScript preload. Without it a script's callers miss every
// scene that mounts it, because Godot reaches a script through its scene.
//
// The project root is recovered by path suffix rather than by locating
// project.godot: the file is the one whose path ends with the `res://` path. If
// two projects of the repository hold it, the answer is "" rather than a guess.
func (r *Resolver) resolveGodotResPath(repo, spec string) string {
	want := strings.Trim(strings.TrimPrefix(spec, godotResScheme), "/")
	if want == "" || !r.ensurePendingDirIndex() {
		return ""
	}
	match, ambiguous := "", false
	take := func(files []graph.FileNodeIdentity) {
		for _, file := range files {
			if file.RepoPrefix != repo || file.ID == match || (file.FilePath != want && !strings.HasSuffix(file.FilePath, "/"+want)) {
				continue
			}
			ambiguous = ambiguous || match != ""
			match = file.ID
		}
	}
	dir := filePathDir(want)
	if dir == "." {
		// A file in the project root: any directory can be that root.
		for _, files := range r.dirIndex {
			take(files)
		}
	} else {
		last := lastPathComponent(dir)
		take(r.lastDirIndex[last])
		if last == dir {
			// lastDirIndex leaves out a directory without a parent.
			take(r.dirIndex[dir])
		}
	}
	if ambiguous {
		return ""
	}
	return match
}
