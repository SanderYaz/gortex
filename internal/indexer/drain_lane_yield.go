package indexer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
)

// A background checkout cycle holds the one build lane for its whole build,
// and gives it up to an edit-driven build by canceling its work context
// (armBackgroundLaneYield, armTreeMoveAbort). The durable drain of a whole
// index — the shadow's rows moved to disk in row/byte-capped chunks — never
// looked at that context: a background cycle bulk-indexing another repository
// kept the lane for the rest of its drain (live: an edit waited 114 s, the
// drain ran 454 s at ~9 s per 8,192-row chunk on a loaded host).
//
// Under an armed background yield the drain now writes each chunk in
// sub-batches of drainYieldRows rows and stops at the first sub-batch
// boundary after the context is canceled; the build then fails with the
// cancellation, publishes nothing, and the cycle reschedules through the
// yield (yieldedCycle). Any other drain (a foreground index, an edit's own
// build, a whole index outside the coordinator) writes the chunk as one
// batch and is never stopped here, except the initial claimed base. That base
// pauses in place for announced interactive work, without abandoning its claim
// or rescheduling the build, and writes larger slices that give way in the
// middle (initialDrainRows).

// drainYieldRows is the sub-batch a cooperative drain writes between checks of
// its context. For the initial claimed base it is the smallest slice, the only
// one that does not give way.
var drainYieldRows = 1024

// initialDrainRows is the largest slice of the initial claimed base. A
// transaction writes every page it touches once, so few large slices write far
// less than many small ones. A larger slice does not make an interactive write
// wait for it: the slice is rolled back when one asks for the writer, and
// written again in slices of half the size (at least drainYieldRows). A slice
// that was not interrupted doubles the next one again.
var initialDrainRows = 8192

// initialDrainPoll is how often a slice in flight looks for such a write.
const initialDrainPoll = time.Millisecond

var errInitialDrainYielded = errors.New("indexer: the drain slice gave way to a write")

// drainSubBatchHook, when set (tests), runs before every sub-batch write of a
// cooperative drain.
var drainSubBatchHook func()

// shadowEvictionBranchHook, when set (tests), observes which eviction a shadow
// drain chose before its first disk write: true for the SQLite
// shadow-replacement retirement, false for the generic current-generation
// eviction.
var shadowEvictionBranchHook func(retirement bool)

type initialDrainCooperationKey struct{}

// The physical drain is sequential; this state lasts across its node and edge
// chunks so a single pinned reader cannot impose another full wait per chunk.
type initialDrainCooperation struct {
	wanted         func() bool
	walWaitRefused bool
	rows           int // size of the next slice
}

// Only the initial claimed base pauses in place for announced checkout work.
// Its claim and bulk window stay owned throughout; this is not lane yielding.
func withInitialDrainCooperation(ctx context.Context, wanted func() bool) context.Context {
	return context.WithValue(ctx, initialDrainCooperationKey{}, &initialDrainCooperation{wanted: wanted, rows: initialDrainRows})
}

func initialDrainState(ctx context.Context) *initialDrainCooperation {
	if ctx == nil {
		return nil
	}
	initial, _ := ctx.Value(initialDrainCooperationKey{}).(*initialDrainCooperation)
	return initial
}

func initialDrainDemand(ctx context.Context) func() bool {
	if initial := initialDrainState(ctx); initial != nil {
		return initial.wanted
	}
	return nil
}

// A continuously announced ticket must not prevent initial publication. Each
// bounded stand-down is followed by one slice, even when demand remains.
const initialDrainStandDownMax = 500 * time.Millisecond

func awaitInitialDrainTurn(ctx context.Context, wanted func() bool) error {
	if wanted == nil || !wanted() {
		return ctx.Err()
	}
	bound := time.NewTimer(initialDrainStandDownMax)
	defer bound.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for wanted() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-bound.C:
			return ctx.Err()
		case <-poll.C:
		}
	}
	return ctx.Err()
}

func drainChecksCancellation(ctx context.Context) bool {
	return drainYieldable(ctx) || initialDrainDemand(ctx) != nil
}

// drainYieldable reports whether ctx is a background build's context armed
// to give the build lane up (it carries the build commit point).
func drainYieldable(ctx context.Context) bool {
	return ctx != nil && ctx.Value(buildCommitPointKey{}) != nil
}

// drainAddBatch writes one drain chunk to target. A lane-yieldable or initial
// claimed drain uses sub-batches and stops on context cancellation. The initial
// claimed drain also stands down, boundedly, for interactive demand before each
// slice, and rolls a large slice back when such demand appears during it. Both
// background drains also wait for WAL headroom between slices; ordinary and
// foreground drains keep their single-batch behavior.
//
// A WAL refusal stops a yieldable build before the next write. The initial
// claimed base may be an edit prerequisite; after one refused wait it drains
// the rest of the payload without waiting on the same pressure again.
func drainAddBatch(ctx context.Context, target graph.Store, nodes []*graph.Node, edges []*graph.Edge) error {
	initial := initialDrainState(ctx)
	if initial == nil && !drainYieldable(ctx) {
		return drainWrite(ctx, target, nodes, edges)
	}
	var wanted func() bool
	if initial != nil {
		wanted = initial.wanted
	}
	store, _ := target.(*store_sqlite.Store)
	step := drainYieldRows
	if step <= 0 {
		step = 1024
	}
	for len(nodes) > 0 || len(edges) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		// The preceding slice has committed and released the store's writer.
		if err := awaitInitialDrainTurn(ctx, wanted); err != nil {
			return err
		}
		if store != nil && (initial == nil || !initial.walWaitRefused) {
			if err := awaitWarmupWAL(store, ctx); err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return ctxErr
				}
				if initial == nil || !errors.Is(err, store_sqlite.ErrWarmupWALPressure) {
					return err
				}
				initial.walWaitRefused = true
			}
		}
		if drainSubBatchHook != nil {
			drainSubBatchHook()
		}
		// Demand that outlasted the stand-down gets the smallest slice, which
		// always lands: the drain goes on, however long the demand lasts.
		rows := step
		large := initial != nil && (wanted == nil || !wanted())
		if large {
			rows = max(initial.rows, step)
		}
		nodeRows := min(len(nodes), rows)
		edgeRows := 0
		if nodeRows == 0 {
			edgeRows = min(len(edges), rows)
		}
		write := drainWrite
		if nodeRows+edgeRows > step {
			write = initial.write
		}
		err := write(ctx, target, nodes[:nodeRows], edges[:edgeRows])
		if errors.Is(err, errInitialDrainYielded) {
			initial.rows = rows / 2
			continue
		}
		if err != nil {
			return err
		}
		if large {
			initial.rows = min(2*rows, initialDrainRows)
		}
		nodes, edges = nodes[nodeRows:], edges[edgeRows:]
	}
	return nil
}

// write is drainWrite for a slice that gives way: once an interactive write
// wants the writer, the slice's transaction is interrupted and rolled back, and
// errInitialDrainYielded says that nothing of it was written. ctx itself still
// stops a drain only between slices.
func (d *initialDrainCooperation) write(ctx context.Context, target graph.Store, nodes []*graph.Node, edges []*graph.Edge) error {
	checked, ok := target.(drainCheckedWriter)
	if !ok || d.wanted == nil {
		return drainWrite(ctx, target, nodes, edges)
	}
	slice, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		poll := time.NewTicker(initialDrainPoll)
		defer poll.Stop()
		for {
			select {
			case <-stop:
				return
			case <-poll.C:
				if d.wanted() {
					cancel(errInitialDrainYielded)
					return
				}
			}
		}
	}()
	err := checked.AddBatchCheckedContext(slice, nodes, edges)
	close(stop)
	<-stopped
	cause := context.Cause(slice)
	cancel(nil)
	if err != nil && errors.Is(cause, errInitialDrainYielded) {
		// A failure that has another reason shows again when the slice is
		// written again.
		return errInitialDrainYielded
	}
	return err
}

// drainCheckedWriter is the error-returning batch write a durable backend
// offers beside the void graph.Store AddBatch.
type drainCheckedWriter interface {
	AddBatchCheckedContext(ctx context.Context, nodes []*graph.Node, edges []*graph.Edge) error
}

// drainWrite writes one batch, through the checked path when target has one,
// so a storage failure (a full volume, an I/O error, a failed deferred-index
// seal) fails the drain as an error instead of panicking out of AddBatch. The
// write itself never observes ctx's cancellation: a drain stops between
// batches, never inside one.
func drainWrite(ctx context.Context, target graph.Store, nodes []*graph.Node, edges []*graph.Edge) error {
	if checked, ok := target.(drainCheckedWriter); ok {
		return checked.AddBatchCheckedContext(context.WithoutCancel(ctx), nodes, edges)
	}
	target.AddBatch(nodes, edges)
	return nil
}

// drainBatchError wraps a drainAddBatch error for the build's result: a
// cooperative stop keeps its established wording, and a refused write says the
// graph could not be persisted.
func drainBatchError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); errors.Is(err, store_sqlite.ErrWarmupWALPressure) || (ctxErr != nil && errors.Is(err, ctxErr)) {
		return fmt.Errorf("indexer: cooperative drain stopped: %w", err)
	}
	return fmt.Errorf("indexer: persist bulk graph batch: %w", err)
}

// retryBulkFlushAfterPanic retries a FlushBulk that panicked, once, while that
// panic is unwinding. The retry recovers its own panic and only logs what it
// hit, so the original panic is the one that reaches the caller. Under an
// outer coordinated or generation window FlushBulk is a no-op, so this is too.
func retryBulkFlushAfterPanic(bl graph.BulkLoader, logger *zap.Logger, repo string) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("indexer: bulk flush retry after panic panicked",
				zap.String("repo", repo), zap.Any("panic", r))
		}
	}()
	if err := bl.FlushBulk(); err != nil {
		logger.Error("indexer: bulk flush retry after panic failed",
			zap.String("repo", repo), zap.Error(err))
	}
}

// flushStreamingChunk drains one streaming chunk through a bulk window. A panic
// closes the window before it goes on: left open, the store would keep a writer
// at synchronous=OFF and refuse every background checkpoint of its log.
func (idx *Indexer) flushStreamingChunk(bl graph.BulkLoader, chunk *graph.Graph, disk graph.Store) error {
	const (
		persistRows  = 8192
		persistBytes = 16 << 20
	)
	closed := false
	defer func() {
		if !closed {
			retryBulkFlushAfterPanic(bl, idx.logger, idx.RepoPrefix())
		}
	}()
	bl.BeginBulkLoad()
	for nodes := range chunk.DrainNodeBatches(persistRows, persistBytes) {
		disk.AddBatch(nodes, nil)
	}
	for edges := range chunk.DrainEdgeBatches(persistRows, persistBytes) {
		disk.AddBatch(nil, edges)
	}
	err := bl.FlushBulk()
	closed = true
	return err
}
