//go:build !gortex_indexer_sharded || gortex_indexer_shard2

package indexer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zzet/gortex/internal/graph"
)

const goOpenCallApp = `package app

import (
	"net/http"

	"example.com/shop/lib"
)

type page struct {
	head  http.Header
	files interface{ Get(name string) string }
}

func Find(p *page) string {
	name := p.head.Get("name")
	return p.files.Get(name)
}

func Outside(w http.ResponseWriter, err error) string {
	http.Error(w, "failed", 500)
	return err.Error()
}

func Inside(err error) string {
	lib.Error("failed")
	return err.Error()
}
`

// Given a function with a linked call and an open one of the same name, when
// the file is saved, then the open call does not take the link of the other,
// and a call written with its package keeps its own.
func TestSaveLeavesAnOpenGoCallOpen(t *testing.T) {
	t.Setenv("GORTEX_ENRICH_MIN_NODES", "0")
	builderIsolateGit(t)
	repo := builderTempDir(t, "open")
	builderWriteTree(t, repo, map[string]string{
		"go.mod":     "module example.com/shop\n\ngo 1.22\n",
		"lib/lib.go": "package lib\n\nfunc Error(text string) string { return text }\n",
		"app/app.go": goOpenCallApp,
	})
	store := builderOpenStore(t, "open")
	idx := newGoDeletionTestIndexer(t, store)
	_, err := idx.Index(repo)
	require.NoError(t, err)

	const file = builderRepoPrefix + "/app/app.go"
	proven := func() []string {
		var links []string
		for _, name := range []string{"Find", "Outside", "Inside"} {
			for _, e := range store.GetOutEdges(file + "::" + name) {
				if e.Kind == graph.EdgeCalls && e.Confidence >= 1 {
					links = append(links, goLink(e))
				}
			}
		}
		return links
	}
	before := proven()
	outside := "calls " + file + "::Outside -> ext::go:net/http::Error @20"
	inside := "calls " + file + "::Inside -> " + builderRepoPrefix + "/lib/lib.go::Error @25"
	require.Subset(t, before, []string{outside, inside})
	require.Len(t, before, 3)

	saved := filepath.Join(repo, "app", "app.go")
	require.NoError(t, os.WriteFile(saved, []byte(goOpenCallApp+"\nfunc Added() int { return 1 }\n"), 0o644))
	require.NoError(t, idx.IndexFile(saved))
	after := proven()
	for _, link := range after {
		assert.Contains(t, before, link, "a link is wrong")
	}
	assert.Subset(t, after, []string{outside, inside}, "a call written with its package keeps its link")
}
