package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// A rescan that no longer asks about a pair closes the card it raised, against
// a real database. What must NOT happen is all in the WHERE clause — a person's
// ruling rewritten, a neighbouring pair closed, a pair named backwards missed —
// so a fake would only prove the Go calls the query.
func TestADistinctVerdictClosesOnlyThatPairsOpenCardPostgres(t *testing.T) {
	l := newRewriteLib(t)
	theSeaWolf := l.book("The Sea-Wolf", "1 day")
	kaiju := l.book("The Star Rover", "1 day")
	theMonsterMen := l.book("The Monster Men", "1 day")
	graphic := l.book("The Monster Men", "1 day")
	ctx := context.Background()
	q := dbq.New(l.pool)

	propose := func(a, b book) {
		t.Helper()
		if _, err := q.ProposeReconciliation(ctx, dbq.ProposeReconciliationParams{
			GroupingA: a.grouping, GroupingB: b.grouping, Proposed: "variant", Evidence: []byte(`{}`),
		}); err != nil {
			t.Fatalf("propose: %v", err)
		}
	}
	propose(theSeaWolf, kaiju)
	propose(theMonsterMen, graphic)
	// A pair a person already ruled on: open once, then closed by them.
	ruled := l.book("The Gods of Mars", "1 day")
	ruledOther := l.book("The Gods of Mars", "1 day")
	propose(ruled, ruledOther)
	l.Exec(`UPDATE grouping_reconciliations SET resolved_as = 'variant', resolved_by = 'human', resolved_at = now()
	        WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)`, ruled.grouping, ruledOther.grouping)

	in := &Ingester{Q: q}
	distinct := grouping.Proposal{Relation: grouping.RelationDistinct}
	// Named the other way round from how it was proposed, deliberately.
	for _, pair := range [][2]book{{kaiju, theSeaWolf}, {ruledOther, ruled}} {
		if _, err := in.Reconcile(ctx, Result{GroupingID: pair[0].grouping}, Result{GroupingID: pair[1].grouping}, distinct); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
	}

	if n := l.Count(`SELECT count(*) FROM grouping_reconciliations
	                 WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)
	                   AND resolved_as = 'distinct' AND resolved_by = 'auto' AND resolved_at IS NOT NULL`,
		theSeaWolf.grouping, kaiju.grouping); n != 1 {
		t.Error("the pair judged distinct still has an open card")
	}
	if n := l.Count(`SELECT count(*) FROM grouping_reconciliations
	                 WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)
	                   AND resolved_at IS NULL`, theMonsterMen.grouping, graphic.grouping); n != 1 {
		t.Error("a pair nobody re-judged was closed with the other")
	}
	if n := l.Count(`SELECT count(*) FROM grouping_reconciliations
	                 WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)
	                   AND resolved_as = 'variant' AND resolved_by = 'human'`, ruled.grouping, ruledOther.grouping); n != 1 {
		t.Error("a person's ruling was rewritten by the engine")
	}
}

// A card between two books this run walked, that the run never asked about, is
// a question the engine has stopped asking — and is closed.
//
// The shape it was found in: "Rilla of Ingleside" and "Sylvie and Bruno's Fairy
// Garden", two ebooks sharing no title, identifier, runtime or file,
// proposed `same` at confidence 1.0. Re-judging closes a pair a rescan finds
// distinct, but this pair was never re-judged: CandidatePairs stopped offering
// it, so Reconcile was never called, and nothing else could close the card.
//
// Every assertion below is one clause of the scope, because what this sweep
// must NOT close matters as much as what it must: a card with a side this run
// did not walk, a card this run did ask about, and a person's ruling.
func TestAPairNoScanAsksAboutAnyMoreIsWithdrawnPostgres(t *testing.T) {
	l := newRewriteLib(t)
	ctx := context.Background()
	q := dbq.New(l.pool)

	propose := func(a, b book, relation string) {
		t.Helper()
		if _, err := q.ProposeReconciliation(ctx, dbq.ProposeReconciliationParams{
			GroupingA: a.grouping, GroupingB: b.grouping, Proposed: relation, Evidence: []byte(`{}`),
		}); err != nil {
			t.Fatalf("propose: %v", err)
		}
	}
	open := func(a, b book) bool {
		t.Helper()
		return l.Count(`SELECT count(*) FROM grouping_reconciliations
		                WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)
		                  AND resolved_at IS NULL`, a.grouping, b.grouping) == 1
	}

	// Both walked, never asked: the real card.
	summer := l.book("Rilla of Ingleside", "1 day")
	dirk := l.book("Sylvie and Bruno's Fairy Garden", "1 day")
	propose(summer, dirk, "same")

	// Both walked, and asked this run — named backwards on purpose, since the
	// set has to find a pair whichever way round a stage happened to hold it.
	theMonsterMen := l.book("The Monster Men", "1 day")
	theMonsterMenToo := l.book("The Monster Men", "1 day")
	propose(theMonsterMen, theMonsterMenToo, "variant")

	// One side walked, the other on a shelf this run never saw.
	walked := l.book("The Time Machine", "1 day")
	elsewhere := l.book("The Time Machine", "1 day")
	propose(walked, elsewhere, "variant")

	// Both walked, never asked — but a person already answered it.
	ruled := l.book("The Gods of Mars", "1 day")
	ruledToo := l.book("The Gods of Mars", "1 day")
	propose(ruled, ruledToo, "same")
	l.Exec(`UPDATE grouping_reconciliations SET resolved_as = 'variant', resolved_by = 'human', resolved_at = now()
	        WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)`,
		ruled.grouping, ruledToo.grouping)

	scanned := []pgtype.UUID{
		summer.grouping, dirk.grouping,
		theMonsterMen.grouping, theMonsterMenToo.grouping,
		walked.grouping,
		ruled.grouping, ruledToo.grouping,
	}
	asked := pairSet{}
	asked.add(theMonsterMenToo.grouping, theMonsterMen.grouping)

	r := Runner{Pool: l.pool, Target: Target{LibraryID: l.lib, RootFolderID: l.root, Format: "audiobook"}}
	n, err := r.withdrawUnasked(ctx, scanned, asked)
	if err != nil {
		t.Fatalf("withdrawUnasked: %v", err)
	}

	if open(summer, dirk) {
		t.Error("a pair both books were walked for, and nobody asked about, is still open")
	}
	if l.Count(`SELECT count(*) FROM grouping_reconciliations
	            WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)
	              AND resolved_as = 'distinct' AND resolved_by = 'auto'`, summer.grouping, dirk.grouping) != 1 {
		t.Error("the withdrawn pair should read as the engine's own distinct verdict, as re-judged pairs do")
	}
	if !open(theMonsterMen, theMonsterMenToo) {
		t.Error("a pair this run DID ask about was closed")
	}
	if !open(walked, elsewhere) {
		t.Error("a pair with one side on a shelf this run never walked was closed")
	}
	if l.Count(`SELECT count(*) FROM grouping_reconciliations
	            WHERE left_id = LEAST($1::uuid, $2::uuid) AND right_id = GREATEST($1::uuid, $2::uuid)
	              AND resolved_by = 'human' AND resolved_as = 'variant'`, ruled.grouping, ruledToo.grouping) != 1 {
		t.Error("a person's ruling was rewritten by the sweep")
	}
	// Exactly one, so the count in the report is a measurement and not a
	// number that would read the same whatever the sweep had done.
	if n != 1 {
		t.Errorf("withdrew %d cards, want 1", n)
	}
}
