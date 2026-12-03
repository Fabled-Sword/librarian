package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// Book is what we know locally about a book we want a series for.
type Book struct {
	Title   string
	Authors []string
	ISBNs   []string
}

// Series is one provider's answer: the series a book is in, and where.
type Series struct {
	Name     string
	Position string
	// Provider is the code that answered, for provenance.
	Provider string
}

// SeriesFor asks each provider in order and returns the first answer.
//
// ORDER IS TESTED: Hardcover answered about half the books with no
// local series, OpenLibrary very few — and those were also Hardcover's.
// OpenLibrary stays as the fallback because it needs no key, and the free tier
// must still do something on an instance that has none.
//
// An answer wins outright, whatever else failed: one provider being down must
// not hide another's answer. Without one, err carries every provider that could
// not be ASKED, so a caller can tell "nobody knows" from "nobody could be
// reached" — the first is a fact about the book, the second is not. An
// unconfigured provider is neither, and is skipped in silence.
func (c *Client) SeriesFor(ctx context.Context, b Book) (Series, bool, error) {
	var errs []error
	for _, lookup := range []func(context.Context, Book) (Series, bool, error){
		c.hardcoverSeries, c.openLibrarySeries,
	} {
		s, ok, err := lookup(ctx, b)
		switch {
		case errors.Is(err, ErrUnconfigured):
			continue
		case err != nil:
			errs = append(errs, err)
		case ok:
			return s, true, nil
		}
	}
	return Series{}, false, errors.Join(errs...)
}

// matches is the strict test every title search must pass before its answer is
// believed: the normalised title agrees AND at least one author does.
//
// A search engine always returns SOMETHING. Title alone would give Zenda's
// Rupert of Hentzau the series of any other book called Rupert of Hentzau; the author is what
// makes a hit the same book. On a real sample, the ISBN route and this
// test never disagreed where both answered.
//
// The TITLE agrees in either its full form or its core — see coreTitle — on
// either side, so "The Valley of Fear A Novel of the Sherlock Holmes" is the same book
// as a provider's "The Valley of Fear". The author test is unchanged, and is what
// keeps a shorter title from matching somebody else's book.
func matches(b Book, title string, authors []string) bool {
	if !SameTitle(b.Title, title) {
		return false
	}
	for _, want := range b.Authors {
		w := grouping.NormalizePerson(want)
		for _, got := range authors {
			if w != "" && w == grouping.NormalizePerson(got) {
				return true
			}
		}
	}
	return false
}

// SameTitle compares two titles in full and by their cores. It is the title
// half of the strict test, and the catalogue's owned-book matching uses it too,
// so a title agrees in exactly the same cases everywhere.
func SameTitle(ours, theirs string) bool {
	return TitleAgreement(ours, theirs) != TitleDiffers
}

// TitleMatch says HOW two titles agree, so a caller weighing several candidates
// can prefer the stronger evidence instead of ranking them all alike.
//
// THE TIER IS A SAFETY DEVICE, not a nicety. The relaxed rules below see past
// real decoration, and seeing past decoration means occasionally seeing past a
// difference that mattered. In such a case the book's own record agrees as
// STATED, so a caller that prefers the stronger tier reaches the right answer,
// and one that treats both alike may not.
type TitleMatch int

const (
	// TitleDiffers — not the same book, as far as the titles can say.
	TitleDiffers TitleMatch = iota
	// TitleDecorated — they agree only once real-world decoration
	// comes off: a franchise prefix, a parenthesised series position, or
	// box-set wording. Real evidence, and weaker than the titles agreeing.
	TitleDecorated
	// TitleStated — the titles agree as stated, or once an edition suffix or a
	// series subtitle is removed. What SameTitle meant before the relaxed
	// rules existed.
	TitleStated
)

// TitleAgreement is SameTitle with its reasoning returned.
//
// Tried in order, strongest first, and the FIRST agreement wins — so a pair
// that could agree two ways is reported at its strongest.
//
// Every relaxed rule is tested, not imagined. Across tens of thousands of
// pairs of stored bibliography titles, the three rules below newly agree on a
// handful, nearly all genuinely one book, and no pair that agreed before
// stopped agreeing. The ones that are not one book are
// `Barsoom Adventure Game: Thuvia, Maid of Mars` against the novel `Thuvia, Maid of Mars`,
// and `The People That Time Forgot: The Land That Time Forgot` against book one
// `The Land That Time Forgot` — a series name used as a SUFFIX, which no
// reading of the string distinguishes from a franchise prefix. Both are
// shadowed by the tier: the shelf holds each of those books under a title that
// agrees with its own record as STATED. Closing them properly needs the
// provider's own series name, which is a change to what the caller reads and is
// deliberately not made here.
func TitleAgreement(ours, theirs string) TitleMatch {
	a, b := grouping.NormalizeTitle(ours), grouping.NormalizeTitle(theirs)
	if a == "" || b == "" {
		return TitleDiffers
	}
	if a == b {
		return TitleStated
	}
	if titleEq(coreTitle(ours), coreTitle(theirs)) {
		return TitleStated
	}

	// Decoration off both sides before anything relaxed is tried, so the rules
	// below compare titles rather than titles plus ornament.
	o := coreTitle(strings.TrimSpace(seriesPosition.ReplaceAllString(ours, "")))
	t := coreTitle(strings.TrimSpace(seriesPosition.ReplaceAllString(theirs, "")))
	if !sameNumbers(o, t) {
		return TitleDiffers
	}
	if titleEq(o, t) {
		return TitleDecorated
	}
	if s := titleAfterColon(t); s != "" && titleEq(s, o) {
		return TitleDecorated
	}
	if s := titleAfterColon(o); s != "" && titleEq(s, t) {
		return TitleDecorated
	}
	// A BUNDLE ONLY EVER MATCHES A BUNDLE. Without that, `The Land That Time Forgot Boxed Set`
	// agrees with the novel `The Land That Time Forgot` and the box set claims the book's record;
	// it is three of the five wrong answers this rule produced before the
	// requirement was added.
	if isBundle(o) && isBundle(t) && titleEq(bundleWording.ReplaceAllString(o, " "),
		bundleWording.ReplaceAllString(t, " ")) {
		return TitleDecorated
	}
	return TitleDiffers
}

// titleEq is the normalised comparison, with empty never equal to empty.
func titleEq(a, b string) bool {
	x := grouping.NormalizeTitle(a)
	return x != "" && x == grouping.NormalizeTitle(b)
}

// seriesPosition is a trailing bracket naming where a book sits in its series:
// "Zenda Sophy (Ruritanian Romances, #1)", "The Monster Men (Book 1)". It says which book
// this is, which the rest of the title already says.
//
// A NUMBER IS REQUIRED — "#1", "Book 1", "Vol. 2" — so an ordinary parenthesised
// subtitle is left alone. grouping.NormalizeTitle already removes the edition
// flavours ("(Unabridged)", "[Dramatized Adaptation]"), and this is the other
// shape brackets carry.
var seriesPosition = regexp.MustCompile(
	`(?i)\s*[\[(][^()\[\]]*?(?:#\s*\d+|\b(?:book|vol|volume|part)\s*\.?\s*\d+)[^()\[\]]*?[\])]\s*$`)

// bundleWording is what a publisher calls a collection of several books.
var bundleWording = regexp.MustCompile(`(?i)\s*\b(?:box(?:ed)?\s*set|collection\s+set|omnibus)\b\s*`)

// bundleMarker is any sign that a title names several books rather than one:
// the wording above, or a plural volume range like "Books 4-6".
//
// The range matters on its own because the two sides of a real pair are not
// worded alike: Hardcover lists `Sea Trader: Books 4-6` for what the operator
// holds as `Sea Trader Box Set - Books 4 - 6`, and only one of those two says
// "box set" at all.
var bundleMarker = regexp.MustCompile(
	`(?i)\b(?:box(?:ed)?\s*set|collection\s+set|omnibus` +
		`|(?:books|vols|volumes)\s*\.?\s*\d+\s*[-–—]\s*\d+)\b`)

func isBundle(t string) bool { return bundleMarker.MatchString(t) }

// notATitle is a colon segment that names a position rather than a book:
// "Books 4-6", "Vol. 2", "#3".
var notATitle = regexp.MustCompile(`(?i)^(?:books?|vols?|volumes?|parts?)?[\s\d,&#\-–—.]*$`)

// titleAfterColon drops a franchise prefix: "Barsoom: A Princess of Mars" ->
// "A Princess of Mars", "Waverley Novels: Tales of My Landlord: Old Mortality"
// -> "Old Mortality". Empty when there is no prefix to drop.
//
// Providers title a franchise novel with the franchise in front; a library
// files it under the bare title, so the two never compare equal. Most
// genuine matches this rule finds are franchise novels a shelf holds bare.
//
// THE LAST COLON, and what follows must look like a title — `Sea Trader:
// Books 4-6` must not offer "Books 4-6" as something a book is called.
func titleAfterColon(t string) string {
	i := strings.LastIndex(t, ":")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(t[i+1:])
	if rest == "" || strings.TrimSpace(t[:i]) == "" || notATitle.MatchString(rest) {
		return ""
	}
	return rest
}

// digitRun is every run of digits in a title.
var digitRun = regexp.MustCompile(`\d+`)

// sameNumbers reports whether two titles carry the same set of numbers.
//
// THE GUARD ON EVERY RELAXED COMPARISON, and what makes having them safe. A
// number in a title is almost always the thing telling one product from another
// in the same family, and a rule loose enough to see past wording is loose
// enough to fuse those: `Sea Trader Box Set - Books 1-3` with `Books 4-6`,
// `Tarzan Series (Book 4 & 5) ... 2 Books Collection Set` with
// `Tarzan Series 6 Books Collection Set`, and `South Sea Tales #8` — one
// story — with the whole of `South Sea Tales`. Every one of those is a real
// shape, and this is what refuses them.
//
// A SET, not a sequence, and leading zeros are not evidence: "Books 4 - 6" and
// "Books 04-6" are one bundle written twice.
func sameNumbers(a, b string) bool {
	set := func(s string) []string {
		found := digitRun.FindAllString(s, -1)
		for i, n := range found {
			if trimmed := strings.TrimLeft(n, "0"); trimmed != "" {
				found[i] = trimmed
			} else {
				found[i] = "0"
			}
		}
		slices.Sort(found)
		return slices.Compact(found)
	}
	return slices.Equal(set(a), set(b))
}

// seriesSubtitle is a subtitle that says which series a book is in rather than
// what the book is called: "A Novel of the Sherlock Holmes", "A Barsoom Novel",
// "A Call of the Wild Novel", "an Lost Continent novella", "Book Three of the Ruritanian
// Romances". Real, not imagined — those are real series a strict
// match misses, because a strict title match
// cannot equal "The Valley of Fear A Novel of the Sherlock Holmes" to "The Valley of Fear".
//
// NARROW, and only ever an extra way to agree: a title keeps its full form as
// the first comparison, the author must still match, and the pattern needs the
// article-then-"novel" or "Book N of" shape, which a real title almost never
// ends in.
//
// "adventure" joined the nouns for `The Sword of Welleran A Fantasy Adventure`,
// which Hardcover lists as `The Sword of Welleran`. One real instance,
// added because it is the shape already here rather than a new one — and the
// falsifiers in TestCoreTitle are what keep the widening honest.
var seriesSubtitle = regexp.MustCompile(
	`(?i)\s+(?:` +
		`(?:a|an)\s+(?:[\p{L}\p{N}'’.-]+\s+){0,4}?(?:novel|novella|novelette|adventure)(?:\s+of\s+.+)?` +
		`|book\s+(?:\d+|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve)\s+of\s+.+` +
		`)$`)

// coreTitle is a title with a series subtitle taken off, or the title as it
// was.
func coreTitle(t string) string {
	core := strings.TrimSpace(seriesSubtitle.ReplaceAllString(t, ""))
	if core == "" {
		return strings.TrimSpace(t)
	}
	return core
}

// orderQualifier is a reading-order label a provider appends to a series name:
// "Romances of Many Dimensions (publication order)", "Romans Nationaux (Chronological)". It names
// a LIST of the series, not the series, and kept it would file one series under
// two names.
var orderQualifier = regexp.MustCompile(`(?i)\s*\((?:publication|chronological|reading|release)(?:\s+order)?\)\s*$`)

// cleanSeries turns a provider's name and position into what we store, or
// reports it unusable.
//
// A POSITION IS REQUIRED. The sample's only series without one was "Rough
// Guides" — a publisher's line, not a series anyone reads in order — and
// requiring it cost nothing else. Floats render as the text a person writes:
// 4.0 is "4", 0.5 stays "0.5".
func cleanSeries(name string, position *float64) (string, string, bool) {
	name = strings.TrimSpace(orderQualifier.ReplaceAllString(name, ""))
	if name == "" || position == nil || *position < 0 {
		return "", "", false
	}
	if grouping.IsStoreCategory(name) || grouping.IsPlaceholder(name, "series") {
		return "", "", false
	}
	return name, strconv.FormatFloat(*position, 'f', -1, 64), true
}

// ---------- Hardcover ----------

const hardcoverSearch = `query($q:String!){ search(query:$q, query_type:"Book", per_page:5){ results } }`

type hardcoverDoc struct {
	Title          string   `json:"title"`
	AuthorNames    []string `json:"author_names"`
	ISBNs          []string `json:"isbns"`
	FeaturedSeries *struct {
		Position *float64 `json:"position"`
		Series   struct {
			Name string `json:"name"`
		} `json:"series"`
	} `json:"featured_series"`
}

type hardcoverResponse struct {
	Data struct {
		Search struct {
			Results struct {
				Hits []struct {
					Document hardcoverDoc `json:"document"`
				} `json:"hits"`
			} `json:"results"`
		} `json:"search"`
	} `json:"data"`
}

// hardcoverGraphQL makes one cached GraphQL call. hit reads a decoded 200 body
// whose `errors` array was empty, and says whether it answered.
//
// GraphQL reports a refused token or a bad field as HTTP 200 with `errors`, so
// that check is here, once, for every Hardcover query: a caller that forgot it
// would cache an error as a day of "knows nothing".
func (c *Client) hardcoverGraphQL(ctx context.Context, endpoint, key, query string, vars map[string]any, hit func([]byte) (bool, error)) ([]byte, error) {
	return c.do(ctx, hardcoverRequest(endpoint, key, query, vars, hit))
}

// hardcoverRequest is the call hardcoverGraphQL makes, for a caller that keeps
// its own cache entries (AuthorNames, one per author).
func hardcoverRequest(endpoint, key, query string, vars map[string]any, hit func([]byte) (bool, error)) request {
	return request{
		provider: "hardcover", endpoint: endpoint, key: key,
		build: func(ctx context.Context, p dbq.Provider) (*http.Request, error) {
			payload, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseUrl, bytes.NewReader(payload))
			if err != nil {
				return nil, err
			}
			req.Header.Set("Content-Type", "application/json")
			// The stored key is the bare token; the scheme is ours to add.
			req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(strings.TrimSpace(p.ApiKey), "Bearer "))
			return req, nil
		},
		judge: func(body []byte) (bool, error) {
			var r struct {
				Errors []json.RawMessage `json:"errors"`
			}
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			if len(r.Errors) > 0 {
				return false, fmt.Errorf("graphql: %s", r.Errors[0])
			}
			return hit(body)
		},
	}
}

func (c *Client) hardcoverQuery(ctx context.Context, q string) ([]hardcoverDoc, error) {
	body, err := c.hardcoverGraphQL(ctx, "search", strings.ToLower(q), hardcoverSearch, map[string]any{"q": q},
		func(body []byte) (bool, error) {
			var r hardcoverResponse
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(r.Data.Search.Results.Hits) > 0, nil
		})
	if err != nil || body == nil {
		return nil, err
	}
	var r hardcoverResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("decode hardcover: %w", err)
	}
	docs := make([]hardcoverDoc, 0, len(r.Data.Search.Results.Hits))
	for _, h := range r.Data.Search.Results.Hits {
		docs = append(docs, h.Document)
	}
	return docs, nil
}

// hardcoverSeries tries the book's ISBNs first — a hit must list the ISBN, so
// it cannot be a different book — then its title and author under the strict
// match.
func (c *Client) hardcoverSeries(ctx context.Context, b Book) (Series, bool, error) {
	answer := func(d hardcoverDoc) (Series, bool) {
		if d.FeaturedSeries == nil {
			return Series{}, false
		}
		name, pos, ok := cleanSeries(d.FeaturedSeries.Series.Name, d.FeaturedSeries.Position)
		return Series{Name: name, Position: pos, Provider: "hardcover"}, ok
	}
	for _, isbn := range b.ISBNs {
		docs, err := c.hardcoverQuery(ctx, isbn)
		if err != nil {
			return Series{}, false, err
		}
		for _, d := range docs {
			if containsFold(d.ISBNs, isbn) {
				if s, ok := answer(d); ok {
					return s, true, nil
				}
			}
		}
	}
	if b.Title == "" || len(b.Authors) == 0 {
		return Series{}, false, nil
	}
	// The CORE title is what is searched for: the series subtitle is noise to a
	// search engine and, worse, can outrank the book with the series' other
	// entries.
	docs, err := c.hardcoverQuery(ctx, coreTitle(b.Title)+" "+b.Authors[0])
	if err != nil {
		return Series{}, false, err
	}
	// Every strict match, not the first: Hardcover lists a book's editions as
	// separate hits, and only some carry the series.
	for _, d := range docs {
		if matches(b, d.Title, d.AuthorNames) {
			if s, ok := answer(d); ok {
				return s, true, nil
			}
		}
	}
	return Series{}, false, nil
}

// ---------- OpenLibrary ----------

type openLibraryResponse struct {
	Docs []struct {
		Title          string   `json:"title"`
		AuthorName     []string `json:"author_name"`
		SeriesName     []string `json:"series_name"`
		SeriesPosition []string `json:"series_position"`
	} `json:"docs"`
}

// openLibrarySeries uses search.json for both routes. The edition and work
// records behind /isbn/{isbn}.json carry no series at all, and search accepts
// isbn= directly.
func (c *Client) openLibrarySeries(ctx context.Context, b Book) (Series, bool, error) {
	search := func(params url.Values) (openLibraryResponse, error) {
		params.Set("fields", "title,author_name,series_name,series_position")
		params.Set("limit", "5")
		body, err := c.do(ctx, request{
			provider: "openlibrary", endpoint: "search", key: params.Encode(),
			build: func(ctx context.Context, p dbq.Provider) (*http.Request, error) {
				return http.NewRequestWithContext(ctx, http.MethodGet,
					strings.TrimRight(p.BaseUrl, "/")+"/search.json?"+params.Encode(), nil)
			},
			judge: func(body []byte) (bool, error) {
				var r openLibraryResponse
				if err := json.Unmarshal(body, &r); err != nil {
					return false, fmt.Errorf("decode: %w", err)
				}
				return len(r.Docs) > 0, nil
			},
		})
		var r openLibraryResponse
		if err != nil || body == nil {
			return r, err
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return r, fmt.Errorf("decode openlibrary: %w", err)
		}
		return r, nil
	}
	answer := func(names, positions []string) (Series, bool) {
		for i, n := range names {
			if i >= len(positions) {
				break
			}
			f, err := strconv.ParseFloat(strings.TrimSpace(positions[i]), 64)
			if err != nil {
				continue
			}
			if name, pos, ok := cleanSeries(n, &f); ok {
				return Series{Name: name, Position: pos, Provider: "openlibrary"}, true
			}
		}
		return Series{}, false
	}

	for _, isbn := range b.ISBNs {
		r, err := search(url.Values{"isbn": {isbn}})
		if err != nil {
			return Series{}, false, err
		}
		for _, d := range r.Docs {
			if s, ok := answer(d.SeriesName, d.SeriesPosition); ok {
				return s, true, nil
			}
		}
	}
	if b.Title == "" || len(b.Authors) == 0 {
		return Series{}, false, nil
	}
	r, err := search(url.Values{"title": {coreTitle(b.Title)}, "author": {b.Authors[0]}})
	if err != nil {
		return Series{}, false, err
	}
	for _, d := range r.Docs {
		if matches(b, d.Title, d.AuthorName) {
			if s, ok := answer(d.SeriesName, d.SeriesPosition); ok {
				return s, true, nil
			}
		}
	}
	return Series{}, false, nil
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}

// CatalogueLanguage is the language this catalogue is read in, as a two-letter
// code.
//
// ONE VALUE, read by both the view that filters translations out
// (internal/api) and the matcher that must not choose one for a book we own
// (internal/enrich). Two copies would let the page hide a book the matcher had
// just picked.
//
// A CONSTANT, and deliberately not yet a setting. There is no per-user locale
// in this product and inventing one to answer this would be out of proportion
// to it. Settings is where it goes when a second language is genuinely wanted —
// a DB-backed row edited in the UI — and this is the one name that then becomes
// a read of that row.
//
// It lives HERE, beside SameTitle, because this package owns both the
// CatalogueBook whose languages are being judged and the other primitive the
// matching test is built from. It is not a statement about providers.
// CatalogueProvider is the bibliography source's code.
//
// HERE rather than in either caller, for the reason CatalogueLanguage is here:
// `internal/enrich` writes the link with it and `internal/api` now deletes the
// link with it, and two spellings of one provider's name would mean an
// operator pressing "take back the match" against a code nothing wrote.
//
// This package still carries the literal at nine internal sites. Folding those
// in is a tidy-up worth doing on its own and not inside a bug fix — what
// matters here is that the value crossing a package boundary is read from one
// place.
const CatalogueProvider = "hardcover"

const CatalogueLanguage = "en"

// InLanguage asks whether this book could be the one a reader of `lang` wants.
//
// ABSENCE IS NOT EVIDENCE OF ABSENCE, which is the whole subtlety: a book
// stating NO language is unknown rather than foreign, and answers true. A
// provider that simply did not say must never lose to a translation that did.
func (b CatalogueBook) InLanguage(lang string) bool {
	if len(b.Languages) == 0 || lang == "" {
		return true
	}
	for _, l := range b.Languages {
		if strings.EqualFold(l, lang) {
			return true
		}
	}
	return false
}
