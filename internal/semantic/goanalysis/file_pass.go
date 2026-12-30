package goanalysis

import (
	"context"
	"fmt"
	"go/build"
	"go/token"
	"go/types"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/semantic"
)

// filePass narrows a pass to the files a save re-parsed. It loads only their
// packages, binds their uses to the nodes the store serves for every other
// file, and leaves the facts of all other files alone.
//
// A re-parse drops every compiler link of its file, so the pass writes them
// anew. A link the re-parse carried over that the compiler binds elsewhere is
// removed (dropContradicted). The pass runs beside saves: it notes each
// file's re-parse epoch before the load and writes nothing for a file whose
// epoch has moved since.
type filePass struct {
	requested []string // graph paths, sorted
	loadDir   string
	patterns  []string

	// linked are the requested files a whole-module load would link. Any
	// other requested file has nothing to check: it is outside the build.
	linked map[string]struct{}
	nodes  []*graph.Node
	abs    map[string]string // linked file -> path on disk
	// fileNode and epoch hold each linked file's node ID and the value of
	// graph.MetaReparseEpoch read before the load.
	fileNode map[string]string
	epoch    map[string]string
	// unchecked are the requested files whose links this pass cannot vouch
	// for; the caller keeps them pending.
	unchecked map[string]struct{}
	// uncheckable are those of them whose package loaded and does not
	// type-check: the next pass finds the same unless something changes.
	uncheckable map[string]struct{}

	// loaded are the files whose binding rows the pass replaces.
	loaded []string

	// unplaced holds the uses whose target has no node here.
	unplaced map[fileUseName][]unplacedUse
	// held are the edges a use took; bound the targets of the uses at a site.
	held  map[goUseSite]struct{}
	bound map[goUseSite][]string
}

// unplacedUse is what a pass knows of a target without a node: the graph path
// of the file that declares it ("" for a builtin, elsewhere for a file outside
// the repository), and whether it is a method.
type unplacedUse struct {
	declared string
	method   bool
}

const elsewhere = "?"

// fileUseName is a name used on one line of a file.
type fileUseName struct {
	file string
	line int
	name string
}

// newFilePass plans the pass over filePaths. A pass without patterns has
// nothing to load.
func newFilePass(ctx context.Context, repoPrefix, repoRoot string, filePaths []string, includeTest bool) (pass *filePass, absRoot string, err error) {
	absRoot, requested, absFiles, loadDir, err := partialLoadFiles(repoPrefix, repoRoot, filePaths)
	if err != nil || len(requested) == 0 {
		return nil, absRoot, err
	}
	pass = &filePass{
		requested:   requested,
		loadDir:     loadDir,
		patterns:    partialLoadPatterns(ctx, loadDir, absFiles, includeTest),
		linked:      make(map[string]struct{}, len(requested)),
		abs:         make(map[string]string, len(requested)),
		fileNode:    make(map[string]string, len(requested)),
		epoch:       make(map[string]string, len(requested)),
		unchecked:   make(map[string]struct{}),
		uncheckable: make(map[string]struct{}),
		unplaced:    make(map[fileUseName][]unplacedUse),
		held:        make(map[goUseSite]struct{}),
		bound:       make(map[goUseSite][]string),
	}
	var nested nestedBuildModules
	for i, abs := range absFiles {
		if !hasGoManifest(loadDir) || !includeTest && strings.HasSuffix(abs, "_test.go") {
			continue
		}
		// "./..." loads neither an ignored directory nor a module outside
		// the build.
		if rel := relativePath(abs, loadDir); rel == "" || ignoredBelow(abs, loadDir) {
			continue
		}
		if dir := filepath.Dir(abs); underNestedGoMod(loadDir, dir) {
			if nested == nil {
				nested = findNestedBuildModules(loadDir, nil, nil)
			}
			if nested.moduleOf(dir) == "" {
				continue
			}
		}
		pass.linked[requested[i]], pass.abs[requested[i]] = struct{}{}, abs
	}
	return pass, absRoot, nil
}

// open reads the linked files' nodes and epochs, before anything is loaded.
func (f *filePass) open(ctx context.Context, g graph.Store) error {
	if len(f.linked) == 0 {
		return ctx.Err()
	}
	if err := lockResolveContext(ctx, g.ResolveMutex()); err != nil {
		return err
	}
	defer g.ResolveMutex().Unlock()
	served := g.GetFileNodesByPaths(sortedKeys(f.linked))
	for _, file := range f.requested {
		if _, ok := f.linked[file]; !ok {
			continue
		}
		goNodes := make([]*graph.Node, 0, len(served[file]))
		for _, node := range served[file] {
			if node == nil || node.Language != "go" {
				continue
			}
			goNodes = append(goNodes, node)
			if node.Kind == graph.KindFile {
				f.fileNode[file] = node.ID
				f.epoch[file], _ = node.Meta[graph.MetaReparseEpoch].(string)
			}
		}
		f.nodes = append(f.nodes, detachGoNodeProjection(goNodes)...)
	}
	return nil
}

// loadedCleanly tells for every file of the loaded packages whether each
// package with it was type-checked without a hard error.
func loadedCleanly(raw []*packages.Package, paths *graphPaths) map[string]bool {
	state := make(map[string]bool)
	for _, pkg := range raw {
		if pkg == nil {
			continue
		}
		clean := pkg.TypesInfo != nil && classifyLoadErrors([]*packages.Package{pkg}).hard == 0
		for _, name := range pkg.GoFiles {
			file := paths.of(name)
			if prior, seen := state[file]; !seen || prior {
				state[file] = clean
			}
		}
		for _, name := range pkg.IgnoredFiles {
			state[paths.of(name)] = true
		}
	}
	return state
}

// uncleanFiles are the files loadedCleanly denies, sorted.
func uncleanFiles(raw []*packages.Package, paths *graphPaths) []string {
	unclean := map[string]struct{}{}
	for file, clean := range loadedCleanly(raw, paths) {
		if !clean {
			unclean[file] = struct{}{}
		}
	}
	return sortedKeys(unclean)
}

// classify marks the linked files the load did not type-check cleanly. A
// file the build constraints exclude has nothing to check.
func (f *filePass) classify(raw []*packages.Package, paths *graphPaths) {
	state := loadedCleanly(raw, paths)
	for file := range f.linked {
		clean, seen := state[file]
		if !seen {
			inBuild, err := build.Default.MatchFile(filepath.Split(f.abs[file]))
			clean = err == nil && !inBuild
		}
		if !clean {
			f.unchecked[file] = struct{}{}
			if seen {
				f.uncheckable[file] = struct{}{}
			}
		}
	}
}

func (f *filePass) uncheckAll() {
	clear(f.uncheckable)
	for file := range f.linked {
		f.unchecked[file] = struct{}{}
	}
}

// bindings keeps the rows of the requested files and of every main-module
// file of the loaded packages: a sibling's inferred bindings can change when
// one declaration changes.
func (f *filePass) bindings(rows []graph.SemanticBindingType, pkgs []*packages.Package, fset *token.FileSet, paths *graphPaths) []graph.SemanticBindingType {
	loaded := make(map[string]struct{}, len(f.requested))
	for _, file := range f.requested {
		loaded[file] = struct{}{}
	}
	for _, pkg := range pkgs {
		for _, syntax := range pkg.Syntax {
			if syntax == nil {
				continue
			}
			if _, graphPath := paths.ofPos(fset, syntax.Pos()); graphPath != "" {
				loaded[normalizeRelPath(graphPath)] = struct{}{}
			}
		}
	}
	f.loaded = sortedKeys(loaded)
	return filterBindingsToFiles(rows, loaded)
}

// ownModules returns every module whose packages are the repository's own:
// the build's main modules (several under a go.work) and its in-repository
// replace targets.
func (f *filePass) ownModules(pkgs []*packages.Package, index map[string]*packages.Package) nestedBuildModules {
	own := nestedBuildModules{}
	for dir, prefix := range findNestedBuildModules(f.loadDir, nil, nil) {
		if !strings.HasPrefix(prefix, "./") {
			own[dir] = prefix
		}
	}
	add := func(pkg *packages.Package) {
		if pkg != nil && pkg.Module != nil && pkg.Module.Main && pkg.Module.Dir != "" {
			own[pkg.Module.Dir] = pkg.Module.Path
		}
	}
	for _, pkg := range pkgs {
		add(pkg)
	}
	for _, pkg := range index {
		add(pkg)
	}
	return own
}

// noteUnplaced records where the targets without a node are declared that the
// linked files' functions use: a link of that name on that line is wrong
// unless it leads into that file.
func (f *filePass) noteUnplaced(pkgs []*packages.Package, fset *token.FileSet, paths *graphPaths, funcIndex map[string]*fileFuncIndex, objToNode map[types.Object]string, externals *externalsAttribution) {
	for _, pkg := range pkgs {
		if pkg == nil || pkg.TypesInfo == nil {
			continue
		}
		for ident, obj := range pkg.TypesInfo.Uses {
			if obj == nil || !ident.Pos().IsValid() {
				continue
			}
			pos, graphPath := paths.ofPos(fset, ident.Pos())
			if _, ok := f.linked[graphPath]; !ok || funcIndex[graphPath].containing(pos.Line) == nil {
				continue
			}
			if _, mapped := objToNode[obj]; mapped || externals.resolveSymbol(obj) != "" {
				continue
			}
			var use unplacedUse
			if obj.Pkg() != nil {
				if _, use.declared = paths.ofPos(fset, obj.Pos()); use.declared == "" {
					use.declared = elsewhere
				}
			}
			if fn, ok := obj.(*types.Func); ok {
				use.method = fn.Signature().Recv() != nil
			}
			at := fileUseName{file: graphPath, line: pos.Line, name: ident.Name}
			f.unplaced[at] = append(f.unplaced[at], use)
		}
	}
}

// current returns the uses that may still be written: those of a file no
// save has re-parsed since open, whose target in the repository still
// exists. The files of the others become unchecked. The caller holds the
// resolve mutex.
func (f *filePass) current(g graph.Store, uses []resolvedGoUse) []resolvedGoUse {
	ids := make([]string, 0, len(uses)+1)
	for _, use := range uses {
		ids = append(ids, f.fileNode[use.graphPath])
		if use.external == nil {
			ids = append(ids, use.targetNodeID)
		}
	}
	stored := g.GetNodesByIDs(ids)
	kept := make([]resolvedGoUse, 0, len(uses))
	for _, use := range uses {
		if !f.unmoved(use.graphPath, stored) || use.external == nil && stored[use.targetNodeID] == nil {
			f.unchecked[use.graphPath] = struct{}{}
			delete(f.uncheckable, use.graphPath)
			continue
		}
		site := use.site()
		site.to = ""
		f.bound[site] = append(f.bound[site], use.targetNodeID)
		kept = append(kept, use)
	}
	return kept
}

func (f *filePass) unmoved(file string, stored map[string]*graph.Node) bool {
	node := stored[f.fileNode[file]]
	if node == nil {
		return false
	}
	epoch, _ := node.Meta[graph.MetaReparseEpoch].(string)
	return epoch == f.epoch[file]
}

// hold records the edge a use took. It is a no-op outside a file pass.
func (f *filePass) hold(edge *graph.Edge) {
	if f != nil {
		f.held[goUseSite{from: edge.From, to: edge.To, kind: edge.Kind, file: edge.FilePath, line: edge.Line}] = struct{}{}
	}
}

// contradicts reports that the uses of the target's name on the edge's line
// all mean another declaration than the target. right is the edge to have in
// its place, nil if the other declaration has no node.
//
// For a call of a method without a node, right is the open reference a new
// index holds. A later save tells by it that the function has two calls of
// that name.
func (f *filePass) contradicts(edge *graph.Edge, target *graph.Node, stored map[string]*graph.Node) (wrong bool, right *graph.Edge) {
	uses := f.unplaced[fileUseName{file: edge.FilePath, line: edge.Line, name: target.Name}]
	method := false
	for _, use := range uses {
		if use.declared == elsewhere || use.declared == target.FilePath || use.declared == "" && target.Kind == graph.KindBuiltin {
			return false, nil
		}
		method = method || use.method
	}
	others := len(uses)
	for _, to := range f.bound[goUseSite{from: edge.From, kind: edge.Kind, file: edge.FilePath, line: edge.Line}] {
		if other := stored[to]; other != nil && other.Name == target.Name {
			if to == edge.To {
				return false, nil
			}
			others++
			right = new(graph.Edge)
			*right = *edge
			right.To = to
		}
	}
	if method && edge.Kind == graph.EdgeCalls {
		right = &graph.Edge{From: edge.From, To: graph.UnresolvedMarker + "*." + target.Name, Kind: edge.Kind, FilePath: edge.FilePath, Line: edge.Line}
		if usage, ok := edge.Meta["return_usage"]; ok {
			right.Meta = map[string]any{"return_usage": usage}
		}
		graph.RecordObjectCallForm([]*graph.Edge{right})
	}
	return others > 0, right
}

// dropContradicted removes the compiler links in the checked files that name a
// target the compiler does not: no use took the link, and every use of the
// same name on the same line means another declaration. A link without such a
// use is left alone. The call of a method without a node becomes open again, as
// in a new index. A link without a source counts as the compiler's: a
// re-parse hands a link of this function on without its source.
func (p *Provider) dropContradicted(ctx context.Context, g graph.Store, f *filePass, locks *resolveLockSlices) (int, error) {
	callers := make(map[string][]string, len(f.linked))
	for _, node := range f.nodes {
		if node.Kind == graph.KindFunction || node.Kind == graph.KindMethod {
			callers[node.FilePath] = append(callers[node.FilePath], node.ID)
		}
	}
	removed := 0
	for _, file := range sortedKeys(f.linked) {
		if _, skip := f.unchecked[file]; skip || len(callers[file]) == 0 {
			continue
		}
		err := locks.with(ctx, func() error {
			var suspects []*graph.Edge
			ids := []string{f.fileNode[file]}
			for _, edges := range g.GetOutEdgesByNodeIDs(callers[file]) {
				for _, edge := range edges {
					if edge == nil || edge.FilePath != file ||
						edge.Kind != graph.EdgeCalls && edge.Kind != graph.EdgeReferences {
						continue
					}
					if source, _ := edge.Meta["semantic_source"].(string); source != p.Name() &&
						(source != "" || edge.Origin != graph.OriginLSPResolved) {
						continue
					}
					site := goUseSite{from: edge.From, to: edge.To, kind: edge.Kind, file: file, line: edge.Line}
					if _, held := f.held[site]; held {
						continue
					}
					site.to = ""
					suspects = append(suspects, edge)
					ids = append(append(ids, edge.To), f.bound[site]...)
				}
			}
			if len(suspects) == 0 {
				return nil
			}
			stored := g.GetNodesByIDs(ids)
			if !f.unmoved(file, stored) {
				f.unchecked[file] = struct{}{}
				return nil
			}
			// The store can say exactly which files a move concerns. A removal
			// makes it resolve the whole repository again.
			var moves []graph.EdgeReindex
			var gone []*graph.Edge
			for _, edge := range suspects {
				target := stored[edge.To]
				if target == nil {
					continue
				}
				if wrong, right := f.contradicts(edge, target, stored); wrong && right != nil {
					moves = append(moves, graph.EdgeReindex{Edge: right, OldTo: edge.To})
				} else if wrong {
					gone = append(gone, edge)
				}
			}
			removed += graph.RemoveEdgesExact(g, gone)
			if refused := graph.ApplyEdgeReindexes(g, moves); len(refused) > 0 {
				f.unchecked[file] = struct{}{}
				return nil
			}
			removed += len(moves)
			return nil
		})
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

// replaceFileBindings replaces the binding rows of the pass's loaded files.
func (p *Provider) replaceFileBindings(ctx context.Context, g graph.Store, repoPrefix, absRoot string, files []string, rows []graph.SemanticBindingType) error {
	if writer, ok := g.(graph.SemanticBindingTypeWriter); ok {
		var bindErr error
		if !semantic.AdmitApply(ctx, func() { bindErr = writer.ReplaceSemanticBindingTypesForFiles(repoPrefix, files, rows) }) {
			return semantic.ErrApplyWithdrawn
		}
		if bindErr != nil {
			return fmt.Errorf("persist semantic binding types for %d files: %w", len(files), bindErr)
		}
	}
	if _, persistent := g.(graph.SemanticBindingTypeStore); !persistent {
		p.replaceBindingIndex(absRoot, files, rows)
	}
	return nil
}

func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
