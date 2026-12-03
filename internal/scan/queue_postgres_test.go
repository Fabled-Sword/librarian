package scan

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The queue is a WATERMARK, and the rule that keeps it honest — an incremental
// request never downgrades a full rescan still waiting to run — lives in SQL
// (RequestRescan). No fake can tell that CASE expression from one that
// takes the last word, so it is checked against a real Postgres.
//
// Named *Postgres by convention so the lane can be pointed at it.

func testPool(t *testing.T) (*pgxpool.Pool, *dbq.Queries) {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE libraries CASCADE")
	return pool, dbq.New(pool)
}

func TestAQueuedFullRescanIsNotDowngradedPostgres(t *testing.T) {
	ctx := context.Background()
	pool, q := testPool(t)

	var library, root pgtype.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`).Scan(&library); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/audiobooks') RETURNING id`,
		library).Scan(&root); err != nil {
		t.Fatal(err)
	}

	mode := func() string {
		wanting, err := q.RootsWantingRescan(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range wanting {
			if r.ID == root {
				return requestedMode(r.RescanMode)
			}
		}
		return "" // not wanted
	}

	if got := mode(); got != "" {
		t.Errorf("a folder nobody asked about is wanted as %q", got)
	}

	// The operator presses Full rescan while a scan of another folder holds the
	// slot, then presses Scan for changes while it waits. The full walk they
	// asked for is what runs.
	for _, asked := range []string{ModeFull, ModeIncremental} {
		if err := q.RequestRescan(ctx, dbq.RequestRescanParams{RootFolderID: root, Mode: asked}); err != nil {
			t.Fatal(err)
		}
	}
	if got := mode(); got != ModeFull {
		t.Errorf("queued mode = %q after full then incremental, want full", got)
	}

	// A full scan runs and succeeds, which settles the watermark.
	if _, err := pool.Exec(ctx,
		`INSERT INTO scans (root_folder_id, library_id, mode, state, started_at, finished_at)
		 VALUES ($1, $2, 'full', 'succeeded', now(), now())`, root, library); err != nil {
		t.Fatal(err)
	}
	if got := mode(); got != "" {
		t.Errorf("a settled watermark still wants a walk (%q)", got)
	}

	// FALSIFIER: the next request stands on its own. Carrying the old 'full'
	// forward would make every later quick look re-read the whole library.
	if err := q.RequestRescan(ctx, dbq.RequestRescanParams{RootFolderID: root, Mode: ModeIncremental}); err != nil {
		t.Fatal(err)
	}
	if got := mode(); got != ModeIncremental {
		t.Errorf("queued mode = %q for a fresh incremental request, want incremental", got)
	}
}

// A walk of one folder. An import asks for the folder it filled, and
// the walk that takes it says nothing about the rest of the root: it does not
// settle the schedule's daily walk, and it clears only the folders it took.
func TestAWalkOfOneFolderIsNotTheDailyWalkPostgres(t *testing.T) {
	ctx := context.Background()
	pool, q := testPool(t)

	var library, root pgtype.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`).Scan(&library); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/audiobooks') RETURNING id`,
		library).Scan(&root); err != nil {
		t.Fatal(err)
	}
	const first, second = "/media/audiobooks/A/One", "/media/audiobooks/B/Two"

	waiting := func() []string {
		t.Helper()
		rows, err := q.ListScanTargets(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.RootFolderID == root {
				return r.Paths
			}
		}
		return nil
	}
	due := func() bool {
		t.Helper()
		rows, err := q.RootsDueForScan(ctx, pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.ID == root {
				return true
			}
		}
		return false
	}

	// Two imports into the root, the second asked twice.
	for _, p := range []string{first, second, second} {
		if err := q.RequestScanOfFolder(ctx, dbq.RequestScanOfFolderParams{RootFolderID: root, Path: p}); err != nil {
			t.Fatal(err)
		}
	}
	if got := waiting(); len(got) != 2 {
		t.Fatalf("folders waiting = %v, want the two asked for", got)
	}

	// A walk of the first folder runs and succeeds.
	scan, err := q.StartScan(ctx, dbq.StartScanParams{
		RootFolderID: root, LibraryID: library, Mode: ModeIncremental, Paths: []string{first},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE scans SET state = 'succeeded', finished_at = now() WHERE id = $1`, scan.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.ClearScanTargets(ctx, dbq.ClearScanTargetsParams{
		RootFolderID: root, ScanStartedAt: scan.StartedAt, Paths: scan.Paths,
	}); err != nil {
		t.Fatal(err)
	}
	if got := waiting(); len(got) != 1 || got[0] != second {
		t.Errorf("folders waiting = %v, want only the one the walk did not take", got)
	}
	// FALSIFIER: the folder walk is not the root's walk. Counting it would let
	// a stream of imports put off the walk that notices a book copied in by
	// hand for ever.
	if !due() {
		t.Error("a walk of one folder settled the whole root's schedule")
	}

	// A whole walk settles the schedule and every folder asked before it.
	whole, err := q.StartScan(ctx, dbq.StartScanParams{RootFolderID: root, LibraryID: library, Mode: ModeIncremental})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE scans SET state = 'succeeded', finished_at = now() WHERE id = $1`, whole.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.ClearScanTargets(ctx, dbq.ClearScanTargetsParams{
		RootFolderID: root, ScanStartedAt: whole.StartedAt, Paths: whole.Paths,
	}); err != nil {
		t.Fatal(err)
	}
	if due() {
		t.Error("a whole walk did not settle the schedule")
	}
	if got := waiting(); len(got) != 0 {
		t.Errorf("folders waiting after a whole walk = %v, want none", got)
	}
}
