//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
	"github.com/zzet/gortex/internal/parser/languages"
	"github.com/zzet/gortex/internal/reach"
	"github.com/zzet/gortex/internal/search"
)

// workspaceLinksFixture holds three repositories. The call in shop gets its link only
// from the workspace-wide pass: its file imports nothing from the folder of the method.
type workspaceLinksFixture struct {
	store *store_sqlite.Store
	mi    *MultiIndexer
	logs  *observer.ObservedLogs
	repos map[string]config.RepoEntry
}

func newWorkspaceLinksFixture(t *testing.T) *workspaceLinksFixture {
	t.Helper()
	f := &workspaceLinksFixture{store: openTestSqlite(t), repos: map[string]config.RepoEntry{}}
	for repo, files := range map[string]map[string]string{
		"shop": {
			"store/cart.py": "class Cart:\n    def refresh(self):\n        pass\n",
			"web/use.py":    "def use(thing):\n    thing.refresh()\n",
		},
		"app": {
			"go.mod":  "module example.org/app\n\ngo 1.22\n",
			"main.go": "package app\n\nimport \"example.org/lib\"\n\nfunc Run(s *lib.Server) { s.Start() }\n",
		},
		"lib": {
			"go.mod": "module example.org/lib\n\ngo 1.22\n",
			"lib.go": "package lib\n\ntype Server struct{}\n\nfunc (s *Server) Start() {}\n",
		},
	} {
		root := filepath.Join(t.TempDir(), repo)
		for name, text := range files {
			writeFileMk(t, filepath.Join(root, name), text)
		}
		f.repos[repo] = config.RepoEntry{Path: root, Name: repo, Workspace: "one"}
	}
	f.open(t)
	return f
}

// open starts a MultiIndexer over the store, as a start of the daemon does.
func (f *workspaceLinksFixture) open(t *testing.T) {
	t.Helper()
	registry := newTestRegistry()
	registry.Register(languages.NewPythonExtractor())
	core, logs := observer.New(zap.InfoLevel)
	f.logs = logs
	f.mi = NewMultiIndexer(f.store, registry, search.NewNull(), newTestConfigManager(t), zap.New(core))
	mi := f.mi
	t.Cleanup(func() { require.NoError(t, mi.Close(context.Background())) })
}

func (f *workspaceLinksFixture) track(t *testing.T, ctx context.Context, repos ...string) {
	t.Helper()
	for _, repo := range repos {
		_, err := f.mi.TrackRepoCtx(ctx, f.repos[repo])
		require.NoError(t, err)
	}
}

func (f *workspaceLinksFixture) passes() int {
	return f.logs.FilterMessage("cross-repo resolve: pass start").Len()
}

func (f *workspaceLinksFixture) target(t *testing.T, caller string) string {
	t.Helper()
	var targets []string
	for _, e := range f.store.GetOutEdges(caller) {
		if e.Kind == graph.EdgeCalls {
			targets = append(targets, e.To)
		}
	}
	require.Len(t, targets, 1)
	return targets[0]
}

const shopCaller, shopTarget = "shop/web/use.py::use", "shop/store/cart.py::Cart.refresh"

func TestFullIndexLinksTheWorkspace(t *testing.T) {
	ctx := context.Background()

	t.Run("track", func(t *testing.T) {
		f := newWorkspaceLinksFixture(t)
		f.track(t, ctx, "shop")
		assert.Equal(t, shopTarget, f.target(t, shopCaller))
		assert.Empty(t, f.store.AllRepoWork(), "nothing is owed any more")
	})

	t.Run("full re-index", func(t *testing.T) {
		f := newWorkspaceLinksFixture(t)
		f.track(t, ctx, "shop")
		_, err := f.mi.IndexRepoCtx(ctx, "shop")
		require.NoError(t, err)
		assert.Equal(t, shopTarget, f.target(t, shopCaller))
		assert.Empty(t, f.store.AllRepoWork(), "nothing is owed any more")
	})

	t.Run("several repositories share one pass", func(t *testing.T) {
		f := newWorkspaceLinksFixture(t)
		held, link := f.mi.holdWorkspaceLinks(ctx)
		inner, linkInner := f.mi.holdWorkspaceLinks(held)
		f.track(t, inner, "shop", "app", "lib")
		linkInner()
		assert.Zero(t, f.passes(), "the outer hold runs the pass")
		assert.Len(t, f.store.AllRepoWork(), 3, "each index recorded the pass it left out")
		link()
		assert.Equal(t, 1, f.passes())
		assert.Equal(t, shopTarget, f.target(t, shopCaller))
		assert.Empty(t, f.store.AllRepoWork(), "nothing is owed any more")
	})
}

// A daemon that stops between an index and its workspace-wide pass finds the pass
// recorded at the next start, although no file has changed.
func TestFullIndexRecordsTheOwedWorkspacePass(t *testing.T) {
	f := newWorkspaceLinksFixture(t)
	held, link := f.mi.holdWorkspaceLinks(context.Background())
	f.track(t, held, "shop")
	mtimes := f.mi.GetIndexer("shop").FileMtimes()
	require.NoError(t, f.mi.Close(context.Background()))
	link()
	require.Zero(t, f.passes(), "a closed MultiIndexer starts no pass")
	require.NotEqual(t, shopTarget, f.target(t, shopCaller))

	f.open(t)
	f.mi.BeginParallelBatch()
	result, err := f.mi.ReconcileRepoCtx(context.Background(), f.repos["shop"], mtimes)
	require.NoError(t, err)
	assert.Equal(t, []string{graph.DeferredPassResolve}, result.RearmedDeferredPasses)
	require.NoError(t, f.mi.RunPreEnrichResolve(context.Background(), nil, nil))
	require.NoError(t, f.mi.EndBatchContext(context.Background()))
	assert.Equal(t, shopTarget, f.target(t, shopCaller))
	assert.Empty(t, f.store.AllRepoWork(), "nothing is owed any more")
}

// A save does not wait for the whole pass, and neither does a search that follows
// what a symbol reaches: the pass holds no lane, not the batch gate and not the
// reachability writer. What it holds, the resolve mutex, it gives up between chunks.
func TestWorkspaceLinksPassHoldsNoGate(t *testing.T) {
	f := newWorkspaceLinksFixture(t)
	held, link := f.mi.holdWorkspaceLinks(context.Background())
	f.track(t, held, "shop")

	f.store.ResolveMutex().Lock() // the pass starts and waits here
	done := make(chan struct{})
	go func() {
		defer close(done)
		link()
	}()
	require.Eventually(t, func() bool {
		f.mi.links.mu.Lock()
		defer f.mi.links.mu.Unlock()
		return f.mi.links.owed == nil
	}, 10*time.Second, time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	assert.NoError(t, f.mi.repositoryMutationCoordinator("shop").runExclusive(ctx, func() error {
		finish, err := reach.BeginTopologyMutationContext(ctx, f.store)
		if err == nil {
			finish(false)
		}
		return err
	}))
	assert.NotEqual(t, shopTarget, f.target(t, shopCaller), "the pass has not run yet")

	f.store.ResolveMutex().Unlock()
	<-done
	assert.Equal(t, shopTarget, f.target(t, shopCaller))
}
