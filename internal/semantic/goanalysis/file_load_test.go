package goanalysis

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"

	"github.com/zzet/gortex/internal/graph"
)

// compiledPatterns records the patterns of every listing that makes the go
// command compile them.
func compiledPatterns(p *Provider) *[][]string {
	var out [][]string
	p.packagesLoad = func(cfg *packages.Config, patterns ...string) ([]*packages.Package, error) {
		if cfg.Mode&(packages.NeedExportFile|packages.NeedTypes) != 0 {
			out = append(out, slices.Clone(patterns))
		}
		return packages.Load(cfg, patterns...)
	}
	return &out
}

// Given a saved file, when its pass and the startup preparation run, then the
// go command compiles what the file's package imports and not the package.
func TestFilePassDoesNotCompileTheSavedPackage(t *testing.T) {
	root, g := filePassFixture(t)
	p := newTestProvider(t)
	compiled := compiledPatterns(p)
	require.NoError(t, p.PrepareFileExportsContext(t.Context(), "", root, []string{"alpha/a.go"}))
	res, err := p.EnrichFiles(g, "", root, []string{"alpha/a.go"})
	require.NoError(t, err)
	assert.Empty(t, res.UncheckedFiles)
	imports := []string{"example.com/repl", "example.com/wmem"}
	assert.Equal(t, [][]string{imports, imports}, *compiled)
	assert.Contains(t, goTypesLinks(g), "calls alpha/a.go::Caller -> wmem/w.go::W")
}

// Given two saved packages one of which imports the other, when their pass
// runs, then neither is compiled and the link between them is written.
func TestFilePassChecksAnImportedSavedPackageFromSource(t *testing.T) {
	root, g := filePassFixture(t)
	p := newTestProvider(t)
	compiled := compiledPatterns(p)
	res, err := p.EnrichFiles(g, "", root, []string{"alpha/a.go", "wmem/w.go"})
	require.NoError(t, err)
	assert.Empty(t, res.UncheckedFiles)
	assert.Equal(t, [][]string{{"example.com/repl"}}, *compiled)
	assert.Contains(t, goTypesLinks(g), "calls alpha/a.go::Caller -> wmem/w.go::W")
}

// Given two saved packages joined by a third, when their pass runs, then
// go/packages' own load checks them at once and the files are linked.
func TestFilePassFallsBackToThePackageLoad(t *testing.T) {
	root := resolvedTempDir(t)
	writeGoMod(t, root, "example.com/fallback")
	writeFile(t, root, "low/l.go", "package low\n\ntype T struct{}\n\nfunc New() T { return T{} }\n")
	writeFile(t, root, "mid/m.go", "package mid\n\nimport \"example.com/fallback/low\"\n\nfunc Take(low.T) {}\n")
	writeFile(t, root, "top/t.go", "package top\n\nimport (\n\t\"example.com/fallback/low\"\n\t\"example.com/fallback/mid\"\n)\n\nfunc Run() { mid.Take(low.New()) }\n")
	g := graph.New()
	for file, fn := range map[string]string{"low/l.go": "New", "mid/m.go": "Take", "top/t.go": "Run"} {
		line := map[string]int{"low/l.go": 5, "mid/m.go": 5, "top/t.go": 8}[file]
		g.AddNode(&graph.Node{ID: file, Kind: graph.KindFile, Name: file, FilePath: file, Language: "go"})
		g.AddNode(&graph.Node{ID: file + "::" + fn, Kind: graph.KindFunction, Name: fn, FilePath: file, StartLine: line, EndLine: line, Language: "go"})
	}
	p := newTestProvider(t)
	compiled := compiledPatterns(p)
	res, err := p.EnrichFiles(g, "", root, []string{"low/l.go", "top/t.go"})
	require.NoError(t, err)
	assert.Len(t, *compiled, 1, "nothing is compiled before the case is known")
	assert.Empty(t, res.UncheckedFiles, "the types of low must not exist twice")
	assert.Subset(t, goTypesLinks(g), []string{
		"calls top/t.go::Run -> low/l.go::New",
		"calls top/t.go::Run -> mid/m.go::Take",
	})
}
