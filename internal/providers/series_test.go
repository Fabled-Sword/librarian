package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// The shapes below are cut down from what the providers return — field names
// and nesting verbatim. No test here touches the network.

// noWait is every test client's Sleep. A client left to pace for real
// waits out its provider's rate limit, and a provider row with no
// rate_limit_per_min is paced at one call a minute, which would make this
// package's tests take minutes.
func noWait(context.Context, time.Duration) error { return nil }

type fakeQ struct {
	mu        sync.Mutex
	providers map[string]dbq.Provider
	cache     map[string][]byte // key -> payload; present with nil = cached miss
	writes    int
	// calls is the ledger: provider|endpoint -> calls, and refused the 429s.
	calls   map[string]int
	refused map[string]int
}

func (f *fakeQ) GetProvider(_ context.Context, code string) (dbq.Provider, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.providers[code]
	if !ok {
		return dbq.Provider{}, pgx.ErrNoRows
	}
	return p, nil
}

func (f *fakeQ) GetProviderCache(_ context.Context, a dbq.GetProviderCacheParams) (dbq.ProviderCache, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	payload, ok := f.cache[a.ProviderCode+"|"+a.Endpoint+"|"+a.CacheKey]
	if !ok {
		return dbq.ProviderCache{}, pgx.ErrNoRows
	}
	return dbq.ProviderCache{Payload: payload}, nil
}

func (f *fakeQ) UpsertProviderCache(_ context.Context, a dbq.UpsertProviderCacheParams) (dbq.ProviderCache, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		f.cache = map[string][]byte{}
	}
	f.cache[a.ProviderCode+"|"+a.Endpoint+"|"+a.CacheKey] = a.Payload
	f.writes++
	return dbq.ProviderCache{}, nil
}

func (f *fakeQ) CountProviderCall(_ context.Context, a dbq.CountProviderCallParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls, f.refused = map[string]int{}, map[string]int{}
	}
	f.calls[a.ProviderCode+"|"+a.Endpoint]++
	if a.Refused {
		f.refused[a.ProviderCode+"|"+a.Endpoint]++
	}
	return nil
}

// The two below write onto the provider row, so the next GetProvider sees
// them the way the next read of the table would.
func (f *fakeQ) SetProviderDailyRemaining(_ context.Context, a dbq.SetProviderDailyRemainingParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.providers[a.Code]
	p.DailyRemaining, p.DailyResetsAt = a.Remaining, a.ResetsAt
	f.providers[a.Code] = p
	return nil
}

func (f *fakeQ) HoldProvider(_ context.Context, a dbq.HoldProviderParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.providers[a.Code]
	if !p.HeldUntil.Valid || a.Until.Time.After(p.HeldUntil.Time) {
		p.HeldUntil = a.Until
	}
	f.providers[a.Code] = p
	return nil
}

// hcDoc builds one Hardcover search hit.
func hcDoc(title string, authors, isbns []string, series string, position any) map[string]any {
	doc := map[string]any{"title": title, "author_names": authors, "isbns": isbns}
	if series != "" {
		doc["featured_series"] = map[string]any{"position": position, "series": map[string]any{"name": series}}
	}
	return map[string]any{"document": doc}
}

func hcBody(hits ...map[string]any) string {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"search": map[string]any{"results": map[string]any{"hits": hits}}}})
	return string(b)
}

// world is a Hardcover and an OpenLibrary, each answering from a function, and a
// client pointed at both.
type world struct {
	q      *fakeQ
	c      *Client
	hcHits int
	olHits int
}

func newWorld(t *testing.T, hardcover func(query string) (int, string), openlibrary func(r *http.Request) (int, string)) *world {
	t.Helper()
	w := &world{}
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.hcHits++
		if got := r.Header.Get("Authorization"); got != "Bearer hc-token" {
			t.Errorf("hardcover Authorization = %q, want the stored token with the Bearer scheme added", got)
		}
		var body struct {
			Variables struct{ Q string } `json:"variables"`
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		status, out := hardcover(body.Variables.Q)
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(out))
	}))
	ol := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.olHits++
		status, out := openlibrary(r)
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(out))
	}))
	t.Cleanup(hc.Close)
	t.Cleanup(ol.Close)
	w.q = &fakeQ{providers: map[string]dbq.Provider{
		"hardcover":   {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, ApiKey: "hc-token", RequiresApiKey: true, RateLimitPerMin: 60, TimeoutMs: 2000},
		"openlibrary": {Code: "openlibrary", Enabled: true, BaseUrl: ol.URL, RateLimitPerMin: 60, TimeoutMs: 2000},
	}}
	w.c = &Client{Q: w.q, Sleep: noWait}
	return w
}

func noOpenLibrary(*http.Request) (int, string) { return 200, `{"docs":[]}` }

var ancillary = Book{Title: "Flatland", Authors: []string{"Abbott, Edwin A."}, ISBNs: []string{"9780000000026"}}

// The ISBN route, with the reading-order qualifier Hardcover appends taken off
// and its float position rendered as a person writes it.
func TestHardcoverAnswersByISBN(t *testing.T) {
	w := newWorld(t, func(q string) (int, string) {
		if q != "9780000000026" {
			t.Errorf("first question was %q, want the ISBN", q)
		}
		return 200, hcBody(hcDoc("Flatland", []string{"Edwin A. Abbott"}, []string{"9780000000026"},
			"Romances of Many Dimensions (publication order)", 1.0))
	}, noOpenLibrary)

	s, ok, err := w.c.SeriesFor(context.Background(), ancillary)
	if err != nil || !ok {
		t.Fatalf("SeriesFor = %+v, %v, %v", s, ok, err)
	}
	if s != (Series{Name: "Romances of Many Dimensions", Position: "1", Provider: "hardcover"}) {
		t.Errorf("got %+v", s)
	}
}

// FALSIFIES THE ABOVE. A search always returns something, so a hit
// that does not LIST the book's ISBN is a different book however well its title
// reads — and the title route must then insist on the author too. "Rupert of Hentzau" by
// somebody else is not Zenda: Rupert of Hentzau.
func TestAHitForADifferentBookIsNotBelieved(t *testing.T) {
	book := Book{Title: "Rupert of Hentzau", Authors: []string{"Stanley Weyman"}, ISBNs: []string{"9780000000385"}}
	w := newWorld(t, func(q string) (int, string) {
		return 200, hcBody(
			hcDoc("Rupert of Hentzau", []string{"Somebody Else"}, []string{"9780000000132"}, "Another Series", 5.0),
		)
	}, noOpenLibrary)

	if s, ok, err := w.c.SeriesFor(context.Background(), book); ok || err != nil {
		t.Errorf("believed a different book: %+v, %v, %v", s, ok, err)
	}
}

// The title+author route, when the book has no ISBN. Inverted author names and
// a leading article must not stop a real match.
func TestHardcoverAnswersByTitleAndAuthor(t *testing.T) {
	book := Book{Title: "Five Weeks in a Balloon", Authors: []string{"Verne, Jules"}}
	w := newWorld(t, func(q string) (int, string) {
		return 200, hcBody(
			hcDoc("Five Weeks in a Balloon", []string{"Jules Verne"}, nil, "", nil), // an edition without the series
			hcDoc("Five Weeks in a Balloon", []string{"Jules Verne"}, nil, "Voyages Extraordinaires", 1.0),
		)
	}, noOpenLibrary)

	s, ok, err := w.c.SeriesFor(context.Background(), book)
	if err != nil || !ok || s.Name != "Voyages Extraordinaires" || s.Position != "1" {
		t.Errorf("SeriesFor = %+v, %v, %v", s, ok, err)
	}
}

// A publisher's line has no position, and is not a series anyone reads in
// order. The measurement's only positionless answer was "Rough Guides".
func TestASeriesWithNoPositionIsRefused(t *testing.T) {
	book := Book{Title: "A Pocket Guide to the Stars", Authors: []string{"Jack London"}}
	w := newWorld(t, func(string) (int, string) {
		return 200, hcBody(hcDoc("A Pocket Guide to the Stars", []string{"Jack London"}, nil, "Rough Guides", nil))
	}, noOpenLibrary)

	if s, ok, _ := w.c.SeriesFor(context.Background(), book); ok {
		t.Errorf("a positionless publisher line was accepted: %+v", s)
	}
}

// No key is a configuration state. Hardcover is skipped without being called
// and OpenLibrary answers alone — the free tier still does something.
func TestWithoutAKeyOpenLibraryStillAnswers(t *testing.T) {
	w := newWorld(t, func(string) (int, string) {
		t.Error("hardcover was called with no key")
		return 500, ""
	}, func(r *http.Request) (int, string) {
		if r.URL.Path != "/search.json" {
			t.Errorf("openlibrary path = %q, want /search.json", r.URL.Path)
		}
		return 200, `{"docs":[{"title":"The Conscript","author_name":["Erckmann-Chatrian"],"series_name":["Romans Nationaux"],"series_position":["1"]}]}`
	})
	p := w.q.providers["hardcover"]
	p.ApiKey = ""
	w.q.providers["hardcover"] = p

	book := Book{Title: "The Conscript", Authors: []string{"Erckmann Chatrian"}, ISBNs: []string{"9780000000019"}}
	s, ok, err := w.c.SeriesFor(context.Background(), book)
	if err != nil || !ok || s != (Series{Name: "Romans Nationaux", Position: "1", Provider: "openlibrary"}) {
		t.Errorf("SeriesFor = %+v, %v, %v", s, ok, err)
	}
}

// A refused token arrives as HTTP 200 with a GraphQL error. It is a provider
// that could not be asked — reported, and NOT remembered as "no series", or one
// bad token would read as a day of misses for every book it touched.
func TestAGraphQLErrorIsUnreachableAndNeverCached(t *testing.T) {
	w := newWorld(t, func(string) (int, string) {
		return 200, `{"errors":[{"message":"invalid token"}]}`
	}, noOpenLibrary)

	_, ok, err := w.c.SeriesFor(context.Background(), ancillary)
	if ok || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("SeriesFor ok=%v err=%v, want ErrUnreachable", ok, err)
	}
	for k := range w.q.cache {
		if strings.HasPrefix(k, "hardcover|") {
			t.Errorf("a failed question was cached: %s", k)
		}
	}
}

// One provider down does not hide another's answer.
func TestAnOutageDoesNotHideAnotherProvidersAnswer(t *testing.T) {
	w := newWorld(t, func(string) (int, string) { return 503, "" }, func(*http.Request) (int, string) {
		return 200, `{"docs":[{"title":"Flatland","author_name":["Edwin A. Abbott"],"series_name":["Romances of Many Dimensions"],"series_position":["1"]}]}`
	})
	s, ok, err := w.c.SeriesFor(context.Background(), ancillary)
	if err != nil || !ok || s.Provider != "openlibrary" {
		t.Errorf("SeriesFor = %+v, %v, %v", s, ok, err)
	}
}

// A miss is remembered, so the second run does not ask again inside the
// negative TTL — and a hit is remembered the same way.
func TestAnswersAndMissesAreCached(t *testing.T) {
	w := newWorld(t, func(string) (int, string) { return 200, hcBody() }, noOpenLibrary)
	book := Book{Title: "The Blue Castle", Authors: []string{"L. M. Montgomery"}}

	for i := 0; i < 2; i++ {
		if _, ok, err := w.c.SeriesFor(context.Background(), book); ok || err != nil {
			t.Fatalf("run %d: ok=%v err=%v", i, ok, err)
		}
	}
	if w.hcHits != 1 || w.olHits != 1 {
		t.Errorf("provider calls = hardcover %d, openlibrary %d; want 1 each, the second run from cache", w.hcHits, w.olHits)
	}
	if payload, ok := w.q.cache["hardcover|search|the blue castle l. m. montgomery"]; !ok || payload != nil {
		t.Errorf("the miss was not remembered as a NULL payload: present=%v payload=%q", ok, payload)
	}
}

// Pacing spaces calls by the provider's own rate limit rather than letting a
// whole library arrive at once.
func TestCallsArePacedByTheProvidersRateLimit(t *testing.T) {
	var waits []time.Duration
	now := time.Unix(0, 0)
	c := &Client{
		Now:   func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil },
	}
	p := dbq.Provider{Code: "openlibrary", RateLimitPerMin: 30}
	for i := 0; i < 3; i++ {
		if err := c.pace(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != 4*time.Second {
		t.Errorf("waits = %v, want [2s 4s] for 30 per minute", waits)
	}
}

// coreTitle, on real series a strict match misses, and on titles
// that must come through untouched.
func TestCoreTitle(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"The Valley of Fear A Novel of the Sherlock Holmes", "The Valley of Fear"},
		{"Thuvia, Maid of Mars A Barsoom Novel", "Thuvia, Maid of Mars"},
		{"South Sea Tales A Call of the Wild Novel", "South Sea Tales"},
		{"Zenda Quisante Book Three of the Ruritanian Romances", "Zenda Quisante"},
		{"The Coming Race an Lost Continent novella", "The Coming Race"},
		{"Kilmeny of the Orchard A Novel", "Kilmeny of the Orchard"},
		{"The Sword of Welleran A Fantasy Adventure", "The Sword of Welleran"},
		// Falsifiers: a leading article, "Stories", and a title that merely
		// contains "novel" or ends in "Adventure" without the article shape in
		// front of it are all left alone.
		{"Five Children and It", "Five Children and It"},
		{"The Endless Adventure", "The Endless Adventure"},
		{"Dead Men Tell No Tales and Other Adventures", "Dead Men Tell No Tales and Other Adventures"},
		{"Dead Men Tell No Tales and Other Stories", "Dead Men Tell No Tales and Other Stories"},
		{"The Anatomy of Melancholy", "The Anatomy of Melancholy"},
		{"The Conscript", "The Conscript"},
	} {
		if got := coreTitle(tc.in); got != tc.want {
			t.Errorf("coreTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TITLE AGREEMENT, on the shapes shelves and Hardcover actually use: each
// `shelf` value is decorated the way library titles are, and each `stored`
// value the way Hardcover's records are. The tier each pair is expected at is
// part of the assertion: a caller weighing several candidates relies on
// decorated evidence never being reported as stated. Agreement is symmetric
// too — the relaxed rules take decoration off whichever side carries it, and a
// rule that only looked one way would match half the shelf — so every pair is
// asked both ways round.
func TestTitleAgreementOnTheShelfsRealDecorations(t *testing.T) {
	for _, tc := range []struct {
		shelf, stored string
		want          TitleMatch
		why           string
	}{
		{"The Outlaw of Torn (Unabridged) [Dramatized Adaptation]", "The Outlaw of Torn", TitleStated,
			"edition flavours, which NormalizeTitle already removes"},
		{"The Valley of Fear A Novel of the Sherlock Holmes", "The Valley of Fear", TitleStated,
			"the series subtitle coreTitle already knew"},
		{"The Sword of Welleran A Fantasy Adventure", "The Sword of Welleran", TitleStated,
			"the same subtitle shape, one noun further"},
		{"Zenda Sophy (Ruritanian Romances, #1)", "Zenda: Sophy", TitleDecorated,
			"a parenthesised series position"},
		{"Zenda Sophy (Ruritanian Romances, #1)", "Zenda: Sophy: Book One of the Ruritanian Romances", TitleDecorated,
			"the position in brackets on one side and spelled out on the other"},
		{"A Princess of Mars", "Barsoom: A Princess of Mars", TitleDecorated,
			"a franchise prefix the shelf does not file under"},
		{"Active Service", "The War in the Air: Active Service", TitleDecorated,
			"the same shape, another franchise"},
		{"Old Mortality", "Waverley Novels: Tales of My Landlord: Old Mortality", TitleDecorated,
			"two prefixes; only the last colon matters"},
		{"Sea Trader Box Set - Books 4 - 6", "Sea Trader: Books 4-6", TitleDecorated,
			"one side says box set, the other says the range"},
		{"Captain Kettle Books 4-6", "Captain Kettle Omnibus Books 4-6", TitleDecorated,
			"and omnibus is the other word for it"},
	} {
		if got := TitleAgreement(tc.shelf, tc.stored); got != tc.want {
			t.Errorf("TitleAgreement(%q, %q) = %d, want %d — %s",
				tc.shelf, tc.stored, got, tc.want, tc.why)
		}
		if got := TitleAgreement(tc.stored, tc.shelf); got != tc.want {
			t.Errorf("reversed, TitleAgreement(%q, %q) = %d, want %d", tc.stored, tc.shelf, got, tc.want)
		}
	}
}

// THE FALSIFIERS, and they are the point of the guards rather than a
// formality: each one is a pair the relaxed rules would fuse without the
// number and bundle guards. Asked both ways round, as above.
func TestTitleAgreementRefusesTheseLookalikes(t *testing.T) {
	for _, tc := range []struct{ shelf, stored, why string }{
		{"South Sea Tales #8", "South Sea Tales",
			"one episode must not claim the whole book's record"},
		{"Sea Trader Box Set - Books 4 - 6", "Sea Trader Box Set - Books 1-3",
			"two bundles of the same series, different books in them"},
		{"Tarzan Series (Book 4 & 5) by Edgar Rice Burroughs 2 Books Collection Set",
			"Tarzan Series 6 Books Collection Set",
			"a two-book set is not a six-book set"},
		{"The Land That Time Forgot", "The Land That Time Forgot Boxed Set",
			"a novel is not the box set it is in — a bundle only matches a bundle"},
		{"Alice's Adventures in Wonderland", "Alice's Adventures in Wonderland Boxed Set",
			"the same, on a title libraries hold many copies of"},
		{"A Princess of Mars", "Barsoom: A Princess of Mars - Annotations",
			"the annotations are a different book about the book"},
		{"Barsoom", "Barsoom: A Princess of Mars",
			"the franchise name is not the first book in it"},
		{"Romans Nationaux", "Romans Nationaux: Origins",
			"and a series name is not a book at all"},
		{"Sea Trader: Books 4-6", "Sea Trader: Books 1-3",
			"a colon segment naming a range is not a title to match on"},
		{"下 - The Time Machine", "The Time Machine",
			"a volume marker is left alone on purpose; the fix for this " +
				"book is the identifier-keyed cross-format link"},
		{"Tanar of Pellucidar At the Earth's Core",
			"Tanar of Pellucidar",
			"a concatenated series name is prefix matching, which is not safe"},
	} {
		for _, pair := range [][2]string{{tc.shelf, tc.stored}, {tc.stored, tc.shelf}} {
			if got := TitleAgreement(pair[0], pair[1]); got != TitleDiffers {
				t.Errorf("TitleAgreement(%q, %q) = %d, want TitleDiffers — %s",
					pair[0], pair[1], got, tc.why)
			}
		}
	}
}

// SHERLOCK HOLMES CASE, end to end: the catalogue title carries the series
// subtitle, the provider's does not, and the search is made with the core.
func TestASeriesSubtitleDoesNotHideTheBook(t *testing.T) {
	book := Book{Title: "The Valley of Fear A Novel of the Sherlock Holmes", Authors: []string{"Arthur Conan Doyle"}}
	w := newWorld(t, func(q string) (int, string) {
		if q != "The Valley of Fear Arthur Conan Doyle" {
			t.Errorf("searched for %q, want the core title and the author", q)
		}
		return 200, hcBody(hcDoc("The Valley of Fear", []string{"Arthur Conan Doyle"}, nil, "Sherlock Holmes", 13.0))
	}, noOpenLibrary)

	s, ok, err := w.c.SeriesFor(context.Background(), book)
	if err != nil || !ok || s.Name != "Sherlock Holmes" || s.Position != "13" {
		t.Errorf("SeriesFor = %+v, %v, %v", s, ok, err)
	}
}

// And the core never loosens the author test: a shorter title is exactly how
// somebody else's book would sneak in.
func TestACoreTitleStillNeedsTheAuthor(t *testing.T) {
	book := Book{Title: "The Valley of Fear A Novel of the Sherlock Holmes", Authors: []string{"Arthur Conan Doyle"}}
	w := newWorld(t, func(string) (int, string) {
		return 200, hcBody(hcDoc("The Valley of Fear", []string{"Algernon Blackwood"}, nil, "Standalone Horror", 1.0))
	}, noOpenLibrary)

	if s, ok, _ := w.c.SeriesFor(context.Background(), book); ok {
		t.Errorf("matched another author's The Valley of Fear: %+v", s)
	}
}

// Status records how each provider answered the last time it was REALLY asked:
// a failure with its reason, a success, and nothing at all for a cache hit or
// an unconfigured provider, neither of which asked anybody.
func TestStatusRecordsRealCallsOnly(t *testing.T) {
	w := newWorld(t, func(string) (int, string) { return 401, "" }, noOpenLibrary)
	book := Book{Title: "The Blue Castle", Authors: []string{"L. M. Montgomery"}}

	_, _, _ = w.c.SeriesFor(context.Background(), book)
	st := w.c.Status()
	if hc := st["hardcover"]; hc.OK || !strings.Contains(hc.Error, "HTTP 401") || hc.At.IsZero() {
		t.Errorf("hardcover outcome = %+v, want a failure naming HTTP 401", hc)
	}
	if ol := st["openlibrary"]; !ol.OK {
		t.Errorf("openlibrary outcome = %+v, want a success", ol)
	}

	// A second run answers OpenLibrary from cache; its recorded time must not move.
	before := st["openlibrary"].At
	_, _, _ = w.c.SeriesFor(context.Background(), book)
	if after := w.c.Status()["openlibrary"].At; !after.Equal(before) {
		t.Error("a cache hit was recorded as a call")
	}
}
