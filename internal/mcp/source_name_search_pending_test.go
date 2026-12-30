//go:build !gortex_mcp_sharded || gortex_mcp_shard2

package mcp

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/daemon"
	"github.com/zzet/gortex/internal/graphview"
	"github.com/zzet/gortex/internal/indexer"
	"github.com/zzet/gortex/internal/parser"
)

// Name searches in a linked worktree while an edit's build is held in the
// parser: the edited file is parsed, every other file is asked of the index.

func pendingNameFixture(t *testing.T, more map[string]string) (*realCheckoutMutationFixture, *lifecycleBlockingExtractor) {
	t.Helper()
	linkedPendingEnv(t)
	return newBlockedLifecycleFixtureWithSetup(t, func(_ *indexer.CheckoutLifecycle, worktree string) {
		var many strings.Builder
		many.WriteString("package repo\n")
		for i := range 130 {
			fmt.Fprintf(&many, "func Many%03d(manyArg int) { manyLocal := manyArg; _ = manyLocal }\n", i)
		}
		files := map[string]string{
			"many.go":          many.String(),
			"other.go":         "package repo\n\ntype Crate struct{ Label string }\n\nfunc (c *Crate) Open() {}\n\nfunc NewCrate() *Crate { return nil }\n",
			"crate_methods.go": "package repo\n\nfunc (c *Crate) Close() {}\n",
			"depot/plain.go":   "package depot\n\nfunc Plain() {}\n",
			"depot/tool.py":    "class Shelf:\n    def reach(self, height):\n        return height\n",
		}
		maps.Copy(files, more)
		for name, body := range files {
			path := filepath.Join(worktree, filepath.FromSlash(name))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		}
	})
}

type nameAnswer struct {
	rows     []string
	total    any
	evidence map[string]any
	body     map[string]any
}

func pendingNameSearch(t *testing.T, f *realCheckoutMutationFixture, ctx context.Context, args map[string]any) nameAnswer {
	t.Helper()
	call := map[string]any{"format": "json", "query_class": "symbol", "limit": 500, "max_per_file": 500}
	for key, value := range args {
		call[key] = value
	}
	res := guardE2ECall(t, f.srv, ctx, 40, "search_symbols", call)
	require.False(t, res.IsError, viewResultText(t, res))
	body := resultJSON(t, res)
	answer := nameAnswer{total: body["total"], body: body, rows: []string{}}
	answer.evidence, _ = body["source_evidence"].(map[string]any)
	for _, raw := range body["results"].([]any) {
		row := raw.(map[string]any)
		answer.rows = append(answer.rows, fmt.Sprintf("%v %v:%v", row["kind"], row["id"], row["start_line"]))
	}
	return answer
}

func readsEveryFile() map[string]any {
	return map[string]any{"wait_deadline": time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)}
}

// requireSameAsFullRead compares the search with the one that reads and parses
// every file, which a caller gets with a deadline of its own.
func requireSameAsFullRead(t *testing.T, f *realCheckoutMutationFixture, ctx context.Context, query string, parsed int) nameAnswer {
	t.Helper()
	full := readsEveryFile()
	full["query"] = query
	want := pendingNameSearch(t, f, ctx, full)
	require.Equal(t, "complete", want.evidence["coverage"], query)
	got := pendingNameSearch(t, f, ctx, map[string]any{"query": query})
	require.Equal(t, float64(parsed), got.evidence["files_scanned"], "files read for %s", query)
	require.Equal(t, want.rows, got.rows, query)
	require.Equal(t, want.total, got.total, query)
	require.Equal(t, "indexed", got.evidence["coverage"], query)
	require.Equal(t, false, got.evidence["corpus_complete"], query)
	require.LessOrEqual(t, got.evidence["files_parsed"], float64(parsed), query)
	require.NotContains(t, got.body, "partial_note", query)
	require.NotContains(t, got.body, "count_is_exact", query)
	require.Equal(t, want.body["freshness"], got.body["freshness"], query)
	return got
}

func TestPendingNameSearchReadsOnlyThePendingFiles(t *testing.T) {
	f, blocker := pendingNameFixture(t, nil)
	edit := startBlockedLinkedEdit(t, f, blocker, "pending-names")
	blocker.diskPath.Store(nil) // only the held build stays blocked

	for _, query := range []string{
		"LifecycleBlocked", "New", "Old", "Crate", "crate", "Open", "Crate.Open", "Label", "manyArg", "Many12",
		"depot.Plain", "Plain", "Shelf", "reach", "NoSuchName", "edit", "Many",
	} {
		requireSameAsFullRead(t, f, edit.ctx, query, 1)
	}
	// The full read skips a file whose text lacks the word, here its path has it.
	require.Equal(t, []string{
		"file repo/depot/plain.go:1", "function repo/depot/plain.go::Plain:3", "file repo/depot/tool.py:1",
		"type repo/depot/tool.py::Shelf:1", "method repo/depot/tool.py::Shelf.reach:2",
	}, pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "depot"}).rows)
	require.Equal(t, []string{"function repo/edit.go::LifecycleBlocked:3"},
		pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "LifecycleBlocked"}).rows)
	require.Empty(t, pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "Old"}).rows)
	require.Empty(t, pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "edit.New"}).rows, "renamed away")

	many := pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "Many", "kind": "function", "limit": 20, "max_per_file": 0})
	require.Equal(t, float64(130), many.total)
	require.Len(t, many.rows, 20)
	next := pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "Many", "kind": "function", "limit": 20, "max_per_file": 0, "cursor": many.body["next_cursor"]})
	require.Len(t, next.rows, 20)
	require.NotContains(t, many.rows, next.rows[0])

	blocker.unblock()
	f.awaitMutation(t, f.worktree, edit.written)
}

// A search that asked for more than the index can prove still reads every file.
func TestPendingNameSearchKeepsTheFullRead(t *testing.T) {
	f, blocker := pendingNameFixture(t, nil)
	edit := startBlockedLinkedEdit(t, f, blocker, "pending-names-full")
	blocker.diskPath.Store(nil)
	soon := readsEveryFile()["wait_deadline"]
	for name, args := range map[string]map[string]any{
		"path":                {"path": "other.go"},
		"deadline":            {"wait_deadline": soon},
		"required capability": {requiredCapabilitiesArgName: []any{string(graphview.CapSearchSymbols)}},
		"selector":            {"view": map[string]any{"kind": "worktree", "checkout_id": f.checkoutID}},
	} {
		call := map[string]any{"query": "NewCrate"}
		for key, value := range args {
			call[key] = value
		}
		answer := pendingNameSearch(t, f, edit.ctx, call)
		require.Equal(t, "complete", answer.evidence["coverage"], "%s: %+v", name, answer.body)
	}

	// The edited file was written past the edit tools as well.
	edited := filepath.Join(f.worktree, "edit.go")
	source, err := os.ReadFile(edited)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(edited, append(source, "\nfunc CrateOutside() {}\n"...), 0o644))
	outside := pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "CrateOutside"})
	require.Equal(t, []string{"function repo/edit.go::CrateOutside:5"}, outside.rows)
	require.Equal(t, "complete", outside.evidence["coverage"])
	require.NoError(t, os.WriteFile(edited, source, 0o644))

	// An editor buffer is newer than the index and the disk.
	req := makeReq("search_symbols", map[string]any{"query": "Crate", "query_class": "symbol", "format": "json"})
	view, err := f.srv.resolveSourceRequestView(edit.ctx, graphview.Selector{Kind: graphview.SelectorAuto}, &req, "search_symbols", requestFreshness{}, capabilityRequest{})
	require.NoError(t, err)
	view.requestedSelector = graphview.Selector{Kind: graphview.SelectorAuto}
	buffered := withOverlayRequestSnapshot(withRequestView(edit.ctx, view), &overlayRequestSnapshot{
		canonical: true, files: []daemon.OverlayFile{{Path: filepath.Join(f.worktree, "other.go"), Content: "package repo\n\nfunc CrateInBuffer() {}\n"}},
	})
	res, err := f.srv.handleSearchSymbols(buffered, req)
	require.NoError(t, err)
	body := resultJSON(t, res)
	require.Equal(t, "complete", body["source_evidence"].(map[string]any)["coverage"])
	require.Contains(t, viewResultText(t, res), "CrateInBuffer")
	require.NotContains(t, viewResultText(t, res), "NewCrate")

	blocker.unblock()
	f.awaitMutation(t, f.worktree, edit.written)
}

// An edit in the middle of which the file does not parse: the declarations the
// parser recovers are shown, as by the full read.
func TestPendingNameSearchFileWithASyntaxError(t *testing.T) {
	f, blocker := pendingNameFixture(t, nil)
	ctx, cancel := context.WithTimeout(WithSessionCWD(guardE2ESession(t, f.srv, "pending-names-broken"), f.worktree), 30*time.Second)
	defer cancel()
	written := guardE2ECall(t, f.srv, ctx, 2, "edit_file", map[string]any{
		"path": linkedPendingPath, "old_string": "func New() {}", "allow_parse_errors": true, "format": "json",
		"new_string": "func CrateBefore() {}\n\nfunc CrateBroken( {\n\nfunc CrateAfter() {} // LifecycleBlocked",
	})
	require.Equal(t, "committed", lifecycleResultPayload(t, written)["disk_status"])
	select {
	case <-blocker.entered:
	case <-ctx.Done():
		t.Fatal("the build of the broken file did not start")
	}
	blocker.diskPath.Store(nil)
	got := requireSameAsFullRead(t, f, ctx, "Crate", 1)
	require.Contains(t, strings.Join(got.rows, "\n"), "CrateBefore")
	requireSameAsFullRead(t, f, ctx, "CrateAfter", 1)

	// Without any declarations of the file the index alone is no answer.
	readable := blocker.Extractor
	blocker.Extractor = &unparsableExtractor{readable}
	res := guardE2ECall(t, f.srv, ctx, 60, "search_symbols", map[string]any{"query": "Crate", "query_class": "symbol", "format": "json"})
	require.NotContains(t, viewResultText(t, res), `"indexed"`)
	require.NotContains(t, viewResultText(t, res), `"exact":true`)
	blocker.Extractor = readable
	blocker.unblock()
}

// unparsableExtractor cannot read the edited file at all.
type unparsableExtractor struct{ parser.Extractor }

func (e *unparsableExtractor) Extract(path string, src []byte) (*parser.ExtractionResult, error) {
	if strings.HasSuffix(path, "edit.go") {
		return nil, errors.New("unparsable")
	}
	return e.Extractor.Extract(path, src)
}

// The pending list is read before the view. An edit published in between is in
// the list and in the view; one of them alone would lose it or show it twice.
func TestPendingNameSearchPublishedBetweenListAndView(t *testing.T) {
	f, blocker := pendingNameFixture(t, nil)
	edit := startBlockedLinkedEdit(t, f, blocker, "pending-names-race")
	blocker.diskPath.Store(nil)
	args := map[string]any{"query": "LifecycleBlocked", "query_class": "symbol", "format": "json"}
	req := makeReq("search_symbols", args)
	view, err := f.srv.resolveSourceRequestView(edit.ctx, graphview.Selector{Kind: graphview.SelectorAuto}, &req, "search_symbols", requestFreshness{}, capabilityRequest{})
	require.NoError(t, err)
	view.requestedSelector = graphview.Selector{Kind: graphview.SelectorAuto}
	require.Equal(t, []string{"edit.go"}, view.sourcePendingPaths)
	blocker.unblock()
	f.awaitMutation(t, f.worktree, edit.written)
	require.Empty(t, f.srv.pendingSourcePaths(f.checkoutID, ""), "published before the view is chosen")

	for query, want := range map[string]string{"LifecycleBlocked": "repo/edit.go::LifecycleBlocked", "edit.New": "", "NewCrate": "repo/other.go::NewCrate"} {
		args["query"] = query
		res, err := f.srv.handleSearchSymbols(withRequestView(edit.ctx, view), makeReq("search_symbols", args))
		require.NoError(t, err)
		answer := resultJSON(t, res)
		ids := ""
		for _, row := range answer["results"].([]any) {
			ids += row.(map[string]any)["id"].(string)
		}
		require.Equal(t, want, ids, query)
		require.Equal(t, "indexed", answer["source_evidence"].(map[string]any)["coverage"], query)
	}
}

// An index that does not answer in time costs the limit once, not once per
// search. The answer is partial then, but still has the names of the pending
// files. A slow read of all files says nothing about the index.
func TestPendingNameSearchRemembersASlowIndex(t *testing.T) {
	f, blocker := pendingNameFixture(t, nil)
	edit := startBlockedLinkedEdit(t, f, blocker, "pending-names-slow")
	blocker.diskPath.Store(nil)
	late := 2 // the pending files with the index, then all files
	slow := withSourceSearchHook(edit.ctx, func(stage sourceSearchStage, _ string) error {
		if stage != sourceSearchStageBeforeInventory || late == 0 {
			return nil
		}
		late--
		return context.DeadlineExceeded
	})
	for _, ctx := range []context.Context{slow, edit.ctx} {
		got := pendingNameSearch(t, f, ctx, map[string]any{"query": "LifecycleBlocked"})
		require.Equal(t, []string{"function repo/edit.go::LifecycleBlocked:3"}, got.rows)
		require.Equal(t, "partial", got.evidence["coverage"])
		require.Equal(t, "deadline_exceeded", got.evidence["partial_reason"])
		require.Zero(t, late)
	}
	// Whoever sets a limit gets the search that belongs to it.
	soon := readsEveryFile()["wait_deadline"]
	for _, args := range []map[string]any{{"wait_deadline": soon}, {"wait_deadline": soon, "require_fresh": true}} {
		args["query"] = "NewCrate"
		got := pendingNameSearch(t, f, edit.ctx, args)
		require.Equal(t, []string{"function repo/other.go::NewCrate:7"}, got.rows)
		require.Equal(t, "complete", got.evidence["coverage"], args)
	}

	require.Len(t, f.srv.slowSourceReads.known, 1)
	for key, read := range f.srv.slowSourceReads.known {
		require.True(t, read.index)
		read.index = false
		f.srv.slowSourceReads.known[key] = read
	}
	require.Equal(t, "indexed", pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "NewCrate"}).evidence["coverage"])

	blocker.unblock()
	f.awaitMutation(t, f.worktree, edit.written)
}

func TestPendingNameSearchTooManyDeclarations(t *testing.T) {
	var bulk strings.Builder
	bulk.WriteString("package repo\n")
	for i := range sourceNameIndexRows + 10 {
		fmt.Fprintf(&bulk, "func Bulk%05d() {}\n", i)
	}
	f, blocker := pendingNameFixture(t, map[string]string{
		"bulk.go": bulk.String(), "zlast.go": "package repo\n\ntype BulkLast struct{}\n",
	})
	edit := startBlockedLinkedEdit(t, f, blocker, "pending-names-bulk")
	blocker.diskPath.Store(nil)

	all := pendingNameSearch(t, f, edit.ctx, map[string]any{"query": "Bulk", "limit": 5})
	require.Equal(t, "indexed", all.evidence["coverage"])
	require.Equal(t, false, all.body["count_is_exact"])
	require.Contains(t, all.body, "partial_note")
	require.Len(t, all.rows, 5)
	// Neither a full name nor a filtered search is lost to that bound.
	for _, args := range []map[string]any{{"query": "BulkLast"}, {"query": "Bulk", "kind": "type"}} {
		got := pendingNameSearch(t, f, edit.ctx, args)
		require.Equal(t, []string{"type repo/zlast.go::BulkLast:3"}, got.rows, args)
		require.NotContains(t, got.body, "count_is_exact", args)
	}
	blocker.unblock()
	f.awaitMutation(t, f.worktree, edit.written)
}
