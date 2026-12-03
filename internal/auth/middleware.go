package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

type ctxKey int

const userCtxKey ctxKey = iota

// UserFrom returns the authenticated user a middleware put in the context.
//
// Handlers behind RequireUser or RequireAdmin can rely on ok being true; the
// boolean exists for handlers that are reachable both ways. Never authorise on
// the absence of a user — an endpoint that treats "no user" as "the operator"
// is the failure access scoping prevents.
func UserFrom(ctx context.Context) (dbq.User, bool) {
	u, ok := ctx.Value(userCtxKey).(dbq.User)
	return u, ok
}

// tokenFrom pulls the credential out of a request: cookie first, then bearer.
//
// Cookie first because a browser sends it on every request and is the common
// case. The bearer form carries either a session or an API token, told apart by
// TokenPrefix — see authenticate.
func tokenFrom(r *http.Request) string {
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		return c.Value
	}
	h := r.Header.Get("Authorization")
	if after, ok := strings.CutPrefix(h, "Bearer "); ok {
		return strings.TrimSpace(after)
	}
	return ""
}

// authenticate resolves a request to a user AND to how they proved it,
// renewing a session that has gone longer than touchInterval without a write.
//
// The two credential kinds live in different tables, so the prefix decides
// which one to ask. Trying both would put a guaranteed-miss query on every
// request; branching also means a session token can never be accepted where an
// API token was presented, or the reverse.
func (s *Service) authenticate(r *http.Request) (dbq.User, Credential, bool) {
	raw := tokenFrom(r)
	if raw == "" {
		return dbq.User{}, Credential{}, false
	}
	if isAPIToken(raw) {
		return s.authenticateToken(r, raw)
	}
	hash := hashToken(raw)

	row, err := s.q.GetSessionUser(r.Context(), hash)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && !httpx.ClientGone(r) {
			// A database failure is not an authentication failure, but it must
			// still deny — and it must be visible, because otherwise a
			// service-wide outage presents to every user as "wrong password".
			// A lookup cut short by the client hanging up is neither.
			s.logger.Error("auth: session lookup failed", "err", err)
		}
		return dbq.User{}, Credential{}, false
	}

	if row.LastSeenAt.Valid && time.Since(row.LastSeenAt.Time) > touchInterval {
		s.renew(r, hash, row.CreatedAt.Time, row.ExpiresAt.Time)
	}
	// No scope: a browser login carries whatever its owner carries. Scope is a
	// property of an ISSUED credential, not of a person.
	return row.User, Credential{Kind: "session"}, true
}

// RequireUser rejects anonymous requests.
func (s *Service) RequireUser(next http.Handler) http.Handler {
	return s.admitted(next, func(w http.ResponseWriter, r *http.Request, _ dbq.User, cred Credential) bool {
		// A read-only token stops here rather than at each endpoint, so no new
		// mutating route can be added that forgets to check.
		return !refuseWrite(w, r, cred)
	})
}

// admitted is every guard's shape: authenticate, answer 401 to anyone who is
// not signed in, let admit refuse the rest (it writes its own answer when it
// returns false), and serve next with the user and their credential on the
// context. The guards differ only in admit.
func (s *Service) admitted(next http.Handler, admit func(http.ResponseWriter, *http.Request, dbq.User, Credential) bool) http.Handler {
	return s.admittedBy(next, s.authenticate, signInToContinue, admit)
}

// admittedBy is admitted with its own way of signing in and its own 401: the
// reading-app guard (readingapp.go) signs in by HTTP Basic and has to answer
// with a Basic challenge, or the app never asks for a password.
func (s *Service) admittedBy(
	next http.Handler,
	authn func(*http.Request) (dbq.User, Credential, bool),
	unauthorized func(http.ResponseWriter, *http.Request),
	admit func(http.ResponseWriter, *http.Request, dbq.User, Credential) bool,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, cred, ok := authn(r)
		if !ok && httpx.ClientGone(r) {
			// Nobody is there to be told to sign in, and a 401 in the log
			// would read as a credential that failed.
			httpx.WriteClientGone(w)
			return
		}
		if !ok {
			unauthorized(w, r)
			return
		}
		if !admit(w, r, user, cred) {
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, user)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, credentialCtxKey, cred)))
	})
}

func signInToContinue(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeUnauthorized, "Sign in to continue.")
}

// RequireAdmin rejects anonymous requests with 401 and non-admins with 403.
//
// It authenticates itself rather than being stacked behind RequireUser,
// because the two statuses have to be distinguishable and a wrapper can only
// see that the inner middleware refused, not why.
//
// The distinction is deliberate and is NOT an information leak: 403 tells the
// caller their own account lacks a privilege, which they are entitled to know.
// Collapsing both to 404 is the right move for library-scoped resources — where
// "not yours" must be indistinguishable from "does not exist" — and the wrong
// one here, where the resource is the admin surface itself and its existence is
// not a secret.
func (s *Service) RequireAdmin(next http.Handler) http.Handler {
	return s.admitted(next, func(w http.ResponseWriter, r *http.Request, user dbq.User, cred Credential) bool {
		if !user.IsAdmin {
			httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden,
				"This needs an administrator account.")
			return false
		}
		// Admin does not lift the scope. A read-only token held by an
		// administrator is still read-only — otherwise the one credential most
		// worth restricting would be the one restriction does not reach.
		return !refuseWrite(w, r, cred)
	})
}
