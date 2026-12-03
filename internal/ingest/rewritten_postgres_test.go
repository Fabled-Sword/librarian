package ingest

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// Files rewritten in place, against a real database.
//
// The shape under test is a shelf after a tagging tool retagged whole
// audiobooks: a book whose every file now carries a
// new content hash, a SECOND book a scan founded from those files, and the old
// rows left filed at the very same paths, never to be seen again. Everything
// the pass decides is in SQL — the pairing, the carry, the comparison — so a
// fake would only prove the Go acts on answers it was handed.

type rewriteLib struct {
	dbtest.Fixtures
	t     *testing.T
	pool  *pgxpool.Pool
	lib   pgtype.UUID
	root  pgtype.UUID
	since pgtype.Timestamptz
}

func newRewriteLib(t *testing.T) *rewriteLib {
	t.Helper()
	pool := placementPool(t)
	l := &rewriteLib{Fixtures: dbtest.On(t, pool), t: t, pool: pool}
	l.lib = l.One(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	l.root = l.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/audiobooks') RETURNING id`, l.lib)
	// The scan began an hour ago: rows touched since were seen by it.
	if err := pool.QueryRow(context.Background(), `SELECT now() - interval '1 hour'`).Scan(&l.since); err != nil {
		t.Fatalf("since: %v", err)
	}
	return l
}

// book is one catalogued book: work, edition and grouping. age is how long ago
// the edition was created, which is what breaks a tie between two copies.
type book struct{ work, edition, grouping pgtype.UUID }

func (l *rewriteLib) book(title, age string) book {
	l.t.Helper()
	var b book
	b.work = l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	b.edition = l.One(`INSERT INTO editions (library_id, format, created_at)
	                   VALUES ($1, 'audiobook', now() - $2::interval) RETURNING id`, l.lib, age)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, b.edition, b.work)
	b.grouping = l.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                    VALUES ($1, 'confirmed', 'auto') RETURNING id`, b.edition)
	return b
}

// file records one media file filed at path, with its audio-stream hash, as
// last seen `seen` ago — "2 days" for a row this scan did not reach, "1 minute"
// for one it did.
func (l *rewriteLib) file(hash, stream, path, seen string) pgtype.UUID {
	l.t.Helper()
	id := l.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes, last_seen)
	             VALUES ($1, $2, $3, 1, now() - $4::interval) RETURNING id`, hash, path, l.root, seen)
	l.Exec(`INSERT INTO media_file_paths (media_file_id, root_folder_id, path) VALUES ($1, $2, $3)`, id, l.root, path)
	l.Exec(`INSERT INTO file_fingerprints (media_file_id, kind, value) VALUES ($1, 'audio_stream_sha256', $2)`, id, stream)
	return id
}

func (l *rewriteLib) member(b book, file pgtype.UUID, ordinal int) {
	l.t.Helper()
	l.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, $3)`, b.grouping, file, ordinal)
}

func (l *rewriteLib) heal() map[pgtype.UUID]pgtype.UUID {
	l.t.Helper()
	r := Runner{Pool: l.pool, Target: Target{LibraryID: l.lib, RootFolderID: l.root, Format: "audiobook"}, SeenSince: l.since}
	absorbed, errs := r.supersedeRewritten(context.Background())
	for _, e := range errs {
		l.t.Errorf("pass reported an error: %s: %v", e.Dir, e.Err)
	}
	return absorbed
}

func (l *rewriteLib) exists(table string, id pgtype.UUID) bool {
	l.t.Helper()
	return l.Count(fmt.Sprintf(`SELECT count(*) FROM %s WHERE id = $1`, table), id) == 1
}

// retaggedBook builds a real shape for an n-file book: the original
// book holding old rows nobody has seen since the retag, and the copy a scan
// founded from the new rows at the same paths.
func (l *rewriteLib) retaggedBook(title string, n int) (orig, copyOf book, olds, news []pgtype.UUID) {
	const dir = "/media/audiobooks/Lewis Carroll/Alice’s Adventures in Wonderland/3 - Through the Looking-Glass and What Alice Found There (2008)"
	orig = l.book(title, "30 days")
	copyOf = l.book(title, "3 days")
	for i := 0; i < n; i++ {
		path := fmt.Sprintf("%s/%s (%d).flac", dir, title, i+1)
		stream := fmt.Sprintf("%s-stream-%d", title, i)
		old := l.file(fmt.Sprintf("%s-old-%d", title, i), stream, path, "2 days")
		nw := l.file(fmt.Sprintf("%s-new-%d", title, i), stream, path, "1 minute")
		l.member(orig, old, i)
		l.member(copyOf, nw, i)
		olds, news = append(olds, old), append(news, nw)
	}
	return orig, copyOf, olds, news
}

// PHANTASMAGORIA, verbatim: one file, retagged, recorded twice.
func TestARetaggedSingleFileBookIsOneBookAgainPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, olds, news := l.retaggedBook("Phantasmagoria", 1)

	absorbed := l.heal()

	if l.exists("media_files", olds[0]) {
		t.Error("the superseded row survived; it is what the scan keeps counting as vanished")
	}
	if !l.exists("editions", orig.edition) {
		t.Fatal("the ORIGINAL book was removed; its locks, cover and history went with it")
	}
	if l.exists("editions", dup.edition) {
		t.Error("the copy a rewrite founded is still in the catalogue")
	}
	if l.exists("works", dup.work) {
		t.Error("the copy's work was left behind with no edition")
	}
	if n := l.Count(`SELECT count(*) FROM grouping_members WHERE grouping_id = $1 AND media_file_id = $2 AND ordinal = 0`,
		orig.grouping, news[0]); n != 1 {
		t.Error("the rewritten file did not take the old file's place in the original book")
	}
	if absorbed[dup.grouping] != orig.grouping {
		t.Errorf("Stage B was not told the copy became the original: %v", absorbed)
	}
}

// Alice's 3 and 4: five files, every one retagged. Ordinals must carry,
// or the book plays its parts in whatever order the new rows were founded.
func TestARetaggedMultiFileBookKeepsItsOrderPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, olds, news := l.retaggedBook("Through the Looking-Glass and What Alice Found There", 5)

	l.heal()

	for i := range olds {
		if l.exists("media_files", olds[i]) {
			t.Errorf("old row %d survived", i)
		}
		if n := l.Count(`SELECT count(*) FROM grouping_members WHERE grouping_id = $1 AND media_file_id = $2 AND ordinal = $3`,
			orig.grouping, news[i], i); n != 1 {
			t.Errorf("file %d is not at ordinal %d of the original book", i, i)
		}
	}
	if l.exists("editions", dup.edition) {
		t.Error("the copy survived")
	}
	if n := l.Count(`SELECT count(*) FROM grouping_members WHERE grouping_id = $1`, orig.grouping); n != 5 {
		t.Errorf("the original holds %d members, want 5", n)
	}
}

// FALSIFIES BOTH ABOVE. "Delete the older of two books sharing a
// path" would pass them. A folder whose files were REPLACED — a different
// recording, so a different audio stream — is a different book, and nothing
// about the old one may be inherited or removed.
func TestAFolderRefilledWithADifferentBookIsLeftAlonePostgres(t *testing.T) {
	l := newRewriteLib(t)
	const path = "/media/audiobooks/Lewis Carroll/Sylvie and Bruno/3 - Phantasmagoria (2024)/salmon.mp3"
	orig := l.book("Phantasmagoria", "30 days")
	other := l.book("The Hunting of the Snark", "3 days")
	old := l.file("old", "salmon-stream", path, "2 days")
	nw := l.file("new", "a-different-recording", path, "1 minute")
	l.member(orig, old, 0)
	l.member(other, nw, 0)

	if absorbed := l.heal(); len(absorbed) != 0 {
		t.Errorf("a different recording merged books: %v", absorbed)
	}
	if !l.exists("media_files", old) || !l.exists("editions", orig.edition) || !l.exists("editions", other.edition) {
		t.Error("a folder refilled with a different recording removed something")
	}
	if n := l.Count(`SELECT count(*) FROM grouping_members WHERE media_file_id = $1`, nw); n != 1 {
		t.Errorf("the new recording joined %d books, want only its own", n)
	}
}

// The same audio with different tags in ANOTHER folder is a second copy, not a
// rewrite. The stream hash alone cannot tell the two apart; the path must.
func TestTheSameRecordingInAnotherFolderIsNotARewritePostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig := l.book("The Man-Eaters of Tsavo", "30 days")
	other := l.book("The Man-Eaters of Tsavo", "3 days")
	old := l.file("old", "tea-time", "/media/audiobooks/Lewis Carroll/Sylvie and Bruno/2 (2021)/tea.mp3", "2 days")
	nw := l.file("new", "tea-time", "/media/audiobooks/Lewis Carroll/Sylvie and Bruno/2 (2024)/tea.mp3", "1 minute")
	l.member(orig, old, 0)
	l.member(other, nw, 0)

	l.heal()

	if !l.exists("media_files", old) || !l.exists("editions", orig.edition) || !l.exists("editions", other.edition) {
		t.Error("a copy in another folder was treated as a rewrite")
	}
}

// A row this scan DID see still has its bytes somewhere, so it is not
// superseded however well the rest matches. This is the guard that stops a
// shared payload being taken from the folder that still holds it.
func TestARowTheScanStillSawIsNotSupersededPostgres(t *testing.T) {
	l := newRewriteLib(t)
	const path = "/media/audiobooks/Lewis Carroll/Sylvie and Bruno/3 - Phantasmagoria (2024)/salmon.mp3"
	orig := l.book("Phantasmagoria", "30 days")
	dup := l.book("Phantasmagoria", "3 days")
	old := l.file("old", "salmon-stream", path, "5 minutes")
	nw := l.file("new", "salmon-stream", path, "1 minute")
	l.member(orig, old, 0)
	l.member(dup, nw, 0)

	l.heal()

	if !l.exists("media_files", old) || !l.exists("editions", dup.edition) {
		t.Error("a row seen by this scan was superseded")
	}
}

// Somebody is reading the COPY. Their place outranks the original's age, so the
// copy is the book that stays.
func TestTheCopyBeingReadIsTheOneKeptPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, _, news := l.retaggedBook("Phantasmagoria", 1)
	user := l.One(`INSERT INTO users (username, display_name, password_hash)
	               VALUES ('reader', 'Reader', 'x') ON CONFLICT (username) DO UPDATE SET display_name = 'Reader' RETURNING id`)
	l.Exec(`DELETE FROM reading_positions WHERE user_id = $1`, user)
	l.Exec(`INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value) VALUES ($1, $2, 'seconds', '4213.5')`,
		user, dup.edition)

	l.heal()

	if !l.exists("editions", dup.edition) {
		t.Fatal("the copy somebody is reading was removed, and their place with it")
	}
	if l.exists("editions", orig.edition) {
		t.Error("the unread original survived beside the copy being read")
	}
	if n := l.Count(`SELECT count(*) FROM grouping_members WHERE grouping_id = $1 AND media_file_id = $2`, dup.grouping, news[0]); n != 1 {
		t.Error("the kept copy lost its file")
	}
}

// Somebody CORRECTED the copy — set its series by hand — and nobody is reading
// either. The correction cannot be re-derived from the files, so the copy
// carrying it outranks the original's age. And a correction on the edition (a
// chosen cover) counts the same as one on the work.
func TestTheCopyAPersonCorrectedIsTheOneKeptPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		entity     func(book) any
	}{
		{"series on the work", "work", func(b book) any { return b.work }},
		{"cover on the edition", "edition", func(b book) any { return b.edition }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newRewriteLib(t)
			orig, dup, _, _ := l.retaggedBook("Phantasmagoria", 1)
			l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
			        VALUES ($1, $2, 'series', 'human', true)`, tc.kind, tc.entity(dup))

			l.heal()

			if !l.exists("editions", dup.edition) || !l.exists("works", dup.work) {
				t.Fatal("the copy a person corrected was removed, and the correction with it")
			}
			if l.exists("editions", orig.edition) {
				t.Error("the uncorrected original survived beside the corrected copy")
			}
		})
	}
}

// Both corrected: deleting either deletes a correction, so both stay.
func TestBothCopiesCorrectedAreBothKeptPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, _, _ := l.retaggedBook("Phantasmagoria", 1)
	for _, b := range []book{orig, dup} {
		l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
		        VALUES ('work', $1, 'title', 'human', true)`, b.work)
	}

	l.heal()

	if !l.exists("editions", orig.edition) || !l.exists("editions", dup.edition) {
		t.Error("a corrected record was removed when both carried a correction")
	}
}

// A provider's or a file's value is not a correction: an unlocked, non-human
// provenance row must not hold a copy back, or every book the series lookup
// filled would stop healing after a retag.
func TestAProviderValueIsNotACorrectionPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, _, _ := l.retaggedBook("Phantasmagoria", 1)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	        VALUES ('work', $1, 'series', 'provider', 'hardcover')`, dup.work)

	l.heal()

	if !l.exists("editions", orig.edition) || l.exists("editions", dup.edition) {
		t.Error("an unlocked provider value changed which copy survived; only age should have decided")
	}
}

// And when both are being read, neither goes.
func TestBothCopiesBeingReadAreBothKeptPostgres(t *testing.T) {
	l := newRewriteLib(t)
	orig, dup, _, _ := l.retaggedBook("Phantasmagoria", 1)
	user := l.One(`INSERT INTO users (username, display_name, password_hash)
	               VALUES ('reader', 'Reader', 'x') ON CONFLICT (username) DO UPDATE SET display_name = 'Reader' RETURNING id`)
	l.Exec(`DELETE FROM reading_positions WHERE user_id = $1`, user)
	for _, ed := range []pgtype.UUID{orig.edition, dup.edition} {
		l.Exec(`INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value) VALUES ($1, $2, 'seconds', '1')`, user, ed)
	}

	if absorbed := l.heal(); len(absorbed) != 0 {
		t.Errorf("merged books both being read: %v", absorbed)
	}
	if !l.exists("editions", orig.edition) || !l.exists("editions", dup.edition) {
		t.Error("a book somebody is reading was removed")
	}
}

// The placeholder repair's SQL against real rows: it must reach the placeholder
// and nothing beside it — not the book's real series, not a real subtitle, not
// a locked one.
func TestPlaceholderRepairTouchesOnlyPlaceholdersPostgres(t *testing.T) {
	l := newRewriteLib(t)
	ctx := context.Background()
	q := dbq.New(l.pool)
	b := l.book("Phantasmagoria", "30 days")
	l.Exec(`DELETE FROM series WHERE sort_name IN ('eries-test', 'sylvie and bruno-test')`)
	eries := l.One(`INSERT INTO series (name, sort_name) VALUES ('ERIES', 'eries-test') RETURNING id`)
	dirk := l.One(`INSERT INTO series (name, sort_name) VALUES ('Sylvie and Bruno', 'sylvie and bruno-test') RETURNING id`)
	l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, 'A'), ($1, $3, '3')`, b.work, eries, dirk)
	l.Exec(`UPDATE works SET subtitle = 'UBTITLE' WHERE id = $1`, b.work)

	series := grouping.PlaceholderSpellings("series")
	n, err := q.RemovePlaceholderWorkSeries(ctx, dbq.RemovePlaceholderWorkSeriesParams{WorkID: b.work, Placeholders: series})
	if err != nil || n != 1 {
		t.Fatalf("removed %d, %v; want exactly the ERIES link", n, err)
	}
	if l.Count(`SELECT count(*) FROM work_series WHERE work_id = $1 AND series_id = $2`, b.work, dirk) != 1 {
		t.Error("the book's real series went with the placeholder")
	}
	if err := q.DeleteUnusedPlaceholderSeries(ctx, series); err != nil {
		t.Fatal(err)
	}
	if l.exists("series", eries) || !l.exists("series", dirk) {
		t.Error("the empty placeholder series should be gone and the real one kept")
	}

	subtitles := grouping.PlaceholderSpellings("subtitle")
	clear := func() int64 {
		t.Helper()
		n, err := q.ClearPlaceholderWorkSubtitleIfUnlocked(ctx, dbq.ClearPlaceholderWorkSubtitleIfUnlockedParams{
			WorkID: b.work, Placeholders: subtitles,
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if clear() != 1 {
		t.Error("the placeholder subtitle was not cleared")
	}
	l.Exec(`UPDATE works SET subtitle = 'The Last Sylvie and Bruno' WHERE id = $1`, b.work)
	if clear() != 0 {
		t.Error("a real subtitle was cleared")
	}
	l.Exec(`UPDATE works SET subtitle = 'UBTITLE' WHERE id = $1`, b.work)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('work', $1, 'subtitle', 'human', true)`, b.work)
	if clear() != 0 {
		t.Error("a LOCKED subtitle was cleared")
	}

	// A series a person set is theirs whatever it is called. Removing the link
	// is what makes the scan re-place the book from its folder, so a held series
	// must refuse the removal outright. Locked, as every saved correction is
	// (ingest.Correct): a person who unlocks has handed the field back.
	l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, 'A')`, b.work,
		l.One(`INSERT INTO series (name, sort_name) VALUES ('ERIES', 'eries-test') RETURNING id`))
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('work', $1, 'series', 'human', true)`, b.work)
	if n, err := q.RemovePlaceholderWorkSeries(ctx, dbq.RemovePlaceholderWorkSeriesParams{WorkID: b.work, Placeholders: series}); err != nil || n != 0 {
		t.Errorf("removed %d links (%v) from a work whose series a person set", n, err)
	}
}
