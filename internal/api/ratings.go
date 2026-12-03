package api

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// A READER'S RATING: half stars on the book — the work, so the
// audiobook and the EPUB of it share one — set on the book page and sent to
// their Hardcover when they send their reading there (internal/hcsync).

// ratingJSON is the reader's rating of a book, as the book page shows it.
type ratingJSON struct {
	// Rating is in half stars, 0.5 to 5; 0 is none.
	Rating float64 `json:"rating"`
	// Review is theirs in a few words, '' for none; Spoilers says it gives
	// the book away, as Hardcover marks one.
	Review   string `json:"review,omitempty"`
	Spoilers bool   `json:"spoilers,omitempty"`
	// OnHardcover is the rating their own Hardcover holds, when they read
	// their shelves back. A difference is said, not settled.
	OnHardcover float64 `json:"on_hardcover,omitempty"`
	// Hardcover is what became of sending it: pending or sent, else empty.
	Hardcover string `json:"hardcover,omitempty"`
	// Result is why it did not go, or why it is waiting.
	Result string `json:"result,omitempty"`
}

// myRating is the reader's rating of a work. Nil on a failed read: the page
// still shows the book.
func (s *service) myRating(ctx context.Context, user, work pgtype.UUID) *ratingJSON {
	row, err := s.q.GetMyWorkRating(ctx, dbq.GetMyWorkRatingParams{UserID: user, WorkID: work})
	if err != nil {
		s.logger.Warn("api: read a rating", "error", err)
		return nil
	}
	out := &ratingJSON{Rating: row.Rating, Review: row.Review, Spoilers: row.ReviewSpoilers,
		OnHardcover: row.HcRating, Result: row.HcResult}
	switch {
	case row.HcPending:
		out.Hardcover = "pending"
	case row.HcSent:
		out.Hardcover = "sent"
	}
	return out
}

// maxReview bounds a review: a few paragraphs, not a book of its own.
const maxReview = 20000

// handleSetMyRating rates or reviews the book; null takes a rating back and
// "" a review. A field left out is left as it is, so the stars and the review
// are saved apart. The ACL is the read's: a book they cannot see is "no such
// book".
func (s *service) handleSetMyRating(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var body struct {
		Rating   json.RawMessage `json:"rating"`
		Review   *string         `json:"review"`
		Spoilers *bool           `json:"spoilers"`
	}
	if !decode(w, r, &body) {
		return
	}
	var rating *float64
	if len(body.Rating) > 0 && string(body.Rating) != "null" {
		var v float64
		if err := json.Unmarshal(body.Rating, &v); err != nil || !halfStar(v) {
			httpx.WriteFieldErrors(w, r, map[string]string{"rating": "Rate from half a star to five, in half stars."})
			return
		}
		rating = &v
	}
	if body.Review != nil && len(*body.Review) > maxReview {
		httpx.WriteFieldErrors(w, r, map[string]string{"review": "Keep a review under 20,000 characters."})
		return
	}
	row, ok := s.bookFor(w, r, user.ID, id, "api: check book before rating")
	if !ok {
		return
	}
	// What is not named keeps what it was.
	now := s.myRating(r.Context(), user.ID, row.Work.ID)
	if now == nil {
		httpx.WriteInternal(w, r, s.logger, "api: read rating before setting it", errors.New("no rating read"))
		return
	}
	p := dbq.SetWorkRatingParams{
		UserID: user.ID, WorkID: row.Work.ID, EditionID: id, Rating: rating,
		Review: now.Review, ReviewSpoilers: now.Spoilers,
	}
	if len(body.Rating) == 0 && now.Rating > 0 {
		p.Rating = &now.Rating
	}
	if body.Review != nil {
		p.Review = strings.TrimSpace(*body.Review)
	}
	if body.Spoilers != nil {
		p.ReviewSpoilers = *body.Spoilers
	}
	if p.Review == "" {
		p.ReviewSpoilers = false
	}
	if err := s.q.SetWorkRating(r.Context(), p); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: set rating", err)
		return
	}
	s.wakeHardcover()
	out := s.myRating(r.Context(), user.ID, row.Work.ID)
	if out == nil {
		out = &ratingJSON{Review: p.Review, Spoilers: p.ReviewSpoilers}
		if p.Rating != nil {
			out.Rating = *p.Rating
		}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// halfStar is a rating Hardcover takes: half a star to five, in halves.
func halfStar(v float64) bool {
	return v >= 0.5 && v <= 5 && v*2 == math.Trunc(v*2)
}
