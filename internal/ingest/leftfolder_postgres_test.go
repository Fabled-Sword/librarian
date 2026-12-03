package ingest

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A "different author" claim stands while the book is in the folder that made
// it, and goes once the book has left. A review queue could hold a card
// per folder each ebook had passed through; only the
// folder a book is in now can still be right about it.
func TestAnAuthorClaimGoesWhenTheBookLeavesItsFolderPostgres(t *testing.T) {
	l := newGoneLib(t)
	ctx := context.Background()

	edition := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.lib)
	group := l.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)
	// The book is in Burroughs's The Monster Men folder now, and the same bytes are
	// also in Montgomery's Anne of Avonlea folder (one payload, two folders, one
	// edition).
	file := l.payload("the monster men", "0",
		filepath.Join(l.dir, "Edgar Rice Burroughs", "The Monster Men", "The Monster Men.epub"),
		filepath.Join(l.dir, "L. M. Montgomery", "Anne of Avonlea", "Anne of Avonlea.epub"))
	l.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
	        VALUES ($1, $2, 0, 'content')`, group, file)

	claim := func(folder string) pgtype.UUID {
		return l.One(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
		              VALUES ($1, 'edition', $2, $3, 'author_provenance_mismatch', 'warning', '{}') RETURNING id`,
			l.lib, edition, "author_provenance:"+folder)
	}
	left := claim("Jules Verne/Doctor Ox and Other Stories")
	here := claim("Edgar Rice Burroughs/The Monster Men")
	copyHere := claim("L. M. Montgomery/Anne of Avonlea")
	// A folder whose name only BEGINS like the one the book is in. The
	// comparison is the whole folder, so this one has been left too.
	prefix := claim("Edgar Rice Burroughs/The Monster Men vol 2")

	n, err := dbq.New(l.pool).WithdrawAuthorAlertsForFoldersLeft(ctx, l.lib)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 2 {
		t.Errorf("withdrew %d claims, want the two about folders the book is not in", n)
	}
	open := func(id pgtype.UUID) bool {
		t.Helper()
		var o bool
		if err := l.pool.QueryRow(ctx, `SELECT resolved_at IS NULL FROM metadata_alerts WHERE id = $1`, id).Scan(&o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	if open(left) {
		t.Error("the claim about the folder the book left is still open")
	}
	if open(prefix) {
		t.Error("a folder whose name merely starts like the book's kept its claim")
	}
	// The control: the folder the book is in keeps its claim — that is its
	// own scan's to settle, and without this the sweep could close everything.
	if !open(here) {
		t.Error("the claim about the folder the book is in was withdrawn")
	}
	if !open(copyHere) {
		t.Error("the claim about a folder still holding a copy of the book was withdrawn")
	}
}

// An alert about a book that has been deleted goes with it. A
// queue could hold cards about editions a merge had folded away; their
// book page said "No such book" and nothing could ever close them.
func TestDeletingABookWithdrawsItsAlertsPostgres(t *testing.T) {
	l := newGoneLib(t)
	ctx := context.Background()

	gone := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.lib)
	kept := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.lib)
	alert := func(edition pgtype.UUID) pgtype.UUID {
		return l.One(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
		              VALUES ($1, 'edition', $2, 'format', 'misfiled_format', 'warning', '{}') RETURNING id`,
			l.lib, edition)
	}
	goneAlert, keptAlert := alert(gone), alert(kept)

	l.Exec(`DELETE FROM editions WHERE id = $1`, gone)

	var resolution *string
	if err := l.pool.QueryRow(ctx, `SELECT resolution FROM metadata_alerts WHERE id = $1`, goneAlert).Scan(&resolution); err != nil {
		t.Fatal(err)
	}
	if resolution == nil || *resolution != "withdrawn" {
		t.Errorf("the deleted book's alert has resolution %v, want withdrawn", resolution)
	}
	// The control: a book that is still here keeps its card.
	if err := l.pool.QueryRow(ctx, `SELECT resolution FROM metadata_alerts WHERE id = $1`, keptAlert).Scan(&resolution); err != nil {
		t.Fatal(err)
	}
	if resolution != nil {
		t.Errorf("a book still on the shelf had its alert closed: %v", *resolution)
	}
}

// A "folder holds a copy of this book" claim stands while a file of the book
// is recorded in two folders, and goes once it is not. Books
// kept theirs after the copies were deleted:
// nothing scans a deleted folder, and an incremental scan passes over the
// book's own unchanged one.
func TestAFolderCardGoesOnceNoCopyIsElsewherePostgres(t *testing.T) {
	l := newGoneLib(t)
	ctx := context.Background()

	book := func(name string, paths ...string) pgtype.UUID {
		t.Helper()
		edition := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.lib)
		group := l.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
		                VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)
		file := l.payload(name, "0", paths...)
		l.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
		        VALUES ($1, $2, 0, 'content')`, group, file)
		return l.One(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
		              VALUES ($1, 'edition', $2, 'folders', 'scan_warning', 'warning', '{}') RETURNING id`, l.lib, edition)
	}
	// The copy's folder was deleted and its path forgotten: one folder left.
	gone := book("korak", filepath.Join(l.dir, "Edgar Rice Burroughs", "The Return of Tarzan", "069 - Interlude 9 - Korak.mp3"))
	// Two names for one payload in ONE folder: the tidy pass's, not this claim.
	sameFolder := book("fog",
		filepath.Join(l.dir, "George Eliot", "Middlemarch", "Middlemarch.mobi"),
		filepath.Join(l.dir, "George Eliot", "Middlemarch", "Middlemarch copy.mobi"))
	// The control: a copy really is still in another folder.
	shared := book("rhythm",
		filepath.Join(l.dir, "Edgar Rice Burroughs", "The Son of Tarzan", "The Son of Tarzan.epub"),
		filepath.Join(l.dir, "Edgar Rice Burroughs", "The Son of Tarzan (4 of 6)", "The Son of Tarzan.epub"))

	n, err := dbq.New(l.pool).WithdrawFolderCardsNoLongerShared(ctx, l.lib)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 2 {
		t.Errorf("withdrew %d cards, want the two whose book has no copy in another folder", n)
	}
	open := func(id pgtype.UUID) bool {
		t.Helper()
		var o bool
		if err := l.pool.QueryRow(ctx, `SELECT resolved_at IS NULL FROM metadata_alerts WHERE id = $1`, id).Scan(&o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	if open(gone) {
		t.Error("the card about a deleted copy's folder is still open")
	}
	if open(sameFolder) {
		t.Error("two names in one folder kept a card about another folder")
	}
	if !open(shared) {
		t.Error("the card about a copy still in another folder was withdrawn")
	}
}
