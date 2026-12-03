package hcsync

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// PROGRESS.
//
// A reader's position is saved every few seconds while they listen, so it is
// NOT queued like a status. hardcover_progress holds one row per reader and
// book saying "a newer position is due at …". The first save after a send is
// due a few minutes out (debounce), and a stop — pause, the end, closing the
// book — is due at once. The position sent is read from reading_positions at
// send time, so it is always the latest.
//
// Audio goes as progress_seconds. Text goes as progress_pages, worked out from
// the reader's percentage and the page count Hardcover gives the edition. That
// is APPROXIMATE: an EPUB has no pages, so "42% through" becomes "page 168 of
// 400". The book page says so.
//
// NEVER BACKWARDS BY ACCIDENT. When Hardcover's read is further along than the
// reader is here, and that is not the number this server last sent, then
// somewhere else moved it — another app, or the reader by hand — and it is
// left alone. When it IS the number we last sent, the reader moved back here
// on purpose, and the new, lower position goes.
//
// Progress rides on a "currently reading" user_book. A reader with no row
// for the book gets one as currently reading, which is what listening means.
// A book Hardcover has as read or did-not-finish gets no progress: the
// reader's explicit status there wins over a position here.

// DebounceSeconds is how long a position waits after the first save since the
// last send, so listening sends every few minutes rather than every save.
const DebounceSeconds = 5 * 60

// ProgressHardcover is what a progress send asks of the provider client, on
// top of the status calls.
type ProgressHardcover interface {
	Hardcover
	HardcoverOpenRead(ctx context.Context, token string, userBookID int) (providers.HardcoverRead, bool, error)
	HardcoverEditionPages(ctx context.Context, token string, editionID int) (int, error)
	HardcoverSetProgress(ctx context.Context, token string, userBookID, readID, editionID int, p providers.HardcoverReadProgress, today string) (int, error)
}

// ProgressStore is the progress rows' queries.
type ProgressStore interface {
	ListDueHardcoverProgress(ctx context.Context, maxRows int32) ([]dbq.ListDueHardcoverProgressRow, error)
	RecordHardcoverProgressSent(ctx context.Context, arg dbq.RecordHardcoverProgressSentParams) error
	DropHardcoverProgress(ctx context.Context, arg dbq.DropHardcoverProgressParams) error
	DeferHardcoverProgress(ctx context.Context, arg dbq.DeferHardcoverProgressParams) error
}

var _ ProgressStore = (*dbq.Queries)(nil)

// progressPass sends the progress that is due. Run after the statuses, so a
// start queued in the same moment has made the reader's row first.
func (s *Service) progressPass(ctx context.Context, refused map[[16]byte]bool, rep *PassReport) {
	store, ok := s.Q.(ProgressStore)
	if !ok {
		return
	}
	hc, ok := s.HC.(ProgressHardcover)
	if !ok {
		return
	}
	rows, err := store.ListDueHardcoverProgress(ctx, perPass)
	if err != nil {
		s.log().Warn("hcsync: could not read the progress due", "error", err)
		return
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return
		}
		s.progressOne(ctx, store, hc, r, refused, rep)
	}
}

func (s *Service) progressOne(ctx context.Context, store ProgressStore, hc ProgressHardcover,
	r dbq.ListDueHardcoverProgressRow, refused map[[16]byte]bool, rep *PassReport) {
	drop := func(reason string) {
		if err := store.DropHardcoverProgress(ctx, dbq.DropHardcoverProgressParams{
			UserID: r.UserID, EditionID: r.EditionID, Result: reason,
		}); err != nil {
			s.log().Warn("hcsync: could not record progress not sent", "error", err)
		}
		rep.ProgressHeld++
	}
	wait := func(d time.Duration, reason string, counts bool) {
		if err := store.DeferHardcoverProgress(ctx, dbq.DeferHardcoverProgressParams{
			UserID: r.UserID, EditionID: r.EditionID, WaitSeconds: d.Seconds(), Result: reason, Counts: counts,
		}); err != nil {
			s.log().Warn("hcsync: could not defer progress", "error", err)
		}
		rep.Waiting++
	}
	fail := func(err error) {
		if errors.Is(err, providers.ErrHardcoverRefused) {
			s.refuse(ctx, r.UserID, refused, "sending your reading")
			wait(waitForRelink, ReasonRelink, false)
			return
		}
		if d, why, ok := notYet(err); ok {
			wait(d, why, false)
			return
		}
		if int(r.Attempts)+1 >= maxAttempts {
			drop(fmt.Sprintf("Gave up after %d tries: %v", maxAttempts, err))
			return
		}
		wait(backoff(int(r.Attempts)), fmt.Sprintf("Will try again: %v", err), true)
	}

	switch {
	case !r.HasAccount:
		drop(ReasonNotLinked)
		return
	case r.SyncStatus == nil || !*r.SyncStatus:
		drop(ReasonSyncOff)
		return
	case r.Skipped:
		drop(ReasonKeptOff)
		return
	case r.OnePart:
		drop(ReasonOnePart)
		return
	case r.Finished:
		drop("Finished here, so Hardcover has it as read.")
		return
	case r.Dnf:
		drop("Marked did not finish, so no progress goes.")
		return
	case !r.HasPosition:
		drop("No position yet.")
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
		fail(err)
		return
	}
	hcUser, book := int(pointer.Val(r.HcUserID)), int(*r.BookID)
	edition := int(pointer.Val(r.EditionHcID))

	// What to send, in Hardcover's unit.
	audio := r.Format == "audiobook"
	var ours int
	if audio {
		secs, err := strconv.ParseFloat(r.PositionValue, 64)
		if r.PositionKind != "seconds" || err != nil {
			drop("This position is not in seconds, so it cannot go as listening progress.")
			return
		}
		ours = int(math.Round(secs))
	} else {
		if edition == 0 {
			drop("Hardcover has no edition for this book to count pages against.")
			return
		}
		pages, err := hc.HardcoverEditionPages(ctx, token, edition)
		if err != nil {
			fail(err)
			return
		}
		if pages <= 0 {
			drop("Hardcover gives this edition no page count, so there is nothing to measure progress against.")
			return
		}
		ours = int(math.Round(r.ProgressPct / 100 * float64(pages)))
	}

	// The reader's row for the book, made or moved to "currently reading".
	held, found, err := hc.HardcoverUserBookFor(ctx, token, hcUser, book)
	if err != nil {
		fail(err)
		return
	}
	userBook := held.ID
	switch {
	case found && (held.StatusID == providers.HardcoverStatusRead || held.StatusID == providers.HardcoverStatusDNF):
		drop("Hardcover has this book as read or did not finish, so progress is not sent over it.")
		return
	case !found || held.StatusID != providers.HardcoverStatusReading:
		id, err := hc.HardcoverSetStatus(ctx, token, held.ID, book, edition, providers.HardcoverStatusReading)
		if err != nil {
			fail(err)
			return
		}
		userBook = id
	}

	read, open, err := hc.HardcoverOpenRead(ctx, token, userBook)
	if err != nil {
		fail(err)
		return
	}
	lastSent := r.SentPages
	theirs := read.ProgressPages
	if audio {
		lastSent, theirs = r.SentSeconds, read.ProgressSeconds
	}
	readID := 0
	if open {
		readID = read.ID
		if theirs > ours && (lastSent == nil || int(*lastSent) != theirs) {
			drop(fmt.Sprintf("Hardcover has you further along (%s), set somewhere else, so it was not moved back.",
				progressWords(audio, theirs)))
			return
		}
	}
	record := func(id int) {
		p := dbq.RecordHardcoverProgressSentParams{UserID: r.UserID, EditionID: r.EditionID}
		v, rid := int32(ours), int32(id)
		p.HcReadID = &rid
		if audio {
			p.SentSeconds = &v
		} else {
			p.SentPages = &v
		}
		if err := store.RecordHardcoverProgressSent(ctx, p); err != nil {
			s.log().Warn("hcsync: could not record progress sent", "error", err)
		}
		rep.ProgressSent++
	}
	if open && theirs == ours {
		record(readID)
		return
	}
	progress := providers.HardcoverReadProgress{}
	if audio {
		progress.Seconds = &ours
	} else {
		progress.Pages = &ours
	}
	id, err := hc.HardcoverSetProgress(ctx, token, userBook, readID, edition, progress, s.today())
	if err != nil {
		fail(err)
		return
	}
	record(id)
}

// today is the date a new read starts on, as Hardcover wants it.
func (s *Service) today() string {
	return s.now().UTC().Format("2006-01-02")
}

// progressWords says a progress the way a reader would: "3h 12m in", "page 168".
func progressWords(audio bool, v int) string {
	if !audio {
		return fmt.Sprintf("page %d", v)
	}
	d := time.Duration(v) * time.Second
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h > 0 {
		return fmt.Sprintf("%dh %dm in", h, m)
	}
	return fmt.Sprintf("%dm in", m)
}
