package enrich

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Looking one book up again, on demand.
//
// Detaching alone reverses a wrong match and leaves the person with nothing
// that could ask for a new one: the automatic repair is detach → scan → lookup, each
// on its own schedule. This is those steps as a single press, and every case
// runs against real SQL because what it does is four statements, a transaction
// and the adoption rules — a fake would only prove the Go calls them in order.

// editionOf is the edition a shelf work hangs off. shelfBook returns the work
// because adoption is work-shaped; the per-book action is EDITION-shaped,
// because that is what a person has open.
func (l *lib) editionOf(work pgtype.UUID) pgtype.UUID {
	l.t.Helper()
	return l.One(`SELECT edition_id FROM edition_works WHERE work_id = $1 AND ordinal = 0`, work)
}

// filedAs refiles a book's files into one folder UNDER the library root, which
// is what filedTitle reads. shelfBook's own fixture files them outside any
// root on purpose — that is the case where no folder name can be trusted — so a
// test about the title has to say where the book actually sits.
func (l *lib) filedAs(edition pgtype.UUID, folder string) {
	l.t.Helper()
	root := l.text(`SELECT path FROM root_folders WHERE id = $1`, l.root)
	l.Exec(`UPDATE media_files SET current_path = $2 || '/' || $3 || '/' || media_files.content_hash || '.epub',
	        root_folder_id = $1
	        WHERE media_files.id IN (
	            SELECT media_file_id FROM grouping_members
	            JOIN book_groupings ON book_groupings.id = grouping_members.grouping_id
	            WHERE book_groupings.edition_id = $4)`, l.root, root, folder, edition)
}

func (l *lib) rematch(edition pgtype.UUID) Rematch {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	out, err := svc.RematchBook(context.Background(), edition)
	if err != nil {
		l.t.Fatalf("rematch: %v", err)
	}
	return out
}

// detach takes the match back exactly as the API route does, so the tests below
// start from the state a person's press actually leaves.
func (l *lib) detach(edition pgtype.UUID) {
	l.t.Helper()
	q := dbq.New(l.pool)
	// A real user with can_manage on the library, because that is what the
	// statement checks — is_admin is a different right and would not pass it.
	user := l.One(`INSERT INTO users (username, display_name, password_hash)
	               VALUES ('rematch-' || gen_random_uuid(), 'Keeper', 'x') RETURNING id`)
	l.Exec(`INSERT INTO library_access (library_id, user_id, can_manage) VALUES ($1, $2, true)`, l.id, user)
	n, err := q.DetachEditionsWorkFromProvider(context.Background(), dbq.DetachEditionsWorkFromProviderParams{
		EditionID: edition, ProviderCode: "hardcover", UserID: user,
	})
	if err != nil {
		l.t.Fatalf("detach: %v", err)
	}
	if n == 0 {
		l.t.Fatalf("detach removed nothing — the fixture was not matched")
	}
	if err := q.DropProviderProvenanceOfEditionsWork(context.Background(),
		dbq.DropProviderProvenanceOfEditionsWorkParams{EditionID: edition, ProviderCode: "hardcover"}); err != nil {
		l.t.Fatalf("drop provenance: %v", err)
	}
}

func (l *lib) dueAuthors(work pgtype.UUID) int {
	l.t.Helper()
	return l.Count(`SELECT count(*)::int FROM work_contributors
	                JOIN people ON people.id = work_contributors.person_id
	                WHERE work_contributors.work_id = $1 AND work_contributors.role = 'author'
	                  AND people.bibliography_checked_at IS NULL`, work)
}

// THE ISSUE'S OWN CASE, and the whole loop in one press: a book matched to the
// wrong record, the match taken back, and then looked up again — WITH NO SCAN
// IN BETWEEN — ending up on the record today's rules would pick.
//
// It only works because the title is restored first, and this fixture is built
// so that is falsifiable: the work still wears the Japanese title its wrong
// match wrote, and matchCatalogue pairs on the title, so without the re-derive
// there is nothing for the English record to pair with. That is exactly why the
// automatic repair needed three passes.
func TestABookIsMatchedAfreshWithNoScanInBetweenPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("H. G. Wells")
	work := l.shelfBook("下 - The Time Machine", author, 0)
	edition := l.editionOf(work)
	l.filedAs(edition, "The Time Machine (2021)")
	// Matched last week to Hardcover's Japanese volume, which wrote the title.
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', 'jp-1')`, work)
	l.setBy(work, "title", "provider", "hardcover", false)

	// The English record, already stored by an earlier bibliography pass —
	// which is why no provider call is needed here.
	l.stored(providers.CatalogueBook{
		ID: "901", Title: "The Time Machine", Readers: 50000,
		Description: "The Traveller has come back.",
	}, author)

	l.detach(edition)

	out := l.rematch(edition)

	if !out.TitleRestored {
		t.Errorf("title_restored = false, want the folder's name written back")
	}
	if out.Title != "The Time Machine" {
		t.Errorf("title = %q, want the folder's name", out.Title)
	}
	if out.Outcome != RematchMatched && out.Outcome != RematchJoined {
		t.Fatalf("outcome = %q (%s), want the book matched", out.Outcome, out.Why)
	}
	if got := l.providerID(work); got != "901" {
		t.Errorf("the book holds %q, want the English record", got)
	}
	// AND THE VALUES ARE THERE, not queued for a later pass. A person who
	// presses a button and is told it matched must see the book change.
	if desc := l.text(`SELECT COALESCE(description, '') FROM works WHERE id = $1`, work); desc == "" {
		t.Errorf("the record's blurb was not written onto the book")
	}
}

// THE FALSIFIER the issue asks for, half one: a book no stored record knows is
// told so, and its author is made due so the NEXT lookup fetches them. Before
// this the author waited their turn in ListAuthorsDue, which on a shelf this
// size is days — and the person was given no reason to think anything would
// ever happen.
func TestABookNoRecordKnowsSaysSoAndMakesItsAuthorDuePostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Someone Unread")
	work := l.shelfBook("A Book Nobody Fetched", author, 0)
	edition := l.editionOf(work)
	// The author was read at some point, so this proves the action RESET it.
	l.Exec(`UPDATE people SET bibliography_checked_at = now() WHERE id = $1`, author)

	out := l.rematch(edition)

	if out.Outcome != RematchNothing {
		t.Fatalf("outcome = %q, want %q", out.Outcome, RematchNothing)
	}
	if out.AuthorsDue != 1 {
		t.Errorf("authors_due = %d, want 1", out.AuthorsDue)
	}
	if n := l.dueAuthors(work); n != 1 {
		t.Errorf("%d authors are due in the database, want 1", n)
	}
}

// A book still holding a match is TOLD so rather than being silently re-matched
// or reported as nothing found. The dialog offers exactly one of the two
// buttons, and this is the answer that decides which.
func TestAnAlreadyMatchedBookIsToldSoPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("H. G. Wells")
	work := l.shelfBook("The Time Machine", author, 0)
	edition := l.editionOf(work)
	l.filedAs(edition, "Something Else Entirely")
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '901')`, work)

	out := l.rematch(edition)

	if out.Outcome != RematchAlreadyMatched {
		t.Fatalf("outcome = %q, want %q", out.Outcome, RematchAlreadyMatched)
	}
	// AND NOTHING WAS TOUCHED. The early return is before the title re-derive,
	// so a matched book cannot have its title rewritten by somebody pressing
	// the wrong button — which the folder name here would do.
	if got := l.title(work); got != "The Time Machine" {
		t.Errorf("title = %q, want it untouched", got)
	}
	if out.TitleRestored {
		t.Errorf("title_restored = true on an already-matched book")
	}
}

// A TITLE A PERSON LOCKED IS NOT TAKEN BACK — and then THEIR title is what the
// match pairs on, which is the right way round: they know what the book is.
func TestALockedTitleIsNotRestoredFromTheFolderPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("H. G. Wells")
	work := l.shelfBook("The Time Machine", author, 0)
	edition := l.editionOf(work)
	l.filedAs(edition, "PHM - audiobook rip 2021")
	l.setBy(work, "title", "human", "", true)
	l.stored(providers.CatalogueBook{ID: "901", Title: "The Time Machine", Readers: 50000}, author)

	out := l.rematch(edition)

	if out.TitleRestored {
		t.Errorf("title_restored = true over a locked title")
	}
	if got := l.title(work); got != "The Time Machine" {
		t.Errorf("title = %q, want the locked title kept", got)
	}
	// And the match still happened, ON their title. A lock must not cost the
	// book its lookup.
	if out.Outcome != RematchMatched && out.Outcome != RematchJoined {
		t.Errorf("outcome = %q (%s), want the book matched on the locked title", out.Outcome, out.Why)
	}
}

// A book holding only PART of a book is held rather than matched, and says why.
// Found-and-refused is a different answer from found-nothing, and reporting it
// as nothing makes fragments look like a broken catalogue.
func TestAFragmentIsHeldAndSaysWhyPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Edgar Rice Burroughs")
	work := l.shelfBook("The Return of Tarzan", author, 1)
	edition := l.editionOf(work)
	l.filedAs(edition, "The Return of Tarzan")
	l.stored(providers.CatalogueBook{ID: "902", Title: "The Return of Tarzan", Readers: 40000}, author)

	out := l.rematch(edition)

	if out.Outcome != RematchHeld {
		t.Fatalf("outcome = %q, want %q", out.Outcome, RematchHeld)
	}
	if out.Why != "fragment" {
		t.Errorf("why = %q, want fragment", out.Why)
	}
	if got := l.providerID(work); got != "" {
		t.Errorf("the fragment took record %q — a part must never claim the whole book's record", got)
	}
}

// Files that disagree about which folder they are in name NOTHING. A
// mislabeled copy inside another book's directory is the shape: the common
// prefix walks up past the book, and a title taken from there would name the
// shelf rather than the book.
func TestFilesInDifferentFoldersRestoreNoTitlePostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("E. Nesbit")
	work := l.shelfBook("Five Children and It", author, 0)
	edition := l.editionOf(work)
	root := l.text(`SELECT path FROM root_folders WHERE id = $1`, l.root)
	// Two files, two unrelated folders, both directly under the root.
	l.Exec(`DELETE FROM grouping_members WHERE grouping_id IN
	        (SELECT id FROM book_groupings WHERE edition_id = $1)`, edition)
	g := l.One(`SELECT id FROM book_groupings WHERE edition_id = $1`, edition)
	for i, folder := range []string{"Five Children and It", "The Phoenix and the Carpet"} {
		f := l.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
		            VALUES ($1, $2, $3, 1) RETURNING id`,
			fmt.Sprintf("disagree-%d-%x", i, edition.Bytes[:4]),
			fmt.Sprintf("%s/%s/book.epub", root, folder), l.root)
		l.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, $3)`, g, f, i)
	}

	out := l.rematch(edition)

	if out.TitleRestored {
		t.Errorf("title_restored = true from files in two different folders")
	}
	if got := l.title(work); got != "Five Children and It" {
		t.Errorf("title = %q, want it untouched", got)
	}
}
