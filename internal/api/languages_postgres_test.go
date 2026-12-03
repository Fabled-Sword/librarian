package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// Languages belong to the person reading: what a shelf, a search and a
// series list show is filtered by the viewer's languages, and a book whose
// language nobody knows is shown to everyone.

func (h *harness) languageShelf(t *testing.T) (lib pgtype.UUID, series string) {
	t.Helper()
	ctx := context.Background()
	var root, seriesID pgtype.UUID
	if err := h.pool.QueryRow(ctx, `INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`).Scan(&lib); err != nil {
		t.Fatalf("library: %v", err)
	}
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/books') RETURNING id`, lib,
	).Scan(&root); err != nil {
		t.Fatalf("root: %v", err)
	}
	if err := h.pool.QueryRow(ctx, `INSERT INTO series (name, sort_name) VALUES ('Saga', 'saga') RETURNING id`).Scan(&seriesID); err != nil {
		t.Fatalf("series: %v", err)
	}
	for _, b := range []struct{ title, language string }{
		{"English Book", "en"}, {"Libro Espanol", "es"}, {"Unknown Book", ""},
	} {
		h.shelfBook(t, lib, root, "ebook", b.title, true, shelfFile{"/media/books/A/" + b.title + ".epub", "content"})
		h.exec(t, `UPDATE editions SET language = NULLIF($1, '')
		           FROM edition_works JOIN works ON works.id = edition_works.work_id
		           WHERE edition_works.edition_id = editions.id AND works.title = $2`, b.language, b.title)
		h.exec(t, `INSERT INTO work_series (work_id, series_id, position)
		           SELECT id, $1, '1' FROM works WHERE title = $2`, seriesID, b.title)
	}
	return lib, db.UUIDString(seriesID)
}

func (h *harness) seriesTitles(t *testing.T, token, series string) []string {
	t.Helper()
	rec := h.send(t, http.MethodGet, "/series/"+series+"/books", token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("series books: %d %s", rec.Code, rec.Body.String())
	}
	var page shelfPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return titles(page)
}

// THE FALSIFIER. "Show every book" passes an English-only fixture;
// this one has a Spanish reader beside an English one, and a book of unknown
// language that both must see.
func TestEachPersonSeesTheirLanguagesAndUnknownBooksPostgres(t *testing.T) {
	h := newHarness(t)
	lib, series := h.languageShelf(t)
	englishID, english := h.user(t, "english", "full")
	spanishID, spanish := h.user(t, "spanish", "full")
	h.grant(t, englishID, lib, false)
	h.grant(t, spanishID, lib, false)

	// Everyone reads English until they say otherwise: the column default.
	rec := h.send(t, http.MethodPut, "/account/languages", spanish, map[string]any{"languages": []string{"Spanish", "es-MX"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("set languages: %d %s", rec.Code, rec.Body.String())
	}
	var got languagesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !slices.Equal(got.Languages, []string{"es"}) {
		t.Fatalf("languages saved as %v (%v), want [es] — folded and de-duplicated", got.Languages, err)
	}

	wantEnglish := []string{"English Book", "Unknown Book"}
	wantSpanish := []string{"Libro Espanol", "Unknown Book"}

	_, page := h.shelf(t, english, "")
	if !slices.Equal(titles(page), wantEnglish) || page.Total == nil || *page.Total != 2 {
		t.Errorf("the English reader's shelf is %v (total %v), want %v and a count of 2", titles(page), page.Total, wantEnglish)
	}
	_, page = h.shelf(t, spanish, "")
	if !slices.Equal(titles(page), wantSpanish) || page.Total == nil || *page.Total != 2 {
		t.Errorf("the Spanish reader's shelf is %v (total %v), want %v and a count of 2", titles(page), page.Total, wantSpanish)
	}
	_, page = h.shelf(t, spanish, "q=o")
	if !slices.Equal(titles(page), wantSpanish) {
		t.Errorf("the Spanish reader's search found %v, want %v", titles(page), wantSpanish)
	}
	if got := h.seriesTitles(t, english, series); !slices.Equal(got, wantEnglish) {
		t.Errorf("the English reader's series lists %v, want %v", got, wantEnglish)
	}

	// Reading both shows all three.
	h.send(t, http.MethodPut, "/account/languages", spanish, map[string]any{"languages": []string{"es", "en"}})
	if _, page := h.shelf(t, spanish, ""); len(page.Items) != 3 {
		t.Errorf("a reader of both sees %v, want all three", titles(page))
	}
}

// A code that is not a language is a field error, and nothing is saved.
func TestALanguageThatIsNotOneIsRefusedPostgres(t *testing.T) {
	h := newHarness(t)
	id, token := h.user(t, "reader", "full")
	if rec := h.send(t, http.MethodPut, "/account/languages", token, map[string]any{"languages": []string{"klingon"}}); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status = %d, want 422", rec.Code)
	}
	var langs []string
	if err := h.pool.QueryRow(context.Background(), `SELECT languages FROM users WHERE id = $1`, id).Scan(&langs); err != nil || !slices.Equal(langs, []string{"en"}) {
		t.Errorf("languages = %v (%v), want the default untouched", langs, err)
	}
}

// The first library created for a format is where its books land; a second of
// the same format is not, and each format has its own.
func TestTheFirstLibraryOfEachFormatIsTheDefaultPostgres(t *testing.T) {
	h := newHarness(t)
	id, token := h.user(t, "admin", "read")
	for _, l := range []struct{ name, format, age string }{
		{"Romance", "ebook", "1 day"}, {"Books", "ebook", "2 days"}, {"Audiobooks", "audiobook", "1 hour"},
	} {
		var lib pgtype.UUID
		if err := h.pool.QueryRow(context.Background(),
			`INSERT INTO libraries (name, format, created_at) VALUES ($1, $2, now() - $3::interval) RETURNING id`,
			l.name, l.format, l.age).Scan(&lib); err != nil {
			t.Fatalf("library: %v", err)
		}
		h.grant(t, id, lib, true)
	}
	rec := h.send(t, http.MethodGet, "/libraries", token, nil)
	var page struct {
		Items []library `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v %s", err, rec.Body.String())
	}
	defaults := map[string]bool{}
	for _, l := range page.Items {
		defaults[l.Name] = l.IsDefault
	}
	if !defaults["Books"] || defaults["Romance"] || !defaults["Audiobooks"] {
		t.Errorf("defaults = %v, want Books (the older ebook library) and Audiobooks", defaults)
	}
}
