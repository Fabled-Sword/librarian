package sched

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// timedWaits lists the timed waits written by hand in one Go source: calls to
// time.NewTimer, time.After or time.Sleep, under whatever name the file
// imports the time package as.
func timedWaits(fset *token.FileSet, f *ast.File) []string {
	name := ""
	for _, imp := range f.Imports {
		if path, _ := strconv.Unquote(imp.Path.Value); path == "time" {
			name = "time"
			if imp.Name != nil {
				name = imp.Name.Name
			}
		}
	}
	if name == "" || name == "_" {
		return nil
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != name {
			return true
		}
		switch sel.Sel.Name {
		case "NewTimer", "After", "Sleep":
			out = append(out, fset.Position(call.Pos()).String()+": time."+sel.Sel.Name)
		}
		return true
	})
	return out
}

// Every timed wait in the service is Sleep. A timer in a select of its own is
// how a wait comes to miss the context, and then stopping the service waits
// out the pause.
func TestEveryTimedWaitIsSleep(t *testing.T) {
	fset := token.NewFileSet()
	var found []string
	walked := 0
	for _, top := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			walked++
			if filepath.ToSlash(path) == "../../internal/sched/sched.go" {
				return nil // Sleep itself
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			found = append(found, timedWaits(fset, f)...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if walked < 150 {
		t.Fatalf("walked %d Go files; the source tree was not where this test looks", walked)
	}
	if len(found) > 0 {
		t.Errorf("timed waits written by hand; use sched.Sleep:\n%s", strings.Join(found, "\n"))
	}
}

// The guard sees the shapes it forbids, under the package's own name and
// under a name the file gives it.
func TestTimedWaitsSeesAHandWrittenTimer(t *testing.T) {
	for _, c := range []struct {
		src  string
		want int
	}{
		{`package p
import "time"
func f() { t := time.NewTimer(1); <-time.After(2); time.Sleep(3); _ = t; _ = time.Now() }`, 3},
		{`package p
import clock "time"
func f() { clock.Sleep(1) }`, 1},
		{`package p
import "context"
func f(time context.Context) { _ = time }`, 0},
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "p.go", c.src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if got := timedWaits(fset, f); len(got) != c.want {
			t.Errorf("found %v in\n%s\nwant %d", got, c.src, c.want)
		}
	}
}
