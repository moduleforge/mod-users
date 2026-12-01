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

// stringConstants maps the name of each package-level string constant of the
// parsed sources to its value, resolving constants defined from literals and
// from concatenations of literals and other constants.
func stringConstants(srcs []parsedSource) map[string]string {
	consts := map[string]string{}
	var eval func(e ast.Expr) (string, bool)
	eval = func(e ast.Expr) (string, bool) {
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return "", false
			}
			v, err := strconv.Unquote(x.Value)
			return v, err == nil
		case *ast.Ident:
			v, ok := consts[x.Name]
			return v, ok
		case *ast.ParenExpr:
			return eval(x.X)
		case *ast.BinaryExpr:
			if x.Op != token.ADD {
				return "", false
			}
			l, ok1 := eval(x.X)
			r, ok2 := eval(x.Y)
			return l + r, ok1 && ok2
		}
		return "", false
	}
	// Iterate to a fixed point so constants defined from later constants resolve.
	for changed := true; changed; {
		changed = false
		for _, src := range srcs {
			ast.Inspect(src.file, func(n ast.Node) bool {
				vs, ok := n.(*ast.ValueSpec)
				if !ok {
					return true
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						break
					}
					if _, done := consts[name.Name]; done {
						continue
					}
					if v, ok := eval(vs.Values[i]); ok {
						consts[name.Name] = v
						changed = true
					}
				}
				return true
			})
		}
	}
	return consts
}

// TestAuthHostURLIsReadOnlyInConfig asserts that no Go string value naming
// AUTH_HOST_URL appears outside api/internal/config, whether written as a
// literal, built by string concatenation, or held in a named constant, and that
// the package does read it.
func TestAuthHostURLIsReadOnlyInConfig(t *testing.T) {
	const setting = "AUTH_HOST_URL"
	srcs := parseModuleSources(t)
	consts := stringConstants(srcs)

	// constValue resolves an expression made only of literals, constant names
	// and concatenations to its string value.
	var constValue func(e ast.Expr) (string, bool)
	constValue = func(e ast.Expr) (string, bool) {
		switch x := e.(type) {
		case *ast.BasicLit:
			if x.Kind != token.STRING {
				return "", false
			}
			v, err := strconv.Unquote(x.Value)
			return v, err == nil
		case *ast.Ident:
			v, ok := consts[x.Name]
			return v, ok
		case *ast.ParenExpr:
			return constValue(x.X)
		case *ast.BinaryExpr:
			if x.Op != token.ADD {
				return "", false
			}
			l, ok1 := constValue(x.X)
			r, ok2 := constValue(x.Y)
			return l + r, ok1 && ok2
		}
		return "", false
	}

	inConfig := false
	for _, src := range srcs {
		isConfig := strings.HasPrefix(src.rel, "api/internal/config/")
		report := func(pos token.Pos, how string) {
			if isConfig {
				inConfig = true
				return
			}
			t.Errorf("%s:%d names %s as %s; the setting is read only in api/internal/config",
				src.rel, src.fset.Position(pos).Line, setting, how)
		}
		ast.Inspect(src.file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				if val, err := strconv.Unquote(x.Value); err == nil && strings.Contains(val, setting) {
					report(x.Pos(), "a string literal")
				}
			case *ast.BinaryExpr:
				// A concatenation whose parts individually miss the name but whose
				// value contains it.
				if x.Op != token.ADD {
					return true
				}
				if val, ok := constValue(x); ok && strings.Contains(val, setting) {
					if lit, isLit := x.X.(*ast.BasicLit); !isLit || !strings.Contains(lit.Value, setting) {
						report(x.Pos(), "a concatenated string")
					}
				}
			case *ast.ValueSpec:
				for i, name := range x.Names {
					if i < len(x.Values) && strings.Contains(consts[name.Name], setting) {
						if _, isLit := x.Values[i].(*ast.BasicLit); !isLit {
							report(name.Pos(), "the value of constant "+name.Name)
						}
					}
				}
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
	scanned := map[string]bool{}
	for _, src := range parseModuleSources(t) {
		scanned[filepath.ToSlash(filepath.Dir(src.rel))] = true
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
	for _, pkg := range []string{"api/internal/server", "api/internal/config", "model/db"} {
		if !scanned[pkg] {
			t.Errorf("the scan did not reach package %s; the scan is vacuous", pkg)
		}
	}
	if checked == 0 {
		t.Error("no exported functions scanned; the scan is vacuous")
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
