package providers

import (
	"context"
	"strings"
	"testing"
)

// The book search against a fake Hardcover. The document shape is the live
// API's: id a STRING, image an object, featured_series with a float position.

func TestABookSearchReadsTheProvidersDocuments(t *testing.T) {
	var asked gqlRequest
	c, _ := hardcoverServer(t, func(r gqlRequest) string {
		asked = r
		return authorHits(
			map[string]any{
				"id": "379040", "title": "The Monster Men", "subtitle": nil,
				"author_names": []any{"Edgar Rice Burroughs"}, "release_year": 2005, "users_count": 5321,
				"has_audiobook": true, "has_ebook": true, "compilation": false,
				"image":           map[string]any{"url": "https://assets.hardcover.app/e.jpg"},
				"featured_series": map[string]any{"position": 1.0, "series": map[string]any{"name": "The Monster Men"}},
			},
			// No id: nothing to add it by, so it is not offered.
			map[string]any{"title": "A Ghost"},
			// The fewest facts a row can carry and still be offered: an author.
			// With no author and nobody reading it, it is a hollow record, and
			// the search does not offer those.
			map[string]any{"id": "7", "title": " The Hope of The Monster Men ", "compilation": true,
				"author_names": []any{"Edgar Rice Burroughs"}},
			// A hollow record: no author, no readers.
			map[string]any{"id": "8", "title": "The Monster Men"},
		)
	})
	got, err := c.SearchBooks(context.Background(), "  the monster men ", 12)
	if err != nil {
		t.Fatal(err)
	}
	if asked.Variables["q"] != "the monster men" || asked.Variables["n"] != 12.0 {
		t.Errorf("asked %v, want the trimmed words and the page size", asked.Variables)
	}
	if len(got) != 2 {
		t.Fatalf("got %d hits, want the two with an id and an author", len(got))
	}
	e := got[0]
	if e.Provider != "hardcover" || e.ID != "379040" || e.Year != 2005 || e.Readers != 5321 ||
		!e.HasAudio || !e.HasEbook || e.CoverURL == "" || e.Series != "The Monster Men" || e.Position != "1" ||
		strings.Join(e.Authors, ",") != "Edgar Rice Burroughs" {
		t.Errorf("the monster men = %+v", e)
	}
	h := got[1]
	if h.Title != "The Hope of The Monster Men" || !h.Compilation || len(h.Authors) != 1 || h.Series != "" {
		t.Errorf("sparse row = %+v", h)
	}
}

func TestNoWordsAsksNothing(t *testing.T) {
	c, calls := hardcoverServer(t, func(gqlRequest) string { return authorHits() })
	got, err := c.SearchBooks(context.Background(), "   ", 10)
	if err != nil || got != nil || *calls != 0 {
		t.Errorf("got %v, %v after %d calls, want nothing asked", got, err, *calls)
	}
}

// A book fetched by id is read by the same code as a bibliography's, so a book
// added by hand is stored exactly as one found through its author.
func TestABookByIDReadsAsTheBibliographyDoes(t *testing.T) {
	var asked gqlRequest
	c, _ := hardcoverServer(t, func(r gqlRequest) string {
		asked = r
		if r.Variables["id"] != 379040.0 {
			return jsonOf(map[string]any{"data": map[string]any{"books": []any{}}})
		}
		return jsonOf(map[string]any{"data": map[string]any{"books": []any{
			book(379040, "The Monster Men", map[string]any{"users_count": 5321,
				"book_series": []any{map[string]any{"position": 1.0, "series": map[string]any{"name": "The Monster Men"}}}}),
		}}})
	})
	got, ok, err := c.BookByID(context.Background(), "hardcover", "379040")
	if err != nil || !ok {
		t.Fatalf("BookByID = %v, %v", ok, err)
	}
	if !strings.Contains(asked.Query, "contributions") {
		t.Errorf("asked %q, want the bibliography's field list", asked.Query)
	}
	if got.ID != "379040" || got.Title != "The Monster Men" || got.Readers != 5321 ||
		len(got.Series) != 1 || got.Series[0].Position != "1" {
		t.Errorf("book = %+v", got)
	}

	if _, ok, err := c.BookByID(context.Background(), "hardcover", "1"); ok || err != nil {
		t.Errorf("an unknown id = %v, %v; want not found and no error", ok, err)
	}
	if _, _, err := c.BookByID(context.Background(), "hardcover", "not-a-number"); err == nil {
		t.Error("a non-numeric id was asked about")
	}
}
