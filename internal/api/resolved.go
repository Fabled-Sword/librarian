package api

import (
	"net/http"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// alertCard is one alert as a review card reads it.
//
// Shared by the open queue and the resolved history, so the two cannot describe
// the same row differently — a title in one and a uuid in the other would make
// the history read like a different set of alerts from the ones answered.
func alertCard(a dbq.MetadataAlert, bookTitle *string) reviewAlert {
	return reviewAlert{
		ID:         db.UUIDString(a.ID),
		LibraryID:  db.UUIDString(a.LibraryID),
		EntityKind: a.EntityKind,
		EntityID:   db.UUIDString(a.EntityID),
		FieldName:  a.FieldName,
		Kind:       a.Kind,
		Severity:   a.Severity,
		Detail:     rawJSON(a.Detail),
		RaisedAt:   stamp(a.RaisedAt),
		BookTitle:  pointer.Val(bookTitle),
	}
}

// resolvedAlert is an alert that has left the queue, and what became of it.
type resolvedAlert struct {
	reviewAlert
	// Resolution is the word the server filed: dismissed, withdrawn, accepted
	// or edited.
	Resolution string `json:"resolution"`
	ResolvedAt string `json:"resolved_at"`
	// ResolvedBy is the person's display name. Absent for a withdrawal, which
	// no person made: the scanner took its own claim back.
	ResolvedBy string `json:"resolved_by,omitempty"`
}

// handleResolvedAlerts is the history behind the alert queue.
//
// Without it, once an alert leaves the queue there is no way to see what
// happened to it, and an alert the scanner withdrew cannot be told from one
// somebody dismissed — two very different statements about a book.
//
// Scoped by the query exactly as the open queue is. Paged by page number like
// the catalogue, because the order is resolution time and a history does not
// change under a reader the way a feed would.
func (s *service) handleResolvedAlerts(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	page := pageParam(r, "page")

	rows, err := s.q.ListResolvedAlertsForManager(r.Context(), dbq.ListResolvedAlertsForManagerParams{
		UserID:     user.ID,
		PageOffset: int32(page * reviewPageSize),
		PageLimit:  reviewPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list resolved alerts", err)
		return
	}

	out := make([]resolvedAlert, 0, len(rows))
	for _, row := range rows {
		out = append(out, resolvedAlert{
			reviewAlert: alertCard(row.MetadataAlert, row.BookTitle),
			Resolution:  pointer.Val(row.MetadataAlert.Resolution),
			ResolvedAt:  stamp(row.MetadataAlert.ResolvedAt),
			ResolvedBy:  pointer.Val(row.ResolvedByName),
		})
	}

	next := nextPage(page, len(rows), reviewPageSize)
	httpx.WriteNumberedPage(w, out, next)
}
