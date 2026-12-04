package api

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// A series' own page: every place in it in reading order, the copies on the
// shelf at each, where the reader is, and the other series its books are
// also filed in.

// seriesView is GET /series/{id}.
type seriesView struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Author *personLink `json:"author,omitempty"`
	// Books is how many places in the series the reader has a copy of, and
	// Gaps how many places the series has that they hold no book at.
	Books   int            `json:"books"`
	Gaps    int            `json:"gaps"`
	Volumes []seriesVolume `json:"volumes"`
	// Next is the first place in reading order with no copy finished, which
	// is where the reader carries on. Absent when every place is finished.
	Next *seriesVolume `json:"next,omitempty"`
	// AlsoIn is the other series these books are filed in: a world and its
	// sub-series share their books.
	AlsoIn []seriesPlace `json:"also_in"`
}

// seriesVolume is one place in the series: its position as the source wrote
// it ("0.5", "1-2", or "" when the series gives none), the book at it, and
// each copy of that book the reader can open.
//
// An Absent place is a gap: a book the series has that is not in the
// reader's library, named by Hardcover, with its cover when one is held. It
// has no work and no copies, and nothing on it can be pressed.
type seriesVolume struct {
	Position string       `json:"position,omitempty"`
	WorkID   string       `json:"work_id,omitempty"`
	Title    string       `json:"title"`
	Copies   []seriesCopy `json:"copies"`
	Finished bool         `json:"finished,omitempty"`
	Absent   bool         `json:"absent,omitempty"`
	CoverURL string       `json:"cover_url,omitempty"`
	// at is the position as a number, for setting gaps among the books;
	// numbered is false for a place the series gives no number.
	at       float64
	numbered bool
}

// seriesCopy is a copy on the shelf at one place. HoldsWorks above one is an
// omnibus: the same copy stands at each place its books hold. State is
// edition_reading_state's: unread, in_progress, finished or gave_up.
type seriesCopy struct {
	book
	HoldsWorks int    `json:"holds_works,omitempty"`
	State      string `json:"state"`
}

// handleGetSeries answers one series for its page. A series this reader has
// no copy of is "No such series.", whether it exists or not: its name alone
// says something about a library they cannot see.
func (s *service) handleGetSeries(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "seriesID", "No such series.")
	if !ok {
		return
	}
	head, err := s.q.GetSeriesForUser(r.Context(), dbq.GetSeriesForUserParams{UserID: user.ID, SeriesID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such series.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: get series", err)
		return
	}
	rows, err := s.q.ListSeriesVolumes(r.Context(), dbq.ListSeriesVolumesParams{UserID: user.ID, SeriesID: id})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list series volumes", err)
		return
	}
	if len(rows) == 0 {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such series.")
		return
	}

	page := seriesView{ID: db.UUIDString(head.ID), Name: head.Name, Volumes: []seriesVolume{}, AlsoIn: []seriesPlace{}}
	if head.PersonID.Valid && head.AuthorName != "" {
		page.Author = &personLink{ID: db.UUIDString(head.PersonID), Name: head.AuthorName}
	}

	// Rows come in reading order, a place's copies together, so a place is
	// a run of rows sharing its work and position.
	var copies []book
	var owner []int
	works := []pgtype.UUID{}
	for _, row := range rows {
		work := db.UUIDString(row.WorkID)
		last := len(page.Volumes) - 1
		if last < 0 || page.Volumes[last].WorkID != work || page.Volumes[last].Position != row.Position {
			page.Volumes = append(page.Volumes, seriesVolume{
				Position: row.Position, WorkID: work, Title: row.WorkTitle,
				at: row.PositionSort, numbered: row.Numbered,
			})
			works = append(works, row.WorkID)
			last++
		}
		b := bookFrom(row.Edition, row.DisplayTitle)
		b.Finished = row.ReadingState == "finished"
		b.ProgressPct = db.Float(row.ProgressPct)
		copies = append(copies, b)
		owner = append(owner, last)
		v := &page.Volumes[last]
		v.Copies = append(v.Copies, seriesCopy{HoldsWorks: int(row.HoldsWorks), State: row.ReadingState})
		if row.ReadingState == "finished" {
			v.Finished = true
		}
	}
	// Bylines and covers for every copy in one pass, then dealt back.
	s.fillCards(r.Context(), user.ID, copies)
	seen := make(map[int]int, len(page.Volumes))
	for i, b := range copies {
		v := owner[i]
		page.Volumes[v].Copies[seen[v]].book = b
		seen[v]++
	}

	held := map[string]bool{}
	for i := range page.Volumes {
		held[page.Volumes[i].WorkID] = true
		if page.Next == nil && !page.Volumes[i].Finished {
			next := page.Volumes[i]
			page.Next = &next
		}
	}
	page.Books = len(held)

	slots, err := s.q.ListSeriesSlots(r.Context(), id)
	if err != nil {
		// The books are the page; the gaps between them are not worth
		// failing it over.
		s.logger.Warn("api: series slots", "series", page.ID, "err", err)
	}
	page.Volumes, page.Gaps = withGaps(page.Volumes, slots)

	others, err := s.q.ListOtherSeriesOfWorks(r.Context(), dbq.ListOtherSeriesOfWorksParams{WorkIds: works, SeriesID: id})
	if err != nil {
		// The page is whole without them; a missing "also part of" is not
		// worth failing the series over.
		s.logger.Warn("api: other series of works", "series", page.ID, "err", err)
	}
	for _, o := range others {
		page.AlsoIn = append(page.AlsoIn, seriesPlace{ID: db.UUIDString(o.ID), Name: o.Name})
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// withGaps sets the series' slots among its books in reading order, leaving
// out any slot at a place the reader already holds a book at: a book that
// arrives fills its slot. Books the series gives no number stay last.
func withGaps(volumes []seriesVolume, slots []dbq.ListSeriesSlotsRow) ([]seriesVolume, int) {
	held := map[float64]bool{}
	for _, v := range volumes {
		if v.numbered {
			held[v.at] = true
		}
	}
	out := make([]seriesVolume, 0, len(volumes)+len(slots))
	gaps := 0
	i := 0
	for _, sl := range slots {
		if held[sl.PositionSort] {
			continue
		}
		for i < len(volumes) && volumes[i].numbered && volumes[i].at < sl.PositionSort {
			out = append(out, volumes[i])
			i++
		}
		out = append(out, seriesVolume{
			Position: sl.Position, Title: sl.Title, Copies: []seriesCopy{},
			Absent: true, CoverURL: assetURL(sl.CoverAssetID), at: sl.PositionSort, numbered: true,
		})
		gaps++
	}
	return append(out, volumes[i:]...), gaps
}
