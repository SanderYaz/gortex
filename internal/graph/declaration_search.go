package graph

import (
	"context"
	"errors"
)

// DeclarationSearcher finds the rows of one repository whose name contains
// substr and, for kinds that can have a qualified name, those whose ID does: an
// ID spells the file path and the owner, which qualify the name. ASCII letters
// match in either case. accept sees the fields NameSearchFilter.Accept sees and
// decides before a row's payload is read. The answer is complete or an error.
type DeclarationSearcher interface {
	SearchDeclarationsContext(ctx context.Context, repo, substr string, accept func(*Node) bool) ([]*Node, error)
}

// SearchDeclarationsContext reads both sides of the view under its own masks.
func (v *OverlaidView) SearchDeclarationsContext(ctx context.Context, repo, substr string, accept func(*Node) bool) ([]*Node, error) {
	layer, ok := v.layer.(DeclarationSearcher)
	base, baseOK := v.base.(DeclarationSearcher)
	if !ok || !baseOK {
		return nil, errors.ErrUnsupported
	}
	nodes, err := layer.SearchDeclarationsContext(ctx, repo, substr, accept)
	if err != nil {
		return nil, err
	}
	below, err := base.SearchDeclarationsContext(ctx, repo, substr, func(node *Node) bool {
		return v.baseNodeVisible(node) && accept(node)
	})
	if err != nil {
		return nil, err
	}
	return append(nodes, below...), nil
}
