package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// An author's bibliography, from Hardcover.
//
// WHY HARDCOVER: it lists nearly every book in an author's bibliography,
// OpenLibrary noticeably fewer, and Audnexus has no bibliography at all. The
// query shapes below include Hardcover's one trap; see bookPage.

// Author is a provider's record of a person.
type Author struct {
	Provider string
	ID       string
	Name     string
	// ByIdentifier says the author was found through one of our own books'
	// ISBNs or ASINs, which names exactly one person. Found by name alone, the
	// caller must still confirm it is the right person.
	ByIdentifier bool
	// Record is the provider's own JSON for the author, stored as it came.
	Record json.RawMessage
}

// AuthorQuery is what we know locally about an author we want to find.
type AuthorQuery struct {
	Name string
	// Identifiers are the ISBNs and ASINs of the author's books on the shelf.
	Identifiers []string
}

// Credit is a person a book credits as its author.
type Credit struct {
	ID   string
	Name string
}

// Identifier is one of a book's ISBNs or ASINs, in our scheme codes.
type Identifier struct {
	Scheme string
	Value  string
}

// CatalogueBook is one book in an author's bibliography.
type CatalogueBook struct {
	Provider string
	ID       string
	// CanonicalID names the book this record duplicates. Empty is a canonical
	// record: the real book. About half of Hardcover's records are duplicates.
	CanonicalID string
	// Stray says CanonicalID is this app's inference (FoldStrays), not the
	// provider's own mark. The provider's is grounds to move a shelf book onto
	// the real record; an inference is not.
	Stray    bool
	Title    string
	Subtitle string
	// Description is the provider's blurb as it came, markup and all.
	Description string
	// Released is the first publication date, zero when unknown.
	Released time.Time
	// Readers is how many of the provider's users have the book.
	Readers     int
	Compilation bool
	// AuthorCredit says the author asked about is credited as Author rather
	// than as editor, foreword or introduction.
	AuthorCredit bool
	// Authors is everyone credited as Author, in the provider's order.
	Authors []Credit
	Series  []Series
	// Identifiers from every edition the provider lists.
	Identifiers []Identifier
	// Languages its editions are known in, as two-letter codes.
	Languages []string
	// WHICH FORMATS the provider lists an edition for. Replaces a single
	// `Digital` boolean that could not tell audio from text.
	//
	// ABSENCE IS NOT EVIDENCE OF ABSENCE: Hardcover lists a digital edition for
	// only about 85% of books that have one. So false means "not listed", never
	// "does not exist", and nothing may refuse to want an audiobook on the
	// strength of it.
	HasAudio    bool
	HasEbook    bool
	HasPhysical bool
	// AudioSeconds is the audiobook's runtime as the provider states it, zero
	// when unknown. Pages is the text extent.
	AudioSeconds int
	Pages        int
	// Partial is the PROVIDER's statement that this is part of a longer book,
	// beside Split which is our title regex's opinion. Kept apart because one
	// is evidence and the other is a guess.
	Partial  bool
	ParentID string
	// Rating and RatingsCount: a second opinion on whether a record is a real
	// book, alongside Readers.
	Rating       float64
	RatingsCount int
	// CoverURL is where the provider's cover lives. Not downloaded here.
	CoverURL string
	// Split says the title is one part of a longer book.
	Split  bool
	Record json.RawMessage
}

// ---------- finding the author ----------

const hardcoverAuthorSearch = `query($q:String!){ search(query:$q, query_type:"Author", per_page:5){ results } }`

// Editions by identifier, and each one's book with its credits. One call for an
// author's whole shelf.
const hardcoverEditions = `query($i:[String!]!,$a:[String!]!){ editions(where:{_or:[{isbn_13:{_in:$i}},{isbn_10:{_in:$i}},{asin:{_in:$a}}]}, limit:200){
  book{ id contributions{ contribution author{ id name } } } } }`

type hardcoverContribution struct {
	Contribution *string `json:"contribution"`
	Author       *struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"author"`
}

// isAuthor reads Hardcover's role: no role at all is its default, Author.
func (c hardcoverContribution) isAuthor() bool {
	return c.Contribution == nil || strings.EqualFold(strings.TrimSpace(*c.Contribution), "author") ||
		strings.TrimSpace(*c.Contribution) == ""
}

// FindAuthor finds a person's provider record.
//
// THE IDENTIFIER ROUTE FIRST. Our own books' ISBNs name editions, and those
// editions' books name their authors; the one whose name is ours is the person,
// with no namesake to confuse. By name alone, the highest books_count among
// exact names won in the spike, but a name cannot tell two Edward Bellamys apart,
// so a name match comes back with ByIdentifier false for the caller to confirm.
func (c *Client) FindAuthor(ctx context.Context, q AuthorQuery) (Author, bool, error) {
	want := grouping.NormalizePerson(q.Name)
	if want == "" {
		return Author{}, false, nil
	}
	if a, ok, err := c.hardcoverAuthorByIdentifiers(ctx, want, q.Identifiers); err != nil || ok {
		return a, ok, err
	}
	return c.hardcoverAuthorByName(ctx, want, q.Name)
}

func (c *Client) hardcoverAuthorByIdentifiers(ctx context.Context, want string, identifiers []string) (Author, bool, error) {
	var isbns, asins []string
	seen := map[string]bool{}
	for _, v := range identifiers {
		v = strings.ToUpper(strings.TrimSpace(v))
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		if isISBN(v) {
			isbns = append(isbns, v)
		} else {
			asins = append(asins, v)
		}
	}
	if len(isbns)+len(asins) == 0 {
		return Author{}, false, nil
	}
	// Sorted, so the cache key is the shelf's identifiers and not the order a
	// query happened to return them in. Capped, because a GraphQL variable is
	// not unbounded and a hundred is far more than it takes to find one author.
	sort.Strings(isbns)
	sort.Strings(asins)
	isbns, asins = isbns[:min(len(isbns), 100)], asins[:min(len(asins), 100)]
	sum := sha256.Sum256([]byte(strings.Join(isbns, ",") + "|" + strings.Join(asins, ",")))
	// A GraphQL `_in` with an empty list matches nothing, which is the meaning
	// wanted, but a placeholder keeps the variable's type unambiguous.
	vars := map[string]any{"i": nonEmpty(isbns), "a": nonEmpty(asins)}

	type editions struct {
		Data struct {
			Editions []struct {
				Book *struct {
					Contributions []hardcoverContribution `json:"contributions"`
				} `json:"book"`
			} `json:"editions"`
		} `json:"data"`
	}
	body, err := c.hardcoverGraphQL(ctx, "editions", hex.EncodeToString(sum[:]), hardcoverEditions, vars,
		func(body []byte) (bool, error) {
			var r editions
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(r.Data.Editions) > 0, nil
		})
	if err != nil || body == nil {
		return Author{}, false, err
	}
	var r editions
	if err := json.Unmarshal(body, &r); err != nil {
		return Author{}, false, fmt.Errorf("decode hardcover editions: %w", err)
	}
	// The author credited on the most of our books, among those with our name.
	votes := map[int]int{}
	names := map[int]string{}
	for _, e := range r.Data.Editions {
		if e.Book == nil {
			continue
		}
		for _, ct := range e.Book.Contributions {
			if ct.Author == nil || !ct.isAuthor() || grouping.NormalizePerson(ct.Author.Name) != want {
				continue
			}
			votes[ct.Author.ID]++
			names[ct.Author.ID] = ct.Author.Name
		}
	}
	best, bestVotes := 0, 0
	for id, n := range votes {
		if n > bestVotes || (n == bestVotes && id < best) {
			best, bestVotes = id, n
		}
	}
	if bestVotes == 0 {
		return Author{}, false, nil
	}
	record, _ := json.Marshal(map[string]any{"id": best, "name": names[best]})
	return Author{Provider: "hardcover", ID: strconv.Itoa(best), Name: names[best], ByIdentifier: true, Record: record}, true, nil
}

func (c *Client) hardcoverAuthorByName(ctx context.Context, want, name string) (Author, bool, error) {
	type doc struct {
		ID             json.Number `json:"id"`
		Name           string      `json:"name"`
		AlternateNames []string    `json:"alternate_names"`
		BooksCount     int         `json:"books_count"`
	}
	type search struct {
		Data struct {
			Search struct {
				Results struct {
					Hits []struct {
						Document json.RawMessage `json:"document"`
					} `json:"hits"`
				} `json:"results"`
			} `json:"search"`
		} `json:"data"`
	}
	body, err := c.hardcoverGraphQL(ctx, "search/author", want, hardcoverAuthorSearch, map[string]any{"q": name},
		func(body []byte) (bool, error) {
			var r search
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(r.Data.Search.Results.Hits) > 0, nil
		})
	if err != nil || body == nil {
		return Author{}, false, err
	}
	var r search
	if err := json.Unmarshal(body, &r); err != nil {
		return Author{}, false, fmt.Errorf("decode hardcover author search: %w", err)
	}
	var found *Author
	bestBooks := -1
	for _, h := range r.Data.Search.Results.Hits {
		var d doc
		if err := json.Unmarshal(h.Document, &d); err != nil || d.ID == "" {
			continue
		}
		same := grouping.NormalizePerson(d.Name) == want
		for _, alt := range d.AlternateNames {
			same = same || grouping.NormalizePerson(alt) == want
		}
		if !same || d.BooksCount <= bestBooks {
			continue
		}
		bestBooks = d.BooksCount
		found = &Author{Provider: "hardcover", ID: d.ID.String(), Name: d.Name, Record: h.Document}
	}
	if found == nil {
		return Author{}, false, nil
	}
	return *found, true, nil
}

// ---------- the bibliography ----------

// bookPage is one page of an author's books.
//
// TOP-LEVEL `books`, PAGED. Hardcover silently caps a NESTED list at 100 rows:
// the spike's first query went through authors{contributions{book}} and got 100
// of Burroughs's 1,108 books with no sign anything was missing. `editions` is
// nested, and capped here on purpose; a book's editions beyond fifty add
// languages and identifiers at the margin, not books.
const hardcoverBooks = `query($id:Int!,$o:Int!,$n:Int!){ books(where:{contributions:{author_id:{_eq:$id}}}, limit:$n, offset:$o, order_by:{id:asc}){` +
	hardcoverBookFields + `} }`

// hardcoverBookFields is every field a catalogue book is built from. ONE LIST,
// shared by the bibliography pass and a book added by hand, so the two
// cannot store a book differently.
const hardcoverBookFields = `
  id title subtitle description release_date release_year users_count compilation canonical_id
  default_audio_edition_id default_ebook_edition_id default_physical_edition_id
  audio_seconds pages is_partial_book parent_book_id
  rating ratings_count alternative_titles
  image{ url }
  book_series{ position series{ name } }
  contributions{ contribution author{ id name } }
  editions(limit:50){ id isbn_13 isbn_10 asin reading_format_id audio_seconds language{ code2 } } `

// pageSize is bounded because a page carries every book's blurb and editions,
// and must come back inside the provider's timeout and the client's 4 MiB body
// limit. Fifty of a prolific author's books, Burroughs's for example, come
// to under 200 KB.
const pageSize = 50

// maxBooks bounds one author. The largest on the shelf has 1,108 records; an
// author past this is a data problem, not a bibliography.
const maxBooks = 5000

type hardcoverBook struct {
	ID          int     `json:"id"`
	Title       string  `json:"title"`
	Subtitle    *string `json:"subtitle"`
	Description *string `json:"description"`
	ReleaseDate *string `json:"release_date"`
	ReleaseYear *int    `json:"release_year"`
	UsersCount  *int    `json:"users_count"`
	Compilation *bool   `json:"compilation"`
	CanonicalID *int    `json:"canonical_id"`
	// WHICH FORMATS EXIST, stated by the provider rather than inferred from
	// reading_format_id across the editions. reading_format_id conflates them
	// — 1 Read and 4 Ebook both mean "a text version" and 3 means Both — and
	// these three fields do not.
	DefaultAudioEditionID    *int `json:"default_audio_edition_id"`
	DefaultEbookEditionID    *int `json:"default_ebook_edition_id"`
	DefaultPhysicalEditionID *int `json:"default_physical_edition_id"`
	// The runtime and extent, for a total-runtime cross-check against the
	// provider as a grouping signal. The book's own audio_seconds is seldom
	// filled; the runtime usually lives on its audio edition, which
	// editionRuntime reads when this is empty.
	AudioSeconds *int `json:"audio_seconds"`
	Pages        *int `json:"pages"`
	// Hardcover's OWN statement that this is part of a longer book, and which
	// book. Our `split` is a title regex beside it, not instead of it.
	IsPartialBook *bool `json:"is_partial_book"`
	ParentBookID  *int  `json:"parent_book_id"`
	// A better "is this a real book" signal than users_count alone.
	Rating       *float64 `json:"rating"`
	RatingsCount *int     `json:"ratings_count"`
	// Fetched and stored in the raw record for title divergence (our "The
	// Princess of Mars" vs their "Barsoom: A Princess of Mars"), and
	// deliberately not modelled yet: asking now costs one query change,
	// asking later costs re-fetching every bibliography.
	AlternativeTitles json.RawMessage `json:"alternative_titles"`
	// The cover's URL only. The BYTES are not downloaded here — tens of
	// thousands of catalogue books is tens of thousands of images, which is a
	// lazy job and not the bibliography pass's business.
	Image *struct {
		URL string `json:"url"`
	} `json:"image"`
	BookSeries []struct {
		Position *float64 `json:"position"`
		Series   *struct {
			Name string `json:"name"`
		} `json:"series"`
	} `json:"book_series"`
	Contributions []hardcoverContribution `json:"contributions"`
	Editions      []struct {
		ID              *int    `json:"id"`
		AudioSeconds    *int    `json:"audio_seconds"`
		ISBN13          *string `json:"isbn_13"`
		ISBN10          *string `json:"isbn_10"`
		ASIN            *string `json:"asin"`
		ReadingFormatID *int    `json:"reading_format_id"`
		Language        *struct {
			Code2 *string `json:"code2"`
		} `json:"language"`
	} `json:"editions"`
}

// Hardcover's reading formats, from its reading_formats table: 1 Read, 2
// Listened, 3 Both, 4 Ebook.
const (
	formatRead     = 1
	formatListened = 2
	formatBoth     = 3
	formatEbook    = 4
)

// AuthorBooks is every book the provider credits to an author, duplicates
// included: a duplicate's ISBNs still identify its canonical book.
func (c *Client) AuthorBooks(ctx context.Context, a Author) ([]CatalogueBook, error) {
	id, err := strconv.Atoi(a.ID)
	if err != nil {
		return nil, fmt.Errorf("hardcover author id %q: %w", a.ID, err)
	}
	type page struct {
		Data struct {
			Books []json.RawMessage `json:"books"`
		} `json:"data"`
	}
	var out []CatalogueBook
	for offset := 0; offset < maxBooks; offset += pageSize {
		body, err := c.hardcoverGraphQL(ctx, "books", fmt.Sprintf("author:%d:%d:%d", id, offset, pageSize), hardcoverBooks,
			map[string]any{"id": id, "o": offset, "n": pageSize},
			func(body []byte) (bool, error) {
				var p page
				if err := json.Unmarshal(body, &p); err != nil {
					return false, fmt.Errorf("decode: %w", err)
				}
				return len(p.Data.Books) > 0, nil
			})
		if err != nil {
			return nil, err
		}
		if body == nil {
			break // past the last page
		}
		var p page
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, fmt.Errorf("decode hardcover books: %w", err)
		}
		for _, raw := range p.Data.Books {
			var hb hardcoverBook
			if err := json.Unmarshal(raw, &hb); err != nil {
				return nil, fmt.Errorf("decode hardcover book: %w", err)
			}
			out = append(out, hb.catalogueBook(id, raw))
		}
		if len(p.Data.Books) < pageSize {
			break
		}
	}
	return out, nil
}

// CatalogueBookFromRecord reads a stored book record back into the form the
// bibliography pass wrote it from, so adoption can apply a record without
// asking the provider again. AuthorCredit is relative to the author the record
// was fetched through and reads false here; nothing that applies a record uses
// it.
func CatalogueBookFromRecord(provider string, raw json.RawMessage) (CatalogueBook, error) {
	if provider != "hardcover" {
		return CatalogueBook{}, fmt.Errorf("no record reader for provider %q", provider)
	}
	var hb hardcoverBook
	if err := json.Unmarshal(raw, &hb); err != nil {
		return CatalogueBook{}, fmt.Errorf("decode hardcover book record: %w", err)
	}
	if hb.ID == 0 {
		return CatalogueBook{}, fmt.Errorf("hardcover book record has no id")
	}
	return hb.catalogueBook(0, raw), nil
}

func (hb hardcoverBook) catalogueBook(authorID int, raw json.RawMessage) CatalogueBook {
	b := CatalogueBook{
		Provider: "hardcover", ID: strconv.Itoa(hb.ID), Title: strings.TrimSpace(hb.Title),
		Subtitle: strings.TrimSpace(pointer.Val(hb.Subtitle)), Description: pointer.Val(hb.Description),
		Readers: pointer.Val(hb.UsersCount), Compilation: hb.Compilation != nil && *hb.Compilation,
		Record: raw,
	}
	if hb.CanonicalID != nil {
		b.CanonicalID = strconv.Itoa(*hb.CanonicalID)
	}

	// WHICH FORMATS EXIST — the provider's own statement, which is why these
	// are set before the per-edition fallback below can add to them. A
	// default edition id being present IS the answer; its value is only ever
	// used as a presence test here.
	b.HasAudio = hb.DefaultAudioEditionID != nil
	b.HasEbook = hb.DefaultEbookEditionID != nil
	b.HasPhysical = hb.DefaultPhysicalEditionID != nil

	b.AudioSeconds = pointer.Val(hb.AudioSeconds)
	if b.AudioSeconds <= 0 {
		b.AudioSeconds = hb.editionRuntime()
	}
	b.Pages = pointer.Val(hb.Pages)
	b.Partial = hb.IsPartialBook != nil && *hb.IsPartialBook
	if hb.ParentBookID != nil {
		b.ParentID = strconv.Itoa(*hb.ParentBookID)
	}
	b.RatingsCount = pointer.Val(hb.RatingsCount)
	if hb.Rating != nil {
		b.Rating = *hb.Rating
	}
	if hb.Image != nil {
		b.CoverURL = strings.TrimSpace(hb.Image.URL)
	}
	if d, err := time.Parse("2006-01-02", pointer.Val(hb.ReleaseDate)); err == nil {
		b.Released = d
	} else if hb.ReleaseYear != nil && *hb.ReleaseYear > 0 {
		b.Released = time.Date(*hb.ReleaseYear, time.January, 1, 0, 0, 0, 0, time.UTC)
	}
	seenAuthor := map[int]bool{}
	for _, ct := range hb.Contributions {
		if ct.Author == nil || !ct.isAuthor() || seenAuthor[ct.Author.ID] {
			continue
		}
		seenAuthor[ct.Author.ID] = true
		b.Authors = append(b.Authors, Credit{ID: strconv.Itoa(ct.Author.ID), Name: strings.TrimSpace(ct.Author.Name)})
		if ct.Author.ID == authorID {
			b.AuthorCredit = true
		}
	}
	for _, bs := range hb.BookSeries {
		if bs.Series == nil {
			continue
		}
		if name, pos, ok := cleanSeries(bs.Series.Name, bs.Position); ok {
			b.Series = append(b.Series, Series{Name: name, Position: pos, Provider: "hardcover"})
		}
		if splitSeries.MatchString(bs.Series.Name) {
			b.Split = true
		}
	}
	seenID := map[Identifier]bool{}
	seenLang := map[string]bool{}
	for _, e := range hb.Editions {
		for _, id := range []Identifier{
			{"isbn13", strings.TrimSpace(pointer.Val(e.ISBN13))},
			{"isbn10", strings.ToUpper(strings.TrimSpace(pointer.Val(e.ISBN10)))},
			{"asin", strings.ToUpper(strings.TrimSpace(pointer.Val(e.ASIN)))},
		} {
			if id.Value != "" && !seenID[id] {
				seenID[id] = true
				b.Identifiers = append(b.Identifiers, id)
			}
		}
		// Kept as a FALLBACK for a record whose default_*_edition_id fields
		// are empty but whose editions say what they are. The default ids are
		// the primary because they are unambiguous; this catches the rest.
		switch pointer.Val(e.ReadingFormatID) {
		case formatListened:
			b.HasAudio = true
		case formatEbook:
			b.HasEbook = true
		case formatRead:
			b.HasPhysical = true
		case formatBoth:
			b.HasAudio, b.HasEbook = true, true
		}
		if e.Language != nil {
			if code := grouping.NormalizeLanguage(pointer.Val(e.Language.Code2)); code != "" && !seenLang[code] {
				seenLang[code] = true
				b.Languages = append(b.Languages, code)
			}
		}
	}
	sort.Strings(b.Languages)
	b.Split = b.Split || IsSplitTitle(b.Title)
	return b
}

// editionRuntime is the audiobook's runtime as its editions state it, for a
// book whose own record leaves it empty: the default audio edition's when it
// states one, otherwise the first edition that does. Zero when none does.
func (hb hardcoverBook) editionRuntime() int {
	first := 0
	for _, e := range hb.Editions {
		seconds := pointer.Val(e.AudioSeconds)
		if seconds <= 0 {
			continue
		}
		if e.ID != nil && hb.DefaultAudioEditionID != nil && *e.ID == *hb.DefaultAudioEditionID {
			return seconds
		}
		if first == 0 {
			first = seconds
		}
	}
	return first
}

// splitTitle is a title naming one piece of a longer book: "Tarzan of the Apes,
// Part 1", "The Return of Tarzan: Part Two", "The Son of Tarzan (Vol. 2)". Anchored at
// the END and needing the separator, so "Part of the Family" and "Volume One of
// Everything" as whole titles are not split parts.
var splitTitle = regexp.MustCompile(`(?i)[,:(\[]\s*(?:part|pt\.?|vol\.?|volume)\s+(?:\d+|one|two|three|four|five|six|seven|eight|nine|ten)\s*[)\]]?\s*$`)

// splitSeries is a series that exists to number split parts: Hardcover files
// "Waverley Novels (Split Editions)" beside the real one.
var splitSeries = regexp.MustCompile(`(?i)\bsplit\b`)

// IsSplitTitle reports a title that names one part of a longer book, including
// the folder form "The Beasts of Tarzan (1 of 3)".
func IsSplitTitle(title string) bool {
	if splitTitle.MatchString(title) {
		return true
	}
	_, _, ok := grouping.PartOf(title)
	return ok
}

// isISBN is ten or thirteen digits, the ten-digit form ending in a check X.
func isISBN(v string) bool {
	if len(v) != 10 && len(v) != 13 {
		return false
	}
	for i, r := range v {
		if (r < '0' || r > '9') && !(r == 'X' && i == len(v)-1 && len(v) == 10) {
			return false
		}
	}
	return true
}

func nonEmpty(list []string) []string {
	if len(list) == 0 {
		return []string{"-"}
	}
	return list
}

// ---------- the author's portrait ----------

// hardcoverAuthorImage asks for one author's picture, and NOTHING ELSE.
//
// READ OFF THEIR PUBLISHED SCHEMA rather than guessed — hardcoverapp/
// hardcover-docs/schema.graphql. `authors` carries both:
//
//	image: images        -- an object relationship; images.url is String
//	cached_image: jsonb! -- opaque to the schema, shape undeclared
//
// So the TYPED RELATION is the primary: the schema guarantees the field name
// and that url is a string. cached_image is the fallback for an author whose
// relation is null but whose cache was filled — a `cached_` column exists to
// avoid exactly that join, so the two can disagree. Its shape is the one
// inference left, and it is only ever consulted after the typed path missed.
//
// Still a query of its own rather than a field on hardcoverBooks, and that is
// unchanged by knowing the field names: a picture must not be able to fail a
// bibliography. authors_by_pk, because we have the id.
const hardcoverAuthorImage = `query($id:Int!){ authors_by_pk(id:$id){ id image{ url } cached_image } }`

// AuthorPortrait is an author's picture as bytes, ready to store.
//
// The PROVIDER fetches it, not the caller, because the provider owns what a
// polite request is here: the configured deadline, the pacing between calls
// and the key. A caller reaching for the URL itself would be a second HTTP
// client with none of that.
//
// Returns nil bytes and a nil error when there is simply no portrait, which is
// the common case and not a failure. Only a reachability problem is an error,
// and even that is one the bibliography pass logs and walks past.
func (c *Client) AuthorPortrait(ctx context.Context, a Author) ([]byte, error) {
	if a.Provider != "hardcover" || strings.TrimSpace(a.ID) == "" {
		return nil, nil
	}
	id, err := strconv.Atoi(strings.TrimSpace(a.ID))
	if err != nil {
		return nil, nil
	}

	body, err := c.hardcoverGraphQL(ctx, "author-image", a.ID, hardcoverAuthorImage,
		map[string]any{"id": id}, func(body []byte) (bool, error) { return true, nil })
	if err != nil || body == nil {
		return nil, err
	}

	var r struct {
		Data struct {
			Author *struct {
				// The typed relation. Null for an author with no picture,
				// which is why it is a pointer.
				Image *struct {
					URL string `json:"url"`
				} `json:"image"`
				// jsonb, so its shape is ours to assume rather than the
				// schema's to promise. Consulted only when the relation
				// missed.
				CachedImage struct {
					URL string `json:"url"`
				} `json:"cached_image"`
			} `json:"authors_by_pk"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("decode hardcover author image: %w", err)
	}
	if r.Data.Author == nil {
		return nil, nil
	}
	url := ""
	if r.Data.Author.Image != nil {
		url = strings.TrimSpace(r.Data.Author.Image.URL)
	}
	if url == "" {
		url = strings.TrimSpace(r.Data.Author.CachedImage.URL)
	}
	if url == "" {
		return nil, nil
	}
	return c.fetchImage(ctx, url)
}

// fetchImage downloads a picture the provider named.
//
// Through c.do, so it inherits the provider's timeout and pacing and reports
// an unreachable host the same way every other call does. No caching: the
// bytes are content-addressed once stored (internal/assets), and putting a
// few hundred KB of JPEG in provider_cache would be storing the same thing
// twice in the place meant for expiring HTTP bodies.
func (c *Client) fetchImage(ctx context.Context, url string) ([]byte, error) {
	return c.do(ctx, request{
		provider: "hardcover", endpoint: "image", key: url, nocache: true, recordURL: true,
		build: func(ctx context.Context, _ dbq.Provider) (*http.Request, error) {
			// The URL comes from the provider's own record, and the request
			// carries no credential — an image host has no business with our
			// token.
			return http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		},
		judge: func(body []byte) (bool, error) {
			// Size needs no check here: `call` already reads through a 4 MiB
			// LimitReader, which is far above any portrait and well under
			// assets.MaxBytes. A second, larger limit would be unreachable
			// code claiming to guard something.
			if len(body) == 0 {
				return false, fmt.Errorf("empty image")
			}
			return true, nil
		},
	})
}

// FetchImage downloads a picture this provider named in a record it gave us.
//
// The exported door onto fetchImage, for the lazy cover fetch: the
// bibliography pass stores a cover's URL and nobody's bytes, and whoever first
// looks at that cover is the one who pays for downloading it.
//
// The URL IS NOT A PARAMETER A CALLER INVENTS. It must be one read back out of
// catalogue_facts, which is only ever written from a provider record — this is
// not a general-purpose fetcher, and handing it a URL from a request would
// make this instance into an open proxy.
func (c *Client) FetchImage(ctx context.Context, url string) ([]byte, error) {
	return c.fetchImage(ctx, url)
}
