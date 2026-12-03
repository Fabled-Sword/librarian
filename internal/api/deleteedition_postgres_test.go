package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// Deleting an edition a person does not want, against a real database
// and a real directory.

// onShelf puts the fixture book's library folder somewhere real, with the
// book's file and its cover in a folder of its own, and returns both paths.
func (h *harness) onShelf(t *testing.T, b misfiledBook) (bookDir, file string) {
	t.Helper()
	root := t.TempDir()
	bookDir = filepath.Join(root, "E. Nesbit", "Driftwood")
	if err := os.MkdirAll(bookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(bookDir, "01.mp3")
	for _, p := range []string{file, filepath.Join(bookDir, "cover.jpg")} {
		if err := os.WriteFile(p, []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// And another author's book beside it, which must survive.
	other := filepath.Join(root, "Jules Verne", "Five Weeks in a Balloon")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "Five Weeks in a Balloon.epub"), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.exec(t, `UPDATE root_folders SET path = $1 WHERE id = $2`, root, b.SrcRoot)
	h.exec(t, `UPDATE media_files SET current_path = $1`, file)
	return bookDir, file
}

func (h *harness) deleteEdition(t *testing.T, token string, b misfiledBook) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, "/books/"+db.UUIDString(b.Edition), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

// The whole of it: the file and the folder go from disk, the rows from the
// catalogue, and a reader's place is kept.
func TestAnAdminDeletesAnEditionPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	uid, token := h.forgetAdmin(t, b.SrcLib)
	bookDir, file := h.onShelf(t, b)
	h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value)
	           VALUES ($1, $2, 'seconds', '812')`, uid, b.Edition)

	rec := h.deleteEdition(t, token, b)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var res deleteEditionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 || !res.SetAside || !strings.Contains(res.Said, "Deleted this edition") {
		t.Errorf("response = %+v", res)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the book's file is still on disk: %v", err)
	}
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Errorf("the book's folder, holding only its cover, is still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(filepath.Dir(bookDir)), "Jules Verne", "Five Weeks in a Balloon", "Five Weeks in a Balloon.epub")); err != nil {
		t.Errorf("another book's file went with it: %v", err)
	}
	if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 0 {
		t.Error("the edition is still in the catalogue")
	}
	if n := h.count(t, `SELECT count(*) FROM media_files`); n != 0 {
		t.Errorf("%d file rows left behind", n)
	}
	if n := h.count(t, `SELECT count(*) FROM reading_set_aside WHERE user_id = $1`, uid); n != 1 {
		t.Error("the reader's place was not kept")
	}
}

// Falsifiers: each is a delete that must not happen, or must not
// take what is not this edition's.
func TestAnEditionIsNotDeletedWhenItShouldNotBePostgres(t *testing.T) {
	t.Run("a manager who is not an admin", func(t *testing.T) {
		h := newHarness(t)
		b := h.book(t, "audiobook")
		uid, token := h.user(t, "manager", "full")
		h.grant(t, uid, b.SrcLib, true)
		_, file := h.onShelf(t, b)

		if rec := h.deleteEdition(t, token, b); rec.Code != http.StatusForbidden {
			t.Fatalf("status %d, want 403: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the file went though the delete was refused: %v", err)
		}
	})
	t.Run("a file outside every library folder", func(t *testing.T) {
		h := newHarness(t)
		b := h.book(t, "audiobook")
		_, token := h.forgetAdmin(t, b.SrcLib)
		h.onShelf(t, b)
		stray := filepath.Join(t.TempDir(), "01.mp3")
		if err := os.WriteFile(stray, []byte("bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.exec(t, `UPDATE media_files SET current_path = $1`, stray)

		if rec := h.deleteEdition(t, token, b); rec.Code != http.StatusConflict {
			t.Fatalf("status %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(stray); err != nil {
			t.Errorf("a file outside the library was removed: %v", err)
		}
		if n := h.count(t, `SELECT count(*) FROM editions WHERE id = $1`, b.Edition); n != 1 {
			t.Error("the edition went though nothing on disk could be")
		}
	})
	t.Run("a file another book also holds", func(t *testing.T) {
		h := newHarness(t)
		b := h.book(t, "audiobook")
		_, token := h.forgetAdmin(t, b.SrcLib)
		_, file := h.onShelf(t, b)
		work := h.one(t, `INSERT INTO works (title, sort_title) VALUES ('Other', 'other') RETURNING id`)
		ed := h.one(t, `INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, b.SrcLib)
		h.exec(t, `INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, work)
		g := h.one(t, `INSERT INTO book_groupings (edition_id, status, decided_by) VALUES ($1, 'confirmed', 'auto') RETURNING id`, ed)
		h.exec(t, `INSERT INTO grouping_members (grouping_id, media_file_id, ordinal)
		           SELECT $1, id, 0 FROM media_files`, g)

		rec := h.deleteEdition(t, token, b)
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		if _, err := os.Stat(file); err != nil {
			t.Errorf("a file the other book holds was removed: %v", err)
		}
		if n := h.count(t, `SELECT count(*) FROM media_files`); n != 1 {
			t.Error("the other book's file row went")
		}
	})
}
