package resolver

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// SetAddedRepos names the repositories that a full index has written since the
// last complete pass over the workspace. ResolveAll links the Go imports between
// them and the other repositories.
func (cr *CrossRepoResolver) SetAddedRepos(repos []string) {
	cr.addedRepos = repos
}

// linkAddedGoImports links Go imports that a repository got while the imported
// one was not there, or not visible: each repository is resolved alone first, and
// then an import of another one is linked to external::<path> or to the
// requirement in its go.mod. No other pass looks at such a link again.
//
// Only the module path of a go.mod decides (goForeignImport.file). The pass reads
// the imports of the added repositories, and of the others only those that name a
// package of an added one.
func (cr *CrossRepoResolver) linkAddedGoImports(ctx context.Context, stats *CrossRepoStats) error {
	if len(cr.addedRepos) == 0 || len(cr.goModuleRepos) == 0 || len(cr.knownRepoPrefixes()) < 2 {
		return nil
	}
	var statements []graph.EdgeSite // where the added repositories import a tracked module
	for _, repo := range cr.addedRepos {
		if len(cr.goModuleRepos) == 1 && cr.goModuleRepos[repo] || len(graph.ReadRepoFilePaths(cr.graph, repo, "", []string{"go"}, nil)) == 0 {
			continue
		}
		for _, n := range graph.ReadRepoNodesByKindsWithMetaKey(cr.graph, repo, "", []graph.NodeKind{graph.KindImport}, "path") {
			if imported, _ := n.Meta["path"].(string); n.Language == "go" && cr.importsOtherModule(repo, imported) {
				statements = append(statements, graph.EdgeSite{From: n.FilePath, Line: n.StartLine, Kind: graph.EdgeImports})
			}
		}
	}
	slices.SortFunc(statements, func(a, b graph.EdgeSite) int {
		return cmp.Or(strings.Compare(a.From, b.From), a.Line-b.Line)
	})
	statements = slices.Compact(statements) // one line can hold several imports
	for page := range slices.Chunk(statements, externalCallMutationChunk) {
		if err := ctx.Err(); err != nil {
			return err
		}
		found := cr.graph.GetEdgeCandidates(nil, page)
		var links []*graph.Edge
		for _, site := range page {
			links = append(links, found.Site(site.From, site.Line, site.Kind)...)
		}
		if err := cr.linkGoImports(links, stats); err != nil {
			return err
		}
	}
	for page := range slices.Chunk(cr.addedGoPackageTargets(), externalCallMutationChunk) {
		if err := ctx.Err(); err != nil {
			return err
		}
		var links []*graph.Edge
		for _, incoming := range cr.graph.GetInEdgesByNodeIDs(page) {
			for _, e := range incoming {
				if links = append(links, e); len(links) == externalCallMutationChunk {
					if err := cr.linkGoImports(links, stats); err != nil {
						return err
					}
					links = links[:0]
				}
			}
		}
		if err := cr.linkGoImports(links, stats); err != nil {
			return err
		}
	}
	return nil
}

// importsOtherModule reports whether another repository than repo declares the
// module of the import path.
func (cr *CrossRepoResolver) importsOtherModule(repo, imported string) bool {
	return slices.ContainsFunc(cr.goModulePaths[cr.goModulePaths.longest(imported)], func(folder string) bool {
		return folder != repo && !strings.HasPrefix(folder, repo+"/")
	})
}

// addedGoPackageTargets returns what an import of a package of the added
// repositories is linked to while its repository is not tracked.
func (cr *CrossRepoResolver) addedGoPackageTargets() []string {
	cr.buildDirIndexes()
	targets := make(map[string]struct{})
	for dir, files := range cr.dirIndex {
		repo := files[0].RepoPrefix
		if !slices.Contains(cr.addedRepos, repo) || !slices.ContainsFunc(files, func(f graph.FileNodeIdentity) bool { return goImportableFile(f.FilePath) }) {
			continue
		}
		folder, module := goModuleOf(cr.goModules, repo, dir)
		if module == "" {
			continue
		}
		imported := module + strings.TrimPrefix(dir, folder)
		targets["external::"+imported] = struct{}{}
		for required := imported; required != ""; {
			targets["dep::"+required] = struct{}{}
			slash := strings.LastIndexByte(required, '/')
			required = required[:max(slash, 0)]
		}
	}
	return slices.Sorted(maps.Keys(targets))
}

// linkGoImports links those of the Go imports to the imported package that lead
// out of the workspace although a tracked module has the package.
func (cr *CrossRepoResolver) linkGoImports(links []*graph.Edge, stats *CrossRepoStats) error {
	links = slices.DeleteFunc(links, func(e *graph.Edge) bool {
		return e == nil || e.Kind != graph.EdgeImports || !strings.HasSuffix(e.FilePath, ".go") ||
			!strings.HasPrefix(e.To, "external::") && !strings.HasPrefix(e.To, "dep::")
	})
	if len(links) == 0 {
		return nil
	}
	cr.buildDirIndexes()
	var importers []string
	for _, e := range links {
		importers = append(importers, e.From)
	}
	nodes, paths := cr.graph.GetNodesByIDs(importers), GoImportPaths(cr.graph, links)
	var batch []graph.EdgeReindex
	repos := make([]string, 0, len(links))
	for _, e := range links {
		importer, imported := nodes[e.From], paths[graph.EdgeIdentityFor(e)]
		if importer == nil || imported == "" {
			continue
		}
		goImport := newGoForeignImport(imported, importer.RepoPrefix, cr.goModules, cr.goModulePaths, cr.goModuleReplacements)
		file, ok := goImport.file(cr.dirIndex, candidateWorkspaceID(importer), cr.crossWorkspaceLookup)
		if !ok || file.RepoPrefix == importer.RepoPrefix {
			continue
		}
		linked := *e
		linked.Meta = maps.Clone(e.Meta)
		linked.To, linked.CrossRepo = file.ID, true
		batch = append(batch, graph.EdgeReindex{Edge: &linked, OldTo: e.To, RefreshIdentity: true, OldFilePath: e.FilePath, OldLine: e.Line})
		repos = append(repos, file.RepoPrefix)
	}
	if len(batch) == 0 {
		return nil
	}
	if !cr.applyReindexEdges(batch) {
		stats.WriteRefused = true
		return fmt.Errorf("%w: Go imports of added repositories", ErrReindexWriteRefused)
	}
	stats.mutated = true
	stats.Resolved += len(batch)
	stats.CrossRepoEdges += len(batch)
	for _, repo := range repos {
		stats.ByRepo[repo]++
	}
	return nil
}

// GoImportPaths returns the path that each of the Go imports is written with. The
// target of an import does not always tell it: a requirement of the go.mod names
// the module, and a linked import names a file. The import statement does.
func GoImportPaths(g graph.Store, imports []*graph.Edge) map[graph.EdgeIdentity]string {
	sites := make([]graph.EdgeSite, 0, len(imports))
	for _, e := range imports {
		sites = append(sites, graph.EdgeSite{From: e.From, Line: e.Line, Kind: graph.EdgeContains})
	}
	statements := g.GetEdgeCandidates(nil, sites)
	paths := make(map[graph.EdgeIdentity]string, len(imports))
	for _, e := range imports {
		var written []string
		for _, statement := range statements.Site(e.From, e.Line, graph.EdgeContains) {
			imported, ok := strings.CutPrefix(statement.To, e.From+"::import::")
			if !ok {
				continue
			}
			if outside, is := strings.CutPrefix(e.To, "external::"); is && outside != imported {
				continue
			}
			if required, is := strings.CutPrefix(e.To, "dep::"); is && imported != required && !strings.HasPrefix(imported, required+"/") {
				continue
			}
			written = append(written, imported)
		}
		if len(written) == 1 { // otherwise the line has several imports that fit
			paths[graph.EdgeIdentityFor(e)] = written[0]
		}
	}
	return paths
}
