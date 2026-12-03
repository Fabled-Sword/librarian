package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/editions"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// DELETE THIS EDITION.
//
// Two copies of one book are two editions; this is how a person keeps the
// better one. Admin only — it removes files from the library's disk — and
// confirmed twice on the page.
//
// How it deletes is internal/editions, shared with the pass that removes the
// later copy of a book held twice in one format:
//
// THE DISK FIRST, THE CATALOGUE AFTER, and nothing on disk inside a
// transaction, as DropRedundant is built. Every path is checked before any is
// touched: one outside a library folder refuses the whole delete. Then the
// files go; if one will not, the catalogue is left exactly as it was and the
// answer says what went and what did not — a book whose rows vanished while a
// file stayed would come back on the next scan as a stranger. Only when every
// file is gone do the rows go, in one transaction.
//
// A FILE ANOTHER BOOK HOLDS STAYS. Its bytes are that book's too.
//
// A READER'S PLACE STAYS TOO: set aside before the edition is deleted,
// and put back on the next copy of the book of the same format — which, when
// the other edition is already on the shelf, is the next enrichment run.

type deleteEditionResponse struct {
	Removed int   `json:"removed"`
	Bytes   int64 `json:"bytes"`
	// Kept is the files left on disk because another book holds them.
	Kept     int    `json:"kept"`
	SetAside bool   `json:"set_aside"`
	Said     string `json:"said"`
}

func (s *service) handleDeleteEdition(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, ok := s.bookFor(w, r, user.ID, editionID, "api: load book to delete"); !ok {
		return
	}

	got, err := editions.Delete(ctx, s.pool, s.logger, editionID)
	switch {
	case errors.Is(err, editions.ErrOutsideLibrary):
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"Nothing was deleted: "+strings.TrimSuffix(err.Error(), ": "+editions.ErrOutsideLibrary.Error())+
				" is not inside any library folder, and a file there is not this app's to remove.")
		return
	case errors.Is(err, editions.ErrNotRemoved):
		s.logger.Error("api: could not remove a file of an edition being deleted",
			"edition", db.UUIDString(editionID), "err", err)
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict, fmt.Sprintf(
			"%v. The book is still in the library, so nothing is lost track of; press again once that file can be removed.",
			strings.TrimSuffix(err.Error(), ": "+editions.ErrNotRemoved.Error())))
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: delete an edition", err)
		return
	}
	res := deleteEditionResponse{Removed: got.Removed, Bytes: got.Bytes, Kept: got.Kept, SetAside: got.SetAside}
	res.Said = deleteEditionSentence(res)
	s.logger.Info("api: deleted an edition", "edition", db.UUIDString(editionID),
		"files", res.Removed, "bytes", res.Bytes, "kept", res.Kept, "set_aside", res.SetAside)
	httpx.WriteJSON(w, http.StatusOK, res)
}

func deleteEditionSentence(r deleteEditionResponse) string {
	files := "1 file"
	if r.Removed != 1 {
		files = fmt.Sprintf("%d files", r.Removed)
	}
	said := fmt.Sprintf("Deleted this edition and %s (%s).", files, humanBytes(r.Bytes))
	if r.Kept > 0 {
		said += fmt.Sprintf(" %d file(s) another book also holds were left on disk.", r.Kept)
	}
	if r.SetAside {
		said += " Each reader's place, bookmarks and highlights were kept, and go on the next copy of this book."
	}
	return said
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f kB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d bytes", n)
}
