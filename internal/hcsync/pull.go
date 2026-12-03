package hcsync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// THE OTHER DIRECTION: a reader's Hardcover shelves, read back.
//
// Only for a reader who turned it on (pull_shelves). Every pullEvery, or at
// once when they press "Read now", their books with a status (Want to Read
// through Did Not Finish) are read into hardcover_shelf, a copy of theirs. The
// book page then says where their Hardcover has the book, and says so when
// that disagrees with what they did here — it never changes either side.
//
// A PULL THAT DID NOT FINISH DELETES NOTHING. Rows a later pull did not see are
// only dropped after a pull that reached the end of their shelves; an error on
// page three is not "the rest are gone".

const (
	// pullEvery is how often a reader's shelves are read unprompted.
	pullEvery = 12 * time.Hour
	// pullPage is one request's worth of their books.
	pullPage = 100
	// pullMaxPages bounds one pull at 5,000 books — their whole daily budget
	// is 5,000 requests, and this is 50 of them.
	pullMaxPages = 50
	// pullsPerPass is how many readers are read in one pass of the loop.
	pullsPerPass = 2
)

// PullHardcover is what a pull asks of the provider client.
type PullHardcover interface {
	HardcoverShelf(ctx context.Context, token string, hcUserID, after, limit int) ([]providers.HardcoverShelfBook, error)
}

// PullStore is the pull's queries.
type PullStore interface {
	ListDueHardcoverPulls(ctx context.Context, arg dbq.ListDueHardcoverPullsParams) ([]dbq.ListDueHardcoverPullsRow, error)
	UpsertHardcoverShelf(ctx context.Context, arg dbq.UpsertHardcoverShelfParams) error
	DeleteHardcoverShelfBefore(ctx context.Context, arg dbq.DeleteHardcoverShelfBeforeParams) error
	RecordHardcoverPull(ctx context.Context, arg dbq.RecordHardcoverPullParams) error
}

var _ PullStore = (*dbq.Queries)(nil)

// pullPass reads the shelves that are due.
func (s *Service) pullPass(ctx context.Context, refused map[[16]byte]bool, rep *PassReport) {
	store, ok := s.Q.(PullStore)
	if !ok {
		return
	}
	hc, ok := s.HC.(PullHardcover)
	if !ok {
		return
	}
	rows, err := store.ListDueHardcoverPulls(ctx, dbq.ListDueHardcoverPullsParams{
		EverySeconds: pullEvery.Seconds(), MaxRows: pullsPerPass,
	})
	if err != nil {
		s.log().Warn("hcsync: could not read the shelves due", "error", err)
		return
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return
		}
		if refused[r.UserID.Bytes] {
			continue
		}
		s.pullOne(ctx, store, hc, r, refused, rep)
	}
}

func (s *Service) pullOne(ctx context.Context, store PullStore, hc PullHardcover,
	r dbq.ListDueHardcoverPullsRow, refused map[[16]byte]bool, rep *PassReport) {
	record := func(ok bool, result string, books int) {
		if err := store.RecordHardcoverPull(ctx, dbq.RecordHardcoverPullParams{
			UserID: r.UserID, Ok: ok, Result: result, Books: int32(books),
		}); err != nil {
			s.log().Warn("hcsync: could not record a pull", "error", err)
		}
	}
	fail := func(err error) {
		if errors.Is(err, providers.ErrHardcoverRefused) {
			s.refuse(ctx, r.UserID, refused, "reading your shelves")
			record(false, "Hardcover did not accept your token.", 0)
			return
		}
		record(false, fmt.Sprintf("Could not read your shelves: %v", err), 0)
	}

	token, err := s.tokenFor(ctx, r.UserID, &r.AccessToken)
	if err != nil {
		fail(err)
		return
	}

	// Every row this pull writes carries the same stamp, so "not seen by
	// this pull" is "older than it".
	stamp := pgtype.Timestamptz{Time: s.now(), Valid: true}
	books, after, complete := 0, 0, false
	for page := 0; page < pullMaxPages && !complete; page++ {
		got, err := hc.HardcoverShelf(ctx, token, int(r.HcUserID), after, pullPage)
		if err != nil {
			fail(err)
			return
		}
		for _, b := range got {
			after = max(after, b.UserBookID)
			if b.BookID == 0 || b.StatusID < 1 || b.StatusID > 5 {
				continue
			}
			p := dbq.UpsertHardcoverShelfParams{
				UserID: r.UserID, HcBookID: int32(b.BookID), HcUserBookID: int32(b.UserBookID),
				StatusID: int32(b.StatusID), Title: b.Title, PulledAt: stamp,
			}
			if b.EditionID > 0 {
				e := int32(b.EditionID)
				p.HcEditionID = &e
			}
			if b.Rating > 0 {
				rating := b.Rating
				p.Rating = &rating
			}
			if err := store.UpsertHardcoverShelf(ctx, p); err != nil {
				s.log().Warn("hcsync: could not keep a shelf book", "error", err)
				record(false, "Could not keep what was read.", 0)
				return
			}
			books++
		}
		complete = len(got) < pullPage
	}

	result := ""
	if complete {
		if err := store.DeleteHardcoverShelfBefore(ctx, dbq.DeleteHardcoverShelfBeforeParams{
			UserID: r.UserID, PulledAt: stamp,
		}); err != nil {
			s.log().Warn("hcsync: could not drop books no longer on the shelves", "error", err)
		}
	} else {
		result = fmt.Sprintf("Read the first %d books; the rest are past what one pull reads.", books)
	}
	record(true, result, books)
	rep.Pulled++
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
