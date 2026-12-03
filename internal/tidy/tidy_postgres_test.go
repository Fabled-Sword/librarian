package tidy

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// WHAT THE TIDY KEEPS is decided in SQL, so it is checked against a real
// Postgres. Each case is a row old enough to go that must not, beside
// one that must.

func TestTheTidyForgetsOnlyWhatNoLaterDecisionReadsPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE libraries, works CASCADE")
	q := dbq.New(pool)
	f := dbtest.On(t, pool)
	one, exec := f.One, f.Exec
	cutoff := pgtype.Timestamptz{Time: time.Now().Add(-30 * 24 * time.Hour), Valid: true}
	old := time.Now().Add(-60 * 24 * time.Hour)

	// ---- scans: each folder's newest scan and newest whole walk stay
	library := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	root := one(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/audiobooks') RETURNING id`, library)
	scan := func(at time.Time, paths []string) pgtype.UUID {
		return one(`INSERT INTO scans (root_folder_id, library_id, mode, state, started_at, finished_at, paths)
		            VALUES ($1, $2, 'incremental', 'succeeded', $3, $3, $4) RETURNING id`, root, library, at, paths)
	}
	scan(old.Add(-time.Hour), nil) // an older whole walk: this one goes
	whole := scan(old, nil)
	newest := scan(old.Add(time.Hour), []string{"/media/audiobooks/A"})
	if n, err := q.TidyScans(ctx, dbq.TidyScansParams{Cutoff: cutoff, Batch: 100}); err != nil || n != 1 {
		t.Fatalf("trimmed %d scans (%v), want the one older whole walk", n, err)
	}
	for _, id := range []pgtype.UUID{whole, newest} {
		if f.Count(`SELECT count(*) FROM scans WHERE id = $1`, id) != 1 {
			t.Errorf("scan %v was trimmed; a folder's newest scan and newest whole walk are kept", id)
		}
	}

	// ---- metadata alerts: the engine's withdrawals go, a person's word stays
	edition := one(`SELECT gen_random_uuid()`)
	alert := func(resolution string) {
		exec(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail,
		                                   resolved_at, resolution)
		      VALUES ($1, 'edition', $2, 'title', 'catalogue_mismatch', 'warning', '{}', $3, $4)`,
			library, edition, old, resolution)
	}
	alert("withdrawn")
	alert("dismissed")
	if n, err := q.TidyWithdrawnAlerts(ctx, dbq.TidyWithdrawnAlertsParams{Cutoff: cutoff, Batch: 100}); err != nil || n != 1 {
		t.Fatalf("trimmed %d alerts (%v), want only the withdrawn one", n, err)
	}
	if f.Count(`SELECT count(*) FROM metadata_alerts WHERE resolution = 'dismissed'`) != 1 {
		t.Error("a dismissal was trimmed; it has to stick or the same question comes back")
	}
}

// A book nothing points at goes, with its field provenance; one with a copy, a
// catalogue record, a field a person locked, or made within the day stays.
func TestTheTidyRemovesOnlyBooksNothingPointsAtPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE libraries, works CASCADE")
	q := dbq.New(pool)
	f := dbtest.On(t, pool)
	one, exec := f.One, f.Exec
	old := time.Now().Add(-48 * time.Hour)
	book := func(title string, made time.Time) pgtype.UUID {
		return one(`INSERT INTO works (title, sort_title, created_at) VALUES ($1, $1, $2) RETURNING id`, title, made)
	}

	stray := book("A stray", old)
	exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind) VALUES ('work', $1, 'title', 'filetag')`, stray)
	fresh := book("Being made", time.Now())
	held := book("Held", old)
	library := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, library)
	exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, held)
	catalogued := book("Catalogued", old)
	exec(`INSERT INTO catalogue_facts (work_id, provider_code) VALUES ($1, 'hardcover')`, catalogued)
	locked := book("Named by a person", old)
	exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked) VALUES ('work', $1, 'title', 'human', true)`, locked)

	n, err := q.TidyStrayWorks(ctx, dbq.TidyStrayWorksParams{
		Cutoff: pgtype.Timestamptz{Time: time.Now().Add(-strayAge), Valid: true}, Batch: 100})
	if err != nil || n != 1 {
		t.Fatalf("removed %d books (%v), want only the stray", n, err)
	}
	if f.Count(`SELECT count(*) FROM works WHERE id = $1`, stray) != 0 {
		t.Error("the stray book is still there")
	}
	if f.Count(`SELECT count(*) FROM field_provenance WHERE entity_id = $1`, stray) != 0 {
		t.Error("the stray book's field provenance was left behind")
	}
	for name, id := range map[string]pgtype.UUID{"made within the day": fresh, "held": held, "catalogued": catalogued, "locked": locked} {
		if f.Count(`SELECT count(*) FROM works WHERE id = $1`, id) != 1 {
			t.Errorf("the %s book was removed", name)
		}
	}
}
