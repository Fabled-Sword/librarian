package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// UP NEXT: the place after the furthest one a reader has reached in each
// series they are reading through. Which series and which place is the
// query's (ListUpNextForUser); this handler shapes each into one of two cards:
// a book on the shelf, or one that is not here, which is either a book of the
// series in another medium or library, or a gap in the series.

// upNextLimit bounds the strip. One card per series, and a reader rarely has
// more series running than this; past it the oldest-read fall off the end.
const upNextLimit = 20

type upNextItem struct {
	Series   personLink `json:"series"`
	Position string     `json:"position,omitempty"`
	// WorkID is the book's work; empty for a gap, which is no book here.
	WorkID string `json:"work_id"`
	Title  string `json:"title"`
	// LastReadAt is when the reader last read in this series: the order.
	LastReadAt time.Time `json:"last_read_at"`
	// Book is the copy on the shelf in this library, absent when there is
	// none — which is the card saying the next book is not here.
	Book *book `json:"book,omitempty"`
	// CoverURL is the cover of a place with no copy to take one from: the
	// book's by its work, or the gap's from its record. Absent when there is
	// none.
	CoverURL string `json:"cover_url,omitempty"`
}

func (s *service) handleUpNext(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	// A library is required, because it says the MEDIUM: a series listened to
	// is up next on the audiobook shelf, and a series read on the ebook one.
	libID, ok := db.ParseUUID(r.URL.Query().Get("library_id"))
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such library.")
		return
	}
	lib, err := s.q.GetVisibleLibrary(r.Context(), dbq.GetVisibleLibraryParams{LibraryID: libID, UserID: user.ID})
	if s.queryFailed(w, r, err, "No such library.", "api: up next library") {
		return
	}
	medium := lib.Library.Format

	rows, err := s.q.ListUpNextForUser(r.Context(), dbq.ListUpNextForUserParams{
		UserID:    user.ID,
		Medium:    medium,
		LibraryID: libID,
		PageLimit: upNextLimit,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list up next", err)
		return
	}

	out := make([]upNextItem, 0, len(rows))
	held := []book{}
	heldAt := []int{}
	for _, row := range rows {
		it := upNextItem{
			Series:     personLink{ID: db.UUIDString(row.SeriesID), Name: row.SeriesName},
			Position:   row.Position,
			WorkID:     db.UUIDString(row.WorkID),
			Title:      row.Title,
			LastReadAt: row.LastReadAt.Time,
		}
		switch {
		case row.WorkID.Valid && row.HasCover:
			it.CoverURL = "/api/works/" + it.WorkID + "/cover"
		case !row.WorkID.Valid:
			it.CoverURL = assetURL(row.GapCoverAssetID)
		}
		i := len(out)
		out = append(out, it)

		if row.HeldEditionID.Valid {
			ed, err := s.q.GetEditionForUser(r.Context(), dbq.GetEditionForUserParams{
				UserID: user.ID, EditionID: row.HeldEditionID,
			})
			if err == nil {
				held = append(held, bookFrom(ed.Edition, ed.DisplayTitle))
				heldAt = append(heldAt, i)
				continue
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				s.logger.Warn("api: up next edition", "err", err)
			}
		}
	}

	s.fillCards(r.Context(), user.ID, held)
	for k, b := range held {
		b := b
		out[heldAt[k]].Book = &b
	}
	httpx.WritePage(w, out, "")
}
