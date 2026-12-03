package enrich

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/epubtest"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// A matched book whose own file names another book, carded.

// epubSays gives an edition's one content file a real EPUB on disk that says
// it is title, by creator — the check opens it, so a path alone is not enough.
func (l *lib) epubSays(edition pgtype.UUID, title, creator string) {
	l.t.Helper()
	path := filepath.Join(l.t.TempDir(), "book.epub")
	epubtest.WriteTitled(l.t, path, title, creator)
	l.Exec(`UPDATE media_files SET current_path = $2
	        WHERE media_files.id IN (
	            SELECT media_file_id FROM grouping_members
	            JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
	            WHERE book_groupings.edition_id = $1)`, edition, path)
}

// matchedBook is a shelf book linked to a provider record, which is the only
// kind the check asks about.
func (l *lib) matchedBook(title, author, record string) pgtype.UUID {
	l.t.Helper()
	work := l.shelfBook(title, l.namedPerson(author), 0)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2)`, work, record)
	return l.editionOf(work)
}

func (l *lib) openMismatchCards(edition pgtype.UUID) int {
	l.t.Helper()
	return l.Count(`SELECT count(*)::int FROM metadata_alerts
	                WHERE entity_id = $1 AND kind = 'catalogue_mismatch' AND resolved_at IS NULL`, edition)
}

func (l *lib) checkFileTitles() FileTitleReport {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	rep := svc.CheckFileTitles(context.Background())
	if rep.Error != "" {
		l.t.Fatalf("check: %s", rep.Error)
	}
	return rep
}

// THE LIVE CASE, and each innocent reading beside it in one shelf, so a rule
// loosened to catch the first cannot quietly start catching the others.
func TestAFileNamingAnotherBookBySameAuthorIsCardedPostgres(t *testing.T) {
	l := newLib(t)

	fused := l.matchedBook("The Lost Princess", "Edgar Rice Burroughs", "427807")
	l.epubSays(fused, "The Oakdale Affair", "Edgar Rice Burroughs")

	// A franchise prefix: the same book, dressed.
	decorated := l.matchedBook("Barsoom: A Princess of Mars", "Edgar Rice Burroughs", "1")
	l.epubSays(decorated, "A Princess of Mars", "Burroughs, Edgar Rice")

	// A shop's code for a title. Quisante's record is better than its file.
	coded := l.matchedBook("Quisante", "Abraham Merritt", "2")
	l.epubSays(coded, "B0FAKE0014 EBOK", "Abraham Merritt")

	rep := l.checkFileTitles()

	if n := l.openMismatchCards(fused); n != 1 {
		t.Errorf("The Oakdale Affair has %d cards, want 1", n)
	}
	msg := l.text(`SELECT detail->>'file_title' FROM metadata_alerts
	               WHERE entity_id = $1 AND kind = 'catalogue_mismatch'`, fused)
	if msg != "The Oakdale Affair" {
		t.Errorf("card's file title = %q, want what the file says", msg)
	}
	for name, e := range map[string]pgtype.UUID{"decorated": decorated, "store code": coded} {
		if n := l.openMismatchCards(e); n != 0 {
			t.Errorf("%s: carded, want no card", name)
		}
	}
	if rep.Checked != 3 || rep.Raised != 1 || rep.Unread != 1 {
		t.Errorf("report = %+v, want 3 checked, 1 raised, 1 unread (the store code)", rep)
	}
}

// A dismissal sticks while the file says the same thing, and a book that comes
// to agree loses its card — and a second run changes nothing, so the card
// never flaps.
func TestAMismatchCardIsKeptDismissedAndWithdrawnWhenItAgreesPostgres(t *testing.T) {
	l := newLib(t)
	fused := l.matchedBook("The Lost Princess", "Edgar Rice Burroughs", "427807")
	l.epubSays(fused, "The Oakdale Affair", "Edgar Rice Burroughs")

	l.checkFileTitles()
	l.checkFileTitles()
	if n := l.Count(`SELECT count(*)::int FROM metadata_alerts WHERE entity_id = $1`, fused); n != 1 {
		t.Fatalf("%d cards after two runs, want the one card, raised once", n)
	}

	l.Exec(`UPDATE metadata_alerts SET resolved_at = now(), resolution = 'dismissed' WHERE entity_id = $1`, fused)
	if rep := l.checkFileTitles(); rep.Kept != 1 || l.openMismatchCards(fused) != 0 {
		t.Errorf("a dismissed card came back (kept = %d)", rep.Kept)
	}

	// The file changes its story: that is news again.
	l.epubSays(fused, "The Mucker", "Edgar Rice Burroughs")
	l.checkFileTitles()
	if n := l.openMismatchCards(fused); n != 1 {
		t.Fatalf("%d open cards after the file changed, want 1", n)
	}

	// The record is corrected to the file's book: the card goes.
	l.Exec(`UPDATE works SET title = 'The Mucker' WHERE id = (
	            SELECT work_id FROM edition_works WHERE edition_id = $1 AND ordinal = 0)`, fused)
	l.checkFileTitles()
	if n := l.openMismatchCards(fused); n != 0 {
		t.Errorf("%d open cards on a book whose file and record agree", n)
	}
}

// A book whose first file is a format the check cannot read is asked through
// the one it can. Filing gave The Green Flag' azw3 the first ordinal, the
// check read nothing from it, and a card raised under an older rule was never
// checked again — so never withdrawn.
func TestTheCheckReadsTheFileThatCanAnswerPostgres(t *testing.T) {
	l := newLib(t)
	fused := l.matchedBook("The Lost Princess", "Edgar Rice Burroughs", "427807")
	l.epubSays(fused, "The Oakdale Affair", "Edgar Rice Burroughs")
	g := l.One(`SELECT id FROM book_groupings WHERE edition_id = $1`, fused)
	l.Exec(`UPDATE grouping_members SET ordinal = ordinal + 1 WHERE grouping_id = $1`, g)
	azw3 := l.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
	               VALUES ('azw3-first', '/books/The Lost Princess/The Lost Princess.azw3', $1, 1) RETURNING id`, l.root)
	l.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, 0)`, g, azw3)

	rep := l.checkFileTitles()
	if rep.Unread != 0 || rep.Raised != 1 {
		t.Errorf("report = %+v, want the epub read and the book carded", rep)
	}
}

// THE FILE IS SURELY RIGHT when it names a book the catalogue holds by the
// same author: the copy is read again, as a person's press on the card
// would, and no card opens. Live, The Purchase of the North Pole sat on Ralph 124C 41+'s
// record. The falsifiers on one shelf: a file naming no catalogued book, and a
// book whose Hardcover link a person picked, are still a person's to say.
func TestAFileNamingACataloguedBookIsReadAgainNotCardedPostgres(t *testing.T) {
	l := newLib(t)
	// The catalogue's sort_title is the normalised key, as the bibliography
	// pass stores it; catalogueWork writes the title as it is.
	catalogued := func(author, title string) {
		w := l.catalogueWork(l.namedPerson(author), title, 10, nil)
		l.Exec(`UPDATE works SET sort_title = $2 WHERE id = $1`, w, grouping.NormalizeTitle(title))
	}
	catalogued("C. J. Cutcliffe Hyne", "The Purchase of the North Pole")
	fused := l.matchedBook("Ralph 124C 41+", "C. J. Cutcliffe Hyne", "300")
	l.epubSays(fused, "The Purchase of the North Pole (Unabridged)", "C. J. Cutcliffe Hyne")

	// Nothing in the catalogue is called this: the card, as before.
	uncatalogued := l.matchedBook("The Lost Princess", "Edgar Rice Burroughs", "427807")
	l.epubSays(uncatalogued, "The Oakdale Affair", "Edgar Rice Burroughs")

	// Catalogued, but a person picked this book's Hardcover link.
	catalogued("Wilkie Collins", "The Woman in White")
	picked := l.matchedBook("Utopia", "Wilkie Collins", "301")
	l.epubSays(picked, "The Woman in White", "Wilkie Collins")
	l.Exec(`INSERT INTO hardcover_links (edition_id, state, book_id, how, chosen_by)
	        VALUES ($1, 'linked', 301, 'person', $2)`, picked, l.reader("picker", "en"))

	rep := l.checkFileTitles()

	if rep.Reread != 1 || rep.Raised != 2 {
		t.Errorf("report = %+v, want 1 read again and 2 carded", rep)
	}
	if n := l.openMismatchCards(fused); n != 0 {
		t.Errorf("The Purchase of the North Pole was carded %d times, want read again", n)
	}
	if got := l.title(l.primaryWork(fused)); got == "Ralph 124C 41+" {
		t.Errorf("the copy is still on %q", got)
	}
	for name, e := range map[string]pgtype.UUID{"uncatalogued": uncatalogued, "picked": picked} {
		if n := l.openMismatchCards(e); n != 1 {
			t.Errorf("%s: %d cards, want 1", name, n)
		}
	}
}

// A READ AGAIN THAT CAME BACK IS NOT PRESSED AGAIN. Live, the first
// run moved The Oakdale Affair off The Lost Princess and the lookup matched it
// straight back: the EPUB carries The Lost Princess's ISBN. Its card carries the
// file's title as tried, and while the file says the same, the check opens
// the card instead of moving the book once more. And a card raised on a file
// that names no book — "Sherlock Holmes, Book 18" — is withdrawn.
func TestAReadAgainThatCameBackIsNotPressedAgainPostgres(t *testing.T) {
	l := newLib(t)
	catalogued := l.catalogueWork(l.namedPerson("Edgar Rice Burroughs"), "The Oakdale Affair", 10, nil)
	l.Exec(`UPDATE works SET sort_title = $2 WHERE id = $1`, catalogued, grouping.NormalizeTitle("The Oakdale Affair"))
	fused := l.matchedBook("The Lost Princess", "Edgar Rice Burroughs", "427807")
	l.epubSays(fused, "The Oakdale Affair", "Edgar Rice Burroughs")
	before := l.primaryWork(fused)
	l.Exec(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail, resolved_at, resolution)
	        VALUES ($1, 'edition', $2, 'catalogue_file_title', 'catalogue_mismatch', 'warning',
	                '{"read_again":"The Oakdale Affair"}', now(), 'withdrawn')`, l.id, fused)

	position := l.matchedBook("The Land of Mist", "Arthur Conan Doyle", "302")
	l.epubSays(position, "Sherlock Holmes, Book 18", "Arthur Conan Doyle")
	l.Exec(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
	        VALUES ($1, 'edition', $2, 'catalogue_file_title', 'catalogue_mismatch', 'warning', '{}')`, l.id, position)

	rep := l.checkFileTitles()

	if rep.Reread != 0 || l.primaryWork(fused) != before {
		t.Errorf("the book was moved again (reread = %d)", rep.Reread)
	}
	if n := l.openMismatchCards(fused); n != 1 {
		t.Errorf("The Oakdale Affair has %d open cards, want 1", n)
	}
	// And raised again, it keeps its mark: the open card is rewritten whole,
	// and a card that lost it would be read again on the pass after.
	l.checkFileTitles()
	if rep := l.checkFileTitles(); rep.Reread != 0 || l.primaryWork(fused) != before {
		t.Errorf("moved on a later pass (reread = %d)", rep.Reread)
	}
	if got := l.text(`SELECT detail->>'read_again' FROM metadata_alerts
	                  WHERE entity_id = $1 AND resolved_at IS NULL`, fused); got != "The Oakdale Affair" {
		t.Errorf("the open card's mark = %q", got)
	}
	if n := l.openMismatchCards(position); n != 0 {
		t.Errorf("a card on a file naming only a series position is still open (%d)", n)
	}
}

// epubFiled files edition in folder under a library root that is a real
// directory, as one EPUB that says it is title, by creator.
func (l *lib) epubFiled(edition pgtype.UUID, folder, title, creator string) string {
	l.t.Helper()
	l.filedAs(edition, folder)
	path := l.text(`SELECT media_files.current_path FROM media_files
	                  JOIN grouping_members ON grouping_members.media_file_id = media_files.id
	                  JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
	                 WHERE book_groupings.edition_id = $1 LIMIT 1`, edition)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		l.t.Fatal(err)
	}
	epubtest.WriteTitled(l.t, path, title, creator)
	return path
}

// A book whose file AND folder name another author and another book leaves
// its record and is looked up again, with no card and nothing on disk moved.
// Beside it, the same file in a folder named for the record's author stays:
// the folder is a witness for the record, so the disagreement is a person's.
func TestABookWhoseFileAndFolderNameAnotherBookLeavesItsRecordPostgres(t *testing.T) {
	l := newLib(t)
	l.root = l.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`, l.id, t.TempDir())

	wrong := l.matchedBook("The Hunting of the Snark", "Lewis Carroll", "154964")
	wrongWork := l.primaryWork(wrong)
	wrongPath := l.epubFiled(wrong, "Alexandre Dumas/Twenty Years After", "Twenty Years After", "Alexandre Dumas")

	// Filed under the record's author, spelt the other way round.
	kept := l.matchedBook("Sylvie and Bruno", "Lewis Carroll", "154965")
	keptWork := l.primaryWork(kept)
	l.epubFiled(kept, "Carroll, Lewis/Sylvie and Bruno", "The Black Tulip", "Alexandre Dumas")

	rep := l.checkFileTitles()

	if rep.Rematched != 1 || rep.Raised != 0 {
		t.Errorf("report = %+v, want 1 rematched and no card", rep)
	}
	if l.primaryWork(wrong) == wrongWork {
		t.Error("the book whose file and folder name another book is still on its record")
	}
	if l.primaryWork(kept) != keptWork {
		t.Error("the book in its record's author's folder left its record")
	}
	got := l.text(`SELECT media_files.current_path FROM media_files
	                 JOIN grouping_members ON grouping_members.media_file_id = media_files.id
	                 JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
	                WHERE book_groupings.edition_id = $1`, wrong)
	if got != wrongPath {
		t.Errorf("the book's file is recorded at %q, want it where it was filed (%q)", got, wrongPath)
	}
	if _, err := os.Stat(wrongPath); err != nil {
		t.Errorf("the book's file is gone from where it was filed: %v", err)
	}
}
