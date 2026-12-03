package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// AudioProvider is the code the audiobook source is configured and stamped
// under. Seeded by the schema, pointed at api.audnex.us, enabled, no key.
const AudioProvider = "audnexus"

// Audnexus is keyed by ASIN and nothing else.
//
// That is the whole shape of this client, and the reason it is a separate pass
// from the bibliography: Hardcover is asked about an AUTHOR and answers with
// their books, while Audnexus is asked about one recording and answers about
// that recording. There is no search, no title route and no fallback — a book
// with no ASIN cannot be asked about at all, which is a fact about the shelf
// rather than a failure.
//
// WHAT IT UNIQUELY HOLDS is the narrator and the chapters. Nothing else this
// project talks to has either: Hardcover describes the text edition, and the
// files carry "Track 7" where Audnexus carries "Zero", "Ten", "Twenty" plus the
// brand intro and outro offsets a player can skip.
//
// Audnexus returns a series name with no position, so it cannot place a book
// in a SERIES. So `seriesPrimary` is carried into
// the stored record and deliberately not written to work_series: a series name
// with no position cannot rank first for series.

// AudioBook is what Audnexus knows about one recording.
type AudioBook struct {
	ASIN      string
	Title     string
	Subtitle  string
	Narrators []string
	Authors   []string
	// Series carries a NAME ONLY. Audnexus gives no position, which is why it
	// is not written as a series placement.
	Series string
	// Summary is Audible's blurb, plain text — it arrives as HTML.
	Summary   string
	Publisher string
	Released  time.Time
	// RuntimeSeconds from runtimeLengthMin, which is MINUTES at the source.
	RuntimeSeconds int
	// Language as an ISO code. Audnexus says "english"; NormalizeLanguage
	// already knows that alias.
	Language string
	ImageURL string
	// Record is the raw body, for provider_records.
	Record []byte
}

// AudioChapter is one chapter of a recording.
type AudioChapter struct {
	Title        string
	StartSeconds float64
	EndSeconds   float64
}

// AudioChapters is a recording's chapter list and what bounds it.
type AudioChapters struct {
	Chapters []AudioChapter
	// BrandIntroSeconds and BrandOutroSeconds are Audible's own bumpers. Kept
	// because a player that can skip them is the point of having them, and
	// because they explain why chapter one does not start at zero.
	BrandIntroSeconds float64
	BrandOutroSeconds float64
	// Accurate is Audnexus's own `isAccurate`: false means it derived the list
	// rather than being given it.
	Accurate       bool
	RuntimeSeconds int
	Record         []byte
}

type audnexusBook struct {
	ASIN     string `json:"asin"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Authors  []struct {
		ASIN string `json:"asin"`
		Name string `json:"name"`
	} `json:"authors"`
	Narrators []struct {
		Name string `json:"name"`
	} `json:"narrators"`
	SeriesPrimary struct {
		Name string `json:"name"`
	} `json:"seriesPrimary"`
	Summary          string `json:"summary"`
	Description      string `json:"description"`
	PublisherName    string `json:"publisherName"`
	ReleaseDate      string `json:"releaseDate"`
	RuntimeLengthMin int    `json:"runtimeLengthMin"`
	Language         string `json:"language"`
	Image            string `json:"image"`
}

type audnexusChapters struct {
	ASIN                 string `json:"asin"`
	BrandIntroDurationMs int    `json:"brandIntroDurationMs"`
	BrandOutroDurationMs int    `json:"brandOutroDurationMs"`
	IsAccurate           bool   `json:"isAccurate"`
	RuntimeLengthSec     int    `json:"runtimeLengthSec"`
	Chapters             []struct {
		LengthMs      int    `json:"lengthMs"`
		StartOffsetMs int    `json:"startOffsetMs"`
		Title         string `json:"title"`
	} `json:"chapters"`
}

// AudioBookFor asks Audnexus about one recording.
//
// (zero, false, nil) is a clean miss: asked, and it does not hold this ASIN —
// which for a 10-character ASIN arrives as a 404, and for a value that is not
// an ASIN at all as a 400 the client is told to read as a miss. See missOn.
func (c *Client) AudioBookFor(ctx context.Context, asin string) (AudioBook, bool, error) {
	asin = strings.TrimSpace(asin)
	if asin == "" {
		return AudioBook{}, false, nil
	}
	body, err := c.do(ctx, request{
		provider: AudioProvider, endpoint: "book", key: asin,
		missOn: []int{http.StatusBadRequest},
		build: func(ctx context.Context, p dbq.Provider) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet,
				strings.TrimRight(p.BaseUrl, "/")+"/books/"+asin, nil)
		},
		judge: func(body []byte) (bool, error) {
			var r audnexusBook
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			// A body with no asin is not an answer about a book. Audnexus
			// reports its own errors as a JSON object with an `error` key and
			// a non-2xx status, so this only guards against a shape change.
			return r.ASIN != "", nil
		},
	})
	if err != nil || body == nil {
		return AudioBook{}, false, err
	}
	var r audnexusBook
	if err := json.Unmarshal(body, &r); err != nil {
		return AudioBook{}, false, fmt.Errorf("decode audnexus book: %w", err)
	}

	out := AudioBook{
		ASIN: r.ASIN, Title: strings.TrimSpace(r.Title), Subtitle: strings.TrimSpace(r.Subtitle),
		Series:         strings.TrimSpace(r.SeriesPrimary.Name),
		Publisher:      strings.TrimSpace(r.PublisherName),
		RuntimeSeconds: r.RuntimeLengthMin * 60,
		Language:       grouping.NormalizeLanguage(r.Language),
		ImageURL:       strings.TrimSpace(r.Image),
		Record:         body,
	}
	// summary is the long blurb and description the short one; both are HTML.
	blurb := r.Summary
	if strings.TrimSpace(blurb) == "" {
		blurb = r.Description
	}
	out.Summary = grouping.PlainDescription(blurb)
	for _, n := range r.Narrators {
		if name := strings.TrimSpace(n.Name); name != "" {
			out.Narrators = append(out.Narrators, name)
		}
	}
	for _, a := range r.Authors {
		if name := strings.TrimSpace(a.Name); name != "" {
			out.Authors = append(out.Authors, name)
		}
	}
	// "2012-06-19T00:00:00.000Z". Unparseable leaves the zero time rather than
	// failing the book: a release date is the least of what this call is for.
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(r.ReleaseDate)); err == nil {
		out.Released = t
	}
	return out, true, nil
}

// AudioChaptersFor asks Audnexus for one recording's chapter list.
//
// Its own call and its own cache entry, because it is a different endpoint with
// a different answer: a book can be held with no chapter list, and a chapter
// list that fails must not cost the narrator that came back a moment earlier.
func (c *Client) AudioChaptersFor(ctx context.Context, asin string) (AudioChapters, bool, error) {
	asin = strings.TrimSpace(asin)
	if asin == "" {
		return AudioChapters{}, false, nil
	}
	body, err := c.do(ctx, request{
		provider: AudioProvider, endpoint: "chapters", key: asin,
		missOn: []int{http.StatusBadRequest},
		build: func(ctx context.Context, p dbq.Provider) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodGet,
				strings.TrimRight(p.BaseUrl, "/")+"/books/"+asin+"/chapters", nil)
		},
		judge: func(body []byte) (bool, error) {
			var r audnexusChapters
			if err := json.Unmarshal(body, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			// AN EMPTY LIST IS A MISS, not an answer. Storing zero chapters
			// would look identical to a book whose chapters we have, and the
			// pass below only ever fills an edition that has none — so an
			// empty answer cached as a hit would make that book permanently
			// chapterless.
			return len(r.Chapters) > 0, nil
		},
	})
	if err != nil || body == nil {
		return AudioChapters{}, false, err
	}
	var r audnexusChapters
	if err := json.Unmarshal(body, &r); err != nil {
		return AudioChapters{}, false, fmt.Errorf("decode audnexus chapters: %w", err)
	}

	out := AudioChapters{
		BrandIntroSeconds: float64(r.BrandIntroDurationMs) / 1000,
		BrandOutroSeconds: float64(r.BrandOutroDurationMs) / 1000,
		Accurate:          r.IsAccurate,
		RuntimeSeconds:    r.RuntimeLengthSec,
		Record:            body,
	}
	for _, ch := range r.Chapters {
		title := strings.TrimSpace(ch.Title)
		if title == "" {
			continue
		}
		// SECONDS FROM THE MILLISECOND FIELDS, not from startOffsetSec, which
		// Audnexus truncates: a real `1601` reports startOffsetSec 5104
		// for a startOffsetMs of 5104996, losing most of a second on every
		// chapter and compounding into a visible drift by the end of a
		// 12-hour book.
		start := float64(ch.StartOffsetMs) / 1000
		out.Chapters = append(out.Chapters, AudioChapter{
			Title:        title,
			StartSeconds: start,
			EndSeconds:   start + float64(ch.LengthMs)/1000,
		})
	}
	if len(out.Chapters) == 0 {
		return AudioChapters{}, false, nil
	}
	return out, true, nil
}
