package store_sqlite

import (
	"context"
	"database/sql"

	"github.com/zzet/gortex/internal/graph"
)

// declarationSearchSQL scans one repository's range of the index that covers
// every column it reads; only accepted rows are read in full afterwards. The
// kinds left out of the ID match never carry a qualified name.
const declarationSearchSQL = `SELECT ` + nameCandidateCols + ` FROM nodes INDEXED BY nodes_name_candidates
WHERE name <> '' AND view_gen = ? AND repo_prefix = ?
AND (name LIKE ? ESCAPE '\' OR (kind NOT IN ('param', 'local', 'import', 'string', 'doc', 'todo', 'fixture') AND id LIKE ? ESCAPE '\')) ORDER BY id`

// SearchDeclarationsContext implements graph.DeclarationSearcher.
func (s *Store) SearchDeclarationsContext(ctx context.Context, repo, substr string, accept func(*graph.Node) bool) ([]*graph.Node, error) {
	nodes, err := s.searchDeclarations(ctx, repo, substr, accept)
	return checkedSymbolRead(s, ctx, nodes, err)
}

func (s *Store) searchDeclarations(ctx context.Context, repo, substr string, accept func(*graph.Node) bool) ([]*graph.Node, error) {
	if s.coreless() || s.db == nil {
		return nil, sql.ErrConnDone
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	pattern := "%" + escapeLikePattern(substr) + "%"
	ids, err := collectNameCandidateIDs(ctx, tx, declarationSearchSQL, []any{s.viewGen, repo, pattern, pattern}, 0, graph.NameSearchFilter{Accept: accept})
	if err != nil {
		return nil, err
	}
	return hydrateNameCandidateIDs(ctx, tx, s.viewGen, ids)
}
