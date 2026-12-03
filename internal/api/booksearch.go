package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Searching: the shelf by edition, for the navbar, and Hardcover's books, for
// linking a book on the shelf to its record by hand. Two endpoints, because
// they answer at different speeds and fail for different reasons: the shelf
// is a local query, Hardcover a paced call across the network.

// BookFinder asks the metadata provider for books. enrich.Service satisfies
// it.
type BookFinder interface {
	SearchBooks(ctx context.Context, q string, n int) ([]providers.BookHit, error)
}

// searchWords is a query as the catalogue search matches it: lowercased
// words, punctuation dropped, at most six. Fewer than two letters in total is
// no query — a typeahead fires on the first keystroke.
func searchWords(q string) []string {
	fields := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	})
	out := make([]string, 0, len(fields))
	letters := 0
	for _, f := range fields {
		if f = strings.Trim(f, "'"); f != "" {
			out = append(out, f)
			letters += len([]rune(f))
		}
		if len(out) == 6 {
			break
		}
	}
	if letters < 2 {
		return nil
	}
	return out
}

// shelfHit is one edition on this reader's shelf, as the navbar lists it.
type shelfHit struct {
	EditionID string   `json:"edition_id"`
	WorkID    string   `json:"work_id"`
	Format    string   `json:"format"`
	Title     string   `json:"title"`
	Authors   []string `json:"authors"`
	Narrators []string `json:"narrators"`
}

// handleShelfSearch is the navbar's search: editions this reader can open,
// found by the work's title or authors, the edition's own title, or its
// narrator. The last two are what a search of works cannot see: a collection
// is found by its own name, and an audiobook by who reads it.
func (s *service) handleShelfSearch(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	out := struct {
		Items []shelfHit `json:"items"`
	}{Items: []shelfHit{}}
	words := searchWords(r.URL.Query().Get("q"))
	if len(words) == 0 {
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	rows, err := s.q.SearchShelfEditions(r.Context(), dbq.SearchShelfEditionsParams{
		UserID: user.ID, Words: words, PageLimit: 8,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: shelf search", err)
		return
	}
	for _, row := range rows {
		out.Items = append(out.Items, shelfHit{
			EditionID: db.UUIDString(row.EditionID), WorkID: db.UUIDString(row.WorkID),
			Format: row.Format, Title: row.Title, Authors: row.Authors, Narrators: row.Narrators,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// providerHit is one Hardcover book as the link picker lists it.
type providerHit struct {
	Provider       string   `json:"provider"`
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Subtitle       string   `json:"subtitle"`
	Year           int      `json:"year"`
	Authors        []string `json:"authors"`
	Series         string   `json:"series"`
	SeriesPosition string   `json:"series_position"`
	Readers        int      `json:"readers"`
	HasAudio       bool     `json:"has_audio"`
	HasEbook       bool     `json:"has_ebook"`
	Compilation    bool     `json:"compilation"`
}

// providerSearchTimeout bounds the Hardcover search. A picker that waits
// longer than this is one nobody is still looking at.
const providerSearchTimeout = 8 * time.Second

// handleHardcoverSearch is Hardcover's books matching the words, for the
// picker that links a book on the shelf to its Hardcover record.
//
// UNAVAILABLE IS AN ANSWER, not an error: an instance with no provider, or one
// whose provider is down, says why the list is empty rather than failing.
func (s *service) handleHardcoverSearch(w http.ResponseWriter, r *http.Request) {
	out := struct {
		Books       []providerHit `json:"books"`
		Unavailable string        `json:"unavailable"`
	}{Books: []providerHit{}}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(searchWords(q)) == 0 {
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	const noProvider = "No metadata provider is set up, so Hardcover cannot be searched."
	if s.finder == nil {
		out.Unavailable = noProvider
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), providerSearchTimeout)
	defer cancel()

	books, err := s.finder.SearchBooks(ctx, q, 10)
	switch {
	case err == nil:
	case errors.Is(err, enrich.ErrNoBookSearch):
		out.Unavailable = noProvider
	default:
		out.Unavailable = "Hardcover could not be asked: " + httpx.FirstLine(err.Error())
	}
	for _, h := range books {
		p := providerHit{
			Provider: h.Provider, ID: h.ID, Title: h.Title, Subtitle: h.Subtitle, Year: h.Year,
			Authors: h.Authors, Series: h.Series, SeriesPosition: h.Position, Readers: h.Readers,
			HasAudio: h.HasAudio, HasEbook: h.HasEbook, Compilation: h.Compilation,
		}
		if p.Authors == nil {
			p.Authors = []string{}
		}
		out.Books = append(out.Books, p)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
