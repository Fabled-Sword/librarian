package scan

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// The reaper fails a scan that has gone quiet, and a failed row frees the
// folder for a fresh Scan. If the walk behind that row is still alive in this
// process, the fresh Scan would walk the same folder beside it — so failing the
// row must also stop the walk.
func TestTheReaperStopsTheWalkOfAScanItFailsPostgres(t *testing.T) {
	ctx := context.Background()
	pool, q := testPool(t)

	var library, root, quiet, live pgtype.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`).Scan(&library); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/audiobooks') RETURNING id`,
		library).Scan(&root); err != nil {
		t.Fatal(err)
	}
	var other pgtype.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/more-audiobooks') RETURNING id`,
		library).Scan(&other); err != nil {
		t.Fatal(err)
	}
	// One scan silent for an hour, one that reported a moment ago.
	if err := pool.QueryRow(ctx,
		`INSERT INTO scans (root_folder_id, library_id, mode, state, started_at, heartbeat_at)
		 VALUES ($1, $2, 'full', 'running', now() - interval '2 hours', now() - interval '1 hour') RETURNING id`,
		root, library).Scan(&quiet); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO scans (root_folder_id, library_id, mode, state, started_at, heartbeat_at)
		 VALUES ($1, $2, 'full', 'running', now() - interval '2 hours', now()) RETURNING id`,
		other, library).Scan(&live); err != nil {
		t.Fatal(err)
	}

	s := New(pool, nil, nil, nil)
	stopped := map[string]bool{}
	for _, id := range []pgtype.UUID{quiet, live} {
		key := db.UUIDString(id)
		s.running[key] = func() { stopped[key] = true }
	}

	s.reapOnce(ctx)

	if !stopped[db.UUIDString(quiet)] {
		t.Error("the reaper failed a silent scan but left its walk running")
	}
	if stopped[db.UUIDString(live)] {
		t.Error("the reaper stopped a scan that is still reporting")
	}
	row, err := q.GetScan(ctx, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if row.Scan.State != StateFailed {
		t.Errorf("silent scan is %q, want %q", row.Scan.State, StateFailed)
	}
}
