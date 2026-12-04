package scan

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// THE LIBRARY IS READ IN PLACE. The program that files books owns the library
// folders, and Librarian never moves, renames, rewrites or deletes what it
// put there; library files are often hardlinks to downloads still seeding.
//
// writers are the only packages that may change anything on disk, each for a
// reason that keeps the library whole:
var writers = map[string]string{
	// metadata.opf beside a book: one of Librarian's own where there is none,
	// and only additions to one another program wrote.
	"internal/sidecar": "writes a metadata.opf",
	// "Delete this edition", files included: an admin's explicit choice.
	"internal/editions": "deletes an edition an admin chose to delete",
	// Covers and other derived pictures, in the data folder, never a library's.
	"internal/assets": "stores pictures in the data folder",
	// The key the stored credentials are sealed with, made once, in the data
	// folder beside the pictures.
	"internal/secret": "writes secret.key into the data folder",
	// Writes EPUBs for tests to read.
	"internal/epubtest": "test fixtures",
}

// writeCalls are the calls that change a filesystem, by the import path of
// their package.
var writeCalls = map[string]map[string]bool{
	"os": set("Chmod", "Chown", "Chtimes", "CopyFS", "Create", "CreateTemp", "Lchown",
		"Link", "Mkdir", "MkdirAll", "MkdirTemp", "OpenFile", "OpenRoot", "Remove",
		"RemoveAll", "Rename", "Symlink", "Truncate", "WriteFile"),
	"io/ioutil":             set("TempDir", "TempFile", "WriteFile"),
	"syscall":               set("Chmod", "Chown", "Link", "Mkdir", "Open", "Rename", "Rmdir", "Symlink", "Truncate", "Unlink", "Utimes"),
	"golang.org/x/sys/unix": set("Chmod", "Link", "Mkdir", "Open", "Openat", "Rename", "Renameat", "Rmdir", "Symlink", "Truncate", "Unlink", "Unlinkat", "Utimes"),
}

func set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// diskWrites lists the calls in one Go source that change a filesystem, under
// whatever name the file imports each package as.
func diskWrites(fset *token.FileSet, f *ast.File) []string {
	local := map[string]string{}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if writeCalls[path] == nil {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		local[name] = path
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if path, ok := local[pkg.Name]; ok && writeCalls[path][sel.Sel.Name] {
			out = append(out, fset.Position(sel.Pos()).String()+": "+path+"."+sel.Sel.Name)
		}
		return true
	})
	return out
}

// Nothing outside the writers changes anything on disk: a scan, enrichment and
// every pass read the library and write only to the database.
func TestOnlyTheWritersChangeAnythingOnDisk(t *testing.T) {
	fset := token.NewFileSet()
	var found []string
	writing := map[string]bool{}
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
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			calls := diskWrites(fset, f)
			if len(calls) == 0 {
				return nil
			}
			pkg := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(path)), "../../")
			if _, ok := writers[pkg]; ok {
				writing[pkg] = true
				return nil
			}
			found = append(found, calls...)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if walked < 100 {
		t.Fatalf("walked %d Go files; the walk is not reaching the source", walked)
	}
	sort.Strings(found)
	for _, f := range found {
		t.Errorf("%s changes the disk outside the packages allowed to", f)
	}
	// A writer that no longer writes is an entry to remove, so the list stays
	// the list of what does.
	for pkg := range writers {
		if !writing[pkg] {
			t.Errorf("%s is listed as a writer and writes nothing", pkg)
		}
	}
}
