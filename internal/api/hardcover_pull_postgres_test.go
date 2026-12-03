package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/hcsync"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// shelfHC is a reader's Hardcover shelves, served a page at a time by the
// keyset the real client uses.
type shelfHC struct {
	recordingHC
	books []providers.HardcoverShelfBook
	reads int
}

func (f *shelfHC) HardcoverShelf(_ context.Context, _ string, _, after, limit int) ([]providers.HardcoverShelfBook, error) {
	f.reads++
	var out []providers.HardcoverShelfBook
	for _, b := range f.books {
		if b.UserBookID > after && len(out) < limit {
			out = append(out, b)
		}
	}
	return out, nil
}

// A reader's Hardcover shelves, read back: only when they turn it on, and
// shown on the book here with a disagreement said and not settled.
func TestAReadersHardcoverShelvesAreReadBackPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "hc-shelf-puller", "full")
	h.grant(t, readerID, lib, false)

	work := h.filed(t, lib, "The Lad and the Lion")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	h.exec(t, `INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how)
	           VALUES ($1, 'linked', 445566, 556677, 'isbn')`, edition)
	h.exec(t, `INSERT INTO hardcover_accounts (user_id, method, access_token, hc_user_id)
	           VALUES ($1, 'token', 'shelf-token', 9)`, readerID)

	hc := &shelfHC{books: []providers.HardcoverShelfBook{
		{UserBookID: 10, BookID: 445566, EditionID: 556677, StatusID: 3, Title: "The Lad and the Lion"},
		{UserBookID: 11, BookID: 990011, StatusID: 1, Title: "The Cave Girl"},
	}}
	sender := &hcsync.Service{Q: h.q, HC: hc}
	shelf := func() int { return h.count(t, `SELECT count(*) FROM hardcover_shelf WHERE user_id = $1`, readerID) }
	set := func(body map[string]any) {
		t.Helper()
		if rec := h.send(t, http.MethodPut, "/account/hardcover/sync", reader, body); rec.Code != http.StatusOK {
			t.Fatalf("switches %v: %d %s", body, rec.Code, rec.Body.String())
		}
	}

	// Off until they turn it on: nothing is read.
	sender.Pass(t.Context())
	if hc.reads != 0 || shelf() != 0 {
		t.Fatalf("read %d pages for a reader who never turned it on", hc.reads)
	}

	set(map[string]any{"pull_shelves": true})
	if rep := sender.Pass(t.Context()); rep.Pulled != 1 {
		t.Fatalf("pass = %+v, want their shelves read", rep)
	}
	if shelf() != 2 {
		t.Errorf("shelf rows = %d, want 2", shelf())
	}

	// On the book: where their Hardcover has it, and the disagreement said.
	h.send(t, http.MethodPut, "/books/"+edition+"/position", reader, map[string]any{"seconds": 90})
	rec := h.send(t, http.MethodGet, "/books/"+edition, reader, nil)
	var b book
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.HardcoverSync == nil {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	if b.HardcoverSync.OnHardcover != "read" || b.HardcoverSync.Conflict == "" {
		t.Errorf("book says on_hardcover %q, conflict %q", b.HardcoverSync.OnHardcover, b.HardcoverSync.Conflict)
	}

	// Read now asks for a pull at once; the shelves are not read again before
	// they are due otherwise.
	if rec := h.send(t, http.MethodPost, "/account/hardcover/pull", reader, nil); rec.Code != http.StatusOK {
		t.Fatalf("read now: %d %s", rec.Code, rec.Body.String())
	}
	if rep := sender.Pass(t.Context()); rep.Pulled != 1 {
		t.Fatalf("pass = %+v, want a pull", rep)
	}
	reads := hc.reads
	sender.Pass(t.Context())
	if hc.reads != reads {
		t.Error("the shelves were read again before they were due")
	}

	// A book gone from their Hardcover goes from the copy after a full pull.
	hc.books = hc.books[1:]
	h.send(t, http.MethodPost, "/account/hardcover/pull", reader, nil)
	sender.Pass(t.Context())
	if shelf() != 1 {
		t.Errorf("shelf rows = %d after a book left their Hardcover, want 1", shelf())
	}

	// Off forgets the copy.
	set(map[string]any{"pull_shelves": false})
	if shelf() != 0 {
		t.Errorf("shelf rows = %d after turning it off, want none", shelf())
	}
}
