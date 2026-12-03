package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The two searches against a real database: the shelf's is SQL, and
// Hardcover's is a fake whose answer the handler shapes and whose absence it
// reports rather than fails on.

type fakeFinder struct {
	hits []providers.BookHit
	err  error
	// goals and goalsErr are what HardcoverGoals answers.
	goals    []providers.HardcoverGoal
	goalsErr error
	// hcTokens and hcDown are what HardcoverMe answers.
	hcTokens map[string]providers.HardcoverUser
	hcDown   bool
	// hcPolls is what each device-grant poll answers in turn, the last one
	// repeating; hcPolled counts them, hcRevoked the revocations.
	hcPolls   []error
	hcPolled  int
	hcRevoked []string
	// hcGranted is the scope an approved device grant reports.
	hcGranted string
}

func (f *fakeFinder) SearchBooks(_ context.Context, _ string, _ int) ([]providers.BookHit, error) {
	return f.hits, f.err
}

func (f *fakeFinder) HardcoverGoals(context.Context, string, int) ([]providers.HardcoverGoal, error) {
	return f.goals, f.goalsErr
}

func (h *harness) bookSearch(t *testing.T, token, path string, into any) int {
	t.Helper()
	rec := h.send(t, http.MethodGet, path, token, nil)
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	return rec.Code
}

func TestSearchWords(t *testing.T) {
	for q, want := range map[string][]string{
		"":                             nil,
		"e":                            nil,
		" The Monster Men ":            {"the", "monster", "men"},
		"Burroughs, Edgar Rice":        {"burroughs", "edgar", "rice"},
		"Children's Crusade":           {"children's", "crusade"},
		"a b c d e f g h":              {"a", "b", "c", "d", "e", "f"},
		"Tarzan of the Apes (Part 1)!": {"tarzan", "of", "the", "apes", "part", "1"},
	} {
		if got := searchWords(q); !slices.Equal(got, want) {
			t.Errorf("searchWords(%q) = %v, want %v", q, got, want)
		}
	}
}

// Hardcover's books, for the picker that links a shelf book by hand: each hit
// as the provider gave it, and no provider an answer rather than a failure.
func TestTheHardcoverSearchAnswersOrSaysWhyNotPostgres(t *testing.T) {
	h := newHarness(t)
	_, token := h.user(t, "reader", "read")
	h.finder.hits = []providers.BookHit{
		{Provider: "hardcover", ID: "379040", Title: "The Monster Men", Authors: []string{"Edgar Rice Burroughs"}},
		{Provider: "hardcover", ID: "7", Title: "The Hope of The Monster Men"},
	}

	var got struct {
		Books       []providerHit
		Unavailable string
	}
	if code := h.bookSearch(t, token, "/hardcover/search?q=the+monster+men", &got); code != http.StatusOK {
		t.Fatalf("hardcover search = %d", code)
	}
	if len(got.Books) != 2 || got.Books[0].ID != "379040" || got.Books[1].Authors == nil {
		t.Errorf("hardcover hits = %+v", got.Books)
	}

	h.finder.hits, h.finder.err = nil, enrich.ErrNoBookSearch
	if code := h.bookSearch(t, token, "/hardcover/search?q=the+monster+men", &got); code != http.StatusOK || got.Unavailable == "" {
		t.Errorf("no provider = %d %q, want 200 with the reason", code, got.Unavailable)
	}
}

// THE SHELF IS FOUND BY WHAT ONLY AN EDITION KNOWS. The Library page's
// own search box went; what it could find that a search of works cannot had
// to come with the navbar: a collection by its own name, and an audiobook by
// who reads it. And only in a library this reader may open.
func TestTheShelfIsFoundByItsOwnTitleAndItsNarratorPostgres(t *testing.T) {
	h := newHarness(t)
	reader, token := h.user(t, "shelf-reader", "read")
	mine := h.one(t, `INSERT INTO libraries (name, format) VALUES ('Mine', 'audiobook') RETURNING id`)
	theirs := h.one(t, `INSERT INTO libraries (name, format) VALUES ('Theirs', 'audiobook') RETURNING id`)
	h.grant(t, reader, mine, false)

	// Works and people outlive the harness's truncate, so the names are this
	// test's own.
	person := func(name string) any {
		return h.one(t, `INSERT INTO people (name, sort_name) VALUES ($1, lower($1)) RETURNING id`, name)
	}
	author, narrator := person("Shelfsearch Author"), person("Shelfsearch Narrator Vale")
	edition := func(library any, work string, title *string) any {
		w := h.one(t, `INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, work)
		h.exec(t, `INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, author)
		e := h.one(t, `INSERT INTO editions (library_id, format, title, sort_title)
		               VALUES ($1, 'audiobook', $2, lower($2)) RETURNING id`, library, title)
		h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, e, w)
		return e
	}
	collectionTitle := "Shelfsearch Gathered Tales"
	edition(mine, "Shelfsearch First Tale", &collectionTitle)
	read := edition(mine, "Shelfsearch Lamplight", nil)
	h.exec(t, `INSERT INTO edition_contributors (edition_id, person_id, role) VALUES ($1, $2, 'narrator')`,
		read, narrator)
	edition(theirs, "Shelfsearch Hidden", nil)

	ask := func(q string) []shelfHit {
		t.Helper()
		var got struct {
			Items []shelfHit `json:"items"`
		}
		if code := h.bookSearch(t, token, "/search?q="+q, &got); code != http.StatusOK {
			t.Fatalf("shelf search %q = %d", q, code)
		}
		return got.Items
	}
	titles := func(hits []shelfHit) []string {
		out := []string{}
		for _, hit := range hits {
			out = append(out, hit.Title)
		}
		return out
	}

	if got := ask("gathered"); len(got) != 1 || got[0].Title != collectionTitle {
		t.Errorf("by the collection's own title: %v", titles(got))
	}
	got := ask("vale")
	if len(got) != 1 || got[0].Title != "Shelfsearch Lamplight" ||
		len(got[0].Narrators) != 1 || got[0].Narrators[0] != "Shelfsearch Narrator Vale" {
		t.Errorf("by the narrator: %+v", got)
	}
	// The words may fall on different fields, and all of them must be there.
	if got := ask("lamplight+vale"); len(got) != 1 {
		t.Errorf("title and narrator together: %v", titles(got))
	}
	if got := ask("gathered+vale"); len(got) != 0 {
		t.Errorf("a word no one field holds still matched: %v", titles(got))
	}
	// The library they cannot open is not searched.
	got = ask("shelfsearch")
	if len(got) != 2 {
		t.Errorf("the reader's shelf = %v, want the two in their own library", titles(got))
	}
	for _, hit := range got {
		if hit.Title == "Shelfsearch Hidden" {
			t.Errorf("found a book in a library the reader cannot open")
		}
	}
}
