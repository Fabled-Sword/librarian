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

const (
	// TokenPrefix marks a credential as an API token rather than a session.
	//
	// Not decoration. Sessions and API tokens live in different tables, and
	// without a prefix every request would have to be looked up in both — a
	// wasted query on whichever it is not, on the hottest path in the app. It
	// also makes a leaked string recognisable in a log or a paste as something
	// that needs revoking.
	TokenPrefix = "flt_"

	// ScopeRead may issue GET and HEAD. ScopeFull may do whatever its owner may.
	//
	// The point of read is that it is enforced HERE rather than trusted to the
	// caller — a credential handed to someone for diagnosis should not be able
	// to change the library even if whoever holds it is mistaken about what
	// they are doing.
	ScopeRead = "read"
	ScopeFull = "full"
)

// Credential describes HOW a request authenticated, not merely as whom.
//
// The scope has to travel with the user: a middleware that knows the caller but
// not what their credential may do cannot enforce a read-only token, and
// fetching the scope separately would be a second chance to forget.
type Credential struct {
	// Kind is "session" or "token".
	Kind string
	// Scope is empty for a session — a browser login carries whatever its owner
	// carries — and ScopeRead or ScopeFull for an API token.
	Scope string
}

const credentialCtxKey ctxKey = 1

// CredentialFrom returns how the request authenticated.
//
// Absent means no middleware ran, which is never a reason to grant anything.
func CredentialFrom(ctx context.Context) (Credential, bool) {
	c, ok := ctx.Value(credentialCtxKey).(Credential)
	return c, ok
}

// NewAPIToken returns the token to show the operator ONCE and the hash to store.
//
// The prefix is inside the hashed string, because the prefix is part of what
// arrives back on the next request — the same reasoning newToken records for
// hashing the encoded form rather than the raw bytes.
func NewAPIToken() (raw string, hash []byte, err error) {
	return mintToken(TokenPrefix, "api token")
}

// authenticateToken resolves an API token to its owner and scope.
func (s *Service) authenticateToken(r *http.Request, raw string) (dbq.User, Credential, bool) {
	row, err := s.q.GetAPITokenUser(r.Context(), hashToken(raw))
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && !httpx.ClientGone(r) {
			// A database failure denies, but it must be visible: otherwise an
			// outage presents to every client as "bad token" and sends someone
			// hunting a credential problem that does not exist. A lookup cut
			// short by the client hanging up is neither.
			s.logger.Error("auth: api token lookup failed", "err", err)
		}
		return dbq.User{}, Credential{}, false
	}

	// Lazily, and only when it would change anything — see TouchAPIToken. A
	// failure here must not deny a request that has already authenticated.
	if !row.LastUsedAt.Valid || time.Since(row.LastUsedAt.Time) > time.Minute {
		if err := s.q.TouchAPIToken(r.Context(), row.TokenID); err != nil {
			s.logger.Warn("auth: could not stamp api token use", "err", err)
		}
	}
	return row.User, Credential{Kind: "token", Scope: row.Scope}, true
}

// refuseWrite denies a write attempted with a read-only credential.
//
// Method-based, and that is the whole enforcement: every mutating endpoint in
// this app is a POST, PUT, PATCH or DELETE, and every read is a GET. Listing
// the endpoints instead would be a list to forget to update.
//
// OPTIONS is allowed because it asks what may be done rather than doing it.
func refuseWrite(w http.ResponseWriter, r *http.Request, c Credential) bool {
	if c.Scope != ScopeRead {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden,
		"This API token is read-only.")
	return true
}

// RequireSession is RequireUser plus "not with an API token".
//
// It guards the token surface itself. Without it a leaked full-scope token
// could mint more tokens, and revoking the one you know about would not end the
// access — the holder simply issues another. Managing credentials is something
// you do while signed in.
func (s *Service) RequireSession(next http.Handler) http.Handler {
	return s.admitted(next, func(w http.ResponseWriter, r *http.Request, _ dbq.User, cred Credential) bool {
		if cred.Kind != "session" {
			httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden,
				"API tokens are managed from a signed-in session, not with a token.")
			return false
		}
		return true
	})
}

// isAPIToken reports whether a credential string is an API token rather than a
// session. Kept beside the prefix so the two cannot drift apart.
func isAPIToken(raw string) bool { return strings.HasPrefix(raw, TokenPrefix) }
