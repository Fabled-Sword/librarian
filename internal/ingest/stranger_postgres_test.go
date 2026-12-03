package ingest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/epubtest"
)

// A folder holding another book, scanned for real: both books are
// catalogued, each with its own file, and nothing on disk moves.
func TestAFolderHoldingAnotherBookCataloguesBothInPlacePostgres(t *testing.T) {
	l := newGoneLib(t)
	l.Exec(`UPDATE libraries SET format = 'ebook' WHERE id = $1`, l.lib)
	dir := filepath.Join(l.dir, "E. Nesbit", "Five Children and It")
	own := filepath.Join(dir, "Five Children and It.epub")
	other := filepath.Join(dir, "The Phoenix and the Carpet.epub")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	epubtest.WriteTitled(t, own, "Five Children and It", "E. Nesbit")
	epubtest.WriteTitled(t, other, "The Phoenix and the Carpet", "E. Nesbit")
	// Settled: a scan passes over files written in the last few seconds.
	settled := time.Now().Add(-time.Hour)
	for _, p := range []string{own, other, dir} {
		if err := os.Chtimes(p, settled, settled); err != nil {
			t.Fatal(err)
		}
	}

	r := Runner{Pool: l.pool, Target: Target{LibraryID: l.lib, RootFolderID: l.root, Format: "ebook"}}
	rep, err := r.Scan(context.Background(), l.dir)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(rep.Errors) != 0 {
		t.Fatalf("scan errors: %+v", rep.Errors)
	}

	// Each file is a member of exactly one book, and the two books differ.
	bookOf := func(path string) string {
		t.Helper()
		var g string
		if err := l.pool.QueryRow(context.Background(), `
			SELECT coalesce(string_agg(gm.grouping_id::text, ','), '')
			  FROM grouping_members gm JOIN media_files mf ON mf.id = gm.media_file_id
			 WHERE mf.current_path = $1`, path).Scan(&g); err != nil {
			t.Fatalf("book of %s: %v", path, err)
		}
		return g
	}
	a, b := bookOf(own), bookOf(other)
	if a == "" || b == "" || a == b {
		t.Fatalf("books = %q and %q, want each file in a book of its own", a, b)
	}
	for _, want := range []string{"Five Children and It", "The Phoenix and the Carpet"} {
		if n := l.Count(`SELECT count(*)::int FROM works WHERE title = $1`, want); n != 1 {
			t.Errorf("%d works titled %q, want 1", n, want)
		}
	}
	// Nothing moved: both files are where they were, and no folder was made.
	for _, p := range []string{own, other} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s is not where it was filed: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(l.dir, "E. Nesbit", "The Phoenix and the Carpet")); !os.IsNotExist(err) {
		t.Errorf("a folder was made for the other book: %v", err)
	}

	// A second scan finds the same two books and founds no third.
	if _, err := r.Scan(context.Background(), l.dir); err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if n := l.Count(`SELECT count(*)::int FROM book_groupings`); n != 2 {
		t.Errorf("%d books after a second scan, want the same 2", n)
	}
}
