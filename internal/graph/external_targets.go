package graph

// ExternalTargetReader lists the `external::` targets that a store has a text for. That is
// one range of an index. The list can hold targets that no edge has any more, or that only
// another generation of the store has: the caller reads their edges and sees.
type ExternalTargetReader interface {
	ExternalTargetTexts() []string
}

// ExternalImportTargets returns at least every `external::` target of an import or a
// re-export in g.
func ExternalImportTargets(g Store) []string {
	var bottom Reader = g
	if dw, ok := g.(*DeltaWriter); ok {
		// The layers of a checkout share the texts of the store below them.
		bottom = dw.stack().base
	}
	if r, ok := bottom.(ExternalTargetReader); ok {
		return r.ExternalTargetTexts()
	}
	return g.DistinctExternalTargets([]EdgeKind{EdgeImports, EdgeReExports}, "")
}

// UnresolvedTargetReader lists the `unresolved::` targets that a store has a text for,
// with or without a repository in front. What ExternalTargetReader says of its list
// holds for this one too.
type UnresolvedTargetReader interface {
	UnresolvedTargetTexts(repoPrefix string) []string
}

// UnresolvedTargets returns at least every open target of a reference of one repository.
func UnresolvedTargets(g Store, repoPrefix string) []string {
	var bottom Reader = g
	if dw, ok := g.(*DeltaWriter); ok {
		bottom = dw.stack().base
	}
	if r, ok := bottom.(UnresolvedTargetReader); ok {
		return r.UnresolvedTargetTexts(repoPrefix)
	}
	seen := make(map[string]struct{})
	var targets []string
	for e := range g.EdgesWithUnresolvedTarget() {
		if _, have := seen[e.To]; !have {
			seen[e.To] = struct{}{}
			targets = append(targets, e.To)
		}
	}
	return targets
}
