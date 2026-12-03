package ingest

import (
	"context"
	"testing"
)

// A flag is a person's complaint about a book, waiting in the managers' queue
// until somebody clears it. Clearing it goes through the book, so a flag left
// on a book that no longer exists can never be cleared: it sits in the queue
// and the count for good. Every way a book leaves the shelf ends in a DELETE
// of its edition, which is where the flag is settled.

func TestDeletingABookClearsItsOpenFlagAndForgetsItsFieldsPostgres(t *testing.T) {
	l := newRewriteLib(t)
	b := l.book("The Hunting of the Snark", "30 days")
	l.Exec(`INSERT INTO data_flags (library_id, entity_kind, entity_id, note)
	        VALUES ($1, 'edition', $2, 'The cover is of another book')`, l.lib, b.edition)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind)
	        VALUES ('edition', $1, 'narrators', 'filetag')`, b.edition)
	l.Exec(`INSERT INTO field_candidates (entity_kind, entity_id, field_name, source_kind, value)
	        VALUES ('edition', $1, 'narrators', 'filetag', 'A Reader')`, b.edition)

	if _, err := l.pool.Exec(context.Background(), `DELETE FROM editions WHERE id = $1`, b.edition); err != nil {
		t.Fatal(err)
	}

	if n := l.Count(`SELECT count(*) FROM data_flags WHERE entity_id = $1 AND cleared_at IS NULL`, b.edition); n != 0 {
		t.Error("the deleted book's flag is still open; nothing can clear it now")
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance WHERE entity_id = $1`, b.edition); n != 0 {
		t.Error("the deleted book's field provenance was left behind")
	}
	if n := l.Count(`SELECT count(*) FROM field_candidates WHERE entity_id = $1`, b.edition); n != 0 {
		t.Error("the deleted book's field candidates were left behind")
	}
}

// When a copy folds into the book it duplicates, the complaint raised on the
// copy is about the book that remains, so it goes with it rather than being
// cleared unread.
func TestAFlagOnACopyFoldedAwayMovesToTheBookKeptPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, _, _ := l.retaggedBook("Phantasmagoria", 1)
	l.Exec(`INSERT INTO data_flags (library_id, entity_kind, entity_id, note)
	        VALUES ($1, 'edition', $2, 'Part of it is missing')`, l.lib, dup.edition)

	l.heal()

	if l.exists("editions", dup.edition) {
		t.Fatal("the copy was not folded away; this test reads nothing")
	}
	if n := l.Count(`SELECT count(*) FROM data_flags
	                 WHERE entity_kind = 'edition' AND entity_id = $1 AND cleared_at IS NULL
	                   AND note = 'Part of it is missing'`, orig.edition); n != 1 {
		t.Error("the flag raised on the copy did not reach the book that was kept")
	}
}
