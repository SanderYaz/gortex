package resolver

import (
	"maps"
	"slices"
	"strings"

	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/graph"
)

// A derive names a trait by the name of its attribute. While the repository has no trait
// of the name, the link ends at the node that all attributes of the name share, as those
// of `Debug` or `Clone` do for good. No later save of the trait would look at it there, so
// the save that brings the trait does.

// rustTraitsAdded returns the traits that the added files declare, and those of the names
// that files which were there declare newly.
func (r *Resolver) rustTraitsAdded(added, declared []string, repoPrefix string) (traits []*graph.Node) {
	add := func(nodes []*graph.Node) {
		for _, n := range nodes {
			if n != nil && n.Kind == graph.KindInterface && n.Language == "rust" && n.Meta["rust_block_local"] != true {
				traits = append(traits, n)
			}
		}
	}
	for _, file := range added {
		add(r.graph.GetFileNodes(file))
	}
	if len(declared) > 0 {
		named, err := rustDeclarations(r.graph, repoPrefix, declared)
		if err != nil {
			r.logger.Warn("resolver: declarations of new Rust names not read", zap.Error(err))
		}
		add(named)
	}
	return traits
}

// linkRustDerives links the derives that ended at the attribute to the trait of the name, in
// the files that see it: they declare it, or a `use` of theirs leads to it. A trait
// that the repository calls `Debug` leaves the derives of the other files where they are.
// An attribute can have very many uses, so each page is read and written on its own.
func (r *Resolver) linkRustDerives(traits []*graph.Node, stats *ResolveStats) {
	pager, paged := r.graph.(graph.InEdgePageReader)
	seen := make(map[string]bool, len(traits))
	for _, trait := range traits {
		attribute := "annotation::rust::" + trait.Name
		if trait.RepoPrefix != "" {
			attribute = trait.RepoPrefix + "/" + attribute
		}
		if seen[attribute] {
			continue
		}
		seen[attribute] = true
		lookup := r.newRustDeriveLookup(trait.RepoPrefix)
		after := graph.InEdgeCursor{Kind: graph.EdgeImplements}
		for more := true; more && !stats.WriteRefused; {
			r.mu.Lock()
			var edges []*graph.Edge
			if paged {
				var err error
				if edges, after, more, err = pager.InEdgesPage(attribute, after, graph.MaxIncomingSourceCandidateRows); err != nil {
					r.logger.Warn("resolver: derives of a new trait not read", zap.String("trait", trait.ID), zap.Error(err))
					more = false
				}
				more = more && after.Kind == graph.EdgeImplements
			} else {
				edges, more = graph.InEdgesByNodeIDsOfKinds(r.graph, []string{attribute}, []graph.EdgeKind{graph.EdgeImplements})[attribute], false
			}
			r.linkRustDerivePageLocked(edges, trait.Name, lookup, stats)
			r.mu.Unlock()
		}
	}
}

func (r *Resolver) linkRustDerivePageLocked(edges []*graph.Edge, name string, lookup *rustDeriveLookup, stats *ResolveStats) {
	edges = slices.DeleteFunc(slices.Clone(edges), func(e *graph.Edge) bool {
		return e == nil || e.Kind != graph.EdgeImplements || e.Meta["via"] != "derive"
	})
	lookup.read(edges)
	var moves []graph.EdgeReindex
	for _, e := range edges {
		trait := lookup.trait(e, name)
		if trait == nil {
			continue
		}
		moves = append(moves, graph.EdgeReindex{Edge: e, OldTo: e.To, OldKind: e.Kind})
		e.To = trait.ID
		stats.Resolved++
		stats.noteBound(e)
		if stats.ReboundFiles == nil {
			stats.ReboundFiles = make(map[string]struct{})
		}
		stats.ReboundFiles[e.FilePath] = struct{}{}
	}
	r.applyIncrementalReindexesLocked(moves, nil, stats)
}

// rustDeriveLookup finds the traits that names mean in the modules of many files.
type rustDeriveLookup struct {
	rustValueLookup
	r       *Resolver
	from    map[string]*graph.Node
	imports map[string][]*graph.Edge
	answers map[[3]string]*graph.Node // by file, inline module and name
}

func (r *Resolver) newRustDeriveLookup(repo string) *rustDeriveLookup {
	d := &rustDeriveLookup{r: r, imports: make(map[string][]*graph.Edge), answers: make(map[[3]string]*graph.Node)}
	var shared rustCargoProviders
	d.rustValueLookup = rustValueLookup{
		get: r.graph.GetNode, nodes: r.graph.GetFileNodes, shared: &shared, repo: repo, kind: graph.EdgeReferences, typeRef: true,
		out: func(file string) []*graph.Edge {
			return readOnce(d.imports, file, func() []*graph.Edge { return r.graph.GetOutEdges(file) })
		},
	}
	d.library = func(file, name string) string {
		entry, _ := shared.lookup(d.get, repo, file, name)
		return entry
	}
	return d
}

// read reads what the lookups for these derives need of their own files.
func (d *rustDeriveLookup) read(derives []*graph.Edge) {
	ids, files := make(map[string]struct{}), make(map[string]struct{})
	for _, e := range derives {
		ids[e.From] = struct{}{}
		if _, known := d.imports[e.FilePath]; !known {
			files[e.FilePath] = struct{}{}
		}
	}
	if len(ids) == 0 {
		return
	}
	d.from = d.r.graph.GetNodesByIDs(slices.Collect(maps.Keys(ids)))
	uses := graph.OutEdgesByNodeIDsOfKinds(d.r.graph, sortedKeys(files), []graph.EdgeKind{graph.EdgeImports})
	for file := range files {
		d.imports[file] = uses[file]
	}
}

// trait returns the trait that name means where the type with the derive is declared.
func (d *rustDeriveLookup) trait(derive *graph.Edge, name string) *graph.Node {
	typ := d.from[derive.From]
	if typ == nil {
		return nil
	}
	scope, _ := typ.Meta["scope_mod"].(string)
	return readOnce(d.answers, [3]string{typ.FilePath, scope, name}, func() *graph.Node {
		d.ambiguous, d.followed, d.private = false, nil, true
		n := d.lookup(typ.FilePath, scope, name, false)
		if d.ambiguous || n == nil || n.Kind != graph.KindInterface {
			return nil
		}
		return n
	})
}

// giveRustTypeUseOrigin gives the use of a Rust type that has just found its declaration
// the origin of the extractor, if a save has cleared that. The source spells the type
// there, so it is no guess from a name, and the guard against those must not open it.
func giveRustTypeUseOrigin(e *graph.Edge) {
	if e.Origin != "" || !strings.HasSuffix(e.FilePath, ".rs") {
		return
	}
	switch {
	case e.Kind == graph.EdgeReferences && e.Meta["ref_context"] != nil:
		e.Origin = graph.OriginASTResolved
	case e.Kind == graph.EdgeImplements && e.Meta["via"] == "derive":
		e.Origin = graph.OriginASTInferred
	}
}
