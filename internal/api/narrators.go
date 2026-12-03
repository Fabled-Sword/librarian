package api

import (
	"net/http"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// Narrators as the shelf knows them: the people whose voice is on an
// audiobook this reader can open, and the books they read. The same shapes
// as an author's (shelfAuthor, authorBook), so the clients draw a narrator
// with the cards they draw an author with.

// shelfNarratorDetail is one narrator for the head of their page.
type shelfNarratorDetail struct {
	shelfAuthor
	// Books is how many books this reader can open a recording of in their
	// voice.
	Books int `json:"books"`
}

// handleShelfNarrators lists the narrators of the audiobooks this reader can
// open, alphabetically. q narrows by name, aliases included.
func (s *service) handleShelfNarrators(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	page := pageParam(r, "page")
	rows, err := s.q.ListShelfNarrators(r.Context(), dbq.ListShelfNarratorsParams{
		UserID:     user.ID,
		NameQuery:  strings.TrimSpace(r.URL.Query().Get("q")),
		PageOffset: int32(page * authorPageSize),
		PageLimit:  authorPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list narrators", err)
		return
	}
	out := make([]shelfAuthor, 0, len(rows))
	for _, row := range rows {
		out = append(out, personCard(row.PersonID, row.Name, row.SortName, row.ImageAssetID))
	}
	writeRowCountedPage(w, out, page, authorPageSize, func() int64 { return rows[0].Total })
}

// handleShelfNarrator is one narrator, with how many books this reader can
// open in their voice.
func (s *service) handleShelfNarrator(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	personID, ok := pathUUID(w, r, "personID", "No such narrator.")
	if !ok {
		return
	}
	row, err := s.q.GetShelfNarrator(r.Context(), dbq.GetShelfNarratorParams{UserID: user.ID, PersonID: personID})
	if s.queryFailed(w, r, err, "No such narrator.", "api: narrator") {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, shelfNarratorDetail{
		shelfAuthor: personCard(row.PersonID, row.Name, row.SortName, row.ImageAssetID),
		Books:       int(row.Books),
	})
}

// handleShelfNarratorBooks is the books one narrator read that this reader
// can open, in series then release order, each opening the recording in
// their voice. One page: bounded by one narrator's recordings.
func (s *service) handleShelfNarratorBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	personID, ok := pathUUID(w, r, "personID", "No such narrator.")
	if !ok {
		return
	}
	// Asked first, so an id naming nobody is a 404 rather than an empty list.
	_, err := s.q.GetShelfNarrator(r.Context(), dbq.GetShelfNarratorParams{UserID: user.ID, PersonID: personID})
	if s.queryFailed(w, r, err, "No such narrator.", "api: narrator") {
		return
	}
	rows, err := s.q.ListShelfBooksByNarrator(r.Context(), dbq.ListShelfBooksByNarratorParams{
		UserID: user.ID, PersonID: personID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: narrator books", err)
		return
	}
	same := make([]dbq.ListShelfBooksByAuthorRow, len(rows))
	for i, row := range rows {
		same[i] = dbq.ListShelfBooksByAuthorRow(row)
	}
	httpx.WritePage(w, authorBooks(same), "")
}
