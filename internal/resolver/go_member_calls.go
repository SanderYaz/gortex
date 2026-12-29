package resolver

import (
	"path"
	"slices"
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// goMemberCall is a Go call `x.name()` whose x is no import of the file, as far as the
// parser knows: a value, or a package that isn't called like its folder.
type goMemberCall struct {
	name, dir, pkg string // the called name, and the folder and package of the call
	packageOf      func(*graph.Node) string
	modules        map[string]string // see SetGoModules
}

// withoutUnreachable drops the candidates that Go does not let the call mean:
//   - a function, which is called through its package and never on a value;
//   - a name that another package does not export;
//   - a declaration in a test file of another folder, which nothing can import.
func (c goMemberCall) withoutUnreachable(e *graph.Edge, candidates []*graph.Node) []*graph.Node {
	if e.Kind != graph.EdgeCalls && e.Kind != graph.EdgeSpawns || !strings.HasSuffix(e.FilePath, ".go") ||
		e.Meta["go_import"] != nil || e.Meta[goSelectorMeta] != nil {
		return candidates
	}
	unreachable := func(n *graph.Node) bool {
		if n.Language != "go" || n.Kind != graph.KindFunction && n.Kind != graph.KindMethod {
			return false
		}
		dir, pkg := filePathDir(n.FilePath), c.packageOf(n)
		own := dir == c.dir && !goPackagesConflict(c.pkg, pkg)
		if n.Kind == graph.KindFunction && (own || pkg != "" && pkg == c.importName(n.RepoPrefix, dir)) {
			return true
		}
		return !own && !isExportedGoName(c.name) || dir != c.dir && strings.HasSuffix(n.FilePath, "_test.go")
	}
	if !slices.ContainsFunc(candidates, unreachable) {
		return candidates
	}
	return slices.DeleteFunc(slices.Clone(candidates), unreachable)
}

// importName returns the name that the parser gives an import of the folder.
func (c goMemberCall) importName(repo, dir string) string {
	if folder, module := goModuleOf(c.modules, repo, dir); module != "" && (dir == folder || dir == ".") {
		return path.Base(module)
	}
	return path.Base(dir)
}
