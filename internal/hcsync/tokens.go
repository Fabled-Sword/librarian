package hcsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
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
//     not, someone else already refreshed, and theirs is used.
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
	now := time.Now()
	if t.Now != nil {
		now = t.Now()
	}
	if row.Method != "device" || row.RefreshToken == "" ||
		(row.ExpiresAt.Valid && row.ExpiresAt.Time.After(now.Add(refreshAhead))) {
		return row.AccessToken, nil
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
			return row.AccessToken, nil
		}
		return "", fmt.Errorf("%w: expired, and no Hardcover app is set to renew it", providers.ErrHardcoverRefused)
	}

	fresh, err := t.HC.HardcoverRefresh(ctx, clientID, row.RefreshToken)
	switch {
	case errors.Is(err, providers.ErrHardcoverRefused):
		if mErr := t.Q.MarkHardcoverAccountRelink(ctx, dbq.MarkHardcoverAccountRelinkParams{
			UserID:  user,
			Problem: "Hardcover no longer accepts this sign-in. Connect again to carry on.",
		}); mErr != nil {
			t.log().Warn("hcsync: could not mark an account for signing in again", "error", mErr)
		}
		return "", err
	case err != nil:
		// Hardcover did not answer. The old token carries on while it lasts.
		if stillGood {
			return row.AccessToken, nil
		}
		return "", err
	}

	n, err := t.Q.StoreRefreshedHardcoverTokens(ctx, dbq.StoreRefreshedHardcoverTokensParams{
		UserID: user, AccessToken: fresh.AccessToken, RefreshToken: fresh.RefreshToken,
		ExpiresAt:         pgtype.Timestamptz{Time: now.Add(fresh.ExpiresIn), Valid: true},
		SpentRefreshToken: row.RefreshToken, Scope: fresh.Scope,
	})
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
		return again.AccessToken, nil
	}
	return fresh.AccessToken, nil
}

func (t *Tokens) log() *slog.Logger {
	if t.Logger == nil {
		return slog.Default()
	}
	return t.Logger
}
