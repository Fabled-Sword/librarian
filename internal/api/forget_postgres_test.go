package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// Forgetting the copies whose files are gone, against a real
// database.
// The fixture's one file sits at a path not on this machine, which is the
// deleted-folder case itself; each test changes one thing about it.

// forgetAdmin is an administrator whose token may write: the press changes the
// catalogue, where the report only reads it.
func (h *harness) forgetAdmin(t *testing.T, lib pgtype.UUID) (pgtype.UUID, string) {
	t.Helper()
	id, token := h.user(t, "keeper", "full")
	h.exec(t, `UPDATE users SET is_admin = true WHERE id = $1`, id)
	h.grant(t, id, lib, true)
	return id, token
}

func (h *harness) forgetGone(t *testing.T, token string) forgetGoneResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/maintenance/forget-gone-books", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var res forgetGoneResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return res
}

// mounted puts the book's library folder somewhere real and not empty, and
// has its scans find files: a share that is there. Without it the press is
// refused as unmounted, which is the point of the tests below it.
func (h *harness) mounted(t *testing.T, b misfiledBook) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "another book.m4b"), []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.exec(t, `UPDATE root_folders SET path = $1 WHERE id = $2`, dir, b.SrcRoot)
	h.exec(t, `UPDATE scans SET files_seen = 1 WHERE root_folder_id = $1`, b.SrcRoot)
}

func (h *harness) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	return dbtest.On(t, h.pool).Count(sql, args...)
}

// A copy whose every file is gone is forgotten, its file rows with it, and the
// check it was offered from then finds nothing and offers nothing. THE BOOK
// STAYS: its work outlives the copy, and reads as missing.
func TestABookWhoseFilesAreGoneIsForgottenPostgres(t *testing.T) {
	h, b, token := forgetBook(t)
	h.scanned(t, b, "succeeded", "1 minute")
	h.mounted(t, b)
	work := dbtest.On(t, h.pool).One(`SELECT work_id FROM edition_works WHERE edition_id = $1`, b.Edition)

	check := h.integrity(t, token)["files_the_last_scan_did_not_find"]
	if check.Action == nil || check.Action.Endpoint != forgetGoneEndpoint {
		t.Fatalf("action = %+v, want the forget press offered beside the missed file", check.Action)
	}

	res := h.forgetGone(t, token)
	if res.Forgotten != 1 || res.StillOnDisk+res.Unchecked != 0 {
		t.Fatalf("response = %+v, want one forgotten and nothing else", res)
	}
	if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 0 {
		t.Error("the edition is still there")
	}
	if n := h.count(t, `SELECT count(*) FROM works WHERE id = $1`, work); n != 1 {
		t.Error("the book went with its copy; forgetting is about the copy")
	}
	if n := h.count(t, `SELECT count(*) FROM edition_works WHERE work_id = $1`, work); n != 0 {
		t.Error("the book still reads as held")
	}
	if n := h.count(t, `SELECT count(*) FROM media_files`); n != 0 {
		t.Errorf("%d file rows left behind, to sit on the missed-files list for ever", n)
	}
	after := h.integrity(t, token)["files_the_last_scan_did_not_find"]
	if after.Count != 0 || after.Action != nil {
		t.Errorf("after: count %d, action %+v; want neither", after.Count, after.Action)
	}
}

// Falsifies the one above: a press that forgot every book the scan
// missed would pass it. A file still on disk keeps its book, and so does a book
// the latest scan saw.
func TestABookWithAFileStillThereIsNotForgottenPostgres(t *testing.T) {
	t.Run("a file still on disk", func(t *testing.T) {
		h, b, token := forgetBook(t)
		h.onDisk(t)
		h.scanned(t, b, "succeeded", "1 minute")
		h.mounted(t, b)

		res := h.forgetGone(t, token)
		if res.Forgotten != 0 || res.StillOnDisk != 1 {
			t.Fatalf("response = %+v, want it counted as still on disk", res)
		}
		if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 1 {
			t.Error("a book with its file on disk was forgotten")
		}
	})
	t.Run("seen by the latest scan", func(t *testing.T) {
		h, b, token := forgetBook(t)
		h.scanned(t, b, "succeeded", "-1 minute")
		h.mounted(t, b)

		if res := h.forgetGone(t, token); res.Forgotten != 0 {
			t.Fatalf("response = %+v, want nothing forgotten", res)
		}
		if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 1 {
			t.Error("a book the latest scan saw was forgotten")
		}
	})
}

// A copy somebody has a place in goes on the one press like any other,
// and their place is set aside for when a copy comes back, so a 0-second
// position from a play that never started does not keep a dead copy on the
// shelf.
func TestACopySomeoneIsReadingIsForgottenWithTheirPlaceSetAsidePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.forgetAdmin(t, b.SrcLib)
	h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value)
	           VALUES ($1, $2, 'seconds', '4213.5')`, uid, b.Edition)
	h.scanned(t, b, "succeeded", "1 minute")
	h.mounted(t, b)

	res := h.forgetGone(t, token)
	if res.Forgotten != 1 || res.SetAside != 1 {
		t.Fatalf("response = %+v, want it forgotten with its reading kept", res)
	}
	if n := h.count(t, `SELECT count(*) FROM reading_set_aside
	                     WHERE user_id = $1 AND reading->'position'->>'value' = '4213.5'`, uid); n != 1 {
		t.Errorf("set-aside rows holding the place: %d, want 1", n)
	}
	if !strings.Contains(res.Said, "was kept") {
		t.Errorf("said = %q, want it to say the reading was kept", res.Said)
	}
}

// A share that is not mounted is an empty folder, and every file under it
// answers "does not exist". Either tell of it refuses the whole press,
// and the book stays.
func TestNothingIsForgottenWhileALibraryFolderLooksUnmountedPostgres(t *testing.T) {
	for _, c := range []struct {
		name    string
		unmount func(h *harness, t *testing.T, b misfiledBook)
		says    string
	}{
		{"the folder is empty", func(h *harness, t *testing.T, b misfiledBook) {
			h.exec(t, `UPDATE root_folders SET path = $1 WHERE id = $2`, t.TempDir(), b.SrcRoot)
		}, "is empty or cannot be read"},
		{"the folder is not there", func(h *harness, t *testing.T, b misfiledBook) {
			h.exec(t, `UPDATE root_folders SET path = $1 WHERE id = $2`,
				filepath.Join(t.TempDir(), "not mounted"), b.SrcRoot)
		}, "is empty or cannot be read"},
		{"its last scan found nothing", func(h *harness, t *testing.T, b misfiledBook) {
			h.exec(t, `UPDATE scans SET files_seen = 0 WHERE root_folder_id = $1`, b.SrcRoot)
		}, "found no files at all"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, b, token := forgetBook(t)
			h.scanned(t, b, "succeeded", "1 minute")
			h.mounted(t, b)
			c.unmount(h, t, b)

			res := h.forgetGone(t, token)
			if !res.Refused || res.Forgotten != 0 || !strings.Contains(res.Said, c.says) {
				t.Fatalf("response = %+v, want the press refused saying %q", res, c.says)
			}
			if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 1 {
				t.Error("a book was forgotten while its library folder looked unmounted")
			}
		})
	}
}

// Did-not-finish is a reader's verdict on the book, and is set aside with the
// copy like a place in it is.
func TestADidNotFinishIsSetAsideWithTheCopyPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.forgetAdmin(t, b.SrcLib)
	h.exec(t, `INSERT INTO reading_dnf (user_id, edition_id) VALUES ($1, $2)`, uid, b.Edition)
	h.scanned(t, b, "succeeded", "1 minute")
	h.mounted(t, b)

	if res := h.forgetGone(t, token); res.Forgotten != 1 || res.SetAside != 1 {
		t.Fatalf("response = %+v, want it forgotten with the verdict set aside", res)
	}
	if n := h.count(t, `SELECT count(*) FROM reading_set_aside WHERE user_id = $1`, uid); n != 1 {
		t.Errorf("set-aside rows: %d, want the did-not-finish kept", n)
	}
}

// looseFile makes the fixture's one file part of no book, as chapters left
// behind by a split can be.
//
// The BOOK goes, not only its claim on the file. Emptying the book would leave
// a book with no files, which the same press now forgets as well, and
// these tests are about the file.
// forgetBook is an audiobook on the shelf, and the token of an admin who
// manages its library and may forget what is gone from it.
func forgetBook(t *testing.T) (*harness, misfiledBook, string) {
	t.Helper()
	h := newHarness(t)
	b := h.book(t, "audiobook")
	_, token := h.forgetAdmin(t, b.SrcLib)
	return h, b, token
}

// onDisk puts every file row at a real file, so it is still there when the
// press looks.
func (h *harness) onDisk(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "01.mp3")
	if err := os.WriteFile(p, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.exec(t, `UPDATE media_files SET current_path = $1`, p)
}

func (h *harness) looseFile(t *testing.T) {
	t.Helper()
	h.exec(t, `DELETE FROM editions`)
}

// A file of no book that is gone is forgotten on the same press, and the check
// it was listed on finds nothing.
func TestAFileOfNoBookThatIsGoneIsForgottenPostgres(t *testing.T) {
	h, b, token := forgetBook(t)
	h.looseFile(t)
	h.scanned(t, b, "succeeded", "1 minute")
	h.mounted(t, b)

	res := h.forgetGone(t, token)
	if res.FilesForgotten != 1 || res.Forgotten != 0 {
		t.Fatalf("response = %+v, want one file forgotten and no book", res)
	}
	if !strings.Contains(res.Said, "Forgot 1 file that was part of no book") {
		t.Errorf("said = %q, want it to say the file went", res.Said)
	}
	if n := h.count(t, `SELECT count(*) FROM media_files`); n != 0 {
		t.Errorf("%d file rows left, to sit on the missed-files list for ever", n)
	}
	if after := h.integrity(t, token)["files_the_last_scan_did_not_find"]; after.Count != 0 {
		t.Errorf("after: count %d, want nothing listed", after.Count)
	}
}

// Falsifies the one above: a press that dropped every loose file the
// scan missed would pass it. One still on disk stays, one the latest scan saw
// stays, and none goes while its folder looks unmounted.
func TestAFileOfNoBookIsKeptUnlessItIsGonePostgres(t *testing.T) {
	t.Run("still on disk", func(t *testing.T) {
		h, b, token := forgetBook(t)
		h.looseFile(t)
		h.onDisk(t)
		h.scanned(t, b, "succeeded", "1 minute")
		h.mounted(t, b)

		if res := h.forgetGone(t, token); res.FilesForgotten != 0 {
			t.Fatalf("response = %+v, want nothing forgotten", res)
		}
		if n := h.count(t, `SELECT count(*) FROM media_files`); n != 1 {
			t.Error("a file still on disk was forgotten")
		}
	})
	t.Run("seen by the latest scan", func(t *testing.T) {
		h, b, token := forgetBook(t)
		h.looseFile(t)
		h.scanned(t, b, "succeeded", "-1 minute")
		h.mounted(t, b)

		if res := h.forgetGone(t, token); res.FilesForgotten != 0 {
			t.Fatalf("response = %+v, want nothing forgotten", res)
		}
		if n := h.count(t, `SELECT count(*) FROM media_files`); n != 1 {
			t.Error("a file the latest scan saw was forgotten")
		}
	})
	t.Run("its folder looks unmounted", func(t *testing.T) {
		h, b, token := forgetBook(t)
		h.looseFile(t)
		h.scanned(t, b, "succeeded", "1 minute")
		h.mounted(t, b)
		h.exec(t, `UPDATE root_folders SET path = $1 WHERE id = $2`, t.TempDir(), b.SrcRoot)

		res := h.forgetGone(t, token)
		if !res.Refused || res.FilesForgotten != 0 {
			t.Fatalf("response = %+v, want the press refused", res)
		}
		if n := h.count(t, `SELECT count(*) FROM media_files`); n != 1 {
			t.Error("a file was forgotten while its library folder looked unmounted")
		}
	})
}

// A BOOK WITH NO FILES GOES ON THE SAME PRESS. A shelf can hold them when
// a scan moves each one's last file to the edition beside it, and some
// still asked "another edition?" of that edition. The report names them, the
// press forgets them without a stat, and the pair card goes with them.
func TestABookWithNoFilesIsForgottenWithItsPairCardPostgres(t *testing.T) {
	h, b, token := forgetBook(t)
	h.mounted(t, b)
	one := dbtest.On(t, h.pool).One

	// The edition that took its file: same library, holding the one file.
	took := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, b.SrcLib)
	tookGroup := one(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                  VALUES ($1, 'confirmed', 'auto') RETURNING id`, took)
	emptied := one(`SELECT id FROM book_groupings WHERE edition_id = $1`, b.Edition)
	h.exec(t, `UPDATE grouping_members SET grouping_id = $1 WHERE grouping_id = $2`, tookGroup, emptied)
	h.exec(t, `INSERT INTO grouping_reconciliations (left_id, right_id, proposed, confidence)
	           VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'variant', 0.8)`, emptied, tookGroup)

	check := h.integrity(t, token)["books_with_no_files"]
	if check.Count != 1 || check.Action == nil || check.Action.Endpoint != forgetGoneEndpoint {
		t.Fatalf("check = count %d, action %+v; want the empty book named with the press beside it", check.Count, check.Action)
	}

	res := h.forgetGone(t, token)
	if res.Forgotten != 1 || res.Unchecked != 0 {
		t.Fatalf("response = %+v, want the empty book forgotten", res)
	}
	if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 0 {
		t.Error("the book with no files is still there")
	}
	// Falsifies the press: the book that took the file stays, file and all.
	if n := h.count(t, `SELECT count(*) FROM grouping_members WHERE grouping_id = $1`, tookGroup); n != 1 {
		t.Errorf("the book that took the file holds %d files, want 1", n)
	}
	if n := h.count(t, `SELECT count(*) FROM grouping_reconciliations`); n != 0 {
		t.Errorf("%d pair cards left asking about a book that is gone", n)
	}
	if after := h.integrity(t, token)["books_with_no_files"]; after.Count != 0 {
		t.Errorf("after: %d books with no files, want none", after.Count)
	}
}

// A copy with no files someone has a place in goes too, their place set aside.
func TestACopyWithNoFilesSomeoneIsReadingIsSetAsidePostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.forgetAdmin(t, b.SrcLib)
	h.mounted(t, b)
	h.exec(t, `DELETE FROM grouping_members`)
	h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value)
	           VALUES ($1, $2, 'seconds', '12')`, uid, b.Edition)

	if res := h.forgetGone(t, token); res.Forgotten != 1 || res.SetAside != 1 {
		t.Fatalf("response = %+v, want it forgotten with the place set aside", res)
	}
	if n := h.count(t, `SELECT count(*) FROM reading_set_aside WHERE user_id = $1`, uid); n != 1 {
		t.Errorf("set-aside rows: %d, want 1", n)
	}
}
