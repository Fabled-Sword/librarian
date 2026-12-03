package scanner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// scanTree writes one small MP3 at each path under a fresh root, ages the
// tree past the settle window, and scans it.
func scanTree(t *testing.T, files ...string) []DirectoryScan {
	t.Helper()
	root := t.TempDir()
	body := albumMP3("Book")
	for _, f := range files {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		data := body
		if strings.HasSuffix(f, ".jpg") {
			data = []byte("not really a jpeg")
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	settle(root)
	dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	return dirs
}

// A real "Through the Looking-Glass and What Alice Found There": five disc
// folders and a Scans folder under one release, catalogued as five books.
func TestDiscFoldersAreOneBook(t *testing.T) {
	const book = "Lewis Carroll - A Tangled Tale [FLAC]"
	var files []string
	for _, n := range []string{"2", "10", "1", "3"} {
		files = append(files, filepath.Join(book, "A Tangled Tale [CD"+n+"]", "Knots & Answers [CD"+n+"].mp3"))
	}
	files = append(files, filepath.Join(book, "Scans", "Book_Front.jpg"))

	dirs := scanTree(t, files...)
	if len(dirs) != 1 {
		var got []string
		for _, d := range dirs {
			got = append(got, d.Dir)
		}
		t.Fatalf("want one book, got %d: %q", len(dirs), got)
	}
	d := dirs[0]
	if d.Dir != book {
		t.Errorf("the book is %q, want the release folder %q", d.Dir, book)
	}
	if len(d.Audio) != 4 {
		t.Fatalf("want every disc's audio, got %d files", len(d.Audio))
	}
	var order []string
	for _, f := range d.Candidate().Files {
		order = append(order, filepath.Base(f.Path))
	}
	for i, n := range []string{"1", "2", "3", "10"} {
		if !strings.Contains(order[i], "[CD"+n+"]") {
			t.Fatalf("discs out of order: %q", order)
		}
	}
	if len(d.Images) != 1 || filepath.Base(d.Images[0]) != "Book_Front.jpg" {
		t.Errorf("the Scans jacket should be the book's, got %q", d.Images)
	}
}

func TestDiscNamesAreRecognised(t *testing.T) {
	for _, name := range []string{"CD1", "CD 02", "Disc 3", "disk_4", "Book [CD5]", "Book - Disc 6 of 9", "Book (Disc 7)"} {
		dirs := scanTree(t, filepath.Join("Author", "Book", name, "a.mp3"), filepath.Join("Author", "Book", "CD99", "b.mp3"))
		if len(dirs) != 1 || dirs[0].Dir != filepath.Join("Author", "Book") {
			t.Errorf("%q: not folded into its book", name)
		}
	}
}

// A part folder holding a stretch of the book its parent names is folded like
// a disc — both shapes seen in real downloads.
func TestPartFoldersOfOneBookAreOneBook(t *testing.T) {
	for _, tc := range []struct{ book, part string }{
		{"The Beasts of Tarzan", "Part %d"},
		{"The Monster Men GA", "The Monster Men Part 0%d"},
	} {
		var files []string
		for n := 1; n <= 3; n++ {
			files = append(files, filepath.Join("Edgar Rice Burroughs", tc.book, fmt.Sprintf(tc.part, n), fmt.Sprintf("Chapter %d.mp3", n)))
		}
		dirs := scanTree(t, files...)
		if len(dirs) != 1 || dirs[0].Dir != filepath.Join("Edgar Rice Burroughs", tc.book) {
			t.Errorf("%s: want one book, got %d", tc.book, len(dirs))
		}
	}
}

// Parts that name a title of their own are separately published volumes.
func TestPartFoldersStayApart(t *testing.T) {
	dirs := scanTree(t,
		filepath.Join("Edgar Rice Burroughs", "Barsoom", "1, part 2 - A Princess of Mars (2 of 3)", "a.mp3"),
		filepath.Join("Edgar Rice Burroughs", "Barsoom", "1, part 3 - A Princess of Mars (3 of 3)", "b.mp3"),
	)
	if len(dirs) != 2 {
		t.Fatalf("parts were folded together: %d books", len(dirs))
	}
}

// A parent holding its own book beside disc folders is not a disc set, and
// two folders claiming one disc are two copies. Both are left as found.
func TestAmbiguousDiscsAreLeftAlone(t *testing.T) {
	dirs := scanTree(t,
		filepath.Join("A", "Book", "Book.mp3"),
		filepath.Join("A", "Book", "CD1", "a.mp3"),
	)
	if len(dirs) != 2 {
		t.Errorf("a parent with its own audio: want 2 books, got %d", len(dirs))
	}
	dirs = scanTree(t,
		filepath.Join("A", "Book", "CD1", "a.mp3"),
		filepath.Join("A", "Book", "Disc 1", "b.mp3"),
	)
	if len(dirs) != 2 {
		t.Errorf("two first discs: want 2 books, got %d", len(dirs))
	}
}

// A disc folder straight under the library root has no book above it.
func TestADiscInTheRootIsNotFoldedIntoTheRoot(t *testing.T) {
	dirs := scanTree(t, filepath.Join("CD1", "a.mp3"), filepath.Join("CD2", "b.mp3"))
	if len(dirs) != 2 {
		t.Errorf("want each disc left standing, got %d books", len(dirs))
	}
}

// `Captain Blood/Abridged` and `/Unabridged` are two recordings of the book
// the parent names, not two books called Abridged and Unabridged.
func TestAnEditionFolderIsNamedByItsParent(t *testing.T) {
	const book = "Adventure Classics/Sabatini/18 - Captain Blood"
	for _, leaf := range []string{"Abridged", "Unabridged", "[Unabridged]", "Full Cast"} {
		d := DirectoryScan{Dir: book + "/" + leaf}
		// The parent's own decorations are ParseName's business; what matters
		// here is that the title is the parent's, not the qualifier.
		if got := d.BookTitle(); !strings.HasPrefix(got, "Captain Blood") {
			t.Errorf("%s: title %q, want the parent's Captain Blood", leaf, got)
		}
		if got, want := d.BookName().Edition, strings.Trim(leaf, "[]"); got != want {
			t.Errorf("%s: edition %q, want %q", leaf, got, want)
		}
	}
	// A qualifier with nothing above it is all the name there is.
	if got := (DirectoryScan{Dir: "Abridged"}).DirTitle(); got != "Abridged" {
		t.Errorf("a top-level Abridged folder: %q", got)
	}
	// Bonus material is not an edition of the book.
	if got := (DirectoryScan{Dir: "Author/Book/Bonus"}).DirTitle(); got != "Bonus" {
		t.Errorf("a Bonus folder was read as its parent: %q", got)
	}
}
