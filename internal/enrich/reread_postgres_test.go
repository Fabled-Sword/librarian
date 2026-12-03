package enrich

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/epubtest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Read it again from its own files, against a real database and a
// real folder: the copy leaves the record, the record stays for what else it
// is, and nothing a reader had is lost.

// onDisk points the library folder at a real directory and files edition in
// folder there, with its content file written and, when sidecar is not empty,
// a metadata.json beside it. The content file is not a readable book, so its
// tags name nobody and the sidecar is what speaks — the GraphicAudio case.
func (l *lib) onDisk(edition pgtype.UUID, folder, sidecar string) string {
	l.t.Helper()
	root := l.t.TempDir()
	l.Exec(`UPDATE root_folders SET path = $2 WHERE id = $1`, l.root, root)
	l.filedAs(edition, folder)
	dir := filepath.Join(root, folder)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		l.t.Fatal(err)
	}
	path := l.text(`SELECT media_files.current_path FROM media_files
	                  JOIN grouping_members ON grouping_members.media_file_id = media_files.id
	                  JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
	                 WHERE book_groupings.edition_id = $1 LIMIT 1`, edition)
	if err := os.WriteFile(path, []byte("not a book"), 0o644); err != nil {
		l.t.Fatal(err)
	}
	if sidecar != "" {
		if err := os.WriteFile(filepath.Join(dir, "metadata.json"), []byte(sidecar), 0o644); err != nil {
			l.t.Fatal(err)
		}
	}
	return dir
}

func (l *lib) reread(edition, user pgtype.UUID) (Rematch, error) {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	return svc.Reread(context.Background(), edition, user)
}

// A copy of one book catalogued under another book's record, which is also
// the real record of that other book's ebook.
func TestACopyReadAgainLeavesTheRecordAndKeepsItsReaderPostgres(t *testing.T) {
	l := newLib(t)
	montgomery := l.namedPerson("L. M. Montgomery")
	summer := l.shelfBook("Rilla of Ingleside", montgomery, 0)
	ebook := l.editionOf(summer)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '1905936')`, summer)
	l.setBy(summer, "title", "provider", "hardcover", false)

	// The The Outlaw of Torn copy, on that record.
	own := l.shelfBook("Rilla of Ingleside", montgomery, 0)
	theOutlawOfTorn := l.editionOf(own)
	l.Exec(`UPDATE edition_works SET work_id = $2 WHERE edition_id = $1`, theOutlawOfTorn, summer)
	l.Exec(`DELETE FROM works WHERE id = $1`, own)
	l.onDisk(theOutlawOfTorn, "The Outlaw of Torn", `{"title":"The Outlaw of Torn","authors":["Edgar Rice Burroughs"]}`)

	manager := l.reader("manager", "en")
	l.Exec(`UPDATE library_access SET can_manage = true WHERE user_id = $1`, manager)
	l.Exec(`INSERT INTO hardcover_links (edition_id, state, book_id, how) VALUES ($1, 'linked', 1905936, 'default')`, theOutlawOfTorn)
	l.Exec(`INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct, updated_at)
	        VALUES ($1, $2, 'seconds', '4200', 12.5, now())`, manager, theOutlawOfTorn)

	if _, err := l.reread(theOutlawOfTorn, manager); err != nil {
		t.Fatalf("reread: %v", err)
	}

	work := l.primaryWork(theOutlawOfTorn)
	if work == summer {
		t.Fatal("the The Outlaw of Torn copy is still on Rilla of Ingleside")
	}
	if got := l.title(work); got != "The Outlaw of Torn" {
		t.Errorf("title = %q, want the folder's", got)
	}
	if n := l.Count(`SELECT count(*)::int FROM work_contributors JOIN people ON people.id = work_contributors.person_id
	                 WHERE work_contributors.work_id = $1 AND people.name = 'Edgar Rice Burroughs'`, work); n != 1 {
		t.Error("the copy is not credited to the author its own sidecar names")
	}
	// The record stays, as the book it is, with the book that is really it.
	if got := l.primaryWork(ebook); got != summer {
		t.Error("the Summer War ebook left its record")
	}
	if got := l.providerID(summer); got != "1905936" {
		t.Errorf("Rilla of Ingleside's match = %q, want it untouched", got)
	}
	// What would pull it back is gone; nothing else is.
	if n := l.Count(`SELECT count(*)::int FROM hardcover_links WHERE edition_id = $1`, theOutlawOfTorn); n != 0 {
		t.Error("the Hardcover link still names Rilla of Ingleside: progress would go on posting there")
	}
	if got := l.text(`SELECT position_value FROM reading_positions WHERE user_id = $1 AND edition_id = $2`, manager, theOutlawOfTorn); got != "4200" {
		t.Errorf("the reader's place = %q, want it kept", got)
	}
	if n := l.Count(`SELECT count(*)::int FROM editions WHERE id = $1`, theOutlawOfTorn); n != 1 {
		t.Error("the copy itself was deleted")
	}
}

// The book a read copy leaves goes once no edition holds it, whatever record
// or want it carried: a book is on the shelf only because its files are.
func TestAReadCopysOldBookGoesWhenNoEditionHoldsItPostgres(t *testing.T) {
	l := newLib(t)
	burroughs := l.namedPerson("Edgar Rice Burroughs")
	theLostPrincess := l.shelfBook("The Lost Princess", burroughs, 0)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '7001')`, theLostPrincess)
	ed := l.editionOf(theLostPrincess)
	l.onDisk(ed, "The Oakdale Affair", `{"authors":["Edgar Rice Burroughs"]}`)
	manager := l.reader("manager", "en")
	l.Exec(`UPDATE library_access SET can_manage = true WHERE user_id = $1`, manager)

	if _, err := l.reread(ed, manager); err != nil {
		t.Fatalf("reread: %v", err)
	}
	if n := l.Count(`SELECT count(*)::int FROM works WHERE id = $1`, theLostPrincess); n != 0 {
		t.Error("the old book outlived its last copy")
	}
	if n := l.Count(`SELECT count(*)::int FROM editions WHERE id = $1`, ed); n != 1 {
		t.Error("the copy itself was deleted")
	}
}

// A book whose files name nobody is not taken off its record: there would be
// nothing to read it again from, and it would land on a work nothing can match.
func TestABookWhoseFilesNameNobodyIsNotReadAgainPostgres(t *testing.T) {
	l := newLib(t)
	montgomery := l.namedPerson("L. M. Montgomery")
	summer := l.shelfBook("Rilla of Ingleside", montgomery, 0)
	ed := l.editionOf(summer)
	l.onDisk(ed, "Untitled", "")
	manager := l.reader("manager", "en")

	_, err := l.reread(ed, manager)
	if !errors.Is(err, ErrNothingToReadFrom) {
		t.Fatalf("err = %v, want ErrNothingToReadFrom", err)
	}
	if got := l.primaryWork(ed); got != summer {
		t.Error("the book was moved although nothing could be read")
	}
}

// contentPath is where an edition's content file is.
func (l *lib) contentPath(edition pgtype.UUID) string {
	l.t.Helper()
	return l.text(`SELECT media_files.current_path FROM media_files
	                 JOIN grouping_members ON grouping_members.media_file_id = media_files.id
	                 JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
	                WHERE book_groupings.edition_id = $1 LIMIT 1`, edition)
}

// epubSaying writes a real EPUB at path whose package document names title
// and creator — what the book's own file says it is.
func (l *lib) epubSaying(path, title, creator string) {
	l.t.Helper()
	epubtest.WriteTitled(l.t, path, title, creator)
}

// THE LIVE CASE, second half: `L. M. Montgomery/Rilla of Ingleside/Rilla of Ingleside.mobi`
// is The Outlaw of Torn by Edgar Rice Burroughs inside, beside a metadata.json that says
// Rilla of Ingleside. Read again, it is the book its file says — not "The Summer
// War by Edgar Rice Burroughs", which is neither book and matches nothing.
func TestAMislabelledCopyIsReadAsTheBookItsFileSaysPostgres(t *testing.T) {
	l := newLib(t)
	montgomery := l.namedPerson("L. M. Montgomery")
	summer := l.shelfBook("Rilla of Ingleside", montgomery, 0)
	ed := l.editionOf(summer)
	l.onDisk(ed, "Rilla of Ingleside", `{"title":"Rilla of Ingleside","authors":["L. M. Montgomery"]}`)
	l.epubSaying(l.contentPath(ed), "The Outlaw of Torn", "Edgar Rice Burroughs")
	manager := l.reader("manager", "en")
	l.Exec(`UPDATE library_access SET can_manage = true WHERE user_id = $1`, manager)

	if _, err := l.reread(ed, manager); err != nil {
		t.Fatalf("reread: %v", err)
	}
	work := l.primaryWork(ed)
	if got := l.title(work); got != "The Outlaw of Torn" {
		t.Errorf("title = %q, want the file's own: the folder is the mislabel", got)
	}
	if n := l.Count(`SELECT count(*)::int FROM work_contributors JOIN people ON people.id = work_contributors.person_id
	                 WHERE work_contributors.work_id = $1 AND people.name = 'Edgar Rice Burroughs'`, work); n != 1 {
		t.Error("not credited to the author its file names")
	}
	if got := l.text(`SELECT source_kind FROM field_provenance
	                   WHERE entity_kind = 'work' AND entity_id = $1 AND field_name = 'title'`, work); got != "filetag" {
		t.Errorf("title provenance = %q, want it marked as the file's", got)
	}
}

// A file title that names the same book as its folder leaves the folder's,
// the cleaner of the two: the album of a dramatized adaptation carries its
// edition and part, and a title wearing them pairs with nothing.
func TestAFileTitleAgreeingWithItsFolderKeepsTheFoldersPostgres(t *testing.T) {
	l := newLib(t)
	montgomery := l.namedPerson("L. M. Montgomery")
	summer := l.shelfBook("Rilla of Ingleside", montgomery, 0)
	ed := l.editionOf(summer)
	l.onDisk(ed, "The Outlaw of Torn", "")
	l.epubSaying(l.contentPath(ed), "The Outlaw of Torn: Tenth Anniversary Edition", "Edgar Rice Burroughs")
	manager := l.reader("manager", "en")
	l.Exec(`UPDATE library_access SET can_manage = true WHERE user_id = $1`, manager)

	if _, err := l.reread(ed, manager); err != nil {
		t.Fatalf("reread: %v", err)
	}
	if got := l.title(l.primaryWork(ed)); got != "The Outlaw of Torn" {
		t.Errorf("title = %q, want the folder's", got)
	}
}

// beyondThirty is a shelf where the wrong book won: the prose novel's EPUB, filed in a
// folder named after the graphic novel's record it was matched to,
// holding that record's ISBN from a metadata.json another tool wrote.
func beyondThirty(l *lib) (ed, vol2, manager, burroughs pgtype.UUID) {
	l.t.Helper()
	burroughs = l.namedPerson("Edgar Rice Burroughs")
	graphic := providers.CatalogueBook{ID: "429287", Title: "Beyond Thirty, Vol. 2", Readers: 50,
		Identifiers: []providers.Identifier{{Scheme: "isbn13", Value: "9780000000330"}}}
	l.stored(graphic, burroughs)
	vol2 = l.shelfBook("Beyond Thirty, Vol. 2", burroughs, 0)
	l.holding(vol2, graphic)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'isbn13', '9780000000330')`, vol2)
	l.setBy(vol2, "title", "provider", "hardcover", false)
	ed = l.editionOf(vol2)
	l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'isbn13', '9780000000330')`, ed)
	l.onDisk(ed, "Beyond Thirty, Vol. 2",
		`{"title":"Edgar Rice Burroughs's Beyond Thirty Volume 3","authors":["Edgar Rice Burroughs"],"isbn":"9780000000330"}`)
	l.epubSaying(l.contentPath(ed), "Beyond Thirty (Prose Version)", "Edgar Rice Burroughs")
	// Its sibling, more read than either, which agrees with "Beyond Thirty"
	// once the volume comes off: the press must not land here.
	l.stored(providers.CatalogueBook{ID: "429286", Title: "Beyond Thirty, Vol. 1", Readers: 900,
		Identifiers: []providers.Identifier{{Scheme: "isbn13", Value: "9780000000378"}}}, burroughs)
	manager = l.reader("manager", "en")
	l.Exec(`UPDATE library_access SET can_manage = true WHERE user_id = $1`, manager)
	return ed, vol2, manager, burroughs
}

// THE LIVE CASE. Read again, it went straight back to Vol. 2 on the
// ISBN it shared with the record. Now the ISBN is set aside, remembered as
// another book's, and the record is refused for this copy, so it is looked up
// by its own title and takes the prose novel's record.
func TestAPersonsReadAgainDoesNotGoBackToTheRecordItLeftPostgres(t *testing.T) {
	l := newLib(t)
	ed, vol2, manager, burroughs := beyondThirty(l)
	l.stored(providers.CatalogueBook{ID: "8800", Title: "Beyond Thirty", Readers: 400}, burroughs)

	r, err := l.reread(ed, manager)
	if err != nil {
		t.Fatalf("reread: %v", err)
	}
	if len(r.SetAside) != 1 || r.SetAside[0] != "9780000000330" {
		t.Errorf("set aside = %v, want Vol. 2's ISBN, so the person is told", r.SetAside)
	}
	work := l.primaryWork(ed)
	if work == vol2 {
		t.Fatal("the prose novel went back to Beyond Thirty, Vol. 2")
	}
	if got := l.providerID(work); got != "8800" {
		t.Errorf("matched to %q, want the prose novel's record (8800); outcome %q", got, r.Outcome)
	}
	if n := l.Count(`SELECT count(*)::int FROM edition_identifiers WHERE edition_id = $1`, ed); n != 0 {
		t.Errorf("the copy still holds %d identifier(s): the next lookup pairs on them first", n)
	}
	if got := l.text(`SELECT verdict FROM identifier_verdicts WHERE edition_id = $1 AND value = '9780000000330'`, ed); got != "another_book" {
		t.Errorf("verdict = %q, want another_book: without it the next scan claims the sidecar's ISBN again", got)
	}
	if n := l.Count(`SELECT count(*)::int FROM record_refusals
	                 WHERE edition_id = $1 AND provider = 'hardcover' AND record_id = '429287' AND refused_by = $2`, ed, manager); n != 1 {
		t.Error("the refused record is not remembered against the copy, by the person who refused it")
	}
	// The record stays for what it is.
	if n := l.Count(`SELECT count(*)::int FROM bibliography_books WHERE external_id = '429287'`); n != 1 {
		t.Error("Vol. 2's record is no longer stored to match a copy of Vol. 2 against")
	}
}

// With nothing else to match, it stays unmatched — and the scheduled pass,
// which pairs by title among the author's books, does not put it back either:
// the folder still says "Beyond Thirty, Vol. 2" and the file "Beyond Thirty", and
// both agree with the record by title.
func TestARefusedRecordIsNotMatchedAgainByTheScheduledPassPostgres(t *testing.T) {
	l := newLib(t)
	ed, vol2, manager, _ := beyondThirty(l)

	if _, err := l.reread(ed, manager); err != nil {
		t.Fatalf("reread: %v", err)
	}
	l.adopt()
	work := l.primaryWork(ed)
	if work == vol2 || l.providerID(work) == "429287" {
		t.Fatal("the scheduled pass matched the copy back to the record a person refused")
	}
	if got := l.providerID(work); got == "429286" {
		t.Fatal("the copy went to Beyond Thirty, Vol. 1: a sibling agreeing only as the refused record did")
	}
	if got := l.title(work); got != "Beyond Thirty" {
		t.Errorf("title = %q, want the file's own: the folder only repeats the refused record", got)
	}
}

// The file-title check's own read again settles nothing a person has not: the
// copy keeps its identifiers and no record is refused (Children of the
// Nameless's file carries The Lost Princess's ISBN, and that is a person's call).
func TestTheEnginesReadAgainSetsNothingAsidePostgres(t *testing.T) {
	l := newLib(t)
	ed, _, _, _ := beyondThirty(l)
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}

	r, err := svc.rereadUnattended(context.Background(), ed)
	if err != nil {
		t.Fatalf("reread: %v", err)
	}
	if len(r.SetAside) != 0 {
		t.Errorf("set aside = %v, want nothing", r.SetAside)
	}
	if n := l.Count(`SELECT count(*)::int FROM record_refusals WHERE edition_id = $1`, ed); n != 0 {
		t.Error("the engine refused a record on its own")
	}
	if n := l.Count(`SELECT count(*)::int FROM identifier_verdicts WHERE edition_id = $1`, ed); n != 0 {
		t.Error("the engine set an identifier aside on its own")
	}
}
