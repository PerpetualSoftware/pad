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

func TestFindTimeLocalWrites(t *testing.T) {
	cases := []struct {
		name           string
		isTestFile     bool
		src            string
		wantDisallowed int
		wantAllowed    int
	}{
		{
			name:       "plain assignment",
			isTestFile: true,
			src: `package p
import "time"
func TestX() { time.Local = time.UTC }`,
			wantDisallowed: 1,
		},
		{
			name:       "tuple assignment",
			isTestFile: true,
			src: `package p
import "time"
func TestX() {
	var old *time.Location
	old, time.Local = time.Local, time.UTC
	_ = old
}`,
			wantDisallowed: 1,
		},
		{
			name:       "aliased import",
			isTestFile: true,
			src: `package p
import tm "time"
func TestX() { tm.Local = tm.UTC }`,
			wantDisallowed: 1,
		},
		{
			name:       "address of time.Local",
			isTestFile: true,
			src: `package p
import "time"
func TestX() { p := &time.Local; _ = p }`,
			wantDisallowed: 1,
		},
		{
			name:       "assignment in cleanup closure",
			isTestFile: true,
			src: `package p
import (
	"testing"
	"time"
)
func TestX(t *testing.T) {
	old := time.Local
	t.Cleanup(func() { time.Local = old })
}`,
			wantDisallowed: 1,
		},
		{
			name:       "allowed TestMain assignment",
			isTestFile: true,
			src: `package p
import (
	"testing"
	"time"
)
func TestMain(m *testing.M) {
	time.Local = time.FixedZone("Machine", -12*3600)
}`,
			wantDisallowed: 0,
			wantAllowed:    1,
		},
		{
			name:       "TestMain in non-test file is disallowed",
			isTestFile: false,
			src: `package p
import "time"
func TestMain() { time.Local = time.UTC }`,
			wantDisallowed: 1,
		},
		{
			name:       "read is not reported",
			isTestFile: true,
			src: `package p
import "time"
func TestX() {
	loc := time.Local
	_ = loc
}`,
			wantDisallowed: 0,
			wantAllowed:    0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "sample.go", tc.src, 0)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			disallowed, allowed := findTimeLocalWrites(fset, f, tc.isTestFile)
			if len(disallowed) != tc.wantDisallowed || allowed != tc.wantAllowed {
				t.Fatalf("got disallowed=%d (%v) allowed=%d; want disallowed=%d allowed=%d",
					len(disallowed), disallowed, allowed, tc.wantDisallowed, tc.wantAllowed)
			}
		})
	}
}
