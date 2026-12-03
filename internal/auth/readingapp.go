package auth

import (
	"net/http"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// ReadingAppRealm is what a reading app shows when it asks for a username and
// password.
const ReadingAppRealm = "Fabled Librarian"

// RequireReadingApp guards the OPDS catalogue, which e-reader apps (KOReader,
// Moon+ Reader, Thorium) read.
//
// Those apps sign in only with HTTP Basic: a username and a password, sent on
// every request. The password here is a READ-ONLY API TOKEN of that user, never
// the account password, so the app never holds the real password, and the
// token can be revoked on its own from the reader's account page. A full-scope
// token is refused: it could change the library, and an app that only reads
// has no use for that.
//
// A browser's session cookie or a bearer token is accepted too, so the web UI
// can open the feed.
//
// A request with no credentials gets the Basic challenge and is not counted:
// apps ask once without them to learn that a password is wanted. A wrong
// username or token counts as a failed sign-in from the address, as a wrong
// password does. A working token is never refused for a block on its
// address, just as sessions and tokens already held are not.
func (s *Service) RequireReadingApp(next http.Handler) http.Handler {
	return s.admittedBy(next, s.authenticateReadingApp, basicChallenge,
		func(w http.ResponseWriter, r *http.Request, _ dbq.User, cred Credential) bool {
			return !refuseWrite(w, r, cred)
		})
}

// authenticateReadingApp is Basic when the request carries it, and the app's
// usual sign-in (cookie or bearer) when it does not.
func (s *Service) authenticateReadingApp(r *http.Request) (dbq.User, Credential, bool) {
	username, password, basic := r.BasicAuth()
	if !basic {
		return s.authenticate(r)
	}
	user, cred, ok := s.readingAppToken(r, username, password)
	if !ok && !httpx.ClientGone(r) {
		s.pauseLikeACompare(r.Context())
		s.recordFailure(r.Context(), s.ClientAddr(r), "")
	}
	return user, cred, ok
}

// readingAppToken resolves a Basic sign-in: the password must be a live,
// read-only API token, and the username must be its owner's.
//
// The username is checked although the token alone names its owner: an app's
// sign-in screen shows the username, and a token pasted under the wrong
// account must fail rather than quietly read someone else's shelf.
func (s *Service) readingAppToken(r *http.Request, username, password string) (dbq.User, Credential, bool) {
	password = strings.TrimSpace(password)
	if !isAPIToken(password) {
		return dbq.User{}, Credential{}, false
	}
	user, cred, ok := s.authenticateToken(r, password)
	if !ok || cred.Scope != ScopeRead {
		return dbq.User{}, Credential{}, false
	}
	if !strings.EqualFold(strings.TrimSpace(username), user.Username) {
		return dbq.User{}, Credential{}, false
	}
	return user, cred, true
}

// basicChallenge is the 401 that makes a reading app ask for a username and
// password. Without the WWW-Authenticate header the app shows an error
// instead of a sign-in screen.
func basicChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", `Basic realm="`+ReadingAppRealm+`", charset="UTF-8"`)
	httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeUnauthorized,
		"Sign in with your username, and a reading-app token from your account page as the password.")
}
