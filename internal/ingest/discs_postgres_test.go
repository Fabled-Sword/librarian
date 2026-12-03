package ingest

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// A real "Through the Looking-Glass and What Alice Found There", three discs
// catalogued as three books before the scan knew to fold them, and a reader
// part-way through the third.
func TestDiscBooksAreJoinedWithTheirReadersPostgres(t *testing.T) {
	pool := placementPool(t)
	ctx := context.Background()
	fx := dbtest.On(t, pool)
	one, exec, count := fx.One, fx.Exec, fx.Count

	lib := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	root := one(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/audiobooks') RETURNING id`, lib)
	reader := one(`INSERT INTO users (username, display_name, password_hash) VALUES ('reader', 'reader', 'x') RETURNING id`)

	const dir = "/media/audiobooks/Lewis Carroll - A Tangled Tale [FLAC]"
	durations := []float64{3415, 4113, 3729}
	var editions, works []pgtype.UUID
	var files []scanner.MediaFile
	for i, secs := range durations {
		n := i + 1
		work := one(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, fmt.Sprintf("CD%d", n))
		edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, lib)
		exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
		grouping := one(`INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition)
		hash := fmt.Sprintf("disc-%d", n)
		path := fmt.Sprintf("%s/A Tangled Tale [CD%d]/Knots & Answers [CD%d].flac", dir, n, n)
		file := one(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes, duration_seconds)
		             VALUES ($1, $2, $3, 1, $4) RETURNING id`, hash, path, root, secs)
		exec(`INSERT INTO media_file_paths (media_file_id, root_folder_id, path) VALUES ($1, $2, $3)`, file, root, path)
		exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, 0)`, grouping, file)
		editions, works = append(editions, edition), append(works, work)
		files = append(files, scanner.MediaFile{ContentHash: hash, RelPath: path, Probe: scanner.Probe{DurationSeconds: secs}})
	}
	// Disc 2 was matched to a record. Its work goes all the same once no
	// edition holds it: a book with no files is not kept.
	exec(`INSERT INTO catalogue_facts (work_id, provider_code, readers, author_credit) VALUES ($1, 'hardcover', 1, true)`, works[1])
	// 20 minutes into disc 3, and a bookmark 5 minutes in.
	exec(`INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	      VALUES ($1, $2, 'seconds', '1200', 32)`, reader, editions[2])
	exec(`INSERT INTO bookmarks (user_id, edition_id, position_kind, position_value) VALUES ($1, $2, 'seconds', '300')`, reader, editions[2])
	exec(`INSERT INTO finished_records (user_id, edition_id) VALUES ($1, $2)`, reader, editions[1])

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	in := &Ingester{Q: dbq.New(tx)}
	d := scanner.DirectoryScan{Dir: "Lewis Carroll - A Tangled Tale [FLAC]", AbsDir: dir, Discs: true, Audio: files}
	joined, err := in.joinDiscs(ctx, d, files)
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if !joined {
		t.Fatal("three disc books wholly inside the folder were not joined")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	if n := count(`SELECT count(*) FROM editions WHERE library_id = $1`, lib); n != 1 {
		t.Errorf("want one book, got %d", n)
	}
	if n := count(`SELECT count(*) FROM grouping_members gm JOIN book_groupings bg ON bg.id = gm.grouping_id WHERE bg.edition_id = $1`, editions[0]); n != 3 {
		t.Errorf("the kept book holds %d files, want all 3", n)
	}
	var pos string
	var pct float64
	if err := pool.QueryRow(ctx, `SELECT position_value, progress_pct::float8 FROM reading_positions WHERE user_id = $1 AND edition_id = $2`,
		reader, editions[0]).Scan(&pos, &pct); err != nil {
		t.Fatalf("the reader's place did not move to the joined book: %v", err)
	}
	if pos != "8728" { // 3415 + 4113 + 1200
		t.Errorf("place = %s, want 8728 (discs 1 and 2, then 20 minutes)", pos)
	}
	if want := 8728 * 100 / (3415.0 + 4113 + 3729); pct < want-0.01 || pct > want+0.01 {
		t.Errorf("progress = %.2f%%, want %.2f%%", pct, want)
	}
	if n := count(`SELECT count(*) FROM bookmarks WHERE edition_id = $1 AND position_value = '7828'`, editions[0]); n != 1 {
		t.Error("the bookmark 5 minutes into disc 3 did not become 7828s into the book")
	}
	if n := count(`SELECT count(*) FROM finished_records WHERE edition_id = $1`, editions[0]); n != 0 {
		t.Error("finishing disc 2 is not finishing the book")
	}
	if n := count(`SELECT count(*) FROM works WHERE id = $1`, works[1]); n != 0 {
		t.Error("disc 2's work outlived its last edition because it held a record")
	}
	if n := count(`SELECT count(*) FROM works WHERE id = $1`, works[2]); n != 0 {
		t.Error("disc 3's bare work was left behind")
	}
}

// A disc book with a file outside the folder is something more than a disc of
// this one, and nothing is joined.
func TestADiscBookWithAFileElsewhereIsNotJoinedPostgres(t *testing.T) {
	pool := placementPool(t)
	ctx := context.Background()
	q := dbq.New(pool)
	var lib, root pgtype.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO libraries (name, format) VALUES ('A', 'audiobook') RETURNING id`).Scan(&lib); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO root_folders (library_id, path) VALUES ($1, '/a') RETURNING id`, lib).Scan(&root); err != nil {
		t.Fatal(err)
	}
	const dir = "/a/Book"
	var files []scanner.MediaFile
	for n, paths := range [][]string{{dir + "/CD1/a.flac"}, {dir + "/CD2/b.flac", "/a/Other/b.flac"}} {
		var edition, grouping, file pgtype.UUID
		_ = pool.QueryRow(ctx, `INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, lib).Scan(&edition)
		_ = pool.QueryRow(ctx, `INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, edition).Scan(&grouping)
		hash := fmt.Sprintf("h%d", n)
		if err := pool.QueryRow(ctx, `INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes) VALUES ($1, $2, $3, 1) RETURNING id`,
			hash, paths[0], root).Scan(&file); err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			_, _ = pool.Exec(ctx, `INSERT INTO media_file_paths (media_file_id, root_folder_id, path) VALUES ($1, $2, $3)`, file, root, p)
		}
		_, _ = pool.Exec(ctx, `INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, 0)`, grouping, file)
		files = append(files, scanner.MediaFile{ContentHash: hash, RelPath: paths[0], Probe: scanner.Probe{DurationSeconds: 60}})
	}
	joined, err := (&Ingester{Q: q}).joinDiscs(ctx, scanner.DirectoryScan{AbsDir: dir, Discs: true, Audio: files}, files)
	if err != nil {
		t.Fatal(err)
	}
	if joined {
		t.Error("a disc book with a file in another folder was joined")
	}
}
