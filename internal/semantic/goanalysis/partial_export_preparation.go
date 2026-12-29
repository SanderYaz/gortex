package goanalysis

import (
	"context"
	"fmt"

	"golang.org/x/tools/go/packages"
)

// PrepareFileExportsContext compiles the export data the file pass over
// filePaths will read, without type-checking or touching the graph. It runs
// that pass's own listing, so the pass finds every dependency already in
// GOCACHE.
//
// It deliberately takes no heavy admission: the semantic manager runs one
// startup preparation at a time under its own slot, and the compile holds no
// type-checked program, so watcher and edit loads keep the admission and are
// never queued behind a cold compile. The file pass takes the admission
// afterwards, as every file pass does.
//
// Under GORTEX_GOTYPES_NEEDDEPS the file pass type-checks dependencies from
// source and reads no export data, so there is nothing to prepare.
func (p *Provider) PrepareFileExportsContext(ctx context.Context, repoPrefix, repoRoot string, filePaths []string) error {
	if goTypesNeedDepsClosure() {
		return ctx.Err()
	}
	_, requested, absFiles, loadDir, err := partialLoadFiles(repoPrefix, repoRoot, filePaths)
	if err != nil || len(requested) == 0 {
		return err
	}
	patterns := partialLoadPatterns(ctx, loadDir, absFiles, p.includeTest)
	if len(patterns) == 0 {
		return ctx.Err()
	}
	if !committedPass(ctx) {
		defer p.beginCompilerLoad(loadDir)()
	}
	program, err := p.listFileProgram(ctx, loadDir, patterns)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("prepare exports for %d files: %w", len(requested), err)
	}
	if program != nil {
		return nil
	}
	// The pass will use go/packages' own load, which compiles the files'
	// packages too.
	cfg := &packages.Config{
		Context:    ctx,
		Mode:       closureListingMode,
		Dir:        loadDir,
		Tests:      p.includeTest,
		Overlay:    committedOverlay(ctx),
		Env:        committedEnv(ctx),
		BuildFlags: compilerLoadBuildFlags(ctx),
	}
	load := p.packagesLoad
	if load == nil {
		load = packages.Load
	}
	if _, err := load(cfg, patterns...); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("prepare exports for %d files: %w", len(requested), err)
	}
	return ctx.Err()
}
