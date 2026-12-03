package api

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// A BOOK THROUGH THE ACL. Every handler that names an edition reads
// it through GetEditionForUser, the query scoped by library_access, and each
// wrote out the same refusal.
//
// No row means "no such book" or "not yours", and they are deliberately one
// answer: telling them apart tells an unauthorised caller which ids exist.

// bookFor reads the edition as the caller may see it, and answers the refusal
// itself: a 404 for a book they cannot see, a 500 for a failed read. `doing`
// names the read in the log line. False means the response is written.
func (s *service) bookFor(w http.ResponseWriter, r *http.Request, userID, id pgtype.UUID, doing string) (dbq.GetEditionForUserRow, bool) {
	row, err := s.q.GetEditionForUser(r.Context(), dbq.GetEditionForUserParams{UserID: userID, EditionID: id})
	return row, !s.queryFailed(w, r, err, "No such book.", doing)
}

// bookForManager is bookFor, refusing too unless the caller may manage the
// book's library — with the same 404, for the same reason. Seeing a book is
// not enough to change it.
func (s *service) bookForManager(w http.ResponseWriter, r *http.Request, userID, id pgtype.UUID, doing string) (dbq.GetEditionForUserRow, bool) {
	row, ok := s.bookFor(w, r, userID, id, doing)
	if !ok {
		return row, false
	}
	can, err := s.q.UserCanManageLibrary(r.Context(), dbq.UserCanManageLibraryParams{
		UserID: userID, LibraryID: row.Edition.LibraryID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, doing+": access", err)
		return row, false
	}
	if !can {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
		return row, false
	}
	return row, true
}

// managedBookFromPath reads the signed-in caller and the {editionID} in the
// path, and refuses as bookForManager does. False means the response is
// written.
func (s *service) managedBookFromPath(w http.ResponseWriter, r *http.Request, doing string) (dbq.User, pgtype.UUID, bool) {
	user, ok := signedIn(w, r)
	if !ok {
		return user, pgtype.UUID{}, false
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return user, id, false
	}
	_, ok = s.bookForManager(w, r, user.ID, id, doing)
	return user, id, ok
}
