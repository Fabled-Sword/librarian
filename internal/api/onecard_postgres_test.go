package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// One card per book in each library. Otherwise Barsoom: A Princess of Mars as
// the plain ebook and as "Edition 2", both in the ebook library, is drawn as
// two cards under one title, and the navbar's search spends rows on it.
//
// The fixture is that shape: the plain ebook, a marked ebook that arrived
// FIRST (so arrival alone would pick the wrong one), the audiobook in its
// own library, and a trilogy omnibus that opens with the same book.
func TestOneCardPerBookInEachLibraryPostgres(t *testing.T) {
	h := newHarness(t)
	one := dbtest.On(t, h.pool).One
	books := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	audio := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	uid, token := h.user(t, "one-card-reader", "read")
	h.grant(t, uid, books, false)
	h.grant(t, uid, audio, false)

	work := h.filed(t, books, "A Princess of Mars")
	plain := one(`SELECT edition_id FROM edition_works WHERE work_id = $1`, work)
	copyOf := func(lib pgtype.UUID, format, marker string) pgtype.UUID {
		t.Helper()
		id := one(`INSERT INTO editions (library_id, format, edition_marker, created_at)
		           VALUES ($1, $2, NULLIF($3, ''), now() - interval '1 day') RETURNING id`, lib, format, marker)
		h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, id, work)
		return id
	}
	marked := copyOf(books, "ebook", "Edition 2")
	listened := copyOf(audio, "audiobook", "")
	second := h.filed(t, books, "The Gods of Mars")
	trilogy := one(`INSERT INTO editions (library_id, format, title, sort_title)
	                VALUES ($1, 'ebook', 'Barsoom Trilogy', 'barsoom trilogy') RETURNING id`, books)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0), ($1, $3, 1)`,
		trilogy, work, second)

	type card struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	shelf := func(lib pgtype.UUID) (map[string][]string, int64) {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/books?library_id="+db.UUIDString(lib), token, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("shelf: %d %s", rec.Code, rec.Body.String())
		}
		var page struct {
			Items []card `json:"items"`
			Total int64  `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
		by := map[string][]string{}
		for _, c := range page.Items {
			by[c.Title] = append(by[c.Title], c.ID)
		}
		return by, page.Total
	}

	// The plain copy stands for the book, though the marked one came first;
	// the omnibus keeps its own card, and the count agrees with the cards.
	got, total := shelf(books)
	if ids := got["A Princess of Mars"]; !slices.Equal(ids, []string{db.UUIDString(plain)}) {
		t.Errorf("A Princess of Mars on the ebook shelf = %v, want the plain copy %s alone", ids, db.UUIDString(plain))
	}
	if len(got["Barsoom Trilogy"]) != 1 {
		t.Errorf("the omnibus = %v, want its own card", got["Barsoom Trilogy"])
	}
	if total != 3 {
		t.Errorf("total = %d, want 3 (A Princess of Mars, The Gods of Mars, the trilogy)", total)
	}
	// The audiobook is another library's card, never folded into the ebook.
	if got, _ := shelf(audio); !slices.Equal(got["A Princess of Mars"], []string{db.UUIDString(listened)}) {
		t.Errorf("A Princess of Mars on the audiobook shelf = %v, want the audiobook", got["A Princess of Mars"])
	}

	// Begun in the marked copy, the card is that copy: it opens where they are.
	h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	           VALUES ($1, $2, 'page', '10', 20)`, uid, marked)
	if got, _ := shelf(books); !slices.Equal(got["A Princess of Mars"], []string{db.UUIDString(marked)}) {
		t.Errorf("after reading the marked copy, the card = %v, want %s", got["A Princess of Mars"], db.UUIDString(marked))
	}

	// The navbar's search: one row per book in each library, so the ebook and
	// the audiobook are each still there, and the omnibus by its own name.
	var hits struct {
		Items []shelfHit `json:"items"`
	}
	if code := h.bookSearch(t, token, "/search?q=princess+of+mars", &hits); code != http.StatusOK {
		t.Fatalf("shelf search: %d", code)
	}
	var formats []string
	for _, hit := range hits.Items {
		if hit.Title == "A Princess of Mars" {
			formats = append(formats, hit.Format)
		}
	}
	slices.Sort(formats)
	if !slices.Equal(formats, []string{"audiobook", "ebook"}) {
		t.Errorf("search rows for A Princess of Mars = %v, want one audiobook and one ebook", formats)
	}

	// The book page lists every other copy — the one the shelf folded, the
	// other format, and the omnibus it is printed in — and not itself.
	rec := h.send(t, http.MethodGet, "/books/"+db.UUIDString(plain), token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("book: %d %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		Copies []copyRef `json:"copies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := map[string]copyRef{
		db.UUIDString(marked):   {ID: db.UUIDString(marked), Format: "ebook", Edition: "Edition 2"},
		db.UUIDString(listened): {ID: db.UUIDString(listened), Format: "audiobook"},
		db.UUIDString(trilogy):  {ID: db.UUIDString(trilogy), Format: "ebook", Collection: "Barsoom Trilogy"},
	}
	if len(detail.Copies) != len(want) {
		t.Fatalf("copies = %+v, want the marked ebook, the audiobook and the trilogy", detail.Copies)
	}
	for _, c := range detail.Copies {
		if w, ok := want[c.ID]; !ok || !reflect.DeepEqual(c, w) {
			t.Errorf("copy %+v not expected (want one of %+v)", c, want)
		}
	}
}
