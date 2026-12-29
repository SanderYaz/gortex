package goanalysis

import (
	"context"
	"go/ast"
	"go/build"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/zzet/gortex/internal/semantic"
)

// closureListingMode lists packages with everything a source check of their
// importers reads: files, module and compiled export data.
const closureListingMode = packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
	packages.NeedImports | packages.NeedExportFile | packages.NeedModule | packages.NeedTypesSizes

// fileProgram is the input of a source check of a file pass's packages.
//
// go/packages lists the packages it checks with -export, so the go command
// compiles them too, although the check reads only the export data of what
// they import. After a save that is most of the load: the saved package is
// the one package the build cache cannot hold. Here the packages are listed
// by name, their imports are read from their files, and only those are
// compiled.
type fileProgram struct {
	roots []*packages.Package
	// state holds the metadata of the roots and of all they import.
	state *checkoutTypecheckState
	// The roots' syntax, parse errors and imports, by package path.
	syntax  map[string][]*ast.File
	errs    map[string][]error
	imports map[string][]string
}

// listFileProgram lists and parses the packages of patterns and compiles
// what they import. It returns nil for a program that only go/packages' own
// load reproduces: a package that does not list cleanly or uses cgo, an
// import without export data, or one that itself imports a listed package and
// so would be compiled against another copy of its types.
func (p *Provider) listFileProgram(ctx context.Context, loadDir string, patterns []string) (*fileProgram, error) {
	if p.includeTest || goTypesNeedDepsClosure() || committedPass(ctx) || !hasGoManifest(loadDir) {
		return nil, nil
	}
	for _, pattern := range patterns {
		if strings.HasPrefix(pattern, "file=") {
			return nil, nil
		}
	}
	list := func(mode packages.LoadMode, names []string) ([]*packages.Package, error) {
		load := p.packagesLoad
		if load == nil {
			load = packages.Load
		}
		return load(&packages.Config{
			Context:    ctx,
			Mode:       mode,
			Dir:        loadDir,
			BuildFlags: compilerLoadBuildFlags(ctx),
		}, names...)
	}
	mode := packages.NeedName | packages.NeedFiles | packages.NeedModule
	if len(patterns) > 1 {
		// Tells, before anything is compiled, whether a package between two
		// listed ones makes this program impossible.
		mode |= packages.NeedImports | packages.NeedDeps
	}
	roots, err := list(mode, patterns)
	if err != nil {
		return nil, err
	}
	// A directory without a file of the build has nothing to check.
	roots = slices.DeleteFunc(roots, func(root *packages.Package) bool { return len(root.GoFiles) == 0 })
	out := &fileProgram{roots: roots, state: newCheckoutTypecheckState(loadDir, "")}
	for _, root := range roots {
		if len(root.Errors) > 0 || root.PkgPath == "" || out.state.meta[root.PkgPath] != nil {
			return nil, nil
		}
		root.CompiledGoFiles = root.GoFiles // equal without cgo
		out.state.meta[root.PkgPath] = root
	}
	for _, pkg := range flattenPackages(roots) {
		if out.state.meta[pkg.PkgPath] != nil {
			continue
		}
		for _, imported := range pkg.Imports {
			if out.state.meta[imported.PkgPath] != nil {
				return nil, nil
			}
		}
	}
	out.syntax, out.errs, out.imports = out.state.parseRootFiles(roots, nil, false, &semantic.CompilerCacheStats{})
	wanted := map[string]struct{}{}
	for _, imports := range out.imports {
		for _, path := range imports {
			if path == "C" {
				return nil, nil
			}
			if path != "unsafe" && out.state.meta[path] == nil {
				wanted[path] = struct{}{}
			}
		}
	}
	out.state.sizes = types.SizesFor("gc", build.Default.GOARCH)
	if len(wanted) == 0 {
		return out, ctx.Err()
	}
	listed, err := list(closureListingMode, sortedKeys(wanted))
	if err != nil {
		return nil, err
	}
	imported := flattenPackages(listed)
	for _, pkg := range imported {
		if out.state.meta[pkg.PkgPath] != nil || pkg.ExportFile == "" && pkg.PkgPath != "unsafe" {
			return nil, nil
		}
	}
	for _, pkg := range imported {
		out.state.meta[pkg.PkgPath] = pkg
		if pkg.TypesSizes != nil {
			out.state.sizes = pkg.TypesSizes
		}
	}
	return out, ctx.Err()
}

// loadFileProgram type-checks the packages of patterns from source. closure
// is the metadata of all they import, nil when go/packages loaded them.
func (p *Provider) loadFileProgram(ctx context.Context, loadDir string, patterns []string) (program compilerProgram, closure map[string]*packages.Package, err error) {
	if !committedPass(ctx) {
		defer p.beginCompilerLoad(loadDir)()
	}
	in, err := p.listFileProgram(ctx, loadDir, patterns)
	if err != nil {
		return compilerProgram{}, nil, err
	}
	if in == nil {
		program, err = p.loadCompilerProgram(ctx, loadDir, nil, patterns...)
		return program, nil, err
	}
	pkgs, err := in.state.typecheckRoots(ctx, in.roots, in.syntax, in.errs, in.imports, &semantic.CompilerCacheStats{})
	if err != nil {
		return compilerProgram{}, nil, err
	}
	program = compilerProgram{pkgs: pkgs, raw: pkgs, fset: in.state.fset, packages: len(pkgs)}
	for _, pkg := range pkgs {
		program.files += len(pkg.CompiledGoFiles)
	}
	return program, in.state.meta, nil
}

// flattenPackages returns roots and everything they import, each once.
func flattenPackages(roots []*packages.Package) []*packages.Package {
	var out []*packages.Package
	seen := map[*packages.Package]bool{}
	var visit func(pkg *packages.Package)
	visit = func(pkg *packages.Package) {
		if pkg == nil || seen[pkg] || pkg.PkgPath == "" {
			return
		}
		seen[pkg] = true
		out = append(out, pkg)
		for _, imp := range pkg.Imports {
			visit(imp)
		}
	}
	for _, root := range roots {
		visit(root)
	}
	return out
}
