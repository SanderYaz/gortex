//go:build !gortex_indexer_sharded || gortex_indexer_shard1

package indexer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/zzet/gortex/internal/config"
	"github.com/zzet/gortex/internal/graph"
	"github.com/zzet/gortex/internal/parser"
	"github.com/zzet/gortex/internal/parser/languages"
	"github.com/zzet/gortex/internal/semantic"
	"github.com/zzet/gortex/internal/semantic/tstypes"
)

// Only the type analysis links a Java class to its parent. An index of one
// repository, as `gortex track` runs it, has to look for overriding methods
// after that step.
func TestIndexOfOneRepositoryFindsJavaOverrides(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
	}
	// Enough symbols that the language is analyzed at all.
	var more strings.Builder
	for i := range semantic.EnrichmentAdmissionFloor() {
		fmt.Fprintf(&more, "    public int other%d() { return %d; }\n", i, i)
	}
	write("p/Base.java", "package p;\npublic class Base {\n    public int size() { return 1; }\n"+more.String()+"}\n")
	write("q/Child.java", "package q;\nimport p.Base;\npublic class Child extends Base {\n    @Override\n    public int size() { return 2; }\n}\n")

	reg := parser.NewRegistry()
	reg.Register(languages.NewJavaExtractor())
	mgr := semantic.NewManager(semantic.Config{Enabled: true}, zap.NewNop())
	mgr.RegisterProvider(tstypes.NewProvider(tstypes.JavaSpec(), zap.NewNop()))
	t.Cleanup(func() { _ = mgr.Close() })
	store := graph.New()
	idx := New(store, reg, config.Default().Index, zap.NewNop())
	t.Cleanup(func() { idx.Close() })
	idx.SetSemanticManager(mgr)
	_, err := idx.IndexCtx(context.Background(), dir)
	require.NoError(t, err)

	var found []string
	for e := range store.EdgesByKind(graph.EdgeOverrides) {
		found = append(found, e.From+" -> "+e.To)
	}
	require.Equal(t, []string{"q/Child.java::Child.size -> p/Base.java::Base.size"}, found)
}
