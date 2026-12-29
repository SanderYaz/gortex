//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/graph/store_sqlite"
	"github.com/zzet/gortex/internal/search"
)

// goImportRepos writes the caller app, the repository lib with a second module
// below its root, and other, which has a folder of the same name as lib.
func goImportRepos(t *testing.T, appGoMod, libWorkspace string) map[string]config.RepoEntry {
	t.Helper()
	repos := map[string]config.RepoEntry{}
	for repo, files := range map[string]map[string]string{
		"app": {
			"go.mod": "module example.org/app\n\ngo 1.22\n" + appGoMod,
			"main.go": `package app

import (
	"example.org/lib"
	"example.org/lib/store"
	"example.org/lib/tools/run"
)

func Run(s *lib.Server, d *store.Disk, j *run.Job) {
	s.Start()
	d.Flush()
	j.Execute()
}
`,
			"gone.go": "package app\n\nimport \"example.org/lib/gone\"\n\nfunc Miss() {\n\tgone.Do()\n}\n",
		},
		"lib": {
			"go.mod":           "module example.org/lib\n\ngo 1.22\n",
			"lib.go":           "package lib\n\ntype Server struct{}\n\nfunc (s *Server) Start() {}\n",
			"store/store.go":   "package store\n\ntype Disk struct{}\n\nfunc (d *Disk) Flush() {}\n",
			"tools/go.mod":     "module example.org/lib/tools\n\ngo 1.22\n",
			"tools/run/run.go": "package run\n\ntype Job struct{}\n\nfunc (j *Job) Execute() {}\n",
		},
		"other": {
			"go.mod":         "module example.org/other\n\ngo 1.22\n",
			"store/store.go": "package store\n\ntype Shelf struct{}\n",
			"gone/gone.go":   "package gone\n\nfunc Do() {}\n",
		},
	} {
		root := filepath.Join(t.TempDir(), repo)
		for name, text := range files {
			writeFileMk(t, filepath.Join(root, name), text)
		}
		repos[repo] = config.RepoEntry{Path: root, Name: repo, Workspace: "one"}
	}
	lib := repos["lib"]
	lib.Workspace = libWorkspace
	repos["lib"] = lib
	return repos
}

func newGoImportIndexer(t *testing.T, entries ...config.RepoEntry) (*MultiIndexer, *store_sqlite.Store) {
	t.Helper()
	store, cm := openTestSqlite(t), newTestConfigManager(t)
	cm.Global().ReplaceRepos(entries)
	mi := NewMultiIndexer(store, newTestRegistry(), search.NewNull(), cm, zap.NewNop())
	t.Cleanup(func() { require.NoError(t, mi.Close(context.Background())) })
	return mi, store
}

func trackInOrder(t *testing.T, mi *MultiIndexer, repos map[string]config.RepoEntry, order ...string) {
	t.Helper()
	for _, repo := range order {
		_, err := mi.TrackRepoCtx(t.Context(), repos[repo])
		require.NoError(t, err)
	}
}

// linksOf lists every link that starts in the file of app. An import that leads
// out of the workspace ends at the requirement in go.mod or at its own path; which
// of them depends on the repositories known when go.mod was read, so it says only
// "outside".
func linksOf(store *store_sqlite.Store, file string) []string {
	var links []string
	for _, e := range store.GetRepoEdges("app") {
		if e.FilePath != "app/"+file {
			continue
		}
		to := e.To
		if e.Kind == graph.EdgeImports && (strings.HasPrefix(to, "dep::") || strings.HasPrefix(to, "external::")) {
			to = "outside"
		}
		links = append(links, fmt.Sprintf("%s:%d -[%s]-> %s cross=%t %s %.2f", e.From, e.Line, e.Kind, to, e.CrossRepo, e.Origin, e.Confidence))
	}
	slices.Sort(links)
	return links
}

func linksInto(links []string, repo string) (into []string) {
	for _, link := range links {
		if strings.Contains(link, "-> "+repo+"/") {
			into = append(into, link)
		}
	}
	return into
}

// Repositories tracked one after another, in any order, get the links of one
// index over all of them.
func TestTrackedGoImportsMatchOneIndex(t *testing.T) {
	const required = "\nrequire (\n\texample.org/lib v1.0.0\n\texample.org/lib/tools v1.0.0\n)\n"
	for name, tc := range map[string]struct {
		appGoMod, libWorkspace string
		linked                 bool
	}{
		"no requirement":        {libWorkspace: "one", linked: true},
		"required":              {appGoMod: required, libWorkspace: "one", linked: true},
		"replaced":              {appGoMod: required + "\nreplace (\n\texample.org/lib => example.org/fork v1.0.0\n\texample.org/lib/tools => example.org/fork/tools v1.0.0\n)\n", libWorkspace: "one"},
		"another workspace":     {libWorkspace: "two"},
		"another, with require": {appGoMod: required, libWorkspace: "two"},
	} {
		t.Run(name, func(t *testing.T) {
			repos := goImportRepos(t, tc.appGoMod, tc.libWorkspace)
			batch, store := newGoImportIndexer(t, repos["app"], repos["lib"], repos["other"])
			_, err := batch.IndexAll()
			require.NoError(t, err)
			want := linksOf(store, "main.go")
			if tc.linked {
				require.NotEmpty(t, linksInto(want, "lib"))
			} else {
				require.Empty(t, linksInto(want, "lib"))
			}
			for _, order := range [][]string{{"app", "lib", "other"}, {"lib", "other", "app"}, {"other", "app", "lib"}} {
				t.Run(strings.Join(order, " "), func(t *testing.T) {
					mi, store := newGoImportIndexer(t)
					trackInOrder(t, mi, repos, order...)
					assert.Equal(t, want, linksOf(store, "main.go"))
					gone := linksOf(store, "gone.go")
					assert.Empty(t, slices.Concat(linksInto(gone, "lib"), linksInto(gone, "other")))
				})
			}
		})
	}
}

// Without the repository its packages are outside again, and tracking it again
// brings the links back.
func TestUntrackedGoImportsAreOutsideAgain(t *testing.T) {
	for name, appGoMod := range map[string]string{
		"no requirement": "",
		"required":       "\nrequire example.org/lib v1.0.0\n",
	} {
		t.Run(name, func(t *testing.T) {
			repos := goImportRepos(t, appGoMod, "one")
			mi, store := newGoImportIndexer(t)
			trackInOrder(t, mi, repos, "app", "other")
			alone := linksOf(store, "main.go")
			trackInOrder(t, mi, repos, "lib")
			linked := linksOf(store, "main.go")
			require.NotEmpty(t, linksInto(linked, "lib"))

			_, _, err := mi.UntrackRepoChecked(t.Context(), "lib")
			require.NoError(t, err)
			assert.Equal(t, alone, linksOf(store, "main.go"))

			trackInOrder(t, mi, repos, "lib")
			assert.Equal(t, linked, linksOf(store, "main.go"))
		})
	}
}
