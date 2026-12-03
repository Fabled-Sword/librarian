package auth

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/sched"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// GUESSING A PASSWORD. A hard limit that blocks only NEW sign-ins: a blocked
// attempt is answered exactly like a wrong password, so an attacker cannot
// tell the two apart; it is kept by address, not by username; and it never
// touches a session or token already held, such as the phone app's.
//
// So, by address (read through the trusted hop count):
//
//   - Each failed sign-in is counted. Enough of them inside the window block
//     the address for a while. Both numbers and the length are Settings.
//   - A blocked address is answered exactly as a wrong password is, after as
//     long as a real check takes — and its password is never checked, so the
//     right one does not get it in either.
//   - Only sign-in is blocked. RequireUser never asks; a session or a token
//     already held, from the same address, carries on.
//   - The admin sees blocked addresses in Settings, and can let one back in.
//
// Not by username, on purpose: a username block lets a stranger keep the owner
// out of their own server, and a locked-out person on an instance like this
// asks the one person who runs it.
//
// Counted in Postgres rather than in memory, so a block holds across replicas
// and restarts and the admin's Unblock is immediate everywhere. A sign-in is a
// human-scale event; the writes are affordable.

// signInBlocked says whether the address may not sign in now.
func (s *Service) signInBlocked(ctx context.Context, address string) (bool, error) {
	if _, err := s.q.SignInBlockedUntil(ctx, address); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// recordFailure counts one failed sign-in from the address, and blocks it when
// that reaches the limit. account is the username tried when it names an
// account, ” otherwise — a name that is not an account may be somebody's
// password typed in the wrong box, and is never written down.
//
// Failures here are logged and swallowed: the person is told their password is
// wrong either way, and a counting error must not turn into a different answer.
func (s *Service) recordFailure(ctx context.Context, address, account string) {
	window, err := s.settings.Duration(ctx, settings.KeyBlockWindow)
	if err != nil {
		s.logger.Warn("auth: could not read the sign-in window", "err", err)
		return
	}
	row, err := s.q.RecordSignInFailure(ctx, dbq.RecordSignInFailureParams{
		Address:       address,
		Account:       account,
		WindowSeconds: window.Seconds(),
	})
	if err != nil {
		s.logger.Warn("auth: could not count a failed sign-in", "err", err)
		return
	}
	if row.Blocked {
		return
	}
	after, err := s.settings.Int(ctx, settings.KeyBlockAfter)
	if err != nil {
		s.logger.Warn("auth: could not read the sign-in limit", "err", err)
		return
	}
	if int(row.Failures) < after {
		return
	}
	length, err := s.settings.Duration(ctx, settings.KeyBlockFor)
	if err != nil {
		s.logger.Warn("auth: could not read how long to block", "err", err)
		return
	}
	if err := s.q.BlockSignIns(ctx, dbq.BlockSignInsParams{
		Address: address, BlockSeconds: length.Seconds(),
	}); err != nil {
		s.logger.Warn("auth: could not block an address", "err", err)
		return
	}
	s.logger.Warn("auth: blocked new sign-ins from an address after repeated wrong passwords",
		"address", address, "failures", row.Failures, "for", length.String())
}

// forgetFailures starts an address's count again after a sign-in that worked.
func (s *Service) forgetFailures(ctx context.Context, address string) {
	if err := s.q.ForgetSignInFailures(ctx, address); err != nil {
		s.logger.Warn("auth: could not clear an address's failed sign-ins", "err", err)
	}
}

// pauseLikeACompare waits as long as a password check takes, without doing
// one. A blocked address answers no faster than a wrong password, and a
// guesser hammering a blocked address costs the server a timer, not a bcrypt.
func (s *Service) pauseLikeACompare(ctx context.Context) {
	s.dummy()
	_ = sched.Sleep(ctx, s.compareCost)
}

// ---------- the admin's list ----------

// BlockRoutes returns the admin-only /api/sign-in-blocks subtree.
func (s *Service) BlockRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.RequireAdmin)
	r.Get("/", s.handleListBlocks)
	r.Delete("/{address}", s.handleUnblock)
	return r
}

// signInBlock is one blocked address as the admin reads it.
type signInBlock struct {
	Address string `json:"address"`
	// Failures is the count since its window began, including what was tried
	// while blocked.
	Failures int32 `json:"failures"`
	// Usernames are the accounts tried. UnknownNames counts the rest, never
	// written down (see recordFailure).
	Usernames     []string `json:"usernames"`
	UnknownNames  int32    `json:"unknown_names"`
	FirstFailedAt string   `json:"first_failed_at"`
	LastFailedAt  string   `json:"last_failed_at"`
	BlockedAt     string   `json:"blocked_at,omitempty"`
	BlockedUntil  string   `json:"blocked_until,omitempty"`
	// Active is blocked now, rather than within the last week.
	Active bool `json:"active"`
}

func (s *Service) handleListBlocks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListSignInBlocks(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: list sign-in blocks", err)
		return
	}
	out := make([]signInBlock, 0, len(rows))
	for _, row := range rows {
		names := row.Usernames
		if names == nil {
			names = []string{}
		}
		out = append(out, signInBlock{
			Address:       row.Address,
			Failures:      row.Failures,
			Usernames:     names,
			UnknownNames:  row.UnknownNames,
			FirstFailedAt: stampOf(row.WindowStartedAt),
			LastFailedAt:  stampOf(row.LastFailedAt),
			BlockedAt:     stampOf(row.BlockedAt),
			BlockedUntil:  stampOf(row.BlockedUntil),
			Active:        row.Active,
		})
	}
	httpx.WritePage(w, out, "")
}

// handleUnblock lets an address sign in again at once, with its count gone.
// 204 whether or not it was blocked: either way it is not blocked now.
func (s *Service) handleUnblock(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if _, err := s.q.UnblockSignIns(r.Context(), address); err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: unblock an address", err)
		return
	}
	s.logger.Info("auth: an admin unblocked sign-ins from an address", "address", address)
	w.WriteHeader(http.StatusNoContent)
}
