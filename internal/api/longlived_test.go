package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/server"
)

// A route that holds its transfer to the bandwidth ceiling sends a whole file
// for minutes, so the server's 30-second request timeout must not apply to it:
// the timeout would end the pacer's wait, and the download with it.
//
// Which routes those are is read from the code rather than listed: every
// handler that reaches the service's pace limiter, through any chain of the
// service's own methods, and every path New mounts it at. A new route to such
// a handler, or a second mount of one, fails here until server.LongLived
// covers it.
func TestEveryPacedRouteIsExemptFromTheRequestTimeout(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}

	// For each method on *service: the receiver methods it calls, and whether
	// it touches the receiver's pace limiter itself.
	calls := map[string]map[string]bool{}
	pacer := map[string]bool{}
	var routes *ast.BlockStmt
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if fn.Recv == nil {
				if fn.Name.Name == "New" {
					routes = fn.Body
				}
				continue
			}
			recv := serviceReceiver(fn)
			if recv == "" {
				continue
			}
			name := fn.Name.Name
			calls[name] = map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == recv {
					if sel.Sel.Name == "pace" {
						pacer[name] = true
					}
					calls[name][sel.Sel.Name] = true
				}
				return true
			})
		}
	}
	if routes == nil {
		t.Fatal("found no New to read the routes from")
	}

	reaches := map[string]bool{}
	var visit func(name string, seen map[string]bool) bool
	visit = func(name string, seen map[string]bool) bool {
		if pacer[name] {
			return true
		}
		if seen[name] {
			return false
		}
		seen[name] = true
		for callee := range calls[name] {
			if visit(callee, seen) {
				return true
			}
		}
		return false
	}
	for name := range calls {
		reaches[name] = visit(name, map[string]bool{})
	}

	var paced []string
	walkRoutes(routes, "/api", func(path, handler string) {
		if reaches[handler] {
			paced = append(paced, path)
		}
	})
	// Read nothing and this test would pass on any code: a renamed limiter or
	// a moved router must fail here rather than vouch for nothing.
	if len(paced) == 0 {
		t.Fatal("found no route that reaches the pace limiter; the test no longer reads the code it guards")
	}
	for _, path := range paced {
		exempt := false
		for _, prefix := range server.LongLived {
			if strings.HasPrefix(path, prefix) {
				exempt = true
			}
		}
		if !exempt {
			t.Errorf("%s is held to the bandwidth ceiling but not in server.LongLived: "+
				"the request timeout would cut its download off", path)
		}
	}
}

// serviceReceiver is the receiver's name when fn is a method on *service.
func serviceReceiver(fn *ast.FuncDecl) string {
	if len(fn.Recv.List) != 1 || len(fn.Recv.List[0].Names) != 1 {
		return ""
	}
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return ""
	}
	if id, ok := star.X.(*ast.Ident); !ok || id.Name != "service" {
		return ""
	}
	return fn.Recv.List[0].Names[0].Name
}

// walkRoutes calls found for each route registered in body: its full path,
// with every enclosing Route's prefix, and the name of the service method
// that handles it.
func walkRoutes(body ast.Node, prefix string, found func(path, handler string)) {
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		path, err := strconv.Unquote(lit.Value)
		if err != nil {
			return true
		}
		switch sel.Sel.Name {
		case "Route":
			if sub, ok := call.Args[1].(*ast.FuncLit); ok {
				walkRoutes(sub.Body, prefix+path, found)
				return false
			}
		case "Get", "Head", "Post", "Put", "Patch", "Delete":
			if h, ok := call.Args[len(call.Args)-1].(*ast.SelectorExpr); ok {
				found(prefix+path, h.Sel.Name)
			}
		}
		return true
	})
}
