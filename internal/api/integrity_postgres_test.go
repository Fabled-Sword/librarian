package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The catalogue checks, against a real database — the only place their SQL can
// be wrong and get caught.
//
// Each test starts from h.book's fixture, which is a CONSISTENT catalogue as far
// as these checks are concerned (the book's one file is under its own library's
// folder), and introduces exactly one defect. The clean test is the control:
// without it, a check that always reported one finding would pass every other
// test in this file.

// admin makes an administrator holding a READ token — an ordinary
// credential shape, so these tests also prove the report is reachable with it.
func (h *harness) admin(t *testing.T) (pgtype.UUID, string) {
	t.Helper()
	id, token := h.user(t, "admin", "read")
	if _, err := h.pool.Exec(context.Background(),
		`UPDATE users SET is_admin = true WHERE id = $1`, id); err != nil {
		t.Fatalf("promote: %v", err)
	}
	return id, token
}

func (h *harness) integrity(t *testing.T, token string) map[string]integrityCheck {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/maintenance/integrity", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var report integrityReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byKey := make(map[string]integrityCheck, len(report.Checks))
	for _, c := range report.Checks {
		byKey[c.Key] = c
	}
	if len(byKey) != len(integrityChecks) {
		t.Fatalf("the report carries %d checks, want %d", len(byKey), len(integrityChecks))
	}
	return byKey
}

func (h *harness) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	dbtest.On(t, h.pool).Exec(sql, args...)
}

func TestACleanCatalogueReportsNothingPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)

	for key, c := range h.integrity(t, token) {
		if c.Count != 0 || c.Hidden != 0 || len(c.Findings) != 0 {
			t.Errorf("%s on a clean catalogue: count %d, hidden %d, %d named",
				key, c.Count, c.Hidden, len(c.Findings))
		}
	}
}

func TestABookWhoseFilesLiveInAnotherLibraryIsNamedPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)

	// A book moved by hand into the other library's folder: the file is
	// there and the edition still belongs to the library it left.
	h.exec(t, `UPDATE media_files SET root_folder_id = $1`, b.DstRoot)

	c := h.integrity(t, token)["books_in_two_libraries"]
	if c.Count != 1 {
		t.Fatalf("count = %d, want 1", c.Count)
	}
	if len(c.Findings) != 1 || len(c.Findings[0].Books) != 1 {
		t.Fatalf("findings = %+v, want one book", c.Findings)
	}
	got := c.Findings[0].Books[0]
	if got.ID != db.UUIDString(b.Edition) || got.Title != "Driftwood" || got.Library != "Books" || !got.HasPage {
		t.Errorf("named %+v, want Driftwood in Books with a page", got)
	}
}

// Access. The check is global — an admin must learn the engine is broken —
// but the title belongs to a library this admin was never given.
func TestABookInALibraryTheAdminCannotSeeIsCountedNotNamedPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	_, token := h.admin(t) // no grant on either library
	h.exec(t, `UPDATE media_files SET root_folder_id = $1`, b.DstRoot)

	c := h.integrity(t, token)["books_in_two_libraries"]
	if c.Count != 1 {
		t.Fatalf("count = %d, want 1: the check is not scoped, only the names are", c.Count)
	}
	if len(c.Findings) != 0 {
		t.Errorf("named %+v from a library the caller cannot see", c.Findings)
	}
	if c.Hidden != 1 {
		t.Errorf("hidden = %d, want 1", c.Hidden)
	}
}

func TestABookWithNoWorkIsNamedWithoutAPagePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)
	h.exec(t, `DELETE FROM edition_works WHERE edition_id = $1`, b.Edition)

	c := h.integrity(t, token)["books_without_a_work"]
	if c.Count != 1 || len(c.Findings) != 1 {
		t.Fatalf("count = %d with %d named, want 1 and 1 — an inner join to works would hide it",
			c.Count, len(c.Findings))
	}
	got := c.Findings[0].Books[0]
	if got.ID != db.UUIDString(b.Edition) {
		t.Errorf("named %s, want %s", got.ID, db.UUIDString(b.Edition))
	}
	if got.HasPage {
		t.Error("has_page is true for a book GetEditionForUser cannot open")
	}
}

// spanningPair builds a second book in the OTHER library and returns the two
// groupings in the order the `left_id < right_id` CHECK demands, ready for a
// reconciliation row. Shared so the tests below differ only in how the
// reconciliation is resolved, which is the thing under test — a copy per
// test would let the fixtures drift and hide which difference mattered.
func (h *harness) spanningPair(t *testing.T, b misfiledBook) (left, right pgtype.UUID) {
	t.Helper()
	ctx := context.Background()
	var work, other pgtype.UUID
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO works (title, sort_title) VALUES ('The Phoenix and the Carpet', 'phoenix and the carpet') RETURNING id`,
	).Scan(&work); err != nil {
		t.Fatalf("insert work: %v", err)
	}
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, b.DstLib,
	).Scan(&other); err != nil {
		t.Fatalf("insert edition: %v", err)
	}
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, other, work)
	h.exec(t, `INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto')`, other)
	if err := h.pool.QueryRow(ctx,
		`SELECT least(a.id, z.id), greatest(a.id, z.id)
		 FROM book_groupings a, book_groupings z
		 WHERE a.edition_id = $1 AND z.edition_id = $2`, b.Edition, other,
	).Scan(&left, &right); err != nil {
		t.Fatalf("order pair: %v", err)
	}
	return left, right
}

// crossLibraryPair is an audiobook in one library and another in a second,
// with their groupings as spanningPair orders them, and the token of an admin
// who can see both libraries.
func crossLibraryPair(t *testing.T) (h *harness, left, right pgtype.UUID, token string) {
	t.Helper()
	h = newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)
	h.grant(t, uid, b.DstLib, false)
	left, right = h.spanningPair(t, b)
	return h, left, right, token
}

// A pair of books in two libraries, by how it was proposed and answered.
//   - An unanswered `same` claim: no damage yet, but confirming it would
//     absorb one book's files into the other, so it counts and names both.
//   - Answered yes: damage already done, said in its own sentence so a
//     question and a mistake do not read alike. A check that counted only
//     open claims would pass every other row and miss this one.
//   - Answered no: harmless, and history belongs in the review queue.
//   - A variant, linked or not: an ebook and an audiobook of one work are a
//     variant by construction, two editions of one work, not a claim about
//     files; counting them would fill the page with the engine working.
func TestACrossLibraryPairIsAFindingOnlyWhenItClaimsTheFilesPostgres(t *testing.T) {
	for _, c := range []struct {
		name               string
		proposed, answered string // answered "" is a pair nobody has answered
		note               string // "" when the pair is not a finding
	}{
		{"unanswered same", "same", "", "Still unanswered"},
		{"same answered yes", "same", "same", "Already answered yes"},
		{"same answered no", "same", "distinct", ""},
		{"variant linked", "variant", "variant", ""},
		{"unanswered variant", "variant", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, left, right, token := crossLibraryPair(t)
			if c.answered == "" {
				h.exec(t, `INSERT INTO grouping_reconciliations (left_id, right_id, proposed) VALUES ($1, $2, $3)`,
					left, right, c.proposed)
			} else {
				h.exec(t, `INSERT INTO grouping_reconciliations
				             (left_id, right_id, proposed, resolved_as, resolved_by, resolved_at)
				           VALUES ($1, $2, $3, $4, 'auto', now())`, left, right, c.proposed, c.answered)
			}

			got := h.integrity(t, token)["one_grouping_claimed_across_two_libraries"]
			if c.note == "" {
				if got.Count != 0 || len(got.Findings) != 0 {
					t.Fatalf("count = %d with %d named, want none", got.Count, len(got.Findings))
				}
				return
			}
			if got.Count != 1 || len(got.Findings) != 1 {
				t.Fatalf("count = %d with %d named, want 1 and 1", got.Count, len(got.Findings))
			}
			titles := map[string]bool{}
			for _, book := range got.Findings[0].Books {
				titles[book.Title] = true
			}
			if len(titles) != 2 || !titles["Driftwood"] || !titles["The Phoenix and the Carpet"] {
				t.Errorf("the pair named %+v, want both books", got.Findings[0].Books)
			}
			if !strings.Contains(got.Findings[0].Note, c.note) {
				t.Errorf("note = %q, want %q", got.Findings[0].Note, c.note)
			}
		})
	}
}

// path records one name these bytes are filed under. The fixture inserts none,
// which is why the clean-catalogue control above still passes with this check
// in the list.
func (h *harness) path(t *testing.T, p string) {
	t.Helper()
	h.exec(t, `INSERT INTO media_file_paths (media_file_id, root_folder_id, path)
	           SELECT id, root_folder_id, $1 FROM media_files`, p)
}

// One payload, two folder names.
//
// HOUSEKEEPING, and the flag is asserted because it is what stops a permanently
// non-zero number reading as a permanent defect — a library's contents are often
// filed this way, so a red number here would never clear and would teach
// them to stop reading the page.
//
// The finding is PATHS: content_hash is unique, so this is ONE media_files row
// and no title can say which two folders hold it.
func TestOnePayloadInTwoFoldersIsNamedByItsPathsPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)

	h.path(t, "/media/books/E. Nesbit/Driftwood/01.mp3")
	h.path(t, "/media/books/Someone Else/Driftwood/01.mp3")

	c := h.integrity(t, token)["contents_in_several_folders"]
	if !c.Housekeeping {
		t.Error("not marked housekeeping: its number can never be zero, so it would read as a defect for ever")
	}
	if c.Count != 1 || len(c.Findings) != 1 {
		t.Fatalf("count = %d with %d named, want 1 and 1", c.Count, len(c.Findings))
	}
	f := c.Findings[0]
	if len(f.Books) != 0 {
		t.Errorf("named books %+v; the subject of this check is the disk", f.Books)
	}
	if len(f.Paths) != 2 {
		t.Fatalf("paths = %+v, want both folders named", f.Paths)
	}
	// array_agg orders them, so the list is the same on every visit — "Check
	// again" reshuffling a list reads as a list that changed.
	if f.Paths[0] > f.Paths[1] {
		t.Errorf("paths = %+v, want them ordered", f.Paths)
	}
}

// Falsifies the test above. TWO NAMES IN ONE FOLDER is the ordinary
// `Title.epub` beside `Author - Title.epub` shape — common in a library filled from
// several sources — and reporting those would bury the ones that
// matter. A check counting every duplicated path would pass the test above and
// fail this one.
func TestTwoNamesInOneFolderIsNotAFindingPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)

	h.path(t, "/media/books/E. Nesbit/Driftwood/01.mp3")
	h.path(t, "/media/books/E. Nesbit/Driftwood/E. Nesbit - 01.mp3")

	c := h.integrity(t, token)["contents_in_several_folders"]
	if c.Count != 0 || len(c.Findings) != 0 {
		t.Errorf("count = %d with %d named, want none: two names in ONE folder is not two folders",
			c.Count, len(c.Findings))
	}
}

// scanned records a completed scan of the fixture's root, started `offset`
// from now. The fixture's one file was last seen at insert time, so a scan
// started after it is a scan that did not come across that file.
func (h *harness) scanned(t *testing.T, b misfiledBook, state, offset string) {
	t.Helper()
	h.exec(t, `INSERT INTO scans (root_folder_id, library_id, state, mode, started_at, finished_at)
	           VALUES ($1, $2, $3, 'full', now() + $4::interval, now() + $4::interval + interval '1 second')`,
		b.SrcRoot, b.SrcLib, state, offset)
}

// A file the latest completed scan did not find, and GONE from disk.
//
// HOUSEKEEPING, named by its path, and the note says both halves: whether it is
// on disk and whether a book holds it. The fixture's path is not on this
// machine, which is the real situation this exists for.
func TestAFileTheLastScanMissedIsNamedWithWhereItStandsPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)
	h.scanned(t, b, "succeeded", "1 minute")

	c := h.integrity(t, token)["files_the_last_scan_did_not_find"]
	if !c.Housekeeping {
		t.Error("not marked housekeeping: this reports the disk, not a defect the scanner left")
	}
	if c.Count != 1 || len(c.Findings) != 1 {
		t.Fatalf("count = %d with %d named, want 1 and 1", c.Count, len(c.Findings))
	}
	f := c.Findings[0]
	if len(f.Paths) != 1 || f.Paths[0] != "/media/books/E. Nesbit/Driftwood/01.mp3" {
		t.Errorf("paths = %+v, want the file's own path", f.Paths)
	}
	if f.Note != "No longer on disk (part of a book)." {
		t.Errorf("note = %q, want it gone from disk and still held by a book", f.Note)
	}
}

// STILL ON DISK is the case that matters in practice: a file that exists and
// that the scan counted as vanished anyway. The report has to say so, or it
// reads as data loss.
func TestAMissedFileStillOnDiskSaysSoPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)

	onDiskPath := filepath.Join(t.TempDir(), "01.mp3")
	if err := os.WriteFile(onDiskPath, []byte("audio"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	h.exec(t, `UPDATE media_files SET current_path = $1`, onDiskPath)
	// And no book holds it: the grouping member goes, the file row stays.
	h.exec(t, `DELETE FROM grouping_members`)
	h.scanned(t, b, "succeeded", "1 minute")

	c := h.integrity(t, token)["files_the_last_scan_did_not_find"]
	if len(c.Findings) != 1 {
		t.Fatalf("findings = %+v, want the one file", c.Findings)
	}
	want := "Still on disk (not part of any book) — the scan passed over it without marking it seen."
	if got := c.Findings[0].Note; got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
}

// Falsifies the two above. A check that named every file would pass
// both. These are the three ways a file must NOT be reported: never scanned, seen
// by the latest scan, and a newer scan that did not finish.
func TestOnlyTheLatestCompletedScanCanMissAFilePostgres(t *testing.T) {
	cases := []struct {
		name  string
		scans [][2]string // state, offset
	}{
		// No completed scan has made any claim about this folder yet.
		{"never scanned", nil},
		// The scan started before the file was last seen, so it saw it.
		{"seen by the latest scan", [][2]string{{"succeeded", "-1 minute"}}},
		// A cancelled scan has "not seen" everything it never reached. The
		// completed scan before it saw the file.
		{"a newer scan that did not finish", [][2]string{
			{"succeeded", "-1 minute"}, {"cancelled", "1 minute"}, {"failed", "2 minutes"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			b := h.book(t, "audiobook")
			uid, token := h.admin(t)
			h.grant(t, uid, b.SrcLib, false)
			for _, s := range tc.scans {
				h.scanned(t, b, s[0], s[1])
			}
			c := h.integrity(t, token)["files_the_last_scan_did_not_find"]
			if c.Count != 0 {
				t.Errorf("count = %d with %+v, want none", c.Count, c.Findings)
			}
		})
	}
}

// A file the scan keeps out of every book — a second copy of a book in a
// format it already has — is named by its path, as housekeeping. The book's
// own file, which a book holds, is not.
func TestAFileNoBookHoldsIsNamedByItsPathPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "ebook")
	uid, token := h.admin(t)
	h.grant(t, uid, b.SrcLib, false)
	h.exec(t, `INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
	           VALUES ('a later copy', '/media/books/George Eliot/Middlemarch/Middlemarch - George Eliot.mobi', $1, 1)`, b.SrcRoot)

	c := h.integrity(t, token)["files_no_book_holds"]
	if !c.Housekeeping {
		t.Error("not marked housekeeping: what is kept on disk is its owner's choice, not a defect")
	}
	if c.Count != 1 || len(c.Findings) != 1 || len(c.Findings[0].Paths) != 1 ||
		c.Findings[0].Paths[0] != "/media/books/George Eliot/Middlemarch/Middlemarch - George Eliot.mobi" {
		t.Fatalf("check = %+v, want the one file no book holds, by its path", c)
	}
	if held := h.integrity(t, token)["books_held_twice"]; !held.Housekeeping || held.Count != 0 {
		t.Errorf("books held twice = %+v, want housekeeping and nothing on a shelf of one book", held)
	}
}
