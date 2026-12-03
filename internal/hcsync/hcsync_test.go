package hcsync

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

type fakeStore struct {
	progressStore
	due      []dbq.ListDueHardcoverSendsRow
	finished map[int64]dbq.FinishHardcoverSendParams
	deferred map[int64]dbq.DeferHardcoverSendParams
	relinked []pgtype.UUID
}

func (f *fakeStore) ListDueHardcoverSends(context.Context, int32) ([]dbq.ListDueHardcoverSendsRow, error) {
	return f.due, nil
}

func (f *fakeStore) FinishHardcoverSend(_ context.Context, a dbq.FinishHardcoverSendParams) error {
	f.finished[a.ID] = a
	return nil
}

func (f *fakeStore) DeferHardcoverSend(_ context.Context, a dbq.DeferHardcoverSendParams) error {
	f.deferred[a.ID] = a
	return nil
}

func (f *fakeStore) MarkHardcoverAccountRelink(_ context.Context, a dbq.MarkHardcoverAccountRelinkParams) error {
	f.relinked = append(f.relinked, a.UserID)
	return nil
}

type setCall struct{ userBook, book, edition, status int }

type fakeHC struct {
	held    map[int]providers.HardcoverUserBook // by book
	errFor  map[int]error                       // by book
	sets    []setCall
	lookups int
}

func (f *fakeHC) HardcoverUserBookFor(_ context.Context, token string, _ int, book int) (providers.HardcoverUserBook, bool, error) {
	f.lookups++
	if token == "" {
		return providers.HardcoverUserBook{}, false, errors.New("no token was passed")
	}
	if err := f.errFor[book]; err != nil {
		return providers.HardcoverUserBook{}, false, err
	}
	ub, ok := f.held[book]
	return ub, ok, nil
}

func (f *fakeHC) HardcoverSetStatus(_ context.Context, _ string, userBook, book, edition, status int) (int, error) {
	f.sets = append(f.sets, setCall{userBook, book, edition, status})
	if userBook > 0 {
		return userBook, nil
	}
	return 9000 + book, nil
}

func user(b byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{b}, Valid: true} }

// row is a due send for a linked reader, sending on, for a matched book.
func row(id int64, u byte, book, status int) dbq.ListDueHardcoverSendsRow {
	return dbq.ListDueHardcoverSendsRow{
		ID: id, UserID: user(u), StatusID: int32(status),
		AccessToken: pointer.To("tok"), HcUserID: pointer.To(int32(7)), AccountState: pointer.To("ok"), SyncStatus: pointer.To(true),
		HasAccount: true, LinkState: "linked", BookID: pointer.To(int32(book)), EditionHcID: pointer.To(int32(book * 10)),
	}
}

// Each thing a pass can find in the outbox, and what it does about it.
func TestAPassSendsWhatIsDueAndSaysWhyNotOtherwise(t *testing.T) {
	noAccount := row(1, 1, 100, 3)
	noAccount.HasAccount, noAccount.AccessToken = false, nil
	off := row(2, 2, 101, 3)
	off.SyncStatus = pointer.To(false)
	kept := row(3, 3, 102, 3)
	kept.Skipped = true
	relink := row(4, 4, 103, 3)
	relink.AccountState = pointer.To("relink")
	unmatched := row(5, 5, 0, 3)
	unmatched.LinkState, unmatched.BookID = "unmatched", nil
	already := row(6, 6, 105, 3)
	update := row(7, 6, 106, 5)
	insert := row(8, 6, 107, 2)
	flaky := row(9, 6, 108, 3)
	lastTry := row(10, 6, 109, 3)
	lastTry.Attempts = maxAttempts - 1
	revoked := row(11, 8, 110, 3)
	revokedToo := row(12, 8, 111, 3) // same reader, later in the pass
	partRead := row(13, 9, 112, 3)   // a copy holding one part, finished
	partRead.OnePart = true
	partStarted := row(14, 9, 113, 2) // the same kind of copy, begun
	partStarted.OnePart = true

	store := &fakeStore{
		due: []dbq.ListDueHardcoverSendsRow{noAccount, off, kept, relink, unmatched, already, update,
			insert, flaky, lastTry, revoked, revokedToo, partRead, partStarted},
		finished: map[int64]dbq.FinishHardcoverSendParams{},
		deferred: map[int64]dbq.DeferHardcoverSendParams{},
	}
	hc := &fakeHC{
		held: map[int]providers.HardcoverUserBook{
			105: {ID: 55, StatusID: 3},
			106: {ID: 56, StatusID: 2},
		},
		errFor: map[int]error{
			108: fmt.Errorf("%w: HTTP 502", providers.ErrUnreachable),
			109: fmt.Errorf("%w: HTTP 502", providers.ErrUnreachable),
			110: fmt.Errorf("%w: invalid_token", providers.ErrHardcoverRefused),
		},
	}
	s := &Service{Q: store, HC: hc}
	rep := s.Pass(context.Background())

	state := func(id int64) string {
		if f, ok := store.finished[id]; ok {
			return f.State
		}
		if _, ok := store.deferred[id]; ok {
			return "waiting"
		}
		return "untouched"
	}
	want := map[int64]string{
		1: "skipped", 2: "skipped", 3: "skipped", 4: "waiting", 5: "waiting",
		6: "unchanged", 7: "sent", 8: "sent", 9: "waiting", 10: "failed", 11: "waiting", 12: "waiting",
		13: "skipped", 14: "sent",
	}
	for id, w := range want {
		if got := state(id); got != w {
			t.Errorf("send %d = %s, want %s", id, got, w)
		}
	}

	// Already held: nothing written. Held otherwise: updated in place, with the
	// edition. Not held: inserted.
	wantSets := []setCall{{56, 106, 1060, 5}, {0, 107, 1070, 2}, {0, 113, 1130, 2}}
	if fmt.Sprint(hc.sets) != fmt.Sprint(wantSets) {
		t.Errorf("writes = %v, want %v", hc.sets, wantSets)
	}
	if got := store.finished[6].HcUserBookID; got == nil || *got != 55 {
		t.Errorf("unchanged send records the row it found: %v", got)
	}
	if got := store.finished[8].HcUserBookID; got == nil || *got != 9107 {
		t.Errorf("inserted send records the new row: %v", got)
	}

	// Waiting for a link or a re-link is not a failed try; a Hardcover error is.
	if store.deferred[5].Counts || store.deferred[4].Counts || store.deferred[11].Counts {
		t.Error("waiting on the reader or the resolver counted as a failed try")
	}
	if !store.deferred[9].Counts || store.deferred[9].WaitSeconds != (2*time.Minute).Seconds() {
		t.Errorf("a failed try = %+v", store.deferred[9])
	}

	// A refused token marks that reader once, and their next row is held
	// without asking Hardcover again.
	if len(store.relinked) != 1 || store.relinked[0] != user(8) {
		t.Errorf("relinked = %v", store.relinked)
	}
	// Lookups: 105, 106, 107, 108, 109, 110, 113 — not 111, not 112.
	if hc.lookups != 7 {
		t.Errorf("Hardcover was asked %d times, want 7", hc.lookups)
	}
	if got := store.finished[13].Result; got != ReasonOnePart {
		t.Errorf("a finished part of a book: %q, want %q", got, ReasonOnePart)
	}
	if rep.Sent != 3 || rep.Unchanged != 1 || rep.Skipped != 4 || rep.Failed != 1 || rep.Waiting != 5 {
		t.Errorf("report = %+v", rep)
	}
}

// NOT YET IS NOT A FAILED TRY. A send refused because
// Hardcover is resting, or because the reader was asked to slow down, waits
// for the rest to end and keeps all its tries — even on its last one.
func TestARestIsWaitedOutWithoutSpendingATry(t *testing.T) {
	until := time.Now().Add(5 * time.Minute)
	rest := fmt.Errorf("%w: hardcover: %w", providers.ErrUnreachable,
		&courtesy.Resting{Host: "api.hardcover.app", Until: until, Why: "failed (HTTP 503)"})
	lastTry := row(1, 1, 100, 3)
	lastTry.Attempts = maxAttempts - 1
	store := &fakeStore{
		due:      []dbq.ListDueHardcoverSendsRow{lastTry},
		finished: map[int64]dbq.FinishHardcoverSendParams{},
		deferred: map[int64]dbq.DeferHardcoverSendParams{},
	}
	s := &Service{Q: store, HC: &fakeHC{errFor: map[int]error{100: rest}}}
	s.Pass(context.Background())

	if f, ok := store.finished[1]; ok {
		t.Fatalf("a rest gave up on the send: %+v", f)
	}
	w, ok := store.deferred[1]
	if !ok || w.Counts {
		t.Fatalf("a rest was counted as a failed try: %+v", w)
	}
	if w.WaitSeconds < (4*time.Minute).Seconds() || w.WaitSeconds > (5*time.Minute).Seconds() {
		t.Errorf("waited %vs, want until the rest ends (~300s)", w.WaitSeconds)
	}
}

func TestBackoffDoublesToACap(t *testing.T) {
	for n, want := range map[int]time.Duration{0: 2 * time.Minute, 1: 4 * time.Minute, 3: 16 * time.Minute, 20: 6 * time.Hour} {
		if got := backoff(n); got != want {
			t.Errorf("backoff(%d) = %v, want %v", n, got, want)
		}
	}
}
