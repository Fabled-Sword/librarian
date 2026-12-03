package api

import (
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/people"
)

// mergePersonRequest names the row to retire and what to call the survivor.
//
// The URL names the SURVIVOR and the body names the row that goes, which is the
// way round the page works: the operator is looking at an author when they
// notice the duplicate, and the author they are looking at is the one they mean
// to keep.
type mergePersonRequest struct {
	Retire string `json:"retire"`
	// Name is what the survivor is called afterwards. Optional; empty keeps the
	// name they already have.
	Name string `json:"name"`
}

// handleMergePeople collapses two people rows that are one human.
//
// ADMIN: this edits the shared record itself, irreversibly and for everyone.
// Credits move, one row disappears, and every book by that author changes the
// folder it will be filed into.
//
// NOT AUTOMATIC, and the package doc says why at length: no comparison of names
// can find the pair this exists for, and the pairs a name comparison DOES find
// are usually different people. A person decides; this performs it.
// (The enrichment run joins a pen name only on the provider's own statement,
// and each of those can be undone by handleUndoJoin.)
func (s *service) handleMergePeople(w http.ResponseWriter, r *http.Request) {
	keep, ok := pathUUID(w, r, "personID", "No such author.")
	if !ok {
		return
	}
	var req mergePersonRequest
	if !decode(w, r, &req) {
		return
	}
	retire, ok := db.ParseUUID(req.Retire)
	if !ok {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"Name the author to merge in.")
		return
	}

	var done people.Result
	err := db.InTx(r.Context(), s.pool, func(q *dbq.Queries) error {
		var err error
		done, err = people.Merge(r.Context(), q, people.Plan{
			Retire: retire,
			Keep:   keep,
			Name:   req.Name,
		})
		return err
	})
	switch {
	case errors.Is(err, people.ErrSamePerson):
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"That is the same author.")
		return
	case errors.Is(err, people.ErrUnnameable):
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"That name has nothing to sort by.")
		return
	case errors.Is(err, people.ErrNoPerson):
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"Name the author to merge in.")
		return
	case errors.Is(err, pgx.ErrNoRows):
		// A well-formed uuid naming nobody. Merge reads both rows before it
		// touches anything, so this is the caller's mistake and not a half-done
		// merge — and it is 404 rather than 500 because "no such author" is
		// exactly what happened.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such author.")
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: merge people", err)
		return
	}
	// The aliases are the useful half of the answer: they are what stops the
	// retired spelling rebuilding the duplicate, so the page can show that the
	// merge will hold.
	aliases, err := s.q.ListPersonAliases(r.Context(), keep)
	if err != nil {
		// The merge committed. Failing the response now would tell the operator
		// it did not.
		s.logger.Error("api: merged, but could not read back the aliases", "err", err)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"aliases":    []string{},
			"unrecorded": done.Unrecorded,
		})
		return
	}
	names := make([]string, 0, len(aliases))
	for _, a := range aliases {
		names = append(names, a.Name)
	}
	// `unrecorded` is the half a caller must not have to infer: a spelling a
	// third author already claims did not become an alias, so this merge will
	// not stop a lookup using it. Empty on every ordinary merge.
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"aliases":    names,
		"unrecorded": done.Unrecorded,
	})
}

// renamePersonRequest is how an author's name should be written.
type renamePersonRequest struct {
	Name string `json:"name"`
}

// handleRenamePerson corrects how an author's name is written — "Aaron De
// Orive" to "Guy de Maupassant" — and locks it, so a provider's spelling
// never writes over it again.
//
// ADMIN, for the reason merge is: it edits the shared record, for everyone,
// and changes the folder every book by that author is filed into.
func (s *service) handleRenamePerson(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "personID", "No such author.")
	if !ok {
		return
	}
	var req renamePersonRequest
	if !decode(w, r, &req) {
		return
	}
	user, ok := signedIn(w, r)
	if !ok {
		return
	}

	var done people.Result
	err := db.InTx(r.Context(), s.pool, func(q *dbq.Queries) error {
		var err error
		done, err = people.Rename(r.Context(), q, id, req.Name, user.ID)
		return err
	})
	switch {
	case errors.Is(err, people.ErrUnnameable):
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"That name has nothing to sort by.")
		return
	case errors.Is(err, people.ErrNameTaken):
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"Another author already has that name. If they are the same person, merge them instead.")
		return
	case errors.Is(err, pgx.ErrNoRows):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such author.")
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: rename person", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"name":       done.Name,
		"unrecorded": done.Unrecorded,
	})
}

// handleUndoJoin takes apart a pen name the enrichment run joined to this
// author by itself: the name is an author of its own again, with the
// books, provider records and aliases it brought, and the run never joins the
// two again.
//
// ADMIN, as merge is: it edits the shared record, for everyone, and changes the
// folder those books are filed into.
func (s *service) handleUndoJoin(w http.ResponseWriter, r *http.Request) {
	keep, ok := pathUUID(w, r, "personID", "No such author.")
	if !ok {
		return
	}
	fold, ok := pathUUID(w, r, "joinID", "That name was not joined to this author, or has been taken apart already.")
	if !ok {
		return
	}

	var restored pgtype.UUID
	err := db.InTx(r.Context(), s.pool, func(q *dbq.Queries) error {
		var err error
		restored, err = people.Unfold(r.Context(), q, keep, fold)
		return err
	})
	switch {
	case errors.Is(err, people.ErrNoFold):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound,
			"That name was not joined to this author, or has been taken apart already.")
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: undo join", err)
		return
	}
	s.logger.Info("api: a joined pen name was taken apart",
		"author", db.UUIDString(keep), "restored", db.UUIDString(restored))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"restored": db.UUIDString(restored)})
}
