package ingest

import (
	"context"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// What an automatic variant link may and may not do to a pair, against a real
// database. The link itself is the cross-format one; same-format
// copies are no longer linked.

func twoCopiesLink() grouping.Proposal {
	return grouping.Proposal{
		Relation: grouping.RelationVariant, Auto: true, Confidence: 1,
		Paired:  []string{`same normalised title "The Mad King"`},
		Reasons: []string{"one title, both filed under \"Edgar Rice Burroughs\", and not one file in common"},
	}
}

// A person who already said these are different books is not overruled by the
// next scan's automatic link.
func TestAPairAPersonCalledDistinctIsNotLinkedPostgres(t *testing.T) {
	f := newCrossFixture(t)
	one := f.shelve("Collected Stories", "collected stories", "ebook", "Ambrose Bierce")
	other := f.shelve("Collected Stories", "collected stories", "ebook", "Ambrose Bierce")
	f.l.Exec(`INSERT INTO grouping_reconciliations
	              (left_id, right_id, proposed, confidence, evidence,
	               resolved_as, resolved_by, resolved_at)
	          VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'variant', 0.8, '{}',
	                  'distinct', 'human', now())`, one.grouping, other.grouping)

	q := dbq.New(f.l.pool)
	in := &Ingester{Q: q, Applier: &Applier{Q: q}}
	if _, err := in.Reconcile(context.Background(),
		Result{GroupingID: one.grouping, EditionID: one.edition},
		Result{GroupingID: other.grouping, EditionID: other.edition}, twoCopiesLink()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n := f.l.Count(`SELECT count(DISTINCT work_id) FROM edition_works
	                   WHERE edition_id IN ($1, $2) AND ordinal = 0`, one.edition, other.edition); n != 2 {
		t.Errorf("%d distinct works, want 2 — a person said these are different books", n)
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2)`, one.grouping, other.grouping); n != 1 {
		t.Errorf("%d ledger rows, want only the person's — the question was asked and answered", n)
	}
}

// A card raised under an older rule, for a pair that has since become one
// work, is answered by the next scan rather than asked for ever — All Systems
// Red and its Dramatized Adaptation, say.
func TestAnOpenCardForAPairAlreadyOneWorkIsSettledPostgres(t *testing.T) {
	f := newCrossFixture(t)
	plain := f.shelve("Five Weeks in a Balloon", "five weeks in a balloon", "ebook", "Jules Verne")
	drama := f.shelve("Five Weeks in a Balloon", "five weeks in a balloon", "ebook", "Jules Verne")
	f.l.Exec(`UPDATE edition_works SET work_id = $1 WHERE edition_id = $2`, plain.work, drama.edition)
	f.l.Exec(`INSERT INTO grouping_reconciliations (left_id, right_id, proposed, confidence, evidence)
	          VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'variant', 0.8, '{}')`,
		plain.grouping, drama.grouping)

	q := dbq.New(f.l.pool)
	in := &Ingester{Q: q, Applier: &Applier{Q: q}}
	if _, err := in.Reconcile(context.Background(),
		Result{GroupingID: plain.grouping, EditionID: plain.edition},
		Result{GroupingID: drama.grouping, EditionID: drama.edition}, twoCopiesLink()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2) AND resolved_at IS NULL`,
		plain.grouping, drama.grouping); n != 0 {
		t.Errorf("%d open cards, want none — the pair is one work already", n)
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2)
	                     AND resolved_as = 'variant' AND resolved_by = 'auto'`,
		plain.grouping, drama.grouping); n != 1 {
		t.Errorf("%d cards answered variant by the engine, want the one card, and no new row", n)
	}
}

// FALSIFIER: a person's answer on such a pair is theirs, and the
// settling touches only an OPEN card.
func TestAPersonsAnswerOnAPairAlreadyOneWorkStandsPostgres(t *testing.T) {
	f := newCrossFixture(t)
	one := f.shelve("Five Weeks in a Balloon", "five weeks in a balloon", "ebook", "Jules Verne")
	two := f.shelve("Five Weeks in a Balloon", "five weeks in a balloon", "ebook", "Jules Verne")
	f.l.Exec(`UPDATE edition_works SET work_id = $1 WHERE edition_id = $2`, one.work, two.edition)
	f.l.Exec(`INSERT INTO grouping_reconciliations
	              (left_id, right_id, proposed, confidence, evidence, resolved_as, resolved_by, resolved_at)
	          VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'variant', 0.8, '{}',
	                  'distinct', 'human', now())`, one.grouping, two.grouping)

	q := dbq.New(f.l.pool)
	in := &Ingester{Q: q, Applier: &Applier{Q: q}}
	if _, err := in.Reconcile(context.Background(),
		Result{GroupingID: one.grouping, EditionID: one.edition},
		Result{GroupingID: two.grouping, EditionID: two.edition}, twoCopiesLink()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if n := f.l.Count(`SELECT count(*) FROM grouping_reconciliations
	                   WHERE left_id IN ($1, $2) AND right_id IN ($1, $2) AND resolved_as = 'distinct'
	                     AND resolved_by = 'human'`, one.grouping, two.grouping); n != 1 {
		t.Error("a person's answer was rewritten")
	}
}
