package api

import (
	"math"
	"net/http"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// BOOKMARKS IN THE EBOOK READER: a reader's own marks in a
// book, listed beside it in book order. Each is a place (a CFI, or a PDF
// page) with the section it is in and the words there, so the list says
// where each one is without opening it. And in the player: a second
// in the recording, named for its chapter.
//
// Every statement carries the sharing ACL itself: a book the reader
// cannot see takes no bookmark and lists none, and is "no such book" either
// way, so a bookmark cannot be used to probe for editions.

type bookmarkJSON struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// Label is the reader's name for it — by default the section it is in.
	Label   string `json:"label,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
	// Fraction is how far through the book (0..1), when the reader said.
	Fraction  *float64 `json:"fraction,omitempty"`
	CreatedAt string   `json:"created_at"`
}

func bookmarkFrom(b dbq.Bookmark) bookmarkJSON {
	return bookmarkJSON{
		ID:        db.UUIDString(b.ID),
		Kind:      b.PositionKind,
		Value:     b.PositionValue,
		Label:     pointer.Val(b.Label),
		Excerpt:   pointer.Val(b.Excerpt),
		Fraction:  b.Fraction,
		CreatedAt: stamp(b.CreatedAt),
	}
}

type addBookmarkRequest struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// Seconds is a LISTENER'S place, for kind "seconds": the player's
	// bookmarks sit in the same table as the reader's, which has allowed a
	// place in seconds since 0001. Required for that kind, so a value alone
	// cannot mark the start of the book by accident.
	Seconds  *float64 `json:"seconds"`
	Label    string   `json:"label"`
	Excerpt  string   `json:"excerpt"`
	Fraction *float64 `json:"fraction"`
}

// Room for a chapter's name and a sentence, not for a payload.
const (
	maxBookmarkLabel   = 300
	maxBookmarkExcerpt = 500
)

func (s *service) handleListBookmarks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())
	rows, err := s.q.ListMyBookmarks(r.Context(), dbq.ListMyBookmarksParams{UserID: user.ID, EditionID: id})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list bookmarks", err)
		return
	}
	out := make([]bookmarkJSON, 0, len(rows))
	for _, b := range rows {
		out = append(out, bookmarkFrom(b))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"bookmarks": out})
}

// handleAddBookmark marks a place. POST, yet a second press on a marked place
// answers with the same bookmark rather than a second one.
func (s *service) handleAddBookmark(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var req addBookmarkRequest
	if !decode(w, r, &req) {
		return
	}
	problems := map[string]string{}
	place := setPositionRequest{Kind: req.Kind, Value: req.Value}
	if req.Seconds != nil {
		place.Seconds = *req.Seconds
	}
	kind, value, problem := positionPlace(place)
	switch {
	case req.Kind != "cfi" && req.Kind != "page" && req.Kind != "seconds":
		problem = "A bookmark is at a second, a CFI or a page."
	case req.Kind == "seconds" && (req.Seconds == nil || *req.Seconds < 0 ||
		math.IsNaN(*req.Seconds) || math.IsInf(*req.Seconds, 0)):
		problem = "A bookmark in a recording says at which second, from 0."
	}
	if problem != "" {
		problems["value"] = problem
	}
	label, excerpt := strings.TrimSpace(req.Label), clipLine(req.Excerpt, maxBookmarkExcerpt)
	if len([]rune(label)) > maxBookmarkLabel {
		problems["label"] = "A bookmark's name is at most 300 characters."
	}
	if p := fractionProblem(req.Fraction); p != "" {
		problems["fraction"] = p
	}
	if len(problems) > 0 {
		httpx.WriteFieldErrors(w, r, problems)
		return
	}
	user, _ := auth.UserFrom(r.Context())
	row, err := s.q.AddMyBookmark(r.Context(), dbq.AddMyBookmarkParams{
		UserID:        user.ID,
		EditionID:     id,
		PositionKind:  kind,
		PositionValue: value,
		Label:         pointer.NonZero(label),
		Excerpt:       pointer.NonZero(excerpt),
		Fraction:      req.Fraction,
	})
	if s.queryFailed(w, r, err, "No such book.", "api: add bookmark") {
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, bookmarkFrom(row))
}

func (s *service) handleDeleteBookmark(w http.ResponseWriter, r *http.Request) {
	id, mark, ok := pathMark(w, r, "bookmarkID", "No such bookmark.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())
	n, err := s.q.DeleteMyBookmark(r.Context(), dbq.DeleteMyBookmarkParams{ID: mark, UserID: user.ID, EditionID: id})
	if s.changedNothing(w, r, n, err, "No such bookmark.", "api: delete bookmark") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
