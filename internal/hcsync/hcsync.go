// Package hcsync sends a reader's reading status, progress and
// ratings to their own Hardcover account, and reads their shelves back.
// Progress is described in progress.go, ratings in ratings.go and the
// reading back in pull.go.
//
// Nothing here runs inline with reading. Marking a book finished, giving up
// on it, or pressing play for the first time writes a row to hardcover_outbox
// beside the reading itself, and this loop sends it. That way an outage at
// Hardcover never blocks a reader, and an unsent status survives a restart.
//
// A PASS, for each row that is due:
//
//   - The reader turned sync off, kept this book off Hardcover, or unlinked:
//     skipped, with the reason. Nothing is sent.
//   - Their token was refused before: waits until they link again. The row
//     is not failed, so re-linking sends it.
//   - The book has no Hardcover book yet (the resolver has not matched it):
//     waits a day. A resolver run may link it.
//   - Otherwise their row for the book is read first. When it already holds
//     this status the send is "unchanged" and nothing is written, which is
//     what makes a resend harmless. Else it is updated, or inserted when they
//     have none.
//
// A refused token marks the account "re-link needed" and leaves the row
// pending. Any other error backs off, and after maxAttempts the row fails with
// Hardcover's last answer on it.
package hcsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/sched"
)

const (
	// interval is how often the outbox is looked at unprompted. A mark wakes
	// the loop at once; this is the backstop.
	interval = time.Minute
	// perPass bounds one pass. Hardcover allows each reader 60 requests a
	// minute, and a send is two.
	perPass = 25
	// maxAttempts is how many failed tries a send gets before it is given up.
	maxAttempts = 8
	// waitForLink is how long a send waits for its book to be matched.
	waitForLink = 24 * time.Hour
	// waitForRelink is how often a send held by a refused token is looked at
	// again. Re-linking clears the account's state, and the next look sends.
	waitForRelink = time.Hour
)

// Why a send has not gone, in the words the ledger shows. Each queue (status,
// progress, ratings) and the reader's Skip say these, and one wording each is
// what keeps the ledger reading as one list.
const (
	ReasonNotLinked = "Hardcover is not linked."
	ReasonSyncOff   = "Sending to Hardcover is turned off."
	ReasonKeptOff   = "This book is kept off Hardcover."
	ReasonRelink    = "Waiting for Hardcover to be linked again."
	ReasonUnmatched = "Waiting for this book to be matched to a Hardcover book."
	// ReasonOnePart: a copy holding one part of a book is matched to the
	// whole book, so finishing it, or how far into it the reader is, says
	// nothing true of the book. Starting it still means reading the book.
	ReasonOnePart = "This copy holds one part of the book, and Hardcover has the whole book."
)

// Hardcover is what a pass asks of the provider client.
type Hardcover interface {
	HardcoverUserBookFor(ctx context.Context, token string, hcUserID, bookID int) (providers.HardcoverUserBook, bool, error)
	HardcoverSetStatus(ctx context.Context, token string, userBookID, bookID, editionID, statusID int) (int, error)
}

// Store is the outbox's queries.
type Store interface {
	ListDueHardcoverSends(ctx context.Context, maxRows int32) ([]dbq.ListDueHardcoverSendsRow, error)
	FinishHardcoverSend(ctx context.Context, arg dbq.FinishHardcoverSendParams) error
	DeferHardcoverSend(ctx context.Context, arg dbq.DeferHardcoverSendParams) error
	MarkHardcoverAccountRelink(ctx context.Context, arg dbq.MarkHardcoverAccountRelinkParams) error
}

var _ Store = (*dbq.Queries)(nil)

// Service sends queued statuses.
type Service struct {
	Q      Store
	HC     Hardcover
	Logger *slog.Logger
	// Now is the clock a new read's start date comes from. Nil is time.Now.
	Now func() time.Time
	// Tokens hands out each reader's access token, refreshing a signed-in
	// one before it expires. Nil uses the stored token as it is.
	Tokens TokenSource

	loop sched.Loop
}

// StartBackground runs the loop until ctx ends.
func (s *Service) StartBackground(ctx context.Context) {
	// FIELD BY FIELD, never `s.loop = sched.Loop{...}`: a Loop holds a
	// sync.Once, and assigning over it copies a lock.
	s.loop.Name = "hardcover sync"
	s.loop.Interval = interval
	s.loop.Timeout = 5 * time.Minute
	s.loop.Logger = s.log()
	s.loop.Pass = func(ctx context.Context) { s.Pass(ctx) }
	s.loop.StartBackground(ctx)
}

// Wake asks for a pass now, for a status a reader has just set.
func (s *Service) Wake() { s.loop.Wake() }

func (s *Service) log() *slog.Logger {
	if s.Logger == nil {
		return slog.Default()
	}
	return s.Logger
}

// PassReport is what one pass did, for tests and the log.
type PassReport struct {
	Sent, Unchanged, Skipped, Waiting, Failed int
	// ProgressSent and ProgressHeld are progress sends: gone, and
	// not going until the position moves again.
	ProgressSent, ProgressHeld int
	// RatingsSent is ratings that went; a rating not sent counts as
	// Skipped, Waiting or Failed as a status does.
	RatingsSent int
	// Pulled is shelves read back.
	Pulled int
}

// Pass sends what is due.
func (s *Service) Pass(ctx context.Context) PassReport {
	var rep PassReport
	if s.Q == nil || s.HC == nil {
		return rep
	}
	rows, err := s.Q.ListDueHardcoverSends(ctx, perPass)
	if err != nil {
		s.log().Warn("hcsync: could not read the outbox", "error", err)
		return rep
	}
	// A reader whose token is refused mid-pass has their other rows held
	// without asking Hardcover again.
	refused := map[[16]byte]bool{}
	for _, r := range rows {
		if ctx.Err() != nil {
			break
		}
		s.one(ctx, r, refused, &rep)
	}
	// Progress after statuses, so a start queued in the same moment has made
	// the reader's row on Hardcover first.
	if ctx.Err() == nil {
		s.progressPass(ctx, refused, &rep)
	}
	if ctx.Err() == nil {
		s.ratingPass(ctx, refused, &rep)
	}
	// Reading back last: what is going out matters more than what comes in.
	if ctx.Err() == nil {
		s.pullPass(ctx, refused, &rep)
	}
	if rep != (PassReport{}) {
		s.log().Info("hcsync: pass", "sent", rep.Sent, "unchanged", rep.Unchanged,
			"skipped", rep.Skipped, "waiting", rep.Waiting, "failed", rep.Failed,
			"progress_sent", rep.ProgressSent, "progress_held", rep.ProgressHeld,
			"ratings_sent", rep.RatingsSent,
			"pulled", rep.Pulled)
	}
	return rep
}

func (s *Service) one(ctx context.Context, r dbq.ListDueHardcoverSendsRow, refused map[[16]byte]bool, rep *PassReport) {
	finish := func(state, result string, userBook int) {
		var id *int32
		if userBook > 0 {
			v := int32(userBook)
			id = &v
		}
		if err := s.Q.FinishHardcoverSend(ctx, dbq.FinishHardcoverSendParams{
			ID: r.ID, State: state, Result: result, HcUserBookID: id,
		}); err != nil {
			s.log().Warn("hcsync: could not record a send", "id", r.ID, "error", err)
		}
	}
	wait := func(d time.Duration, result string, counts bool) {
		if err := s.Q.DeferHardcoverSend(ctx, dbq.DeferHardcoverSendParams{
			ID: r.ID, WaitSeconds: d.Seconds(), Result: result, Counts: counts,
		}); err != nil {
			s.log().Warn("hcsync: could not defer a send", "id", r.ID, "error", err)
		}
		rep.Waiting++
	}

	switch {
	case !r.HasAccount:
		finish("skipped", ReasonNotLinked, 0)
		rep.Skipped++
		return
	case r.SyncStatus == nil || !*r.SyncStatus:
		finish("skipped", ReasonSyncOff, 0)
		rep.Skipped++
		return
	case r.Skipped:
		finish("skipped", ReasonKeptOff, 0)
		rep.Skipped++
		return
	case r.OnePart && r.StatusID != providers.HardcoverStatusReading:
		finish("skipped", ReasonOnePart, 0)
		rep.Skipped++
		return
	case mustRelink(refused, r.UserID, r.AccountState):
		wait(waitForRelink, ReasonRelink, false)
		return
	case r.LinkState != "linked" || r.BookID == nil || *r.BookID == 0:
		wait(waitForLink, ReasonUnmatched, false)
		return
	}

	token, err := s.tokenFor(ctx, r.UserID, r.AccessToken)
	if err != nil {
		if errors.Is(err, providers.ErrHardcoverRefused) {
			refused[r.UserID.Bytes] = true
			wait(waitForRelink, ReasonRelink, false)
			return
		}
		if d, why, ok := notYet(err); ok {
			wait(d, why, false)
			return
		}
		wait(backoff(int(r.Attempts)), fmt.Sprintf("Will try again: %v", err), true)
		return
	}
	hcUser, book := int(pointer.Val(r.HcUserID)), int(*r.BookID)
	edition := 0
	if r.EditionHcID != nil {
		edition = int(*r.EditionHcID)
	}

	held, found, err := s.HC.HardcoverUserBookFor(ctx, token, hcUser, book)
	if err == nil && found && held.StatusID == int(r.StatusID) {
		finish("unchanged", "Hardcover already had this.", held.ID)
		rep.Unchanged++
		return
	}
	var id int
	if err == nil {
		id, err = s.HC.HardcoverSetStatus(ctx, token, held.ID, book, edition, int(r.StatusID))
	}
	rest, restWhy, rested := notYet(err)
	switch {
	case err == nil:
		finish("sent", "", id)
		rep.Sent++
	case errors.Is(err, providers.ErrHardcoverRefused):
		s.refuse(ctx, r.UserID, refused, "sending your reading")
		wait(waitForRelink, ReasonRelink, false)
	case rested:
		wait(rest, restWhy, false)
	case int(r.Attempts)+1 >= maxAttempts:
		finish("failed", fmt.Sprintf("Gave up after %d tries: %v", maxAttempts, err), 0)
		rep.Failed++
	default:
		wait(backoff(int(r.Attempts)), fmt.Sprintf("Will try again: %v", err), true)
	}
}

// refuse records that Hardcover refused a reader's token while doing
// something: the rest of their rows wait out this pass without asking again,
// and their account says to link again.
func (s *Service) refuse(ctx context.Context, user pgtype.UUID, refused map[[16]byte]bool, while string) {
	refused[user.Bytes] = true
	if err := s.Q.MarkHardcoverAccountRelink(ctx, dbq.MarkHardcoverAccountRelinkParams{
		UserID:  user,
		Problem: "Hardcover stopped accepting your token while " + while + ". Link again to carry on.",
	}); err != nil {
		s.log().Warn("hcsync: could not mark an account for re-linking", "error", err)
	}
}

// mustRelink says a reader's rows wait for them to link Hardcover again:
// their token was refused earlier this pass, or their account already says
// so.
func mustRelink(refused map[[16]byte]bool, user pgtype.UUID, accountState *string) bool {
	return refused[user.Bytes] || pointer.Val(accountState) == "relink"
}

// TokenSource is a working access token for a reader.
type TokenSource interface {
	For(ctx context.Context, user pgtype.UUID) (string, error)
}

// tokenFor is the reader's token: from Tokens when set, else as stored.
func (s *Service) tokenFor(ctx context.Context, user pgtype.UUID, stored *string) (string, error) {
	if s.Tokens == nil {
		return pointer.Val(stored), nil
	}
	return s.Tokens.For(ctx, user)
}

// backoff is the wait after the nth failed try: 2, 4, 8 … minutes, at most six
// hours.
// notYet reads an error that says Hardcover is resting after it strained, or
// asked this reader to slow down. The send waits for the
// rest to end and does not spend one of its maxAttempts: not yet is not a
// failed try. Only an answer that really failed counts towards giving up.
func notYet(err error) (time.Duration, string, bool) {
	var r *courtesy.Resting
	if !errors.As(err, &r) {
		return 0, "", false
	}
	return max(time.Until(r.Until), time.Second),
		fmt.Sprintf("Hardcover %s, so this waits until it has rested.", r.Why), true
}

func backoff(attempts int) time.Duration {
	d := 2 * time.Minute << min(attempts, 8)
	return min(d, 6*time.Hour)
}
