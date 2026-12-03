package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/httpx"
)

func TestASessionTokenIsUniqueAndStoredOnlyAsItsHash(t *testing.T) {
	seen := make(map[string]bool, 128)
	for i := 0; i < 128; i++ {
		raw, hash, err := newToken()
		if err != nil {
			t.Fatalf("newToken: %v", err)
		}
		if seen[raw] {
			t.Fatal("newToken returned a duplicate — the source of randomness is broken")
		}
		seen[raw] = true

		// What is stored is the SHA-256 of the ENCODED token, never the token:
		// that string is what comes back on the next request, and the sessions
		// already in the database were stored this way. If it ever diverges,
		// every session stops resolving with no error anywhere.
		if want := sha256.Sum256([]byte(raw)); !bytes.Equal(hash, want[:]) || !bytes.Equal(hashToken(raw), want[:]) {
			t.Fatal("the stored hash is not the SHA-256 of the token as presented")
		}
	}
}

func TestValidateRegistration(t *testing.T) {
	ok := registerRequest{Username: "alex", DisplayName: "Alex", Password: "a good long passphrase"}

	tests := []struct {
		name  string
		req   registerRequest
		field string // the field expected to fail, "" for none
	}{
		{"accepts a reasonable account", ok, ""},
		{"rejects a short username", withUsername(ok, "ab"), "username"},
		{"rejects a long username", withUsername(ok, strings.Repeat("a", 33)), "username"},
		{"rejects punctuation in a username", withUsername(ok, "alex@home"), "username"},
		{"accepts dots dashes underscores", withUsername(ok, "b.v-d_1"), ""},
		{"rejects a short password", withPassword(ok, "short"), "password"},
		// bcrypt truncates silently at 72 bytes. Accepting a longer password
		// means a password whose tail does nothing, which nobody could tell
		// from the outside.
		{"rejects a password past bcrypt's 72-byte limit", withPassword(ok, strings.Repeat("x", 73)), "password"},
		{"accepts exactly 72", withPassword(ok, strings.Repeat("x", 72)), ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fields := validateRegistration(tc.req)
			if tc.field == "" {
				if len(fields) != 0 {
					t.Fatalf("expected no problems, got %v", fields)
				}
				return
			}
			if _, ok := fields[tc.field]; !ok {
				t.Fatalf("expected a problem on %q, got %v", tc.field, fields)
			}
		})
	}
}

func TestValidateRegistrationReportsEveryProblemAtOnce(t *testing.T) {
	// A form that reveals one problem per submission is a form people fill in
	// four times.
	fields := validateRegistration(registerRequest{Username: "a", DisplayName: "", Password: "x"})
	if len(fields) < 3 {
		t.Fatalf("expected username, password and display_name to all be reported, got %v", fields)
	}
}

func TestLimiterAllowsUpToTheLimitThenRefuses(t *testing.T) {
	l := newLimiter(3, time.Minute)
	for i := 1; i <= 3; i++ {
		if ok, _ := l.allow("10.0.0.1"); !ok {
			t.Fatalf("attempt %d was refused, limit is 3", i)
		}
	}
	ok, retry := l.allow("10.0.0.1")
	if ok {
		t.Fatal("the fourth attempt was allowed past a limit of 3")
	}
	if retry <= 0 {
		t.Fatal("a refusal must say how long to wait — a retry with no deadline is unusable")
	}
	// Budgets are per key, so one noisy address cannot lock everybody else out.
	if ok, _ := l.allow("10.0.0.2"); !ok {
		t.Fatal("a different address was refused because of the first one")
	}
}

func TestLimiterSweepDropsExpiredWindowsOnly(t *testing.T) {
	l := newLimiter(1, time.Minute)
	l.allow("stale")
	l.allow("fresh")
	l.counts["stale"].reset = time.Now().Add(-time.Second)

	l.sweep(time.Now())

	if _, ok := l.counts["stale"]; ok {
		t.Fatal("an expired window survived the sweep — the map grows without bound")
	}
	if _, ok := l.counts["fresh"]; !ok {
		t.Fatal("a live window was swept, which resets somebody's budget early")
	}
}

func TestTokenFromPrefersCookieThenBearer(t *testing.T) {
	t.Run("cookie", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: "from-cookie"})
		if got := tokenFrom(r); got != "from-cookie" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("bearer", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer from-header")
		if got := tokenFrom(r); got != "from-header" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("ignores a non-bearer scheme", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
		if got := tokenFrom(r); got != "" {
			t.Fatalf("Basic credentials were accepted as a session token: %q", got)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if got := tokenFrom(r); got != "" {
			t.Fatalf("got %q", got)
		}
	})
}

func TestTruncateBoundsAttackerControlledHeaders(t *testing.T) {
	if got := truncate(strings.Repeat("u", 600), 512); len(got) != 512 {
		t.Fatalf("got %d bytes, want 512", len(got))
	}
	if got := truncate("short", 512); got != "short" {
		t.Fatalf("a short value was altered: %q", got)
	}
}

func withUsername(r registerRequest, u string) registerRequest { r.Username = u; return r }
func withPassword(r registerRequest, p string) registerRequest { r.Password = p; return r }

// TestAPITokenIsRecognisableAndHashesWithItsPrefix guards the two things the
// prefix is load-bearing for: telling a token from a session before either
// table is queried, and hashing what actually arrives on the wire.
func TestAPITokenIsRecognisableAndHashesWithItsPrefix(t *testing.T) {
	raw, hash, err := NewAPIToken()
	if err != nil {
		t.Fatalf("NewAPIToken: %v", err)
	}
	if !strings.HasPrefix(raw, TokenPrefix) {
		t.Fatalf("token %q carries no prefix; authenticate would look it up as a session", raw)
	}
	if !isAPIToken(raw) {
		t.Error("isAPIToken disagrees with the prefix it is defined next to")
	}
	// A SESSION token must not be mistaken for an API token, or every login
	// would be resolved against the wrong table.
	session, _, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	if isAPIToken(session) {
		t.Errorf("session token %q was taken for an API token", session)
	}
	// The hash is over the WHOLE string including the prefix, because that is
	// what comes back on the next request.
	if !bytes.Equal(hash, hashToken(raw)) {
		t.Error("stored hash does not match the hash of the token as presented")
	}
	if bytes.Equal(hash, hashToken(strings.TrimPrefix(raw, TokenPrefix))) {
		t.Error("hash ignores the prefix; changing the prefix would silently invalidate nothing")
	}
}

// TestReadOnlyTokensCannotWrite is the whole value of handing one out.
//
// Enforced on the METHOD rather than on a list of endpoints, so a mutating
// route added tomorrow is covered without anybody remembering to add it.
func TestReadOnlyTokensCannotWrite(t *testing.T) {
	cases := []struct {
		method  string
		scope   string
		refused bool
	}{
		{http.MethodGet, ScopeRead, false},
		{http.MethodHead, ScopeRead, false},
		{http.MethodOptions, ScopeRead, false},
		{http.MethodPost, ScopeRead, true},
		{http.MethodPut, ScopeRead, true},
		{http.MethodPatch, ScopeRead, true},
		{http.MethodDelete, ScopeRead, true},

		// A full token writes, and so does a session — whose scope is empty
		// because a browser login carries whatever its owner carries.
		{http.MethodDelete, ScopeFull, false},
		{http.MethodDelete, "", false},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(c.method, "/api/books/x", nil)
		got := refuseWrite(w, r, Credential{Kind: "token", Scope: c.scope})
		if got != c.refused {
			t.Errorf("%s with scope %q: refused=%v, want %v", c.method, c.scope, got, c.refused)
		}
		if got && w.Code != http.StatusForbidden {
			t.Errorf("%s with scope %q: status %d, want 403", c.method, c.scope, w.Code)
		}
	}
}

// A request whose client has hung up is not told to sign in: the 401 would
// read in the log as a credential that failed. A live anonymous request still
// gets its 401.
func TestAGuardDoesNotAnswer401ToAClientThatLeft(t *testing.T) {
	s := &Service{}
	guarded := s.RequireUser(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("an anonymous request reached the handler")
	}))
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		status int
	}{
		{"the client left", gone, httpx.StatusClientClosed},
		{"the client is there", context.Background(), http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			guarded.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/authors", nil).WithContext(tc.ctx))
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d", w.Code, tc.status)
			}
		})
	}
}
