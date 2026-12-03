package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// ListGroupingMemberPlacement against a real database.
//
// The fake in ingest_test.go answers the placement question from its own
// bookkeeping, which proves the ingester acts on the answer — not that the SQL
// gives it. The SQL decides whether every folder in the library may re-derive
// its book, so a prefix compare that matched a neighbouring folder would quietly
// turn every full rescan into one that re-derives nothing, or everything.

func placementPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE libraries CASCADE")
	return pool
}

func TestPlacementReadsTheFolderAndNotItsNeighbourPostgres(t *testing.T) {
	pool := placementPool(t)
	ctx := context.Background()
	fx := dbtest.On(t, pool)
	one, exec := fx.One, fx.Exec

	lib := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	root := one(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/books') RETURNING id`, lib)
	edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, lib)
	grouping := one(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)

	member := func(hash, currentPath string, paths ...string) pgtype.UUID {
		t.Helper()
		id := one(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
		           VALUES ($1, $2, $3, 1) RETURNING id`, hash, currentPath, root)
		exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, 0)`, grouping, id)
		for _, p := range paths {
			exec(`INSERT INTO media_file_paths (media_file_id, root_folder_id, path) VALUES ($1, $2, $3)`, id, root, p)
		}
		return id
	}

	const dir = "/media/books/E. Nesbit/Driftwood"
	here := member("here", dir+"/a.epub", dir+"/a.epub")
	// A neighbour whose name BEGINS with this folder's. A compare without the
	// trailing slash would call it here, and a moved folder's old home would
	// read as its new one.
	neighbour := member("neighbour", dir+" (2023)/b.epub", dir+" (2023)/b.epub")
	both := member("both", dir+"/c.epub", dir+"/c.epub", "/media/books/E. Nesbit/Other/c.epub")
	// Never recorded in media_file_paths, and in a disc subfolder: current_path
	// speaks for it, and a subfolder is still inside the folder.
	unrecorded := member("unrecorded", dir+"/Disc 1/d.epub")

	rows, err := dbq.New(pool).ListGroupingMemberPlacement(ctx, dbq.ListGroupingMemberPlacementParams{
		GroupingID: grouping, Dir: dir,
	})
	if err != nil {
		t.Fatalf("placement: %v", err)
	}

	type where struct{ here, elsewhere bool }
	want := map[pgtype.UUID]where{
		here:       {here: true},
		neighbour:  {elsewhere: true},
		both:       {here: true, elsewhere: true},
		unrecorded: {here: true},
	}
	if len(rows) != len(want) {
		t.Fatalf("placement returned %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for _, r := range rows {
		w, ok := want[r.MediaFileID]
		if !ok {
			t.Errorf("unexpected member %s", r.ContentHash)
			continue
		}
		if r.FiledHere != w.here || r.FiledElsewhere != w.elsewhere {
			t.Errorf("%s: here=%v elsewhere=%v, want here=%v elsewhere=%v",
				r.ContentHash, r.FiledHere, r.FiledElsewhere, w.here, w.elsewhere)
		}
	}
}
