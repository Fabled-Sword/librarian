package hcsync

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// progressStore records what a progress pass decided, keyed by user byte.
type progressStore struct {
	progressDue []dbq.ListDueHardcoverProgressRow
	sent        map[byte]dbq.RecordHardcoverProgressSentParams
	dropped     map[byte]string
	waited      map[byte]dbq.DeferHardcoverProgressParams
}

func (f *progressStore) ListDueHardcoverProgress(context.Context, int32) ([]dbq.ListDueHardcoverProgressRow, error) {
	return f.progressDue, nil
}

func (f *progressStore) RecordHardcoverProgressSent(_ context.Context, a dbq.RecordHardcoverProgressSentParams) error {
	f.sent[a.UserID.Bytes[0]] = a
	return nil
}

func (f *progressStore) DropHardcoverProgress(_ context.Context, a dbq.DropHardcoverProgressParams) error {
	f.dropped[a.UserID.Bytes[0]] = a.Result
	return nil
}

func (f *progressStore) DeferHardcoverProgress(_ context.Context, a dbq.DeferHardcoverProgressParams) error {
	f.waited[a.UserID.Bytes[0]] = a
	return nil
}

type progressCall struct {
	userBook, read, edition int
	seconds, pages          int
	today                   string
}

// progressHC is Hardcover for progress: a user_book and open read per book,
// page counts per edition, and every write kept.
type progressHC struct {
	fakeHC
	reads    map[int]providers.HardcoverRead // by user_book
	pages    map[int]int                     // by edition
	progress []progressCall
}

func (f *progressHC) HardcoverOpenRead(_ context.Context, _ string, userBook int) (providers.HardcoverRead, bool, error) {
	r, ok := f.reads[userBook]
	return r, ok, nil
}

func (f *progressHC) HardcoverEditionPages(_ context.Context, _ string, edition int) (int, error) {
	return f.pages[edition], nil
}

func (f *progressHC) HardcoverSetProgress(_ context.Context, _ string, userBook, read, edition int, p providers.HardcoverReadProgress, today string) (int, error) {
	c := progressCall{userBook: userBook, read: read, edition: edition, today: today}
	if p.Seconds != nil {
		c.seconds = *p.Seconds
	}
	if p.Pages != nil {
		c.pages = *p.Pages
	}
	f.progress = append(f.progress, c)
	if read > 0 {
		return read, nil
	}
	return 7000 + userBook, nil
}

// audioAt is a due progress row for an audiobook at secs, for user u and
// Hardcover book `book` (edition book*10).
func audioAt(u byte, book int, secs string) dbq.ListDueHardcoverProgressRow {
	return dbq.ListDueHardcoverProgressRow{
		UserID: pgtype.UUID{Bytes: [16]byte{u}, Valid: true}, Format: "audiobook",
		PositionKind: "seconds", PositionValue: secs, HasPosition: true,
		AccessToken: pointer.To("tok"), HcUserID: pointer.To(int32(7)), AccountState: pointer.To("ok"), SyncStatus: pointer.To(true),
		HasAccount: true, LinkState: "linked", BookID: pointer.To(int32(book)), EditionHcID: pointer.To(int32(book * 10)),
	}
}

// Each thing a progress send can find, and what it does about it.
func TestProgressGoesAsTheReaderIsAndNeverBackwardsByAccident(t *testing.T) {
	fresh := audioAt(1, 100, "3600.4") // no user_book on Hardcover at all
	ahead := audioAt(2, 101, "1200")   // Hardcover further along, set elsewhere
	rewound := audioAt(3, 102, "600")  // Hardcover further along because WE sent it
	rewound.SentSeconds = pointer.To(int32(900))
	same := audioAt(4, 103, "500") // Hardcover already has exactly this
	ebook := audioAt(5, 104, "")
	ebook.Format, ebook.PositionKind, ebook.PositionValue, ebook.ProgressPct = "ebook", "cfi", "/6/4!/2", 42
	noPages := audioAt(6, 105, "")
	noPages.Format, noPages.PositionKind, noPages.ProgressPct = "ebook", "cfi", 10
	read := audioAt(8, 107, "100") // Hardcover has it as read
	finishedHere := audioAt(9, 108, "100")
	finishedHere.Finished = true
	unmatched := audioAt(10, 0, "100")
	unmatched.LinkState, unmatched.BookID = "unmatched", nil
	wanted := audioAt(11, 109, "100") // Hardcover has it as want-to-read
	part := audioAt(12, 110, "100")   // a copy holding one part of the book
	part.OnePart = true

	store := &fakeStore{
		progressStore: progressStore{
			progressDue: []dbq.ListDueHardcoverProgressRow{fresh, ahead, rewound, same, ebook, noPages,
				read, finishedHere, unmatched, wanted, part},
			sent: map[byte]dbq.RecordHardcoverProgressSentParams{}, dropped: map[byte]string{},
			waited: map[byte]dbq.DeferHardcoverProgressParams{},
		},
		finished: map[int64]dbq.FinishHardcoverSendParams{},
		deferred: map[int64]dbq.DeferHardcoverSendParams{},
	}
	hc := &progressHC{
		fakeHC: fakeHC{held: map[int]providers.HardcoverUserBook{
			101: {ID: 11, StatusID: 2}, 102: {ID: 12, StatusID: 2}, 103: {ID: 13, StatusID: 2},
			104: {ID: 14, StatusID: 2}, 105: {ID: 15, StatusID: 2}, 107: {ID: 17, StatusID: 3},
			109: {ID: 19, StatusID: 1},
		}},
		reads: map[int]providers.HardcoverRead{
			11: {ID: 211, ProgressSeconds: 5000},
			12: {ID: 212, ProgressSeconds: 900},
			13: {ID: 213, ProgressSeconds: 500},
		},
		pages: map[int]int{1040: 400},
	}
	s := &Service{Q: store, HC: hc, Now: func() time.Time { return time.Date(2026, 9, 28, 23, 30, 0, 0, time.UTC) }}
	rep := s.Pass(context.Background())

	// Sent: the fresh book (a row made as reading, a read started today), the
	// deliberate rewind, the unchanged one (recorded, nothing written), the
	// ebook as pages, and the want-to-read moved to reading.
	for _, u := range []byte{1, 3, 4, 5, 11} {
		if _, ok := store.sent[u]; !ok {
			t.Errorf("reader %d: not sent (dropped %q, waited %+v)", u, store.dropped[u], store.waited[u])
		}
	}
	for u, why := range map[byte]string{2: "further along", 6: "no page count", 8: "as read", 9: "Finished here",
		12: "one part of the book"} {
		if got := store.dropped[u]; !strings.Contains(got, why) {
			t.Errorf("reader %d: dropped %q, want it to say %q", u, got, why)
		}
	}
	if w, ok := store.waited[10]; !ok || w.Counts {
		t.Errorf("an unmatched book waits without counting a try: %+v %v", w, ok)
	}

	want := []progressCall{
		{userBook: 9100, read: 0, edition: 1000, seconds: 3600, today: "2026-09-28"},
		{userBook: 12, read: 212, edition: 1020, seconds: 600, today: "2026-09-28"},
		{userBook: 14, read: 0, edition: 1040, pages: 168, today: "2026-09-28"},
		{userBook: 19, read: 0, edition: 1090, seconds: 100, today: "2026-09-28"},
	}
	if fmt.Sprint(hc.progress) != fmt.Sprint(want) {
		t.Errorf("progress written =\n%v\nwant\n%v", hc.progress, want)
	}
	// Status rows made or moved to "currently reading" for progress to ride on.
	wantStatus := []setCall{{0, 100, 1000, 2}, {19, 109, 1090, 2}}
	if fmt.Sprint(hc.sets) != fmt.Sprint(wantStatus) {
		t.Errorf("status writes = %v, want %v", hc.sets, wantStatus)
	}
	if got := store.sent[4]; got.HcReadID == nil || *got.HcReadID != 213 || *got.SentSeconds != 500 {
		t.Errorf("unchanged progress records the read it found: %+v", got)
	}
	if got := store.sent[5]; got.SentPages == nil || *got.SentPages != 168 || got.SentSeconds != nil {
		t.Errorf("ebook progress is recorded in pages: %+v", got)
	}
	if rep.ProgressSent != 5 || rep.ProgressHeld != 5 {
		t.Errorf("report = %+v", rep)
	}
}
