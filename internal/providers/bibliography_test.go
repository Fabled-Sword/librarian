package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// The bibliography client against a fake Hardcover that answers each of the
// three queries by what it is asked. Shapes follow the spike's live responses;
// no test touches the network.

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables"`
}

func hardcoverServer(t *testing.T, answer func(gqlRequest) string) (*Client, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		var req gqlRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("request body: %v", err)
		}
		_, _ = rw.Write([]byte(answer(req)))
	}))
	t.Cleanup(srv.Close)
	q := &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: srv.URL, ApiKey: "hc-token", RequiresApiKey: true, RateLimitPerMin: 60, TimeoutMs: 2000},
	}}
	return &Client{Q: q, Sleep: noWait}, &calls
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func contribution(id int, name string, role any) map[string]any {
	return map[string]any{"contribution": role, "author": map[string]any{"id": id, "name": name}}
}

func authorHits(docs ...map[string]any) string {
	hits := make([]map[string]any, 0, len(docs))
	for _, d := range docs {
		hits = append(hits, map[string]any{"document": d})
	}
	return jsonOf(map[string]any{"data": map[string]any{"search": map[string]any{"results": map[string]any{"hits": hits}}}})
}

// Our own book's ISBN names the author, and it names them among the book's
// other credits by NAME, so "Burroughs, Edgar Rice" on the shelf is Hardcover's
// Edgar Rice Burroughs and not the book's illustrator.
func TestAnOwnedISBNNamesTheAuthor(t *testing.T) {
	c, _ := hardcoverServer(t, func(r gqlRequest) string {
		if !strings.Contains(r.Query, "editions(") {
			t.Errorf("asked %q before the identifier route answered", r.Query)
		}
		return jsonOf(map[string]any{"data": map[string]any{"editions": []any{
			map[string]any{"book": map[string]any{"id": 1, "contributions": []any{
				contribution(204214, "Edgar Rice Burroughs", nil),
				contribution(9, "Frank E. Schoonover", "Illustrator"),
			}}},
		}}})
	})
	a, ok, err := c.FindAuthor(context.Background(), AuthorQuery{Name: "Burroughs, Edgar Rice", Identifiers: []string{"9780000000170", "B0FAKE0004"}})
	if err != nil || !ok {
		t.Fatalf("FindAuthor = %+v, %v, %v", a, ok, err)
	}
	if a.ID != "204214" || a.Name != "Edgar Rice Burroughs" || !a.ByIdentifier {
		t.Errorf("got %+v, want Hardcover's Edgar Rice Burroughs found by identifier", a)
	}
}

// FALSIFIES THE ABOVE. The shelf files Morgan Blake, the narrator, as
// the author of The Sea-Wolf; the ISBN's book credits Jack London. That must not
// come back as Blake by identifier. The name search finds a Morgan Blake — a
// real author — and says only that it was found BY NAME, which the pass then
// refuses to believe without one of our books in his bibliography.
func TestANarratorFiledAsAuthorIsOnlyANameMatch(t *testing.T) {
	c, _ := hardcoverServer(t, func(r gqlRequest) string {
		if strings.Contains(r.Query, "editions(") {
			return jsonOf(map[string]any{"data": map[string]any{"editions": []any{
				map[string]any{"book": map[string]any{"id": 2, "contributions": []any{contribution(126561, "Jack London", nil)}}},
			}}})
		}
		return authorHits(
			map[string]any{"id": "148210", "name": "Morgan Blake", "alternate_names": []string{}, "books_count": 59},
			map[string]any{"id": "7", "name": "Morgan Blake Fan Club", "books_count": 900},
		)
	})
	a, ok, err := c.FindAuthor(context.Background(), AuthorQuery{Name: "Morgan Blake", Identifiers: []string{"9780000000187"}})
	if err != nil || !ok {
		t.Fatalf("FindAuthor = %+v, %v, %v", a, ok, err)
	}
	if a.ID != "148210" || a.ByIdentifier {
		t.Errorf("got %+v, want the exact name found by name only", a)
	}
}

func book(id int, title string, extra map[string]any) map[string]any {
	b := map[string]any{"id": id, "title": title, "users_count": 10, "compilation": false, "canonical_id": nil,
		"contributions": []any{contribution(168073, "Jules Verne", nil)}}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

// Top-level books, paged until a short page: a nested list is capped at 100
// rows without saying so, which is how the spike first read Burroughs as 19 of
// 62.
func TestABibliographyIsPagedToItsEnd(t *testing.T) {
	var offsets []int
	c, calls := hardcoverServer(t, func(r gqlRequest) string {
		o := int(r.Variables["o"].(float64))
		offsets = append(offsets, o)
		n := pageSize
		if o > 0 {
			n = 3
		}
		books := make([]any, 0, n)
		for i := 0; i < n; i++ {
			books = append(books, book(o+i+1, "Book", nil))
		}
		return jsonOf(map[string]any{"data": map[string]any{"books": books}})
	})
	got, err := c.AuthorBooks(context.Background(), Author{Provider: "hardcover", ID: "168073"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != pageSize+3 || *calls != 2 || offsets[1] != pageSize {
		t.Errorf("got %d books in %d calls at offsets %v, want %d in 2", len(got), *calls, offsets, pageSize+3)
	}
}

// What one record becomes: the facts the catalogue reads, the credits, the
// series cleaned as the series lookup cleans them.
func TestABookRecordReadsAsTheCatalogueNeedsIt(t *testing.T) {
	c, _ := hardcoverServer(t, func(gqlRequest) string {
		return jsonOf(map[string]any{"data": map[string]any{"books": []any{
			book(1, "Journey to the Center of the Earth", map[string]any{
				"subtitle": "", "description": "<p>A voyages extraordinaires.</p>", "release_date": "2018-05-08", "users_count": 4100,
				"book_series": []any{map[string]any{"position": 2.0, "series": map[string]any{"name": "Voyages Extraordinaires"}}},
				"editions": []any{
					map[string]any{"isbn_13": "9780000000286", "reading_format_id": 1, "language": map[string]any{"code2": "en"}},
					map[string]any{"asin": "b0fake0018", "reading_format_id": 4, "language": map[string]any{"code2": "EN"}},
					map[string]any{"isbn_13": "9780000000408", "reading_format_id": 1, "language": map[string]any{"code2": "es"}},
				},
			}),
			book(2, "Journey to the Center of the Earth", map[string]any{"canonical_id": 1, "users_count": 0}),
			book(3, "Voyages Extraordinaires, Vol. 1", map[string]any{"compilation": true,
				"contributions": []any{contribution(5, "Somebody Else", nil), contribution(168073, "Jules Verne", "Editor")}}),
		}}})
	})
	got, err := c.AuthorBooks(context.Background(), Author{Provider: "hardcover", ID: "168073"})
	if err != nil || len(got) != 3 {
		t.Fatalf("AuthorBooks = %d books, %v", len(got), err)
	}

	ac := got[0]
	if !ac.AuthorCredit || !ac.HasEbook || ac.Split || ac.Compilation || ac.Readers != 4100 {
		t.Errorf("facts = credit %v ebook %v split %v compilation %v readers %d",
			ac.AuthorCredit, ac.HasEbook, ac.Split, ac.Compilation, ac.Readers)
	}
	if strings.Join(ac.Languages, ",") != "en,es" {
		t.Errorf("languages = %v, want en and es once each", ac.Languages)
	}
	if len(ac.Series) != 1 || ac.Series[0].Name != "Voyages Extraordinaires" || ac.Series[0].Position != "2" {
		t.Errorf("series = %+v", ac.Series)
	}
	if len(ac.Identifiers) != 3 || ac.Identifiers[1] != (Identifier{"asin", "B0FAKE0018"}) {
		t.Errorf("identifiers = %+v", ac.Identifiers)
	}
	if ac.Released.Format("2006-01-02") != "2018-05-08" || len(ac.Authors) != 1 || ac.Authors[0].ID != "168073" {
		t.Errorf("released %v, authors %+v", ac.Released, ac.Authors)
	}
	if got[1].CanonicalID != "1" {
		t.Errorf("a duplicate record reads canonical %q, want 1", got[1].CanonicalID)
	}
	omnibus := got[2]
	if omnibus.AuthorCredit || !omnibus.Compilation || !omnibus.Split {
		t.Errorf("an omnibus she edited reads credit %v compilation %v split %v", omnibus.AuthorCredit, omnibus.Compilation, omnibus.Split)
	}
}

func TestSplitTitles(t *testing.T) {
	for title, want := range map[string]bool{
		"Tarzan of the Apes, Part 1":     true,
		"The Return of Tarzan: Part Two": true,
		"The Son of Tarzan (Vol. 2)":     true,
		"The Beasts of Tarzan (1 of 3)":  true,
		"Tarzan of the Apes":             false,
		"Part of the Family":             false,
		"Volume One of Everything Else":  false,
		"Catch-22":                       false,
	} {
		if IsSplitTitle(title) != want {
			t.Errorf("IsSplitTitle(%q) = %v, want %v", title, !want, want)
		}
	}
}

// A stored record reads back as the book it was stored from: adoption writes
// details from provider_records without asking Hardcover again.
func TestAStoredRecordReadsBackAsTheBook(t *testing.T) {
	raw := json.RawMessage(jsonOf(book(7, "Around the World in Eighty Days", map[string]any{
		"subtitle": "A Voyages Extraordinaires Novel", "release_year": 2020, "users_count": 3000, "canonical_id": nil,
		"book_series": []any{map[string]any{"position": 5.0, "series": map[string]any{"name": "Voyages Extraordinaires"}}},
		"editions":    []any{map[string]any{"isbn_13": "9780000000293", "reading_format_id": 2}},
	})))
	b, err := CatalogueBookFromRecord("hardcover", raw)
	if err != nil {
		t.Fatal(err)
	}
	if b.ID != "7" || b.Title != "Around the World in Eighty Days" || b.Subtitle != "A Voyages Extraordinaires Novel" || b.Released.Year() != 2020 ||
		len(b.Authors) != 1 || len(b.Series) != 1 || b.Series[0].Position != "5" ||
		// reading_format_id 2 is Listened, so this record is an AUDIOBOOK.
		// Which format it is has to be asserted per fixture now that audio
		// and text are two answers rather than one `Digital` boolean.
		!b.HasAudio || b.HasEbook || string(b.Record) != string(raw) {
		t.Errorf("read back %+v", b)
	}

	if _, err := CatalogueBookFromRecord("openlibrary", raw); err == nil {
		t.Error("a record was read with another provider's shape")
	}
	if _, err := CatalogueBookFromRecord("hardcover", json.RawMessage(`{"changed":true}`)); err == nil {
		t.Error("a record with no id read as a book")
	}
}

// WHICH FORMATS EXIST is read from the provider's own statement, not inferred
// from the editions.
//
// The distinction the old single `Digital` boolean could not carry: an
// audiobook of every ebook is assumed, but an ebook is stated only when it is
// a known quantity. Being explicit is only possible if audio and text are
// two answers rather than one.
func TestFormatsComeFromTheProviderNotFromInference(t *testing.T) {
	book := func(fields map[string]any) CatalogueBook {
		t.Helper()
		hb := map[string]any{"id": 1, "title": "A Book"}
		for k, v := range fields {
			hb[k] = v
		}
		raw, err := json.Marshal(hb)
		if err != nil {
			t.Fatal(err)
		}
		b, err := CatalogueBookFromRecord("hardcover", raw)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		return b
	}

	// The primary path: Hardcover names a default edition per format.
	audioOnly := book(map[string]any{"default_audio_edition_id": 7})
	if !audioOnly.HasAudio || audioOnly.HasEbook || audioOnly.HasPhysical {
		t.Errorf("audio-only book: audio %v ebook %v physical %v",
			audioOnly.HasAudio, audioOnly.HasEbook, audioOnly.HasPhysical)
	}

	both := book(map[string]any{"default_audio_edition_id": 7, "default_ebook_edition_id": 8})
	if !both.HasAudio || !both.HasEbook {
		t.Errorf("a book with both: audio %v ebook %v", both.HasAudio, both.HasEbook)
	}

	// THE CASE THAT MATTERS MOST: a book Hardcover says nothing about. It lists
	// a digital edition for only about 85% of books that have one, so "not
	// listed" must read as unknown and never as "does not exist" — a caller may
	// still want this as audio.
	silent := book(nil)
	if silent.HasAudio || silent.HasEbook || silent.HasPhysical {
		t.Error("a book the provider said nothing about claims a format")
	}

	// The per-edition fallback, for a record with no default editions but
	// editions that say what they are. reading_format_id 3 is Both.
	fallback := book(map[string]any{"editions": []any{
		map[string]any{"reading_format_id": formatBoth},
	}})
	if !fallback.HasAudio || !fallback.HasEbook {
		t.Errorf("reading_format_id 3 (Both): audio %v ebook %v", fallback.HasAudio, fallback.HasEbook)
	}

	// THE RUNTIME: the book's own when it states one, otherwise its default
	// audio edition's, otherwise the first edition that states one.
	for _, tc := range []struct {
		name   string
		fields map[string]any
		want   int
	}{
		{"the book's own", map[string]any{"audio_seconds": 100, "default_audio_edition_id": 7,
			"editions": []any{map[string]any{"id": 7, "audio_seconds": 200}}}, 100},
		{"the default audio edition's", map[string]any{"default_audio_edition_id": 7,
			"editions": []any{map[string]any{"id": 6, "audio_seconds": 300}, map[string]any{"id": 7, "audio_seconds": 200}}}, 200},
		{"the first edition that states one", map[string]any{"default_audio_edition_id": 9,
			"editions": []any{map[string]any{"id": 6}, map[string]any{"id": 7, "audio_seconds": 300}}}, 300},
		{"none stated", map[string]any{"editions": []any{map[string]any{"id": 6}}}, 0},
	} {
		if got := book(tc.fields).AudioSeconds; got != tc.want {
			t.Errorf("runtime, %s: %d, want %d", tc.name, got, tc.want)
		}
	}

	// The provider's OWN partial-book statement, beside our title regex.
	// Hardcover knows a part whose title does not say so; the regex knows one
	// Hardcover has not curated. Both must survive.
	stated := book(map[string]any{"is_partial_book": true, "parent_book_id": 42})
	if !stated.Partial || stated.ParentID != "42" {
		t.Errorf("partial %v parent %q, want true and 42", stated.Partial, stated.ParentID)
	}
	if stated.Split {
		t.Error("a title with no part marker was called split by the regex")
	}
	guessed := book(map[string]any{"title": "Tarzan of the Apes, Part 1"})
	if guessed.Partial {
		t.Error("the regex set the provider's partial flag")
	}
	if !guessed.Split {
		t.Error("the regex missed an explicit Part 1")
	}

	// Extent and rating: absent is zero rather than a claim.
	rich := book(map[string]any{"audio_seconds": 45296, "pages": 541, "rating": 4.29, "ratings_count": 120})
	if rich.AudioSeconds != 45296 || rich.Pages != 541 || rich.RatingsCount != 120 {
		t.Errorf("extent = %ds %dp %d ratings", rich.AudioSeconds, rich.Pages, rich.RatingsCount)
	}
	if rich.Rating < 4.28 || rich.Rating > 4.30 {
		t.Errorf("rating = %v, want about 4.29", rich.Rating)
	}
	if silent.AudioSeconds != 0 || silent.Pages != 0 || silent.Rating != 0 {
		t.Error("a silent record invented an extent or a rating")
	}

	// The cover's URL is captured; the bytes are deliberately not fetched
	// here, because a catalogue of tens of thousands of books is tens of
	// thousands of images.
	withCover := book(map[string]any{"image": map[string]any{"url": "https://example.test/c.jpg"}})
	if withCover.CoverURL != "https://example.test/c.jpg" {
		t.Errorf("cover url = %q", withCover.CoverURL)
	}
}
