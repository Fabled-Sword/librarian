package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// The Audnexus client.
//
// EVERY BODY BELOW HAS THE REAL SHAPE, cut down: `1601` (ASIN B0FAKE0011), in
// the field names and nesting api.audnex.us answers with, so a test cannot
// pass against a shape the service never sends.

// The book body. Note `language: "english"` — a WORD, not an ISO code — and
// `runtimeLengthMin`, which is MINUTES.
const audnexusBookBody = `{
  "asin": "B0FAKE0011",
  "authors": [{"asin": "B0FAKE0010", "name": "Bram Stoker"}],
  "narrators": [{"name": "Sam Carter"}],
  "seriesPrimary": {"asin": "B0FAKE0019", "name": "Stoker Universe"},
  "summary": "<p><b>A Classic Recording</b></p> <p>Locked doors. Strange noises.</p>",
  "publisherName": "Audible Studios",
  "releaseDate": "2014-06-19T00:00:00.000Z",
  "runtimeLengthMin": 754,
  "language": "english",
  "image": "https://m.media-amazon.com/images/I/example-cover.jpg",
  "title": "1601",
  "formatType": "unabridged"
}`

// The chapters body. startOffsetSec is TRUNCATED at the source — 5104 for a
// startOffsetMs of 5104996 — which is why the client reads the ms fields.
const audnexusChaptersBody = `{
  "asin": "B0FAKE0011",
  "brandIntroDurationMs": 3970,
  "brandOutroDurationMs": 4945,
  "isAccurate": true,
  "runtimeLengthMs": 45295239,
  "runtimeLengthSec": 45295,
  "chapters": [
    {"lengthMs": 22271, "startOffsetMs": 0, "startOffsetSec": 0, "title": "Opening Credits"},
    {"lengthMs": 5082725, "startOffsetMs": 22271, "startOffsetSec": 22, "title": "Zero"},
    {"lengthMs": 4856773, "startOffsetMs": 5104996, "startOffsetSec": 5104, "title": "Ten"}
  ]
}`

// audioWorld is an Audnexus answering from a function, and a client pointed at
// it. Requests are recorded so a test can prove the cache stopped a second one.
type audioWorld struct {
	q    *fakeQ
	c    *Client
	reqs []string
}

func newAudioWorld(t *testing.T, answer func(path string) (int, string)) *audioWorld {
	t.Helper()
	w := &audioWorld{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.reqs = append(w.reqs, r.URL.Path)
		if got := r.Header.Get("User-Agent"); got != UserAgent {
			t.Errorf("User-Agent = %q, want the project's — these are free community services", got)
		}
		status, out := answer(r.URL.Path)
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(out))
	}))
	t.Cleanup(srv.Close)
	w.q = &fakeQ{providers: map[string]dbq.Provider{
		// No key: Audnexus needs none, which is why it works on an instance
		// that has configured nothing.
		"audnexus": {Code: "audnexus", Enabled: true, BaseUrl: srv.URL, RateLimitPerMin: 600, TimeoutMs: 2000},
	}}
	w.c = &Client{Q: w.q, Sleep: noWait}
	return w
}

func serveReal(path string) (int, string) {
	if strings.HasSuffix(path, "/chapters") {
		return http.StatusOK, audnexusChaptersBody
	}
	return http.StatusOK, audnexusBookBody
}

func TestTheRecordingsNarratorAndBlurbAreRead(t *testing.T) {
	w := newAudioWorld(t, serveReal)

	book, ok, err := w.c.AudioBookFor(context.Background(), "B0FAKE0011")
	if err != nil || !ok {
		t.Fatalf("AudioBookFor = %v, %v", ok, err)
	}

	if got := book.Narrators; len(got) != 1 || got[0] != "Sam Carter" {
		t.Errorf("narrators = %v, want [Sam Carter] — the one thing no other source has", got)
	}
	// MINUTES AT THE SOURCE. 754 minutes is 12h34m; reading it as seconds
	// would have put a 12-hour book at 12 minutes.
	if book.RuntimeSeconds != 754*60 {
		t.Errorf("runtime = %ds, want %ds", book.RuntimeSeconds, 754*60)
	}
	// A WORD AT THE SOURCE, and the column holds ISO codes.
	if book.Language != "en" {
		t.Errorf("language = %q, want en — Audnexus says \"english\"", book.Language)
	}
	// The blurb arrives as HTML and the catalogue stores plain text.
	if strings.Contains(book.Summary, "<") {
		t.Errorf("summary still carries markup: %q", book.Summary)
	}
	if !strings.Contains(book.Summary, "Locked doors") {
		t.Errorf("summary = %q, want the blurb's text kept", book.Summary)
	}
	if book.Series != "Stoker Universe" {
		t.Errorf("series = %q", book.Series)
	}
	if book.Released.IsZero() || book.Released.Year() != 2014 {
		t.Errorf("released = %v, want 2014", book.Released)
	}
	if len(book.Record) == 0 {
		t.Error("the raw record was not kept")
	}
}

func TestTheChaptersComeBackWithRealTitlesAndMillisecondOffsets(t *testing.T) {
	w := newAudioWorld(t, serveReal)

	ch, ok, err := w.c.AudioChaptersFor(context.Background(), "B0FAKE0011")
	if err != nil || !ok {
		t.Fatalf("AudioChaptersFor = %v, %v", ok, err)
	}

	if len(ch.Chapters) != 3 {
		t.Fatalf("read %d chapters, want 3", len(ch.Chapters))
	}
	// The whole point of asking: the files say "Track 2" and this says "Zero".
	if ch.Chapters[1].Title != "Zero" {
		t.Errorf("chapter 2 = %q, want Zero", ch.Chapters[1].Title)
	}
	// FROM THE MILLISECONDS, not from startOffsetSec. The source truncates
	// that field to 5104 where the real offset is 5104.996 — under a second
	// each time, compounding over a 12-hour book.
	if got := ch.Chapters[2].StartSeconds; got != 5104.996 {
		t.Errorf("chapter 3 starts at %v, want 5104.996 — startOffsetSec would give 5104", got)
	}
	// End is start plus length, because the source gives no end.
	if got := ch.Chapters[0].EndSeconds; got != 22.271 {
		t.Errorf("chapter 1 ends at %v, want 22.271", got)
	}
	if ch.BrandIntroSeconds != 3.970 || ch.BrandOutroSeconds != 4.945 {
		t.Errorf("brand bumpers = %v / %v", ch.BrandIntroSeconds, ch.BrandOutroSeconds)
	}
	if !ch.Accurate {
		t.Error("isAccurate was not carried")
	}
}

// A WELL-FORMED ASIN AUDNEXUS DOES NOT HOLD answers 404 with
// REGION_UNAVAILABLE. A clean miss: the recording was never sold there, which
// is a fact about the library and not a failure.
func TestAnAsinTheProviderDoesNotHoldIsACleanMiss(t *testing.T) {
	w := newAudioWorld(t, func(string) (int, string) {
		return http.StatusNotFound, `{"error":{"code":"REGION_UNAVAILABLE","message":"Item not available in region 'us'"}}`
	})

	_, ok, err := w.c.AudioBookFor(context.Background(), "B0FAKE0012")
	if err != nil {
		t.Fatalf("a 404 became an error: %v", err)
	}
	if ok {
		t.Error("a 404 read as an answer")
	}
	if o := w.c.Status()["audnexus"]; !o.OK {
		t.Errorf("the provider was recorded as failing on a plain miss: %+v", o)
	}
}

// A VALUE THAT IS NOT AN ASIN answers 400 "Bad ASIN", and the shelf HAS such
// values: an ISBN-10 filed under `asin`, for one.
//
// This is the case the shared client got wrong by default, and the reason
// `missOn` exists: read as unreachable, it would report Audnexus as broken
// while it works perfectly, never cache the miss, and re-ask the same junk
// identifier on every run for ever.
func TestAValueThatIsNotAnAsinIsAMissAndNotAnOutage(t *testing.T) {
	w := newAudioWorld(t, func(string) (int, string) {
		return http.StatusBadRequest, `{"error":{"code":"BAD_REQUEST","message":"Bad ASIN"}}`
	})

	_, ok, err := w.c.AudioBookFor(context.Background(), "not-an-asin")
	if err != nil {
		t.Fatalf("a 400 became an error: %v", err)
	}
	if ok {
		t.Error("a 400 read as an answer")
	}
	if o := w.c.Status()["audnexus"]; !o.OK {
		t.Errorf("Audnexus was reported as failing because WE sent junk: %+v", o)
	}
	// AND THE MISS IS REMEMBERED, which is what stops the re-asking.
	if w.q.writes != 1 {
		t.Errorf("%d cache writes, want the miss cached", w.q.writes)
	}
	if _, ok, _ := w.c.AudioBookFor(context.Background(), "not-an-asin"); ok {
		t.Error("the second ask answered differently")
	}
	if len(w.reqs) != 1 {
		t.Errorf("asked %d times, want 1 — the cached miss must stop the second", len(w.reqs))
	}
}

// AN EMPTY CHAPTER LIST IS A MISS. Cached as a hit it would be
// indistinguishable from a book whose chapters we have, and the pass only ever
// fills an edition with none — so the book would be chapterless for ever.
func TestAnEmptyChapterListIsAMissRatherThanZeroChapters(t *testing.T) {
	w := newAudioWorld(t, func(string) (int, string) {
		return http.StatusOK, `{"asin":"B0FAKE0011","chapters":[],"isAccurate":false,"runtimeLengthSec":0}`
	})

	ch, ok, err := w.c.AudioChaptersFor(context.Background(), "B0FAKE0011")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if ok || len(ch.Chapters) != 0 {
		t.Errorf("an empty list read as an answer: ok=%v, %d chapters", ok, len(ch.Chapters))
	}
	// AND IT IS CACHED AS A MISS, which is the half that matters and the half a
	// caller cannot see. A miss lives for negative_ttl_hours and a hit for
	// ttl_days, so an empty list remembered as an answer would leave this book
	// chapterless for a month — while the caller, guarded a second time on the
	// way out, would report the same "no chapters" either way.
	if payload := w.q.cache["audnexus|chapters|B0FAKE0011"]; payload != nil {
		t.Errorf("the empty list was cached as an answer: %s", payload)
	}
}

// A 5xx is genuinely "could not ask": never cached, and reported, so the next
// run asks again and Settings says the provider is not answering.
func TestAProviderOutageIsNotRememberedAsAnAnswer(t *testing.T) {
	w := newAudioWorld(t, func(string) (int, string) {
		return http.StatusBadGateway, `upstream is down`
	})

	if _, _, err := w.c.AudioBookFor(context.Background(), "B0FAKE0011"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
	if w.q.writes != 0 {
		t.Errorf("%d cache writes, want none — an outage is not an answer", w.q.writes)
	}
	if o := w.c.Status()["audnexus"]; o.OK {
		t.Error("the outage was not recorded")
	}
}

// A provider switched off is skipped in silence, never an error.
func TestAnUnconfiguredAudioProviderIsSkipped(t *testing.T) {
	w := newAudioWorld(t, serveReal)
	p := w.q.providers["audnexus"]
	p.Enabled = false
	w.q.providers["audnexus"] = p

	if _, _, err := w.c.AudioBookFor(context.Background(), "B0FAKE0011"); !errors.Is(err, ErrUnconfigured) {
		t.Fatalf("err = %v, want ErrUnconfigured", err)
	}
	if len(w.reqs) != 0 {
		t.Errorf("a disabled provider was still called %d times", len(w.reqs))
	}
}

// An empty ASIN asks nobody. A book with no ASIN cannot be asked about, and
// spending a call to be told so would be the pass's most common request.
func TestNoAsinAsksNobody(t *testing.T) {
	w := newAudioWorld(t, serveReal)
	if _, ok, err := w.c.AudioBookFor(context.Background(), "  "); ok || err != nil {
		t.Errorf("AudioBookFor(blank) = %v, %v", ok, err)
	}
	if _, ok, err := w.c.AudioChaptersFor(context.Background(), ""); ok || err != nil {
		t.Errorf("AudioChaptersFor(blank) = %v, %v", ok, err)
	}
	if len(w.reqs) != 0 {
		t.Errorf("asked %d times about a book with no ASIN", len(w.reqs))
	}
}

// The two endpoints are cached SEPARATELY, so a chapter list that fails does
// not cost the narrator that came back a moment earlier.
func TestTheBookAndItsChaptersAreCachedApart(t *testing.T) {
	w := newAudioWorld(t, serveReal)
	ctx := context.Background()

	if _, _, err := w.c.AudioBookFor(ctx, "B0FAKE0011"); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := w.c.AudioChaptersFor(ctx, "B0FAKE0011"); err != nil || !ok {
		t.Fatalf("chapters = %v, %v — the book's cache entry answered for them", ok, err)
	}
	if len(w.reqs) != 2 {
		t.Fatalf("made %d requests, want 2 distinct endpoints: %v", len(w.reqs), w.reqs)
	}
	if !strings.HasSuffix(w.reqs[1], "/chapters") {
		t.Errorf("second request was %q", w.reqs[1])
	}
}
