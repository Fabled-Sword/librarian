package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// A BOOK'S HARDCOVER BOOK AND EDITION, on the book.
//
// The link the resolver worked out — or why there is none — so a person can
// see what reading sync will be sent against, and name the right Hardcover
// book when it is unmatched or ambiguous. Never guessed at on their behalf.

// hardcoverLinkJSON is one book's link as the book page shows it.
type hardcoverLinkJSON struct {
	// State is linked | unmatched | ambiguous, or unchecked before the first
	// look.
	State     string `json:"state"`
	BookID    int32  `json:"book_id,omitempty"`
	EditionID int32  `json:"edition_id,omitempty"`
	// How is asin | isbn | default | book | person.
	How    string `json:"how,omitempty"`
	Reason string `json:"reason,omitempty"`
	// URL is the book on hardcover.app: /id/ redirects to its current slug.
	URL string `json:"url,omitempty"`
}

func (s *service) hardcoverFor(ctx context.Context, edition pgtype.UUID) *hardcoverLinkJSON {
	row, err := s.q.GetHardcoverLink(ctx, edition)
	if errors.Is(err, pgx.ErrNoRows) {
		return &hardcoverLinkJSON{State: "unchecked"}
	}
	if err != nil {
		s.logger.Warn("api: read hardcover link", "err", err)
		return nil
	}
	out := &hardcoverLinkJSON{State: row.State, How: row.How, Reason: row.Reason}
	if row.BookID != nil {
		out.BookID = *row.BookID
		out.URL = fmt.Sprintf("https://hardcover.app/id/book/%d", *row.BookID)
	}
	if row.EditionHcID != nil {
		out.EditionID = *row.EditionHcID
	}
	return out
}

// hardcoverDefaults is what a pick asks for the edition that fits the book.
type hardcoverDefaults interface {
	HardcoverDefaultEdition(ctx context.Context, bookID int, format string) (int, error)
}

// handlePickHardcover is a person naming a book's Hardcover book.
func (s *service) handlePickHardcover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var body struct {
		BookID int `json:"book_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.BookID <= 0 {
		httpx.WriteFieldErrors(w, r, map[string]string{"book_id": "Choose a Hardcover book."})
		return
	}

	// The edition that fits this book's format, when Hardcover names one. A
	// pick that cannot be asked about still stands on the book alone.
	params := dbq.PickHardcoverBookParams{EditionID: editionID, UserID: user.ID}
	book := int32(body.BookID)
	params.BookID = &book
	if d, ok := s.finder.(hardcoverDefaults); ok {
		if row, err := s.q.GetEditionForUser(r.Context(), dbq.GetEditionForUserParams{
			UserID: user.ID, EditionID: editionID,
		}); err == nil {
			if ed, err := d.HardcoverDefaultEdition(r.Context(), body.BookID, row.Edition.Format); err == nil && ed > 0 {
				e := int32(ed)
				params.EditionHcID = &e
			}
		}
	}

	n, err := s.q.PickHardcoverBook(r.Context(), params)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: pick hardcover book", err)
		return
	}
	if n == 0 {
		// No such book and not yours to manage wear one answer, as a cover's.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s.hardcoverFor(r.Context(), editionID))
}

// handleClearHardcover forgets a book's link, so the resolver works it out
// afresh on its next run — the undo of a pick.
func (s *service) handleClearHardcover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	n, err := s.q.ClearHardcoverLink(r.Context(), dbq.ClearHardcoverLinkParams{EditionID: editionID, UserID: user.ID})
	if s.changedNothing(w, r, n, err, "No such book, or no link to forget.", "api: clear hardcover link") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// hardcoverCoverage is how much of the shelf can sync.
type hardcoverCoverage struct {
	Total       int64 `json:"total"`
	Linked      int64 `json:"linked"`
	WithEdition int64 `json:"with_edition"`
	Unmatched   int64 `json:"unmatched"`
	Ambiguous   int64 `json:"ambiguous"`
	Unchecked   int64 `json:"unchecked"`
	// Sync is how sending to readers' Hardcover is going: counts
	// across every reader, never whose reading. Absent when it cannot be read.
	Sync *hardcoverSyncHealth `json:"sync,omitempty"`
}

type hardcoverSyncHealth struct {
	Readers      int64 `json:"readers"`
	Relink       int64 `json:"relink"`
	Paused       int64 `json:"paused"`
	Pending      int64 `json:"pending"`
	SentWeek     int64 `json:"sent_week"`
	FailedWeek   int64 `json:"failed_week"`
	ProgressWeek int64 `json:"progress_week"`
	ProgressHeld int64 `json:"progress_held"`
}

func (s *service) handleHardcoverCoverage(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.CountHardcoverLinks(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: hardcover coverage", err)
		return
	}
	var out hardcoverCoverage
	for _, row := range rows {
		out.Total += row.N
		switch row.State {
		case "linked":
			out.Linked += row.N
			if row.HasEdition {
				out.WithEdition += row.N
			}
		case "unmatched":
			out.Unmatched += row.N
		case "ambiguous":
			out.Ambiguous += row.N
		default:
			out.Unchecked += row.N
		}
	}
	if h, err := s.q.HardcoverSyncHealth(r.Context()); err != nil {
		s.logger.Warn("api: hardcover sync health", "err", err)
	} else {
		out.Sync = &hardcoverSyncHealth{
			Readers: h.Readers, Relink: h.Relink, Paused: h.Paused, Pending: h.Pending,
			SentWeek: h.SentWeek, FailedWeek: h.FailedWeek,
			ProgressWeek: h.ProgressWeek, ProgressHeld: h.ProgressHeld,
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
