package indexer

import (
	"context"
	"sync"
	"sync/atomic"

	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/reach"
)

// workspaceLinks tracks the repositories a full index finished without the
// workspace-wide reference pass. That pass binds the references between
// repositories, and the ones inside a repository that only its stricter rules
// decide, so a full index is complete once it has run.
//
// The full index does not run it itself: it holds the repository's lane, the
// batch gate and the reachability writer, and every save in every repository
// would wait for the pass. finishWorkspaceLinks runs it after these are
// released. The pass then holds only the resolve mutex, and gives that up
// between chunks.
type workspaceLinks struct {
	run sync.Mutex // one pass at a time

	mu     sync.Mutex
	owed   map[string]struct{}
	closed bool
	cancel context.CancelFunc // stops the pass that is running
}

type workspaceLinkHoldKey struct{}

// workspaceLinkHold leaves the pass of every full index under one context to
// the end of the hold.
type workspaceLinkHold struct {
	owner  *MultiIndexer
	active atomic.Bool
}

// holdWorkspaceLinks makes the full indexes under the returned context share one
// workspace-wide pass, which release runs. A hold inside another one leaves the
// pass to the outer one.
func (mi *MultiIndexer) holdWorkspaceLinks(ctx context.Context) (held context.Context, release func()) {
	if mi.workspaceLinksHeld(ctx) {
		return ctx, func() {}
	}
	hold := &workspaceLinkHold{owner: mi}
	hold.active.Store(true)
	return context.WithValue(ctx, workspaceLinkHoldKey{}, hold), sync.OnceFunc(func() {
		hold.active.Store(false)
		mi.linkWorkspace()
	})
}

func (mi *MultiIndexer) workspaceLinksHeld(ctx context.Context) bool {
	hold, _ := ctx.Value(workspaceLinkHoldKey{}).(*workspaceLinkHold)
	return hold != nil && hold.owner == mi && hold.active.Load()
}

// oweWorkspaceLinks leaves the pass that the full index of idx still needs to
// finishWorkspaceLinks. The caller holds the repository's lane, and the index has
// recorded the pass with its result (deferredPassesForPublish).
func (mi *MultiIndexer) oweWorkspaceLinks(idx *Indexer) {
	if !idx.owesWorkspaceLinks {
		return // a batch runs the pass itself, or the index was not a full one
	}
	idx.owesWorkspaceLinks = false
	mi.links.mu.Lock()
	defer mi.links.mu.Unlock()
	if mi.links.owed == nil {
		mi.links.owed = make(map[string]struct{})
	}
	mi.links.owed[idx.repoPrefix] = struct{}{}
}

// finishWorkspaceLinks runs the owed pass for a caller that holds no lane and no
// gate, or leaves it to the hold ctx carries.
func (mi *MultiIndexer) finishWorkspaceLinks(ctx context.Context) {
	if !mi.workspaceLinksHeld(ctx) {
		mi.linkWorkspace()
	}
}

// linkWorkspace runs the pass once for everything that is owed. A caller that
// waited for a running pass finds nothing left when the next one, which started
// after its index, already covered it.
//
// The pass belongs to the graph and not to the request that caused it, so only
// Close stops it. The durable record of a pass that did not complete stays, and
// the next start then resolves the workspace.
func (mi *MultiIndexer) linkWorkspace() {
	l := &mi.links
	l.run.Lock()
	defer l.run.Unlock()

	l.mu.Lock()
	owed := l.owed
	if len(owed) == 0 || l.closed {
		l.mu.Unlock()
		return
	}
	l.owed = nil
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	l.mu.Unlock()
	defer cancel()

	recorded := mi.deferredPassOwners(owed, graph.DeferredPassResolve)
	cr := mi.newCrossRepoResolver()
	if cr != nil {
		cr.KeepWaitingGoCalls()
	}
	err := mi.runCrossRepoResolver(ctx, cr, false)
	// The records of what a symbol reaches were built from the links before.
	reach.BeginTopologyMutation(mi.graph)(true)
	if err != nil {
		mi.logger.Warn("indexer: links between repositories are incomplete", zap.Error(err))
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.owed == nil {
			l.owed = owed
			return
		}
		for prefix := range owed {
			l.owed[prefix] = struct{}{}
		}
		return
	}
	mi.clearDeferredPassFor(recorded, graph.DeferredPassResolve)
}

// close stops a running pass and waits for it. Later passes do not start.
func (l *workspaceLinks) close() {
	l.mu.Lock()
	l.closed = true
	if l.cancel != nil {
		l.cancel()
	}
	l.mu.Unlock()
	l.run.Lock()
	defer l.run.Unlock()
}
