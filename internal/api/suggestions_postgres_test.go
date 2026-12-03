package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// Suggestions: books to START — a standalone, or the first of a
// series — from worlds the reader has not begun. Against Postgres because the
// whole rule is the query's, and a fake would be the predicate written twice.

func (h *harness) suggestions(t *testing.T, token, query string) []string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/suggestions"+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("suggestions: %d %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items []struct {
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	titles := make([]string, 0, len(page.Items))
	for _, b := range page.Items {
		titles = append(titles, b.Title)
	}
	// The draw is shuffled; what is drawn is the claim, not the order.
	slices.Sort(titles)
	return titles
}

func (h *harness) readerID(t *testing.T, name string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := h.pool.QueryRow(context.Background(),
		`SELECT id FROM users WHERE username = $1`, name).Scan(&id); err != nil {
		t.Fatalf("user %s: %v", name, err)
	}
	return id
}

func TestSuggestionsAreTheWaysIntoWorldsNotYetBegunPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	// Every edition of a work, for marking it read.
	mark := func(table string, work pgtype.UUID) {
		t.Helper()
		switch table {
		case "position":
			h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
			           SELECT $1, edition_id, 'page', '10', 20 FROM edition_works WHERE work_id = $2`, uid, work)
		case "finished":
			h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
			           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, uid, work)
		case "dnf":
			h.exec(t, `INSERT INTO reading_dnf (user_id, edition_id)
			           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, uid, work)
		}
	}

	// Ways in.
	h.filed(t, lib, "The Monster Men")                               // a standalone
	h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom", "1"}) // the first of a series

	// Not ways in.
	h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom", "2"})                      // mid-series
	h.filed(t, lib, "Tarzan of the Apes", [2]string{"Tarzan", "1"})                     // first, but the world is begun…
	mark("position", h.filed(t, lib, "The Return of Tarzan", [2]string{"Tarzan", "2"})) // …here
	mark("finished", h.filed(t, lib, "The Outlaw of Torn"))                             // read
	mark("dnf", h.filed(t, lib, "The Lad and the Lion"))                                // given up on
	h.filed(t, lib, "The Master Mind of Mars", [2]string{"The Moon Men", "2"})          // book 1 exists, not here
	h.filed(t, lib, "The Efficiency Expert", [2]string{"Rithmatist", "下"})              // place unknown

	// The Moon Men's first book is in a library this reader cannot see: it
	// is still book 1 of that series, so book 2 is still not the way in.
	var hidden pgtype.UUID
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO libraries (name, format) VALUES ('Elsewhere', 'ebook') RETURNING id`).Scan(&hidden); err != nil {
		t.Fatalf("library: %v", err)
	}
	h.filed(t, hidden, "Thuvia, Maid of Mars", [2]string{"The Moon Men", "1"})

	got := h.suggestions(t, token, "?library_id="+db.UUIDString(lib))
	if want := []string{"A Princess of Mars", "The Monster Men"}; !slices.Equal(got, want) {
		t.Fatalf("suggested %v, want %v", got, want)
	}

	// Begun is begun whichever book was opened: reading the standalone takes
	// it off, and opening Barsoom 2 closes Barsoom's door too.
	h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	           SELECT $1, ew.edition_id, 'page', '1', 1 FROM edition_works ew
	           JOIN works ON works.id = ew.work_id WHERE works.title IN ('The Monster Men', 'The Gods of Mars')`, uid)
	if got := h.suggestions(t, token, ""); len(got) != 0 {
		t.Fatalf("with both worlds begun, suggested %v, want nothing", got)
	}
}

func TestSuggestionsAreAnotherReadersOwnPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	other, _ := h.user(t, "someone-else", "read")
	h.grant(t, other, lib, false)

	// Someone else finishing a book does not make it begun for this reader.
	work := h.filed(t, lib, "The Monster Men")
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
	           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, other, work)

	if got := h.suggestions(t, token, ""); !slices.Equal(got, []string{"The Monster Men"}) {
		t.Fatalf("suggested %v, want [The Monster Men]", got)
	}
}
