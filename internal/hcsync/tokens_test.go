package hcsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/secret"
)

type tokenStore struct {
	row      dbq.GetHardcoverAccountAuthRow
	stored   []dbq.StoreRefreshedHardcoverTokensParams
	relinked int
	// raced makes the compare-and-swap miss, as if another refresh landed.
	raced *dbq.GetHardcoverAccountAuthRow
}

func (f *tokenStore) GetHardcoverAccountAuth(context.Context, pgtype.UUID) (dbq.GetHardcoverAccountAuthRow, error) {
	return f.row, nil
}

func (f *tokenStore) StoreRefreshedHardcoverTokens(_ context.Context, a dbq.StoreRefreshedHardcoverTokensParams) (int64, error) {
	f.stored = append(f.stored, a)
	if f.raced != nil {
		f.row = *f.raced
		return 0, nil
	}
	if a.SpentRefreshToken != f.row.RefreshToken {
		return 0, nil
	}
	f.row.AccessToken, f.row.RefreshToken, f.row.ExpiresAt = a.AccessToken, a.RefreshToken, a.ExpiresAt
	return 1, nil
}

func (f *tokenStore) MarkHardcoverAccountRelink(context.Context, dbq.MarkHardcoverAccountRelinkParams) error {
	f.relinked++
	return nil
}

type refresher struct {
	calls []string
	err   error
}

func (r *refresher) HardcoverRefresh(_ context.Context, _, refresh string) (providers.HardcoverTokens, error) {
	r.calls = append(r.calls, refresh)
	if r.err != nil {
		return providers.HardcoverTokens{}, r.err
	}
	n := len(r.calls)
	return providers.HardcoverTokens{
		AccessToken: fmt.Sprintf("at-%d", n), RefreshToken: fmt.Sprintf("rt-%d", n), ExpiresIn: 7 * 24 * time.Hour,
	}, nil
}

// A signed-in reader's token is renewed before it runs out, the new pair kept
// before it is used, and a refresh token never spent twice.
func TestTokensRenewASignInBeforeItRunsOut(t *testing.T) {
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) pgtype.Timestamptz { return pgtype.Timestamptz{Time: now.Add(d), Valid: true} }
	user := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	ctx := context.Background()
	newTokens := func(row dbq.GetHardcoverAccountAuthRow, hc *refresher) (*Tokens, *tokenStore) {
		st := &tokenStore{row: row}
		return &Tokens{Q: st, HC: hc, Now: func() time.Time { return now },
			ClientID: func(context.Context) string { return "client-1" }}, st
	}

	// A pasted token is handed out as it is.
	hc := &refresher{}
	tk, _ := newTokens(dbq.GetHardcoverAccountAuthRow{Method: "token", AccessToken: "pat", State: "ok"}, hc)
	if got, err := tk.For(ctx, user); got != "pat" || err != nil || len(hc.calls) != 0 {
		t.Errorf("pasted = %q %v, refreshes %v", got, err, hc.calls)
	}

	// Days left: no refresh.
	tk, _ = newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(3 * 24 * time.Hour), State: "ok"}, hc)
	if got, _ := tk.For(ctx, user); got != "at-0" || len(hc.calls) != 0 {
		t.Errorf("fresh = %q, refreshes %v", got, hc.calls)
	}

	// Under a day left: refreshed once, the new pair stored against the spent
	// token, and the next ask uses the new pair without refreshing again.
	tk, st := newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(2 * time.Hour), State: "ok"}, hc)
	if got, err := tk.For(ctx, user); got != "at-1" || err != nil {
		t.Fatalf("near expiry = %q %v", got, err)
	}
	if len(st.stored) != 1 || st.stored[0].SpentRefreshToken != "rt-0" || st.stored[0].RefreshToken != "rt-1" ||
		!st.stored[0].ExpiresAt.Time.Equal(now.Add(7*24*time.Hour)) {
		t.Errorf("stored = %+v", st.stored)
	}
	if got, _ := tk.For(ctx, user); got != "at-1" || len(hc.calls) != 1 {
		t.Errorf("after refreshing = %q, refreshes %v", got, hc.calls)
	}

	// Another refresh landed first: theirs is used, ours is not stored over it.
	hc = &refresher{}
	tk, st = newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(time.Hour), State: "ok"}, hc)
	st.raced = &dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-theirs", RefreshToken: "rt-theirs",
		ExpiresAt: at(7 * 24 * time.Hour), State: "ok"}
	if got, _ := tk.For(ctx, user); got != "at-theirs" {
		t.Errorf("lost the race = %q, want the stored pair", got)
	}

	// Refused: the reader signs in again.
	hc = &refresher{err: fmt.Errorf("%w: invalid_grant", providers.ErrHardcoverRefused)}
	tk, st = newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(time.Hour), State: "ok"}, hc)
	if _, err := tk.For(ctx, user); !errors.Is(err, providers.ErrHardcoverRefused) || st.relinked != 1 {
		t.Errorf("refused = %v, relinked %d", err, st.relinked)
	}

	// Hardcover down: the old token carries on while it lasts, and not after.
	hc = &refresher{err: fmt.Errorf("%w: HTTP 502", providers.ErrUnreachable)}
	tk, _ = newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(time.Hour), State: "ok"}, hc)
	if got, err := tk.For(ctx, user); got != "at-0" || err != nil {
		t.Errorf("down, still good = %q %v", got, err)
	}
	tk, _ = newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(-time.Hour), State: "ok"}, hc)
	if _, err := tk.For(ctx, user); !errors.Is(err, providers.ErrUnreachable) {
		t.Errorf("down, expired = %v", err)
	}

	// Already waiting on the reader: no token, no call.
	hc = &refresher{}
	tk, _ = newTokens(dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: "at-0", RefreshToken: "rt-0",
		ExpiresAt: at(time.Hour), State: "relink"}, hc)
	if _, err := tk.For(ctx, user); !errors.Is(err, providers.ErrHardcoverRefused) || len(hc.calls) != 0 {
		t.Errorf("relink = %v, refreshes %v", err, hc.calls)
	}
}

// Sealed at rest: the pair is opened to talk to Hardcover, the refreshed pair
// is stored sealed, and the swap still compares the stored value it read.
// A pair this server can no longer open asks the reader to sign in again.
func TestTokensAreStoredSealed(t *testing.T) {
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	user := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	owner := db.UUIDString(user)
	ctx := context.Background()
	keys := func(fill byte) secret.Keys {
		k, err := secret.NewKeys(bytes.Repeat([]byte{fill}, 32))
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	mine := keys(1)
	access, refresh, err := mine.SealHardcover(owner, "at-0", "rt-0")
	if err != nil {
		t.Fatal(err)
	}
	row := dbq.GetHardcoverAccountAuthRow{Method: "device", AccessToken: access, RefreshToken: refresh,
		ExpiresAt: pgtype.Timestamptz{Time: now.Add(time.Hour), Valid: true}, State: "ok"}

	hc := &refresher{}
	st := &tokenStore{row: row}
	tk := &Tokens{Q: st, HC: hc, Keys: mine, Now: func() time.Time { return now },
		ClientID: func(context.Context) string { return "client-1" }}
	if got, err := tk.For(ctx, user); got != "at-1" || err != nil {
		t.Fatalf("For = %q %v, want the refreshed token in the clear", got, err)
	}
	if len(hc.calls) != 1 || hc.calls[0] != "rt-0" {
		t.Errorf("refreshed with %v, want the opened refresh token", hc.calls)
	}
	stored := st.stored[0]
	if stored.SpentRefreshToken != refresh {
		t.Error("the swap compared something other than the stored, sealed refresh token")
	}
	if !secret.Sealed(stored.AccessToken) || !secret.Sealed(stored.RefreshToken) {
		t.Errorf("refreshed pair stored in the clear: %+v", stored)
	}

	// Sealed under another server's key.
	st = &tokenStore{row: row}
	tk = &Tokens{Q: st, HC: &refresher{}, Keys: keys(2), Now: func() time.Time { return now }}
	if _, err := tk.For(ctx, user); !errors.Is(err, providers.ErrHardcoverRefused) || st.relinked != 1 {
		t.Errorf("unreadable pair = %v, relinked %d; want the reader asked to sign in again", err, st.relinked)
	}
}
