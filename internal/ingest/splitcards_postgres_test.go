package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A "two books in one folder" card goes once a scan of its root walks the
// folder without finding it split (the other book's file has left), or does
// not find the folder at all.
func TestASplitCardGoesWhenItsFolderNoLongerSplitsPostgres(t *testing.T) {
	l := newGoneLib(t)
	ctx := context.Background()
	otherRoot := l.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/elsewhere') RETURNING id`, l.lib)

	card := func(dir string, root pgtype.UUID) pgtype.UUID {
		edition := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.lib)
		return l.One(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
		              VALUES ($1, 'edition', $2, 'grouping', 'split_directory', 'warning',
		                      jsonb_build_object('message', 'files in ' || $3::text, 'dir', $3::text, 'root_folder_id', $4::text))
		              RETURNING id`, l.lib, edition, dir, db.UUIDString(root))
	}
	whole := card("Edgar Rice Burroughs/The Monster Men", l.root)
	gone := card("Edgar Rice Burroughs/The Outlaw of Torn (1 of 3)", l.root)
	stillSplit := card("Erckmann-Chatrian/The Bells", l.root)
	failed := card("Lewis Carroll/The Hunting of the Snark", l.root)
	// Another root's folder is that root's scan to answer.
	otherRootCard := card("Edgar Rice Burroughs/The Monster Men", otherRoot)

	n, err := dbq.New(l.pool).WithdrawSplitCardsNotRaised(ctx, dbq.WithdrawSplitCardsNotRaisedParams{
		LibraryID: l.lib, RootFolderID: db.UUIDString(l.root),
		Keep: []string{"Erckmann-Chatrian/The Bells", "Lewis Carroll/The Hunting of the Snark"},
	})
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 2 {
		t.Errorf("withdrew %d cards, want the whole folder's and the gone one's", n)
	}
	open := func(id pgtype.UUID) bool {
		t.Helper()
		var o bool
		if err := l.pool.QueryRow(ctx, `SELECT resolved_at IS NULL FROM metadata_alerts WHERE id = $1`, id).Scan(&o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	if open(whole) || open(gone) {
		t.Error("a card about a folder that no longer splits stayed open")
	}
	// The controls: without them the sweep could close every card.
	if !open(stillSplit) {
		t.Error("the card about a folder split this run was withdrawn")
	}
	if !open(failed) {
		t.Error("the card about a folder whose ingest failed was withdrawn")
	}
	if !open(otherRootCard) {
		t.Error("another root's card was withdrawn")
	}
}

// A deferred merge's card goes once its pair is settled: a book that already
// holds both its folders as one does not still say the merge is waiting. The
// falsifiers: a book whose pair is still open keeps its card, and so does
// another library's.
func TestADeferredMergeCardGoesOnceItsPairIsSettledPostgres(t *testing.T) {
	l := newGoneLib(t)
	ctx := context.Background()
	otherLib := l.One(`INSERT INTO libraries (name, format) VALUES ('Other', 'audiobook') RETURNING id`)

	book := func(lib pgtype.UUID) (edition, grouping pgtype.UUID) {
		edition = l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, lib)
		grouping = l.One(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)
		return edition, grouping
	}
	card := func(lib, edition pgtype.UUID) pgtype.UUID {
		return l.One(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
		              VALUES ($1, 'edition', $2, 'reconciliation', 'scan_warning', 'warning',
		                      jsonb_build_object('message', 'automatic merge deferred to review'))
		              RETURNING id`, lib, edition)
	}
	pair := func(a, b pgtype.UUID, settled bool) {
		l.Exec(`INSERT INTO grouping_reconciliations
		            (left_id, right_id, proposed, confidence, evidence, resolved_at, resolved_as, resolved_by)
		        VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'same', 0.9, '{}'::jsonb,
		                CASE WHEN $3::boolean THEN now() END,
		                CASE WHEN $3::boolean THEN 'same' END,
		                CASE WHEN $3::boolean THEN 'human' END)`, a, b, settled)
	}

	settledEd, settledG := book(l.lib)
	_, otherG := book(l.lib)
	pair(settledG, otherG, true)
	settled := card(l.lib, settledEd)

	waitingEd, waitingG := book(l.lib)
	_, partnerG := book(l.lib)
	pair(waitingG, partnerG, false)
	waiting := card(l.lib, waitingEd)

	elsewhereEd, _ := book(otherLib)
	elsewhere := card(otherLib, elsewhereEd)

	n, err := dbq.New(l.pool).WithdrawSettledMergeCards(ctx, l.lib)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 1 {
		t.Errorf("withdrew %d cards, want the settled pair's", n)
	}
	open := func(id pgtype.UUID) bool {
		t.Helper()
		var o bool
		if err := l.pool.QueryRow(ctx, `SELECT resolved_at IS NULL FROM metadata_alerts WHERE id = $1`, id).Scan(&o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	if open(settled) {
		t.Error("the card of a settled merge stayed open")
	}
	if !open(waiting) {
		t.Error("the card of a merge still waiting was withdrawn")
	}
	if !open(elsewhere) {
		t.Error("another library's card was withdrawn")
	}
}
