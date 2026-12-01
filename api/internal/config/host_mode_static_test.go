package config_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Singleton and managed mode run the same code and differ only in
// AUTH_HOST_URL. Two static guards keep it that way: the setting is read only
// in this package, and no exported API takes a run-mode or install-mode
// parameter. Both scan the module's non-test Go sources.

// moduleRoots are the source trees of the module: the repository's api and
// model sub-projects.
func moduleRoots(t *testing.T) []string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve the test file's location")
	}
	repo := filepath.Join(filepath.Dir(thisFile), "..", "..", "..")
	return []string{filepath.Join(repo, "api"), filepath.Join(repo, "model")}
}

// parsedSource is one parsed non-test Go file and its path relative to the
// repository.
type parsedSource struct {
	rel  string
	fset *token.FileSet
	file *ast.File
}

func parseModuleSources(t *testing.T) []parsedSource {
	t.Helper()
	var out []parsedSource
	for _, root := range moduleRoots(t) {
		repo := filepath.Dir(root)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case "node_modules", "testdata", ".git", "vendor":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repo, path)
			if err != nil {
				return err
			}
			out = append(out, parsedSource{rel: filepath.ToSlash(rel), fset: fset, file: f})
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", root, err)
		}
	}
	if len(out) == 0 {
		t.Fatal("no Go sources found")
	}
	return out
}

// TestAuthHostURLIsReadOnlyInConfig asserts that no Go string literal naming
// AUTH_HOST_URL appears outside api/internal/config, and that the package does
// read it.
func TestAuthHostURLIsReadOnlyInConfig(t *testing.T) {
	const setting = "AUTH_HOST_URL"
	inConfig := false
	for _, src := range parseModuleSources(t) {
		isConfig := strings.HasPrefix(src.rel, "api/internal/config/")
		ast.Inspect(src.file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil || !strings.Contains(val, setting) {
				return true
			}
			if isConfig {
				inConfig = true
			} else {
				t.Errorf("%s:%d names %s in a string literal; the setting is read only in api/internal/config",
					src.rel, src.fset.Position(lit.Pos()).Line, setting)
			}
			return true
		})
	}
	if !inConfig {
		t.Errorf("api/internal/config does not read %s; the scan is vacuous", setting)
	}
}

// runModeName matches the name of a run-mode or install-mode input, in
// whatever casing or word order a signature spells it: runMode, InstallMode,
// managedMode, singletonMode, hostMode, isManaged, isSingleton.
var runModeName = regexp.MustCompile(`(?i)(run|install|managed|singleton|host)_?mode|^is_?(managed|singleton)$`)

// TestNoExportedAPITakesARunMode asserts that no exported function or method
// of the module takes, returns or is named for a run-mode or install-mode
// value. Host selection reaches the code as the single *config.RemoteHost
// derived from the one setting, never as a mode argument.
func TestNoExportedAPITakesARunMode(t *testing.T) {
	flag := func(src parsedSource, pos token.Pos, what string) {
		t.Errorf("%s:%d: %s carries a run-mode or install-mode input", src.rel, src.fset.Position(pos).Line, what)
	}
	checkFields := func(src parsedSource, fn *ast.FuncDecl, fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, f := range fl.List {
			if runModeName.MatchString(typeName(f.Type)) {
				flag(src, f.Pos(), "exported "+fn.Name.Name+" type "+typeName(f.Type))
			}
			for _, n := range f.Names {
				if runModeName.MatchString(n.Name) {
					flag(src, n.Pos(), "exported "+fn.Name.Name+" parameter "+n.Name)
				}
			}
		}
	}
	checked := 0
	for _, src := range parseModuleSources(t) {
		for _, decl := range src.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || !fn.Name.IsExported() {
				continue
			}
			if fn.Recv != nil && len(fn.Recv.List) > 0 && !ast.IsExported(typeName(fn.Recv.List[0].Type)) {
				continue
			}
			checked++
			if runModeName.MatchString(fn.Name.Name) {
				flag(src, fn.Pos(), "exported "+fn.Name.Name)
			}
			checkFields(src, fn, fn.Type.Params)
			checkFields(src, fn, fn.Type.Results)
		}
	}
	if checked < 100 {
		t.Errorf("only %d exported functions scanned; the scan is vacuous", checked)
	}
}

// typeName returns the identifier a type expression names, looking through
// pointers, slices, selectors and generic instantiations.
func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return typeName(x.X)
	case *ast.ArrayType:
		return typeName(x.Elt)
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.IndexExpr:
		return typeName(x.X)
	case *ast.Ellipsis:
		return typeName(x.Elt)
	}
	return ""
}
