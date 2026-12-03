package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The shelves above the Library page — New arrivals and Continue — and the
// fixtures the other shelf tests file their books with. (The shelf's own
// sorts and its series filing are the all-books grid's.)

// filed catalogues one book and, when series is given, places it.
func (h *harness) filed(t *testing.T, lib pgtype.UUID, title string, places ...[2]string) pgtype.UUID {
	t.Helper()
	ctx := context.Background()
	one := dbtest.On(t, h.pool).One
	work := one(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
	edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, lib)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
	for _, p := range places {
		name, pos := p[0], p[1]
		// Looked up then inserted, rather than an upsert: `series` has no
		// unique index on the name on purpose (two different series can share
		// one), so there is no conflict target to upsert against.
		var series pgtype.UUID
		if err := h.pool.QueryRow(ctx, `SELECT id FROM series WHERE name = $1`, name).Scan(&series); err != nil {
			series = one(`INSERT INTO series (name, sort_name) VALUES ($1, lower($1)) RETURNING id`, name)
		}
		// position_sort as the writers derive it: the numeric projection, or
		// NULL for a position that has none ('下' is a real value in real
		// libraries).
		//
		// NON-CAPTURING on the decimal part, and that is not style. Postgres'
		// substring(text from pattern) returns the FIRST CAPTURE GROUP when
		// the pattern has one, so `'^[0-9]+(\.[0-9]+)?'` returns the optional
		// decimals — nothing, for a whole number — and every row in this
		// fixture got a NULL position_sort. The shelf then had nothing to
		// order by and fell through to the title, which is precisely the
		// behaviour these tests exist to catch, so they failed on a fixture
		// bug that looked exactly like the real one.
		h.exec(t, `INSERT INTO work_series (work_id, series_id, position, position_sort)
		           VALUES ($1, $2, $3, substring($3 from '^([0-9]+(?:\.[0-9]+)?)')::numeric)`,
			work, series, pos)
		// And the fixture checks its own arithmetic, so a silent NULL cannot
		// come back and make these tests pass for the wrong reason.
		var sortable bool
		if err := h.pool.QueryRow(ctx,
			`SELECT position_sort IS NOT NULL FROM work_series
			 WHERE work_id = $1 AND series_id = $2 AND position = $3`, work, series, pos).Scan(&sortable); err != nil {
			t.Fatalf("read back position_sort: %v", err)
		}
		if want := pos != "" && pos[0] >= '0' && pos[0] <= '9'; sortable != want {
			t.Fatalf("position %q derived position_sort non-null = %v, want %v — the fixture is wrong, not the shelf",
				pos, sortable, want)
		}
	}
	return work
}

type sortedPage struct {
	Items []struct {
		Title string `json:"title"`
	} `json:"items"`
}

// inOrder is the titles AS THE SERVER GAVE THEM. Not titles(), which sorts —
// the order is the whole subject here, and a sorted copy of it would pass
// whatever the server did.
func inOrder(p sortedPage) []string {
	out := make([]string, 0, len(p.Items))
	for _, b := range p.Items {
		out = append(out, b.Title)
	}
	return out
}

func (h *harness) shelfLibrary(t *testing.T) (pgtype.UUID, string) {
	t.Helper()
	var lib pgtype.UUID
	if err := h.pool.QueryRow(context.Background(),
		`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`).Scan(&lib); err != nil {
		t.Fatalf("library: %v", err)
	}
	uid, token := h.user(t, "shelf-reader", "read")
	h.grant(t, uid, lib, false)
	return lib, token
}

// The New arrivals strip: newest first, and only what arrived inside
// the window — a book added long ago is not new, however few came after it.
func TestNewArrivalsAreTheRecentOnesNewestFirstPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	for title, age := range map[string]string{"Old": "40 days", "Fresh": "1 hour", "Week": "7 days"} {
		work := h.filed(t, lib, title)
		h.exec(t, `UPDATE editions SET created_at = now() - $2::interval
		           WHERE id = (SELECT edition_id FROM edition_works WHERE work_id = $1)`, work, age)
	}

	req := httptest.NewRequest(http.MethodGet, "/new-arrivals?library_id="+db.UUIDString(lib), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("new arrivals: %d %s", rec.Code, rec.Body.String())
	}
	var page sortedPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got, want := inOrder(page), []string{"Fresh", "Week"}; !slices.Equal(got, want) {
		t.Errorf("new arrivals = %v, want %v", got, want)
	}
}

// Continue follows the library on screen, as the audiobooks/books filter
// does. Without a library it is still every book this reader has started.
func TestContinueFollowsTheLibraryOnScreenPostgres(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	lib := func(name, format string) pgtype.UUID {
		var id pgtype.UUID
		if err := h.pool.QueryRow(ctx, `INSERT INTO libraries (name, format) VALUES ($1, $2) RETURNING id`,
			name, format).Scan(&id); err != nil {
			t.Fatalf("library: %v", err)
		}
		return id
	}
	books, audio := lib("Books", "ebook"), lib("Audiobooks", "audiobook")
	uid, token := h.user(t, "continuing-reader", "read")
	h.grant(t, uid, books, false)
	h.grant(t, uid, audio, false)
	for l, title := range map[pgtype.UUID]string{books: "The Monster Men", audio: "The Outlaw of Torn"} {
		work := h.filed(t, l, title)
		h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
		           SELECT $1, edition_id, 'page', '10', 20 FROM edition_works WHERE work_id = $2`, uid, work)
	}

	continuing := func(query string) []string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/continuing"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("continuing%s: %d %s", query, rec.Code, rec.Body.String())
		}
		var page sortedPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
		got := inOrder(page)
		slices.Sort(got)
		return got
	}

	if got := continuing("?library_id=" + db.UUIDString(audio)); !slices.Equal(got, []string{"The Outlaw of Torn"}) {
		t.Errorf("Continue in the audiobook library = %v, want The Outlaw of Torn alone", got)
	}
	if got := continuing("?library_id=" + db.UUIDString(books)); !slices.Equal(got, []string{"The Monster Men"}) {
		t.Errorf("Continue in the ebook library = %v, want The Monster Men alone", got)
	}
	if got := continuing(""); !slices.Equal(got, []string{"The Monster Men", "The Outlaw of Torn"}) {
		t.Errorf("Continue with no library = %v, want both", got)
	}
}

// Continue says where in the book the reader is, in words: the
// label the reader saved with its place, not the CFI or page fraction no one
// reads.
func TestContinueSaysWhereTheReaderIsPostgres(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	var books pgtype.UUID
	if err := h.pool.QueryRow(ctx, `INSERT INTO libraries (name, format) VALUES ('Labelled', 'ebook') RETURNING id`).
		Scan(&books); err != nil {
		t.Fatalf("library: %v", err)
	}
	// A token that may write: the reader's place is saved through the API.
	uid, token := h.user(t, "labelled-reader", "full")
	h.grant(t, uid, books, false)
	work := h.filed(t, books, "Barsoom")
	var edition pgtype.UUID
	if err := h.pool.QueryRow(ctx, `SELECT edition_id FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}

	put := httptest.NewRequest(http.MethodPut, "/books/"+db.UUIDString(edition)+"/position", strings.NewReader(
		`{"kind":"cfi","value":"epubcfi(/6/8!/4/2)","progress_pct":25,"label":"  Chapter 3  "}`))
	put.Header.Set("Authorization", "Bearer "+token)
	put.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, put)
	if rec.Code != http.StatusOK {
		t.Fatalf("put position: %d %s", rec.Code, rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/continuing?library_id="+db.UUIDString(books), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	var page struct {
		Items []struct {
			Title         string  `json:"title"`
			ProgressPct   float64 `json:"progress_pct"`
			ProgressLabel string  `json:"progress_label"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || len(page.Items) != 1 {
		t.Fatalf("continuing: %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if got := page.Items[0]; got.ProgressLabel != "Chapter 3" || got.ProgressPct != 25 {
		t.Errorf("Continue shows %+v, want Chapter 3 at 25%%", got)
	}
}
