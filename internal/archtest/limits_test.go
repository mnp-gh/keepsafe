package archtest

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "lower baseline.json to what the code now measures; it never raises an entry or adds one")

type limit struct {
	name, unit, fix string
	max             int
}

var limits = map[string]limit{
	"complexity":       {"cyclomatic complexity", "", "split it into functions that each do one thing", 20},
	"functionLines":    {"function length", " lines", "split it into functions that each do one thing", 80},
	"fileLines":        {"file length", " lines", "move a part with its own job into a file or package of its own", 500},
	"interfaceMethods": {"interface size", " methods", "split it by what each consumer uses, and let each consumer ask only for its part", 10},
	"internalImports":  {"internal imports", "", "the package does too much: split it so each part depends on less", 12},
	"commentLines":     {"comment lines", "", "delete them and put the reason in an ADR (docs/adr), the issue or the commit message; only doc comments on exported names and package clauses, and //go: directives, stay", 0},
}

type baseline map[string]map[string]int

func baselinePath(t *testing.T) string {
	return filepath.Join(root(t), "internal", "archtest", "baseline.json")
}

func readBaseline(t *testing.T) baseline {
	t.Helper()
	text, err := os.ReadFile(baselinePath(t))
	if os.IsNotExist(err) {
		return baseline{}
	}
	if err != nil {
		t.Fatal(err)
	}
	var b baseline
	if err := json.Unmarshal(text, &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func writeBaseline(t *testing.T, b baseline) {
	t.Helper()
	for metric, entries := range b {
		if len(entries) == 0 {
			delete(b, metric)
		}
	}
	text, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baselinePath(t), append(text, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

type parsed struct {
	path string
	file *ast.File
	fset *token.FileSet
	text []byte
}

func parseGo(t *testing.T, tests bool) []parsed {
	t.Helper()
	var files []parsed
	for _, src := range sources(t) {
		if !strings.HasSuffix(src.path, ".go") || !tests && strings.HasSuffix(src.path, "_test.go") {
			continue
		}
		if strings.Contains("/"+src.path, "/testdata/") {
			continue
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, src.path, src.text, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, parsed{src.path, file, fset, src.text})
	}
	return files
}

func funcName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recv := fn.Recv.List[0].Type
	for {
		switch r := recv.(type) {
		case *ast.StarExpr:
			recv = r.X
			continue
		case *ast.IndexExpr:
			recv = r.X
			continue
		case *ast.IndexListExpr:
			recv = r.X
			continue
		case *ast.Ident:
			return r.Name + "." + fn.Name.Name
		}
		return fn.Name.Name
	}
}

func complexity(fn *ast.FuncDecl) int {
	n := 1
	ast.Inspect(fn, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
			n++
		case *ast.CaseClause:
			if node.List != nil {
				n++
			}
		case *ast.CommClause:
			if node.Comm != nil {
				n++
			}
		case *ast.BinaryExpr:
			if node.Op == token.LAND || node.Op == token.LOR {
				n++
			}
		}
		return true
	})
	return n
}

func measure(t *testing.T) baseline {
	t.Helper()
	mod := module(t)
	got := baseline{}
	for metric := range limits {
		got[metric] = map[string]int{}
	}
	imports := map[string]map[string]bool{}
	seen := map[string]int{}
	for _, f := range parseGo(t, false) {
		pkg := path.Dir(f.path)
		got["fileLines"][f.path] = f.fset.Position(f.file.End()).Line
		if imports[pkg] == nil {
			imports[pkg] = map[string]bool{}
		}
		for _, spec := range f.file.Imports {
			if p, _ := strconv.Unquote(spec.Path.Value); strings.HasPrefix(p, mod+"/") {
				imports[pkg][p] = true
			}
		}
		for _, decl := range f.file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Body == nil {
					continue
				}
				key := pkg + "." + funcName(decl)
				if seen[key]++; seen[key] > 1 {
					key += "#" + strconv.Itoa(seen[key])
				}
				got["complexity"][key] = complexity(decl)
				got["functionLines"][key] = f.fset.Position(decl.Body.Rbrace).Line - f.fset.Position(decl.Body.Lbrace).Line - 1
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if ts, ok := spec.(*ast.TypeSpec); ok {
						if it, ok := ts.Type.(*ast.InterfaceType); ok {
							got["interfaceMethods"][pkg+"."+ts.Name.Name] = len(it.Methods.List)
						}
					}
				}
			}
		}
	}
	for pkg, set := range imports {
		got["internalImports"][pkg] = len(set)
	}
	for _, f := range parseGo(t, true) {
		got["commentLines"][f.path] = bannedCommentLines(f.file)
	}
	return got
}

func TestLimits(t *testing.T) {
	got := measure(t)
	base := readBaseline(t)
	lowered := baseline{}
	var problems []string
	for metric, l := range limits {
		allowed := base[metric]
		lowered[metric] = map[string]int{}
		for key, value := range got[metric] {
			was, listed := allowed[key]
			switch {
			case value <= l.max && listed:
				problems = append(problems, fmt.Sprintf("%s: %s is %d%s, within the limit of %d: run `go test ./internal/archtest -update` to drop it from baseline.json", key, l.name, value, l.unit, l.max))
			case value <= l.max:
			case !listed:
				problems = append(problems, fmt.Sprintf("%s: %s is %d%s, over the limit of %d: %s", key, l.name, value, l.unit, l.max, l.fix))
				continue
			case value > was:
				problems = append(problems, fmt.Sprintf("%s: %s grew from %d to %d%s (limit %d): %s; never raise baseline.json to let it through", key, l.name, was, value, l.unit, l.max, l.fix))
				lowered[metric][key] = was
			case value < was:
				problems = append(problems, fmt.Sprintf("%s: %s fell from %d to %d%s: run `go test ./internal/archtest -update` to lower baseline.json", key, l.name, was, value, l.unit))
				lowered[metric][key] = value
			default:
				lowered[metric][key] = value
			}
		}
		for key := range allowed {
			if _, ok := got[metric][key]; !ok {
				problems = append(problems, fmt.Sprintf("%s: gone: run `go test ./internal/archtest -update` to drop it from baseline.json", key))
			}
		}
	}
	if *update {
		writeBaseline(t, lowered)
		return
	}
	slices.Sort(problems)
	for _, problem := range problems {
		t.Error(problem)
	}
}
