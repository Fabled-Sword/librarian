package editions

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func put(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func isEPUB(name string) bool { return strings.HasSuffix(name, ".epub") }

// A deleted edition's file goes only when it is a regular file strictly
// inside its library root: a directory, a file outside the root, and the root
// itself are refused and left. A file already gone is not an error.
func TestADeletedEditionRemovesOnlyARegularFileInsideItsRoot(t *testing.T) {
	root := t.TempDir()
	book := filepath.Join(root, "Abraham Merritt", "Quisante", "Quisante.epub")
	put(t, book, "the book")
	outside := filepath.Join(t.TempDir(), "x.epub")
	put(t, outside, "not the library's")

	empty := filepath.Join(root, "Abraham Merritt", "Empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, refused := range []string{empty, outside, root} {
		if _, err := removeFile(quiet(), "remove", refused, root); err == nil {
			t.Errorf("%s was accepted for removal", refused)
		}
	}
	for _, kept := range []string{empty, outside} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s is gone: %v", kept, err)
		}
	}

	if n, err := removeFile(quiet(), "remove", book, root); err != nil || n != int64(len("the book")) {
		t.Fatalf("remove = %d, %v", n, err)
	}
	if _, err := os.Stat(book); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the book's file is still there: %v", err)
	}
	if n, err := removeFile(quiet(), "remove", book, root); err != nil || n != 0 {
		t.Errorf("removing it again = %d, %v; want nothing and no error", n, err)
	}
}

// A folder a deleted edition leaves is cleared only when what remains in it is
// no book's, and it takes an emptied author folder with it, stopping at the
// first folder still holding something and never reaching the root.
func TestAFolderADeletedEditionLeavesIsClearedOnlyWhenNoBookRemains(t *testing.T) {
	root := filepath.Join(t.TempDir(), "books")

	// Leftovers only: the folder goes, and its emptied author folder too.
	alone := filepath.Join(root, "Robert W. Chambers", "The King in Yellow")
	put(t, filepath.Join(alone, "metadata.opf"), "<package/>")
	put(t, filepath.Join(alone, "cover.jpg"), "jpeg")
	if !clearFolder(quiet(), alone, root, isEPUB) {
		t.Fatal("a folder holding only leftovers was kept")
	}
	if _, err := os.Stat(filepath.Join(root, "Robert W. Chambers")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the emptied author folder is still there")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("the library root was removed: %v", err)
	}

	// Another book in the folder: nothing in it goes.
	shared := filepath.Join(root, "David Lindsay", "A Voyage to Arcturus")
	put(t, filepath.Join(shared, "cover.jpg"), "jpeg")
	put(t, filepath.Join(shared, "Deathless.epub"), "another book")
	if clearFolder(quiet(), shared, root, isEPUB) {
		t.Error("a folder holding another book was cleared")
	}
	if _, err := os.Stat(filepath.Join(shared, "cover.jpg")); err != nil {
		t.Errorf("a file beside another book was removed: %v", err)
	}

	// The emptied book folder goes; an author folder holding another book stays.
	gone := filepath.Join(root, "Edgar Rice Burroughs", "The Moon Maid")
	put(t, filepath.Join(root, "Edgar Rice Burroughs", "The Monster Men", "The Monster Men.epub"), "another book")
	if err := os.MkdirAll(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	if n, err := dropEmptyFolders(quiet(), gone, root); err != nil || n != 1 {
		t.Errorf("dropped %d, %v; want only the emptied book folder", n, err)
	}
}

// The library root, and a folder beside it, are never removed however empty
// they are. "books-old" is a byte prefix neighbour of "books": the comparison
// is by path segment.
func TestTheLibraryRootAndWhatIsBesideItAreNeverDropped(t *testing.T) {
	root := filepath.Join(t.TempDir(), "books")
	beside := filepath.Join(filepath.Dir(root), "books-old")
	for _, d := range []string{root, beside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if gone, err := dropEmptyFolder(quiet(), d, root); err != nil || gone {
			t.Errorf("%s: gone = %v, %v; want it left alone", d, gone, err)
		}
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s was removed: %v", d, err)
		}
	}
}
