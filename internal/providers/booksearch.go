package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// Finding a book by what a person types, and fetching one by its id: the
// picker that links a book on the shelf to its Hardcover record by hand, and
// the link pass reading the book it settled on.

// BookHit is one book a provider's search offered, as a list row reads it.
type BookHit struct {
	Provider string
	ID       string
	Title    string
	Subtitle string
	Authors  []string
	Year     int
	// Readers is how many of the provider's users have the book: the one
	// number that tells the real The Monster Men from somebody's dramatised split.
	Readers  int
	CoverURL string
	Series   string
	Position string
	HasAudio bool
	HasEbook bool
	// Compilation marks a box set or an omnibus.
	Compilation bool
}

// hardcoverBookSearch asks for more rows than the series lookup's five: a
// typeahead is choosing among namesakes, and the right book is often not the
// most-read title containing the words.
const hardcoverBookSearch = `query($q:String!,$n:Int!){ search(query:$q, query_type:"Book", per_page:$n){ results } }`

// The search document's fields, measured against the live API:
// id is a string, image an object with url, featured_series carries
// position and series.name.
type hardcoverBookDoc struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Subtitle     *string  `json:"subtitle"`
	AuthorNames  []string `json:"author_names"`
	ReleaseYear  *int     `json:"release_year"`
	UsersCount   *int     `json:"users_count"`
	HasAudiobook bool     `json:"has_audiobook"`
	HasEbook     bool     `json:"has_ebook"`
	Compilation  bool     `json:"compilation"`
	Image        *struct {
		URL string `json:"url"`
	} `json:"image"`
	FeaturedSeries *struct {
		Position *float64 `json:"position"`
		Series   struct {
			Name string `json:"name"`
		} `json:"series"`
	} `json:"featured_series"`
}

// SearchBooks is the provider's books matching free text, best first as the
// provider ranks them. An empty answer is not an error.
func (c *Client) SearchBooks(ctx context.Context, q string, n int) ([]BookHit, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	if n <= 0 || n > 25 {
		n = 10
	}
	type response struct {
		Data struct {
			Search struct {
				Results struct {
					Hits []struct {
						Document hardcoverBookDoc `json:"document"`
					} `json:"hits"`
				} `json:"results"`
			} `json:"search"`
		} `json:"data"`
	}
	body, err := c.hardcoverGraphQL(ctx, "search/book", fmt.Sprintf("%d:%s", n, strings.ToLower(q)),
		hardcoverBookSearch, map[string]any{"q": q, "n": n},
		func(body []byte) (bool, error) {
			var r response
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(r.Data.Search.Results.Hits) > 0, nil
		})
	if err != nil || body == nil {
		return nil, err
	}
	var r response
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("decode hardcover book search: %w", err)
	}
	out := make([]BookHit, 0, len(r.Data.Search.Results.Hits))
	for _, h := range r.Data.Search.Results.Hits {
		if hit, ok := h.Document.hit(); ok {
			out = append(out, hit)
		}
	}
	// Hollow records and stray copies of a book on the same page are not
	// offered: eleven of the twelve hits for "The Maracot Deep"
	// were copies with no author.
	return DropStrayHits(out), nil
}

func (d hardcoverBookDoc) hit() (BookHit, bool) {
	if strings.TrimSpace(d.ID) == "" || strings.TrimSpace(d.Title) == "" {
		return BookHit{}, false
	}
	h := BookHit{
		Provider: "hardcover", ID: strings.TrimSpace(d.ID), Title: strings.TrimSpace(d.Title),
		Subtitle: strings.TrimSpace(pointer.Val(d.Subtitle)), Authors: d.AuthorNames,
		Year: pointer.Val(d.ReleaseYear), Readers: pointer.Val(d.UsersCount),
		HasAudio: d.HasAudiobook, HasEbook: d.HasEbook, Compilation: d.Compilation,
	}
	if h.Authors == nil {
		h.Authors = []string{}
	}
	if d.Image != nil {
		h.CoverURL = strings.TrimSpace(d.Image.URL)
	}
	if d.FeaturedSeries != nil {
		if name, pos, ok := cleanSeries(d.FeaturedSeries.Series.Name, d.FeaturedSeries.Position); ok {
			h.Series, h.Position = name, pos
		}
	}
	return h, true
}

// hardcoverBookByID is one book with every field the bibliography pass reads,
// so a book added by hand is stored exactly as one found through its author.
const hardcoverBookByID = `query($id:Int!){ books(where:{id:{_eq:$id}}, limit:1){` + hardcoverBookFields + `} }`

// BookByID is one book's full record, ready for the catalogue.
func (c *Client) BookByID(ctx context.Context, provider, id string) (CatalogueBook, bool, error) {
	if provider != "hardcover" {
		return CatalogueBook{}, false, fmt.Errorf("no book lookup for provider %q", provider)
	}
	n, err := strconv.Atoi(strings.TrimSpace(id))
	if err != nil {
		return CatalogueBook{}, false, fmt.Errorf("hardcover book id %q: %w", id, err)
	}
	type page struct {
		Data struct {
			Books []json.RawMessage `json:"books"`
		} `json:"data"`
	}
	body, err := c.hardcoverGraphQL(ctx, "book", strconv.Itoa(n), hardcoverBookByID, map[string]any{"id": n},
		func(body []byte) (bool, error) {
			var p page
			if err := json.Unmarshal(body, &p); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(p.Data.Books) > 0, nil
		})
	if err != nil || body == nil {
		return CatalogueBook{}, false, err
	}
	var p page
	if err := json.Unmarshal(body, &p); err != nil {
		return CatalogueBook{}, false, fmt.Errorf("decode hardcover book: %w", err)
	}
	var hb hardcoverBook
	if err := json.Unmarshal(p.Data.Books[0], &hb); err != nil {
		return CatalogueBook{}, false, fmt.Errorf("decode hardcover book: %w", err)
	}
	return hb.catalogueBook(0, p.Data.Books[0]), true, nil
}

// hardcoverBooksByID reads books by their Hardcover ids, with the fields a
// stored book carries.
const hardcoverBooksByID = `query($ids:[Int!]!){ books(where:{id:{_in:$ids}}){` + hardcoverBookFields + `} }`

// HardcoverBookCoverURL is the cover Hardcover names for one of its books, by
// its id: the book's own image. "" when it names none. Asked through the
// shared books query, so a cover and a stored book are read the same way.
func (c *Client) HardcoverBookCoverURL(ctx context.Context, id int) (string, error) {
	var books struct {
		Data struct {
			Books []hardcoverBook `json:"books"`
		} `json:"data"`
	}
	body, err := c.hardcoverGraphQL(ctx, "books", strconv.Itoa(id), hardcoverBooksByID,
		map[string]any{"ids": []int{id}},
		func(body []byte) (bool, error) {
			if err := json.Unmarshal(body, &books); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(books.Data.Books) > 0, nil
		})
	if err != nil || body == nil {
		return "", err
	}
	if err := json.Unmarshal(body, &books); err != nil {
		return "", fmt.Errorf("decode hardcover book: %w", err)
	}
	if len(books.Data.Books) == 0 || books.Data.Books[0].Image == nil {
		return "", nil
	}
	return strings.TrimSpace(books.Data.Books[0].Image.URL), nil
}
