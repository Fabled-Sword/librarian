package hcsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// RATINGS.
//
// A reader's rating is theirs on the WORK, in half stars, and is kept whether
// or not they use Hardcover. work_ratings says when one is due to go, as
// hardcover_progress does for a position: rating a book makes it due at once,
// and the pass sends whatever the rating is by then.
//
// Rating sets theirs on Hardcover, whatever it held: the press here is the
// newest thing the reader said. TAKING ONE BACK is careful, as progress is
// about going backwards — it clears Hardcover's only when Hardcover still holds
// the rating this server sent. One changed there since was the reader's own
// doing elsewhere, and is left.
//
// A reader with no row for the book on Hardcover gets one carrying the rating
// alone. The status is the status sender's to write; a rating does not say
// whether they have read it.

// RatingHardcover is what a rating send asks of the provider client, on top
// of the status calls.
type RatingHardcover interface {
	Hardcover
	HardcoverWriteUserBook(ctx context.Context, token string, userBookID, bookID int, object map[string]any) (int, error)
	HardcoverUserReview(ctx context.Context, token string, userBookID int) (string, error)
}

// RatingStore is the rating rows' queries.
type RatingStore interface {
	ListDueHardcoverRatings(ctx context.Context, maxRows int32) ([]dbq.ListDueHardcoverRatingsRow, error)
	RecordHardcoverRatingSent(ctx context.Context, arg dbq.RecordHardcoverRatingSentParams) error
	DropHardcoverRating(ctx context.Context, arg dbq.DropHardcoverRatingParams) error
	DeferHardcoverRating(ctx context.Context, arg dbq.DeferHardcoverRatingParams) error
}

var _ RatingStore = (*dbq.Queries)(nil)

// ratingPass sends the ratings that are due.
func (s *Service) ratingPass(ctx context.Context, refused map[[16]byte]bool, rep *PassReport) {
	store, ok := s.Q.(RatingStore)
	if !ok {
		return
	}
	hc, ok := s.HC.(RatingHardcover)
	if !ok {
		return
	}
	rows, err := store.ListDueHardcoverRatings(ctx, perPass)
	if err != nil {
		s.log().Warn("hcsync: could not read the ratings due", "error", err)
		return
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return
		}
		s.ratingOne(ctx, store, hc, r, refused, rep)
	}
}

func (s *Service) ratingOne(ctx context.Context, store RatingStore, hc RatingHardcover,
	r dbq.ListDueHardcoverRatingsRow, refused map[[16]byte]bool, rep *PassReport) {
	drop := func(reason string) {
		if err := store.DropHardcoverRating(ctx, dbq.DropHardcoverRatingParams{
			UserID: r.UserID, WorkID: r.WorkID, RatedAt: r.RatedAt, Result: reason,
		}); err != nil {
			s.log().Warn("hcsync: could not record a rating not sent", "error", err)
		}
	}
	wait := func(d time.Duration, reason string, counts bool) {
		if err := store.DeferHardcoverRating(ctx, dbq.DeferHardcoverRatingParams{
			UserID: r.UserID, WorkID: r.WorkID, WaitSeconds: d.Seconds(), Result: reason, Counts: counts,
		}); err != nil {
			s.log().Warn("hcsync: could not defer a rating", "error", err)
		}
		rep.Waiting++
	}
	fail := func(err error) {
		rest, restWhy, rested := notYet(err)
		switch {
		case errors.Is(err, providers.ErrHardcoverRefused):
			s.refuse(ctx, r.UserID, refused, "sending your rating")
			wait(waitForRelink, ReasonRelink, false)
		case rested:
			wait(rest, restWhy, false)
		case int(r.HcAttempts)+1 >= maxAttempts:
			drop(fmt.Sprintf("Gave up after %d tries: %v", maxAttempts, err))
			rep.Failed++
		default:
			wait(backoff(int(r.HcAttempts)), fmt.Sprintf("Will try again: %v", err), true)
		}
	}

	switch {
	case !r.HasAccount:
		drop(ReasonNotLinked)
		rep.Skipped++
		return
	case r.SyncStatus == nil || !*r.SyncStatus:
		drop(ReasonSyncOff)
		rep.Skipped++
		return
	case r.Skipped:
		drop(ReasonKeptOff)
		rep.Skipped++
		return
	case mustRelink(refused, r.UserID, r.AccountState):
		wait(waitForRelink, ReasonRelink, false)
		return
	case r.BookID == 0:
		wait(waitForLink, ReasonUnmatched, false)
		return
	}

	token, err := s.tokenFor(ctx, r.UserID, r.AccessToken)
	if err != nil {
		fail(err)
		return
	}
	held, found, err := hc.HardcoverUserBookFor(ctx, token, int(pointer.Val(r.HcUserID)), int(r.BookID))
	if err != nil {
		fail(err)
		return
	}

	// What to write, field by field; what is left out is left alone.
	fields := map[string]any{}
	var notes []string
	switch {
	case r.Rating > 0 && held.Rating != r.Rating:
		fields["rating"] = r.Rating
	case r.Rating == 0 && held.Rating != 0 && held.Rating == r.SentRating:
		fields["rating"] = nil
	case r.Rating == 0 && held.Rating != 0:
		notes = append(notes, "Your rating on Hardcover was changed there, so it was left as it is.")
	}
	sentReview := s.reviewFields(ctx, hc, token, r, held, found, fields, &notes)

	if len(fields) > 0 {
		if !found && r.EditionHcID > 0 {
			fields["edition_id"] = int(r.EditionHcID)
		}
		_, err := hc.HardcoverWriteUserBook(ctx, token, held.ID, int(r.BookID), fields)
		if errors.Is(err, providers.ErrHardcoverScope) && dropReview(fields) {
			// A pasted token whose grant we could not see, short of
			// write:reviews: the review stays here, the rest still goes.
			notes = append(notes, reviewNotAllowed)
			sentReview = nil
			err = nil
			if hasOwn(fields) {
				_, err = hc.HardcoverWriteUserBook(ctx, token, held.ID, int(r.BookID), fields)
			}
		}
		if err != nil {
			fail(err)
			return
		}
		rep.RatingsSent++
	} else {
		rep.Unchanged++
	}
	p := dbq.RecordHardcoverRatingSentParams{
		UserID: r.UserID, WorkID: r.WorkID, RatedAt: r.RatedAt, Result: strings.Join(notes, " "),
		SentReview: sentReview,
	}
	if r.Rating > 0 {
		rating := r.Rating
		p.SentRating = &rating
	}
	if err := store.RecordHardcoverRatingSent(ctx, p); err != nil {
		s.log().Warn("hcsync: could not record a rating sent", "error", err)
	}
}

// reviewNotAllowed is said when a review cannot go for want of write:reviews.
const reviewNotAllowed = "Your review is kept here: your Hardcover sign-in does not allow reviews. Connect again to send it."

// dropReview takes the review out of what is written, saying whether there
// was one.
func dropReview(fields map[string]any) bool {
	_, had := fields["review_markdown"]
	for _, k := range []string{"review_markdown", "review_has_spoilers", "reviewed_at"} {
		delete(fields, k)
	}
	return had
}

// hasOwn is whether anything is left to write besides the edition a new row
// would name.
func hasOwn(fields map[string]any) bool {
	for k := range fields {
		if k != "edition_id" {
			return true
		}
	}
	return false
}

// reviewFields adds the review to what is written, when the reader's sign-in
// may send reviews, and answers the review Hardcover will hold from us (nil:
// none of ours). A review is set whatever Hardcover held, as a rating is, and
// taken back only while Hardcover still holds the one this server sent.
func (s *Service) reviewFields(ctx context.Context, hc RatingHardcover, token string,
	r dbq.ListDueHardcoverRatingsRow, held providers.HardcoverUserBook, found bool,
	fields map[string]any, notes *[]string) *string {
	if r.Review == "" && r.SentReview == "" {
		return nil
	}
	if !providers.HardcoverGrantAllows(r.Scope, "write:reviews") {
		*notes = append(*notes, reviewNotAllowed)
		return nil
	}
	if r.Review != "" {
		fields["review_markdown"] = r.Review
		fields["review_has_spoilers"] = r.ReviewSpoilers
		fields["reviewed_at"] = s.today()
		review := r.Review
		return &review
	}
	// Taking ours back: only while it is still ours.
	if !found {
		return nil
	}
	theirs, err := hc.HardcoverUserReview(ctx, token, held.ID)
	switch {
	case err != nil:
		*notes = append(*notes, "Your review on Hardcover could not be read, so it was left as it is.")
	case theirs == r.SentReview:
		fields["review_markdown"] = nil
		fields["review_has_spoilers"] = false
	case theirs != "":
		*notes = append(*notes, "Your review on Hardcover was changed there, so it was left as it is.")
	}
	return nil
}
