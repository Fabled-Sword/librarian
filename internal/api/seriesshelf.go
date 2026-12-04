package api

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// The Series shelf: one card per series with a book in the library,
// its books stacked, newest arrival first.
//
// "Most recent update" is the newest book of the series to ARRIVE — an
// edition's created_at, the clock New arrivals reads — not reading activity,
// which drives Up next.

// seriesShelfPage is how many series one page carries, and seriesStackDepth
// how many of a series' books are stacked on its card. A card shows the
// stack and says the count; a 40-book series is not forty covers.
const (
	seriesShelfPage  = 12
	seriesStackDepth = 6
)

// seriesCard is one series on the shelf.
type seriesCard struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Author is the person most of its books are by. Absent when nobody is
	// credited.
	Author *personLink `json:"author,omitempty"`
	// Books is how many of the series' books are in the library on screen;
	// Stack is the first few of them in series order.
	Books    int       `json:"books"`
	LatestAt time.Time `json:"latest_at"`
	Stack    []book    `json:"stack"`
	// Next is the first book in series order the reader has not finished —
	// where the card starts them reading. It is also in Stack when
	// the stack reaches it, and only here when it lies past the stack's cut.
	// Absent when every book on the shelf is finished.
	Next *book `json:"next,omitempty"`
}

type personLink struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// seriesStates are where a reader stands with a series, as ?state= names
// them: none of its books here begun, one begun and not all finished, every
// one finished. "" is every series.
var seriesStates = []string{"", "unstarted", "reading", "finished"}

// seriesSorts are the series shelf's orders: "name" A to Z, and newest
// arrival first, which "" (Home's shelf) and "added" both ask for.
var seriesSorts = []string{"", "name", "added"}

// handleSeriesShelf answers a page of series, newest arrival first or by
// name, each with its stacked books. Its own endpoint rather than a grouping of the
// shelf: the shelf is paged by BOOK and a series straddles pages, and the
// order here is the series' newest arrival, which no book's sort carries.
func (s *service) handleSeriesShelf(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	libID, ok := libraryFilter(w, r)
	if !ok {
		return
	}
	page, ok := pageNumber(w, r)
	if !ok {
		return
	}
	state, ok := oneOf(w, r, "state", seriesStates, "That is not a reading state.")
	if !ok {
		return
	}
	sort, ok := oneOf(w, r, "sort", seriesSorts, "That is not a way to sort the series.")
	if !ok {
		return
	}

	rows, err := s.q.ListSeriesShelfForUser(r.Context(), dbq.ListSeriesShelfForUserParams{
		UserID:       user.ID,
		LibraryID:    libID,
		ReadingState: state,
		Sort:         sort,
		PageLimit:    seriesShelfPage,
		PageOffset:   int32(page * seriesShelfPage),
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list series shelf", err)
		return
	}

	cards := make([]seriesCard, 0, len(rows))
	at := map[string]int{}
	ids := make([]pgtype.UUID, 0, len(rows))
	for _, row := range rows {
		c := seriesCard{
			ID:    db.UUIDString(row.SeriesID),
			Name:  row.Name,
			Books: int(row.Books),
			Stack: []book{},
		}
		if row.LatestAt.Valid {
			c.LatestAt = row.LatestAt.Time
		}
		if row.PersonID.Valid && row.AuthorName != "" {
			c.Author = &personLink{ID: db.UUIDString(row.PersonID), Name: row.AuthorName}
		}
		at[c.ID] = len(cards)
		cards = append(cards, c)
		ids = append(ids, row.SeriesID)
	}

	if len(ids) > 0 {
		stacked, err := s.q.ListSeriesShelfBooks(r.Context(), dbq.ListSeriesShelfBooksParams{
			UserID:    user.ID,
			SeriesIds: ids,
			LibraryID: libID,
			PerSeries: seriesStackDepth,
		})
		if err != nil {
			httpx.WriteInternal(w, r, s.logger, "api: stack series shelf", err)
			return
		}
		// Every stacked book through fillCards ONCE, then dealt back to its
		// card: the covers and authors are a query per batch, not per series.
		all := make([]book, 0, len(stacked))
		owner := make([]string, 0, len(stacked))
		for _, row := range stacked {
			b := bookFrom(row.Edition, row.DisplayTitle)
			b.Finished = row.Finished
			if row.IsNext {
				b.ProgressPct = db.Float(row.ProgressPct)
			}
			all = append(all, b)
			owner = append(owner, db.UUIDString(row.SeriesID))
		}
		s.fillCards(r.Context(), user.ID, all)
		for i, b := range all {
			j, ok := at[owner[i]]
			if !ok {
				continue
			}
			if stacked[i].IsNext {
				next := b
				cards[j].Next = &next
			}
			// The query returns the next book past the cut too; it goes on
			// the card as Next only, so the stack stays the first few.
			if len(cards[j].Stack) < seriesStackDepth {
				cards[j].Stack = append(cards[j].Stack, b)
			}
		}
	}

	next := nextPage(page, len(rows), seriesShelfPage)
	httpx.WriteNumberedPage(w, cards, next)
}
