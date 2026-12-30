package indexer

import (
	"context"
	"fmt"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
)

// evictRepoCurrentGeneration is the replacement path. An older backend that
// does not expose generations has only one logical generation, so its ordinary
// Store eviction is the compatible fallback. The links other repositories keep
// into this one are parked first. SQLite keeps the results of `gortex enrich`;
// dropOrphanedEnrichLinks removes those of symbols that do not come back.
func evictRepoCurrentGeneration(target graph.Store, repoPrefix string) (nodesRemoved, edgesRemoved int, err error) {
	if err := restubTrackedNpmRepoIncoming(target, repoPrefix); err != nil {
		return 0, 0, err
	}
	if _, err := parkRepoIncoming(target, repoPrefix); err != nil {
		return 0, 0, err
	}
	if store, ok := target.(*store_sqlite.Store); ok && store.SupportsShadowReplacementRetirement() {
		return store.EvictRepoForReindex(repoPrefix)
	}
	if scoped, ok := target.(graph.CurrentGenerationRepoEvicter); ok {
		nodesRemoved, edgesRemoved = scoped.EvictRepoCurrentGeneration(repoPrefix)
	} else {
		nodesRemoved, edgesRemoved = target.EvictRepo(repoPrefix)
	}
	return nodesRemoved, edgesRemoved, nil
}

// evictReplacedRepo removes the rows a whole-repository replacement is about to
// write again. SQLite removes them in bounded pages, so that a large repository
// does not end up in one transaction.
func evictReplacedRepo(ctx context.Context, target graph.Store, repoPrefix string) (nodesRemoved, edgesRemoved int, err error) {
	store, ok := target.(*store_sqlite.Store)
	if !ok || !store.SupportsShadowReplacementRetirement() {
		return evictRepoCurrentGeneration(target, repoPrefix)
	}
	if err := restubTrackedNpmRepoIncoming(target, repoPrefix); err != nil {
		return 0, 0, err
	}
	if _, err := parkRepoIncoming(target, repoPrefix); err != nil {
		return 0, 0, fmt.Errorf("indexer: park references from other repositories: %w", err)
	}
	nodesRemoved, edgesRemoved, err = store.EvictRepoForShadowReplacement(ctx, repoPrefix)
	if err != nil {
		return nodesRemoved, edgesRemoved, fmt.Errorf("indexer: remove replaced rows: %w", err)
	}
	return nodesRemoved, edgesRemoved, nil
}

// dropOrphanedEnrichLinks removes the enrichment links evictReplacedRepo kept
// whose symbol the replacement did not write again. A first index replaced
// nothing.
func (idx *Indexer) dropOrphanedEnrichLinks(ctx context.Context, target graph.Store) error {
	store, ok := target.(*store_sqlite.Store)
	if !ok || !store.SupportsShadowReplacementRetirement() {
		return nil
	}
	if row, ok := graph.FindRepoWork(store.RepoWork(idx.repoPrefix), graph.RepoWorkRetrack); ok && row.Phase == graph.RetrackPhaseFirstIndex {
		return nil
	}
	if _, err := store.DropOrphanedEnrichLinks(ctx, idx.repoPrefix); err != nil {
		return fmt.Errorf("indexer: remove enrichment links of removed symbols: %w", err)
	}
	return nil
}

// evictRepoAllGenerations is reserved for authoritative repository removal.
// It fails closed unless the backend declares the destructive capability: the
// ordinary Store eviction is generation-scoped and must never masquerade as a
// complete purge through a capability-hiding wrapper.
func evictRepoAllGenerations(target graph.Store, repoPrefix string) (nodesRemoved, edgesRemoved int, err error) {
	if repoPrefix == "" {
		return 0, 0, fmt.Errorf("all-generation repository eviction refuses an empty repo prefix")
	}
	if checked, ok := target.(graph.CheckedAllGenerationsRepoEvicter); ok {
		return checked.EvictRepoAllGenerationsChecked(repoPrefix)
	}
	destructive, ok := target.(graph.AllGenerationsRepoEvicter)
	if !ok {
		return 0, 0, fmt.Errorf("store %T does not expose all-generation repository eviction", target)
	}
	nodesRemoved, edgesRemoved = destructive.EvictRepoAllGenerations(repoPrefix)
	return nodesRemoved, edgesRemoved, nil
}
