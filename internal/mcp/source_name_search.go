package mcp

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graphview"
	"github.com/zzet/gortex/internal/indexer"
	"github.com/zzet/gortex/internal/parser"
)

// sourceNameIndexLimit is how many declarations of a name the index is asked
// for when the files of a checkout cannot all be read.
const sourceNameIndexLimit = 100

// sourceNameIndexRows bounds the rows of an index answer whose name only
// contains the query, once for declarations and once for their parameters and
// locals.
const sourceNameIndexRows = 5000

// slowSourceReadRetry is how long name searches remember that the files of a
// checkout could not all be read, instead of spending the limit again.
const slowSourceReadRetry = 30 * time.Second

// partialReasonResourceBudget: the checkout holds more than a live search reads.
const partialReasonResourceBudget = "resource_budget"

// errSourceDeclarations: a file was read, but its declarations are unknown.
var errSourceDeclarations = errors.New("source declarations unavailable")

// Declaration lookup uses the same complete current corpus proof as text
// search. Its results contain parser facts rather than relationship metadata.
//
// When the files cannot all be read in time, the index says which of them hold
// the name. Those are read and parsed as usual, so that every row is still a
// declaration of this checkout, and the answer says that it is partial.
func (s *Server) handleSourceSearchSymbols(ctx context.Context, req mcp.CallToolRequest, view *requestView, query string, pf pathFilterResult, resolved ResolvedScope) (*mcp.CallToolResult, error) {
	parentCtx, started := ctx, time.Now()
	deadline, requested := s.sourceSearchDeadline(started, ctx, view)
	if requested {
		// The default bounds reading the files, not parsing them. In a large
		// repository the ones that may hold the name take longer than that.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	fq, paths := pf.fq, pf.paths
	filters := compileSearchPaths(paths, scopedRepoPrefixes(pf.tracked, resolved.RepoAllow))
	kind := strings.TrimSpace(req.GetString("kind", ""))
	if kind == "" {
		kind = fq.Kind
	}
	flavor := strings.TrimSpace(req.GetString("flavor", ""))
	if flavor == "" {
		flavor = fq.Flavor
	}
	kind, movedFlavor := reclassifyKindFlavor(kind)
	if movedFlavor != "" {
		if flavor != "" {
			flavor += ","
		}
		flavor += movedFlavor
	}
	scan := s.newSourceNameScan(view, query)
	failed := func(err error) (*mcp.CallToolResult, error) {
		if parentErr := parentCtx.Err(); parentErr != nil {
			return nil, parentErr // the request itself ended
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return mcp.NewToolResultError(fmt.Sprintf(
				"search_symbols: %v, files parsed: %d; set a later wait_deadline or a narrower path", err, scan.parsed)), nil
		}
		return mcp.NewToolResultError("search_symbols: " + err.Error()), nil
	}
	// This caller takes a complete, current answer or none.
	strict := view.sourceRequestFreshness.requireFresh && view.sourceRequestFreshness.requireExact ||
		slices.Contains(view.sourceCapabilities.required, graphview.CapSearchSymbols)
	// A path or a limit of the caller's own always gets the full search.
	remembers := !requested && !strict && len(paths) == 0
	partial := ""
	var corpus *sourceSearchCorpus
	var rest []sourceSearchFile
	slowIndex := false
	if remembers {
		slow := s.slowSourceReads.read(view, started)
		if !slow.index {
			pending, files, err := s.searchIndexAndPending(ctx, deadline, view, query, kind, resolved)
			if pending != nil {
				scan, corpus = pending, files
			}
			slowIndex = errors.Is(err, context.DeadlineExceeded)
		}
		if corpus == nil && !slowIndex {
			partial = slow.reason
		}
	}
	if partial == "" && corpus == nil {
		var err error
		corpus, err = s.sourceSearchSnapshot(withSourceSearchDeadline(ctx, deadline), view, paths, resolved)
		if err == nil {
			rest, err = scan.search(ctx, corpus.files, nil)
		}
		switch {
		case err == nil:
		case errors.Is(err, errSourceDeclarations):
			return s.fallbackSourceSearch(ctx, req, view, s.handleSearchSymbols)
		case errors.Is(err, indexer.ErrSourceSearchBudget):
			// The checkout's own index answers in full once it is ready.
			result, fallbackErr := s.fallbackSourceSearch(withSourceSearchFallbackDeadline(parentCtx, deadline), req, view, s.handleSearchSymbols)
			if strict || fallbackErr != nil || view.sourceFallback != nil || parentCtx.Err() != nil {
				return result, fallbackErr
			}
			partial = partialReasonResourceBudget
		case errors.Is(err, context.DeadlineExceeded) && !strict && parentCtx.Err() == nil:
			partial = freshReasonDeadlineExceeded
		default:
			return failed(err)
		}
		if partial != "" && remembers && !deadline.Before(started.Add(freshnessDefaultWait)) {
			s.slowSourceReads.note(view, partial, slowIndex)
		}
	}
	if partial != "" {
		// The limit is over, but these files are few. They get one of their own.
		until := time.Now().Add(freshnessDefaultWait)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(parentCtx, until)
		defer cancel()
		known, err := s.indexedNameFiles(ctx, view, scan, query, filters, resolved)
		if err == nil && corpus == nil {
			corpus, err = s.sourceSearchSnapshotOf(withSourceSearchDeadline(ctx, until), view, known, paths, resolved)
			if err == nil {
				rest = corpus.files
			}
		}
		if err == nil {
			_, err = scan.search(ctx, rest, known)
		}
		if err != nil {
			return failed(err)
		}
	}
	nodes := scan.nodes
	nodes = filterNodes(nodes, resolved.RepoAllow)
	nodes = filterNodesByKind(nodes, kind)
	nodes = applyFieldFilters(nodes, fq)
	if flavor != "" {
		nodes = applyFlavorFilter(nodes, flavor)
	}
	nodes = filterNodesByCorpus(nodes, corpusCode)
	nodes = filters.filter(nodes)
	// Parameters and locals carry the name they bind, so a bare name matches
	// every one of them: they follow the declarations, as in ranked search,
	// unless the query spells a binding ID.
	demoteBindings := !strings.Contains(query, "#")
	sort.SliceStable(nodes, func(i, j int) bool {
		a, b := nodes[i], nodes[j]
		if demoteBindings {
			if bindA, bindB := graph.IsBindingKind(a.Kind), graph.IsBindingKind(b.Kind); bindA != bindB {
				return bindB
			}
		}
		exactA := strings.EqualFold(a.Name, query) || strings.EqualFold(a.QualName, query) || strings.EqualFold(a.RetrievalMetadata().QualName, query)
		exactB := strings.EqualFold(b.Name, query) || strings.EqualFold(b.QualName, query) || strings.EqualFold(b.RetrievalMetadata().QualName, query)
		if exactA != exactB {
			return exactA
		}
		if a.FilePath != b.FilePath {
			return a.FilePath < b.FilePath
		}
		if a.StartLine != b.StartLine {
			return a.StartLine < b.StartLine
		}
		if a.StartColumn != b.StartColumn {
			return a.StartColumn < b.StartColumn
		}
		return a.ID < b.ID
	})
	nodes, _ = diversifyByFile(nodes, nil, req.GetInt("max_per_file", defaultMaxPerFile))
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	limit := req.GetInt("limit", 20)
	if limit <= 0 {
		limit = 20
	}
	offset := min(max(0, decodeCursor(req.GetString("cursor", ""))), len(nodes))
	end := offset + min(limit, len(nodes)-offset)
	results := make([]map[string]any, 0, end-offset)
	for _, node := range s.withAbsPaths(ctx, nodes[offset:end]) {
		results = append(results, node.Brief())
	}
	// Pagination limits returned rows, not the declaration scan.
	coverage := ""
	if scan.indexed {
		coverage = "indexed"
	}
	if partial != "" {
		coverage = "partial"
	}
	evidence := corpus.evidence(scan.scanned, coverage)
	evidence["files_parsed"] = scan.parsed
	response := map[string]any{
		"results": results, "total": len(nodes), "truncated": end < len(nodes),
		"ranking": "lexical_name", "query_class": "symbol",
		"source_evidence": evidence,
	}
	if partial != "" {
		evidence["partial_reason"] = partial
		response["count_is_exact"] = false
		note := "rows are current declarations of this checkout, but other files may hold more"
		if len(nodes) == 0 {
			note = "zero results does not establish absence; set a narrower path or a later wait_deadline to search every file"
		}
		response["partial_note"] = fmt.Sprintf("coverage is partial (%s); %s", partial, note)
	}
	if scan.overflow {
		response["count_is_exact"] = false
		response["partial_note"] = "the name is part of too many declarations to count them all; use a longer one or set a path"
	}
	if end < len(nodes) {
		response["next_cursor"] = encodeTaggedCursor(end, "source")
	}
	if err := s.validateSourceCheckoutIdentity(ctx, view); err != nil {
		return failed(err)
	}
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	if view.freshness != nil {
		view.freshness.fresh = partial == ""
		if partial != "" {
			view.freshness.reason = freshReasonDeadlineExceeded
		}
	}
	return s.respondScopedJSONOrTOON(ctx, req, response, resolved)
}

// sourceNameScan parses the files that may hold a name and keeps the
// declarations that do.
type sourceNameScan struct {
	view              *requestView
	idx               *indexer.Indexer
	needle, prefilter string
	nodes             []*graph.Node
	scanned, parsed   int
	// indexed: files without edits were asked of the index, not read.
	// overflow: it holds more rows than sourceNameIndexRows.
	indexed, overflow bool
}

func (s *Server) newSourceNameScan(view *requestView, name string) *sourceNameScan {
	needle := strings.ToLower(name)
	return &sourceNameScan{
		view: view, idx: s.sourceSearchIndexer(view),
		needle: needle, prefilter: needle[strings.LastIndexAny(needle, ".:")+1:],
	}
}

func (n *sourceNameScan) matches(node *graph.Node) bool {
	return node != nil && !graph.IsRustAttribute(node) && (strings.Contains(strings.ToLower(node.Name), n.needle) ||
		strings.Contains(strings.ToLower(node.QualName), n.needle) ||
		strings.Contains(strings.ToLower(node.RetrievalMetadata().QualName), n.needle))
}

// search adds the matching declarations of files, and returns the files it did
// not get to when ctx ends. With known set the answer is partial anyway: it
// skips every other file and those whose declarations are unknown.
func (n *sourceNameScan) search(ctx context.Context, files []sourceSearchFile, known map[string]bool) ([]sourceSearchFile, error) {
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return files[i:], err
		}
		if known != nil && !known[file.path] {
			continue
		}
		// Qualified names may be synthesized from package/receiver facts.
		// Some languages allow escape spelling in identifiers. Go identifiers
		// are literal UTF-8, so escapes in strings do not require extraction.
		graphPath := sourceSearchGraphPath(n.view, file.path)
		extractor, source, ok, err := n.idx.PrepareSourceDeclaration(file.abs, graphPath, file.content)
		if err != nil {
			if known != nil {
				continue
			}
			return nil, errSourceDeclarations
		}
		if !ok {
			continue
		}
		n.scanned++
		raw := string(source)
		escapedIdentifierPossible := extractor.Language() != "go" && (strings.Contains(raw, "\\u") || strings.Contains(raw, "\\U"))
		if n.prefilter != "" && !escapedIdentifierPossible && !strings.Contains(strings.ToLower(raw), n.prefilter) {
			continue
		}
		result, err := parser.Extract(extractor, graphPath, source, parser.ExtractionOptions{})
		n.parsed++
		if err != nil || result == nil {
			if result != nil {
				result.ReleaseTree()
			}
			if known != nil {
				continue
			}
			return nil, errSourceDeclarations
		}
		indexer.NormalizeSourceDeclarations(result, source)
		for _, node := range result.Nodes {
			if !n.matches(node) {
				continue
			}
			node.RepoPrefix, node.WorkspaceID, node.ProjectID = n.view.sourceRepoPrefix, n.idx.WorkspaceID(), n.idx.ProjectID()
			n.nodes = append(n.nodes, node)
		}
		result.ReleaseTree()
	}
	return nil, nil
}

// searchIndexAndPending answers from the index of this checkout and reads only
// the files with edits the index has not taken in. It returns no scan when that
// does not prove as much as an ordinary indexed search does; every file is read
// then, whatever the error.
//
// The pending files were listed before the view is selected here. A file leaves
// that list once its edit is published, so an edit missing from the list is in
// the view, and one that is in both is read from its file only.
func (s *Server) searchIndexAndPending(ctx context.Context, deadline time.Time, view *requestView, query, kind string, resolved ResolvedScope) (*sourceNameScan, *sourceSearchCorpus, error) {
	if snapshot, ok := overlayRequestSnapshotFromContext(ctx); ok && len(snapshot.files) > 0 {
		return nil, nil, nil
	}
	scan := s.newSourceNameScan(view, query)
	if scan.prefilter == "" || strings.ContainsFunc(query, func(r rune) bool {
		return r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_$.:", r)
	}) {
		return nil, nil, nil // the index folds and splits other spellings differently
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	index, err := s.selectRequestView(context.WithValue(ctx, linkedPendingReadKey{}, "search_symbols"), view.requestedSelector, requestViewPolicy{})
	if err != nil || index == nil {
		return nil, nil, err
	}
	defer index.close()
	searcher, ok := index.reader.(graph.DeclarationSearcher)
	if !ok || !index.rider.Exact || index.rider.CheckoutID != view.rider.CheckoutID {
		return nil, nil, nil
	}

	pending, folded := make(map[string]bool), make(map[string]bool)
	for _, path := range view.sourcePendingPaths {
		if !filepath.IsLocal(path) {
			return nil, nil, nil
		}
		pending[path], folded[strings.ToLower(path)] = true, true
	}
	corpus, err := s.sourceSearchSnapshotOf(withSourceSearchDeadline(ctx, deadline), view, pending, nil, resolved)
	if err != nil {
		return nil, nil, err
	}
	if _, err := scan.search(ctx, corpus.files, nil); err != nil {
		return nil, nil, err
	}
	unread := maps.Clone(pending)
	for _, file := range corpus.files {
		delete(unread, file.path)
	}
	for path := range unread {
		// Deleted, or on disk under a name or in a form that was not read.
		if _, err := os.Lstat(filepath.Join(view.viewRoot, filepath.FromSlash(path))); !errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
	}

	rows, ambiguous := map[bool]int{}, false
	nodes, err := searcher.SearchDeclarationsContext(graph.WithSymbolSearchRead(ctx), view.sourceRepoPrefix, scan.prefilter, func(node *graph.Node) bool {
		if path := repoRelativePath(node); folded[strings.ToLower(path)] {
			ambiguous = ambiguous || !pending[path]
			return false
		}
		if len(filterNodesByKind([]*graph.Node{node}, kind)) == 0 {
			return false
		}
		if strings.EqualFold(node.Name, query) {
			return true
		}
		binding := graph.IsBindingKind(node.Kind)
		if rows[binding] >= sourceNameIndexRows {
			scan.overflow = true
			return false
		}
		rows[binding]++
		return true
	})
	if err != nil || ambiguous {
		return nil, nil, err
	}
	for _, node := range nodes {
		if scan.matches(node) {
			scan.nodes = append(scan.nodes, node)
		}
	}
	scan.indexed = true
	return scan, corpus, nil
}

// indexedNameFiles names the files in which the index declares the name, and
// the files with edits it has not taken in yet. It asks the index that any
// other read of this session gets: the checkout's own once that is ready, the
// primary's until then. The index only says where to look.
func (s *Server) indexedNameFiles(ctx context.Context, view *requestView, scan *sourceNameScan, query string, filters searchPaths, resolved ResolvedScope) (map[string]bool, error) {
	// Only a search that takes a partial answer gets here, and it was already
	// found not to ask for contracts: it may read a withdrawn working tree.
	selectCtx := context.WithValue(ctx, linkedPendingReadKey{}, "search_symbols")
	if indexed, err := s.selectRequestView(selectCtx, view.requestedSelector, requestViewPolicy{}); err == nil && indexed != nil {
		defer indexed.close()
		ctx = withRequestView(ctx, indexed)
	}
	scope := queryOptionsForResolvedScope(resolved)
	scope.SkipVectorChannel = true
	filters.apply(&scope)
	nodes, err := searchSymbolsScopedContextErr(ctx, s.engineFor(ctx), query, sourceNameIndexLimit, scope)
	if err != nil {
		return nil, err
	}
	files := make(map[string]bool, len(view.sourcePendingPaths))
	for _, node := range nodes {
		if scan.matches(node) {
			files[repoRelativePath(node)] = true
		}
	}
	for _, path := range view.sourcePendingPaths {
		files[path] = true
	}
	return files, nil
}

// slowSourceReads remembers the checkouts whose files a name search could not
// all read, and why.
type slowSourceReads struct {
	mu    sync.Mutex
	known map[slowSourceReadKey]slowSourceRead
}

type slowSourceReadKey struct{ root, incarnation string }

type slowSourceRead struct {
	reason string
	index  bool // the index did not answer in time either
	until  time.Time
}

func (r *slowSourceReads) read(view *requestView, now time.Time) slowSourceRead {
	r.mu.Lock()
	defer r.mu.Unlock()
	read := r.known[slowSourceReadKey{view.viewRoot, view.sourceCheckoutIncarnation}]
	if !now.Before(read.until) {
		return slowSourceRead{}
	}
	return read
}

func (r *slowSourceReads) note(view *requestView, reason string, index bool) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.known == nil {
		r.known = make(map[slowSourceReadKey]slowSourceRead)
	}
	maps.DeleteFunc(r.known, func(_ slowSourceReadKey, read slowSourceRead) bool { return !now.Before(read.until) })
	r.known[slowSourceReadKey{view.viewRoot, view.sourceCheckoutIncarnation}] = slowSourceRead{reason, index, now.Add(slowSourceReadRetry)}
}
