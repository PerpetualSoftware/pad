package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoTestSwapsTimeLocal guards against mutating the global time.Local after
// process startup. Runtime timers call time.Now (which reads time.Local), so
// any assignment after TestMain races with concurrent goroutines under -race.
// Only a top-level TestMain in a _test.go file may pin time.Local once before
// tests start.
func TestNoTestSwapsTimeLocal(t *testing.T) {
	fset := token.NewFileSet()
	allowed := 0

	for _, root := range []string{filepath.Join("..", "..", "cmd"), filepath.Join("..", "..", "internal")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Contains(src, []byte(".Local")) {
				return nil
			}
			f, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Errorf("%s: parse failed: %v", path, err)
				return nil
			}
			disallowed, nAllowed := findTimeLocalWrites(fset, f, strings.HasSuffix(path, "_test.go"))
			allowed += nAllowed
			for _, pos := range disallowed {
				t.Errorf("%s:%d: writes or takes address of time.Local outside TestMain; pin time.Local once in TestMain instead", pos.Filename, pos.Line)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}

	if allowed == 0 {
		t.Fatal("found zero allowed time.Local assignments in TestMain; guard walk paths may be wrong")
	}
}

// findTimeLocalWrites inspects a parsed Go file and returns the positions of
// every assignment to time.Local and every &time.Local expression outside a
// top-level TestMain function in a _test.go file, along with the count of
// allowed TestMain assignments.
func findTimeLocalWrites(fset *token.FileSet, f *ast.File, isTestFile bool) (disallowed []token.Position, allowed int) {
	timeNames := map[string]bool{}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil || p != "time" {
			continue
		}
		name := "time"
		if imp.Name != nil {
			name = imp.Name.Name
		}
		if name != "_" && name != "." {
			timeNames[name] = true
		}
	}
	if len(timeNames) == 0 {
		return nil, 0
	}

	var stack []ast.Node
	inTopLevelTestMain := func() bool {
		if !isTestFile {
			return false
		}
		for i := len(stack) - 1; i >= 0; i-- {
			switch fn := stack[i].(type) {
			case *ast.FuncDecl:
				return fn.Recv == nil && fn.Name.Name == "TestMain"
			case *ast.FuncLit:
				return false
			}
		}
		return false
	}

	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)

		switch node := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range node.Lhs {
				if isTimeLocalExpr(lhs, timeNames) {
					if inTopLevelTestMain() {
						allowed++
					} else {
						disallowed = append(disallowed, fset.Position(lhs.Pos()))
					}
				}
			}
		case *ast.UnaryExpr:
			if node.Op == token.AND && isTimeLocalExpr(node.X, timeNames) {
				if !inTopLevelTestMain() {
					disallowed = append(disallowed, fset.Position(node.Pos()))
				}
			}
		}
		return true
	})

	return disallowed, allowed
}

func isTimeLocalExpr(expr ast.Expr, timeNames map[string]bool) bool {
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}
		expr = paren.X
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Local" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && timeNames[id.Name]
}
