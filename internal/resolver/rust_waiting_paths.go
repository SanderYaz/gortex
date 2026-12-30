package resolver

import (
	"path"
	"strings"

	"github.com/zzet/gortex/internal/graph"
)

// ResolveRustPathsThrough decides again the open Rust references whose written path can
// lead through one of the added files, or that names one of declared, which files that
// were there declare newly. Such a reference waits under the whole path
// (`crate::shapes::Circle`), so a pass over the names of a file does not find it. The path
// can also end in a file that was there all the time, below a `mod` line of an added one.
//
// The derives of a trait that comes with the save are decided again too.
//
// A `mod` line that is new in a file that was there does not count as added.
//
// One call serves a whole batch: it reads the texts of the open targets once.
func (r *Resolver) ResolveRustPathsThrough(added, declared []string, repoPrefix string) *ResolveStats {
	var waiting, variants []string
	names := r.rustNamesThrough(added, repoPrefix)
	for _, name := range declared {
		if _, known := names[name]; !known {
			names[name] = false // the pass over the file has looked it up without a path
		}
	}
	if len(names) > 0 {
		for _, target := range graph.UnresolvedTargets(r.graph, repoPrefix) {
			if variant, meant := rustPathMeans(graph.UnresolvedName(target), names); !meant {
				continue
			} else if variant {
				variants = append(variants, target)
			} else {
				waiting = append(waiting, target)
			}
		}
	}
	open := r.rustRowsAt(append(waiting, variants...), repoPrefix)
	var paths []string
	for _, target := range waiting {
		if len(open[target]) > 0 {
			paths = append(paths, graph.UnresolvedName(target))
		}
	}
	stats := r.ResolveIncomingForNames(paths, []string{repoPrefix})
	var refs []*graph.Edge
	for _, target := range variants {
		refs = append(refs, open[target]...)
	}
	if stats.WriteRefused {
		return stats
	}
	r.linkRustDerives(r.rustTraitsAdded(added, declared, repoPrefix), stats)
	if len(refs) == 0 || stats.WriteRefused {
		return stats
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var mounts rustMountFiles
	stats.Resolved += resolveRustVariantReferences(newRustVariantReads(r.graph, refs), &frameworkPassCandidates{refs: refs}, &mounts)
	for _, e := range refs {
		if !graph.IsUnresolvedTarget(e.To) {
			stats.noteBound(e)
			if stats.ReboundFiles == nil {
				stats.ReboundFiles = make(map[string]struct{})
			}
			stats.ReboundFiles[e.FilePath] = struct{}{}
		}
	}
	return stats
}

// rustRowsAt returns the references in the Rust files of one repository that wait at targets.
func (r *Resolver) rustRowsAt(targets []string, repoPrefix string) map[string][]*graph.Edge {
	if len(targets) == 0 {
		return nil
	}
	rows := r.graph.GetInEdgesByNodeIDs(targets)
	for target, edges := range rows {
		var own []*graph.Edge
		for _, e := range edges {
			if e != nil && strings.HasSuffix(e.FilePath, ".rs") && (repoPrefix == "" || strings.HasPrefix(e.FilePath, repoPrefix+"/")) {
				own = append(own, e)
			}
		}
		rows[target] = own
	}
	return rows
}

// rustNamesThrough returns the names that the added files declare or re-export under
// another name, and those of the files that their `mod` lines lead to. The value is true
// for a name of the second kind: nothing has looked that one up yet, with or without a path.
func (r *Resolver) rustNamesThrough(added []string, repoPrefix string) map[string]bool {
	names := make(map[string]bool)
	var shared rustCargoProviders
	l := rustValueLookup{get: r.graph.GetNode, nodes: r.graph.GetFileNodes, out: r.graph.GetOutEdges, shared: &shared, repo: repoPrefix}
	seen := make(map[string]bool, len(added))
	for _, file := range added {
		seen[file] = true
	}
	for files, below := added, false; len(files) > 0; below = true {
		var next []string
		for _, file := range files {
			base := path.Base(file)
			for _, n := range r.graph.GetFileNodes(file) {
				switch {
				case n == nil || n.Name == "" || n.Language != "rust" || n.Meta["rust_block_local"] == true || n.Meta["synthetic"] == true:
				case n.Kind == graph.KindPackage:
					if n.Meta["declaration_only"] != true {
						continue
					}
					if to := l.moduleFile(n, base == "lib.rs" || base == "main.rs"); to != "" && !seen[to] {
						seen[to] = true
						next = append(next, to)
					}
				case n.Kind == graph.KindType, n.Kind == graph.KindInterface, n.Kind == graph.KindFunction,
					n.Kind == graph.KindConstant, n.Kind == graph.KindVariable && n.Meta["decl"] == "static":
					names[n.Name] = names[n.Name] || below
				}
			}
			for _, uses := range shared.usesOf(l.out, file) {
				for _, use := range uses {
					if use.reexport && use.name != "" && use.name != rustUseBindingName(use.source) {
						names[use.name] = names[use.name] || below
					}
				}
			}
		}
		files = next
	}
	return names
}

// rustPathMeans reports whether a part of the path that an open target spells is one of
// names, and whether the target is a variant or a struct, which the Rust pass links.
func rustPathMeans(name string, names map[string]bool) (variant, meant bool) {
	for _, prefix := range []string{rustVariantPrefix, rustVariantEnumPrefix, rustStructPrefix} {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			name, variant = rest, true
			break
		}
	}
	first, _, qualified := strings.Cut(strings.TrimPrefix(name, "::"), "::")
	if rustStandardCrate(first) || first == "fnvalue" || first == "import" {
		return variant, false
	}
	for part := range strings.SplitSeq(name, "::") {
		part, _, _ = strings.Cut(part, ".")
		if below, ok := names[part]; ok && (qualified || variant || below) {
			return variant, true
		}
	}
	return variant, false
}

// rustVariantReads keeps the nodes and edges that the variants of many files ask for one by
// one. The pass reads the same few modules and enums again and again.
type rustVariantReads struct {
	graph.Store
	nodes map[string]*graph.Node
	files map[string][]*graph.Node
	out   map[string][]*graph.Edge
	named map[[2]string][]*graph.Node
}

func newRustVariantReads(g graph.Store, refs []*graph.Edge) *rustVariantReads {
	ids := make(map[string]struct{}, 2*len(refs))
	for _, e := range refs {
		ids[e.From], ids[e.FilePath] = struct{}{}, struct{}{}
	}
	return &rustVariantReads{
		Store: g, nodes: g.GetNodesByIDs(sortedKeys(ids)), files: map[string][]*graph.Node{},
		out: map[string][]*graph.Edge{}, named: map[[2]string][]*graph.Node{},
	}
}

func (s *rustVariantReads) GetNode(id string) *graph.Node {
	return readOnce(s.nodes, id, func() *graph.Node { return s.Store.GetNode(id) })
}

func (s *rustVariantReads) GetFileNodes(file string) []*graph.Node {
	return readOnce(s.files, file, func() []*graph.Node { return s.Store.GetFileNodes(file) })
}

func (s *rustVariantReads) GetOutEdges(id string) []*graph.Edge {
	return readOnce(s.out, id, func() []*graph.Edge { return s.Store.GetOutEdges(id) })
}

func (s *rustVariantReads) FindNodesByNameInRepo(name, repo string) []*graph.Node {
	return readOnce(s.named, [2]string{name, repo}, func() []*graph.Node { return s.Store.FindNodesByNameInRepo(name, repo) })
}

// FindEdgesByIdentities implements graph.EdgeIdentityBatchFinder with what the store has for it.
func (s *rustVariantReads) FindEdgesByIdentities(ids []graph.EdgeIdentity) map[graph.EdgeIdentity]*graph.Edge {
	return findFrameworkEdgesByIdentities(s.Store, ids)
}

func readOnce[K comparable, V any](have map[K]V, key K, read func() V) V {
	value, ok := have[key]
	if !ok {
		value = read()
		have[key] = value
	}
	return value
}
