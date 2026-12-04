package hcsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/secret"
)

// TOKENS.
//
// A reader who signed in with the device grant holds an access token that
// lasts a week and a refresh token that lasts six months. Tokens.For hands
// out a working access token, refreshing it when it has under a day left.
//
// THE REFRESH TOKEN IS GOOD ONCE. Hardcover rotates it on every use, and
// spending one twice revokes the whole chain — the reader would have to sign
// in again. So:
//
//   - every refresh in this process goes through one lock, so the API's
//     "check again" and the sender can never refresh the same reader at once;
//   - the new pair is stored before the new access token is handed to anyone,
//     and only if the refresh token spent is still the stored one — if it is
//     not, someone else already refreshed, and theirs is used. The pair is
//     stored sealed (Keys), and that check compares the stored, sealed
//     value as it was read, so sealing does not change what it compares.
//
// A pasted personal token has no refresh token and is handed out as it is.

// refreshAhead is how long before expiry a token is refreshed.
const refreshAhead = 24 * time.Hour

// TokenStore is the account rows Tokens reads and writes.
type TokenStore interface {
	GetHardcoverAccountAuth(ctx context.Context, userID pgtype.UUID) (dbq.GetHardcoverAccountAuthRow, error)
	StoreRefreshedHardcoverTokens(ctx context.Context, arg dbq.StoreRefreshedHardcoverTokensParams) (int64, error)
	MarkHardcoverAccountRelink(ctx context.Context, arg dbq.MarkHardcoverAccountRelinkParams) error
}

var _ TokenStore = (*dbq.Queries)(nil)

// Refresher spends a refresh token.
type Refresher interface {
	HardcoverRefresh(ctx context.Context, clientID, refreshToken string) (providers.HardcoverTokens, error)
}

// Tokens hands out readers' Hardcover access tokens. One per process, shared
// by everything that talks to Hardcover as a reader.
type Tokens struct {
	Q  TokenStore
	HC Refresher
	// ClientID is the hardcover.client_id setting, read when a refresh needs it.
	ClientID func(ctx context.Context) string
	Now      func() time.Time
	Logger   *slog.Logger
	// Keys opens the stored token pair and seals a refreshed one.
	Keys secret.Keys

	mu sync.Mutex
}

// For is a working access token for the reader, or ErrHardcoverRefused when
// they need to sign in again.
func (t *Tokens) For(ctx context.Context, user pgtype.UUID) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	row, err := t.Q.GetHardcoverAccountAuth(ctx, user)
	if err != nil {
		return "", err
	}
	if row.State == "relink" {
		return "", fmt.Errorf("%w: waiting for the reader to sign in again", providers.ErrHardcoverRefused)
	}
	access, refresh, err := t.Keys.OpenHardcover(db.UUIDString(user), row.AccessToken, row.RefreshToken)
	if errors.Is(err, secret.ErrUnreadable) {
		// Sealed under a key this server no longer has: only signing in again
		// gives it a token it can read.
		t.relink(ctx, user, "This server can no longer read your Hardcover sign-in. Connect again to carry on.")
		return "", fmt.Errorf("%w: %w", providers.ErrHardcoverRefused, err)
	}
	if err != nil {
		return "", err
	}
	now := time.Now()
	if t.Now != nil {
		now = t.Now()
	}
	if row.Method != "device" || refresh == "" ||
		(row.ExpiresAt.Valid && row.ExpiresAt.Time.After(now.Add(refreshAhead))) {
		return access, nil
	}
	clientID := ""
	if t.ClientID != nil {
		clientID = t.ClientID(ctx)
	}
	stillGood := row.ExpiresAt.Valid && row.ExpiresAt.Time.After(now)
	if clientID == "" {
		// The app's id was removed from settings. The token works until it
		// expires; after that the reader signs in again.
		if stillGood {
			return access, nil
		}
		return "", fmt.Errorf("%w: expired, and no Hardcover app is set to renew it", providers.ErrHardcoverRefused)
	}

	fresh, err := t.HC.HardcoverRefresh(ctx, clientID, refresh)
	switch {
	case errors.Is(err, providers.ErrHardcoverRefused):
		t.relink(ctx, user, "Hardcover no longer accepts this sign-in. Connect again to carry on.")
		return "", err
	case err != nil:
		// Hardcover did not answer. The old token carries on while it lasts.
		if stillGood {
			return access, nil
		}
		return "", err
	}

	sealedAccess, sealedRefresh, err := t.Keys.SealHardcover(db.UUIDString(user), fresh.AccessToken, fresh.RefreshToken)
	var n int64
	if err == nil {
		n, err = t.Q.StoreRefreshedHardcoverTokens(ctx, dbq.StoreRefreshedHardcoverTokensParams{
			UserID: user, AccessToken: sealedAccess, RefreshToken: sealedRefresh,
			ExpiresAt: pgtype.Timestamptz{Time: now.Add(fresh.ExpiresIn), Valid: true},
			// The stored value as it was read: still there unless someone
			// else refreshed first.
			SpentRefreshToken: row.RefreshToken, Scope: fresh.Scope,
		})
	}
	if err != nil {
		// The refresh token we spent is gone and the new one was not kept:
		// this reader will have to sign in again. Said loudly, because it is
		// the one way this file can lose a sign-in.
		t.log().Error("hcsync: a refreshed Hardcover sign-in could not be stored", "error", err)
		return "", err
	}
	if n == 0 {
		// Someone else refreshed first; theirs is the stored pair.
		again, err := t.Q.GetHardcoverAccountAuth(ctx, user)
		if err != nil {
			return "", err
		}
		theirs, _, err := t.Keys.OpenHardcover(db.UUIDString(user), again.AccessToken, again.RefreshToken)
		return theirs, err
	}
	return fresh.AccessToken, nil
}

// relink marks the reader's account as needing them to sign in again, with
// the reason they are shown.
func (t *Tokens) relink(ctx context.Context, user pgtype.UUID, problem string) {
	if err := t.Q.MarkHardcoverAccountRelink(ctx, dbq.MarkHardcoverAccountRelinkParams{
		UserID: user, Problem: problem,
	}); err != nil {
		t.log().Warn("hcsync: could not mark an account for signing in again", "error", err)
	}
}

func (t *Tokens) log() *slog.Logger {
	if t.Logger == nil {
		return slog.Default()
	}
	return t.Logger
}
