package resolver

import (
	"path"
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
	match := ""
	for _, file := range r.filesByName()[repoFileName{repo, path.Base(want)}] {
		if file.FilePath != want && !strings.HasSuffix(file.FilePath, "/"+want) {
			continue
		}
		if match != "" {
			return ""
		}
		match = file.ID
	}
	return match
}

// repoFileName is the last part of a file's path within one repository.
type repoFileName struct{ repo, name string }

// indexFileNames lists the files of the directory index by name.
func (r *Resolver) indexFileNames() map[repoFileName][]graph.FileNodeIdentity {
	byName := make(map[repoFileName][]graph.FileNodeIdentity)
	for _, files := range r.dirIndex {
		for _, file := range files {
			key := repoFileName{file.RepoPrefix, path.Base(file.FilePath)}
			byName[key] = append(byName[key], file)
		}
	}
	return byName
}
