package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// "This is wrong" — the one mark a person can make without knowing the answer.
//
// Every other correction surface in this application asks the operator to
// SUPPLY something: a corrected title, a chosen cover, an answer to a review
// card. That is the right shape when they know, and no shape at all when they
// are looking at a book whose data is visibly junk and they have no idea what
// it should say. Until this, the honest response to that book was to do
// nothing.

// flagEntity is what a flag can be raised on.
//
// Only editions today, because the book page is the one surface that has a
// flag button. The column takes the same four kinds as metadata_alerts and the
// queries are written against all of them, so a person or series flag is a UI
// change rather than a schema one when somebody wants it.
const flagEntity = "edition"

// dataFlag is one open flag as the client reads it.
type dataFlag struct {
	ID         string `json:"id"`
	LibraryID  string `json:"library_id"`
	EntityKind string `json:"entity_kind"`
	EntityID   string `json:"entity_id"`
	// FieldName is which field is wrong, or "" for the whole record.
	FieldName string `json:"field_name,omitempty"`
	Note      string `json:"note,omitempty"`
	RaisedBy  string `json:"raised_by,omitempty"`
	RaisedAt  string `json:"raised_at"`
	// BookTitle names what the flag is about, for the queue. Empty on a book
	// with no work linked — which is exactly the kind of record that gets
	// flagged, so its absence is information rather than a gap.
	BookTitle string `json:"book_title,omitempty"`
}

type raiseFlagRequest struct {
	// FieldName is optional: empty means "something about this record".
	FieldName string `json:"field_name"`
	// Note is optional. REQUIRING an explanation is how a report button goes
	// unused, and a flag with no note still carries the only fact that matters
	// — a person looked at this and said it was wrong.
	Note string `json:"note"`
}

// flagNoteMax bounds the note at a paragraph.
//
// Not a validation of content, only of size: this is free text a person types
// about their own library, and the only thing worth refusing is a payload big
// enough to be a mistake or an attack.
const flagNoteMax = 2000

func flagFrom(f dbq.DataFlag) dataFlag {
	return dataFlag{
		ID:         db.UUIDString(f.ID),
		LibraryID:  db.UUIDString(f.LibraryID),
		EntityKind: f.EntityKind,
		EntityID:   db.UUIDString(f.EntityID),
		FieldName:  f.FieldName,
		Note:       f.Note,
		RaisedAt:   stamp(f.RaisedAt),
	}
}

// handleFlagBook records that a person believes this book's data is wrong.
func (s *service) handleFlagBook(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var body raiseFlagRequest
	if !decode(w, r, &body) {
		return
	}
	body.Note = strings.TrimSpace(body.Note)
	body.FieldName = strings.TrimSpace(body.FieldName)
	if len(body.Note) > flagNoteMax {
		httpx.WriteFieldErrors(w, r, map[string]string{
			"note": "Keep this under 2000 characters.",
		})
		return
	}

	row, ok := s.bookForManager(w, r, user.ID, id, "api: flag: load book")
	if !ok {
		return
	}

	// Raise-once: a second press on a book already flagged edits the note
	// rather than filing a second flag, which is what the partial unique index
	// on the open rows enforces underneath.
	f, err := s.q.RaiseDataFlag(r.Context(), dbq.RaiseDataFlagParams{
		LibraryID:      row.Edition.LibraryID,
		EntityKind:     flagEntity,
		EntityID:       id,
		FieldName:      body.FieldName,
		Note:           body.Note,
		RaisedByUserID: user.ID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: raise flag", err)
		return
	}
	out := flagFrom(f)
	out.RaisedBy = user.Username
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleUnflagBook takes the mark off.
//
// NO BODY and no resolution vocabulary: a flag says one thing, so taking it
// down says one thing, as with alertDismissed next door.
func (s *service) handleUnflagBook(w http.ResponseWriter, r *http.Request) {
	user, id, ok := s.managedBookFromPath(w, r, "api: flag: load book")
	if !ok {
		return
	}

	f, err := s.q.ClearDataFlag(r.Context(), dbq.ClearDataFlagParams{
		EntityKind:      flagEntity,
		EntityID:        id,
		FieldName:       r.URL.Query().Get("field"),
		ClearedByUserID: user.ID,
	})
	// No row means somebody already cleared it, or it was never raised. A 409
	// rather than a 404, because the BOOK exists and the caller can see it —
	// the same distinction handleDismissAlert draws.
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict, "That flag has already been cleared.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: clear flag", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, flagFrom(f))
}
