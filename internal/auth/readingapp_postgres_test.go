package auth

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// A READING APP SIGNS IN WITH THE USERNAME AND A READ-ONLY TOKEN, AND NOTHING
// ELSE. Every other Basic sign-in is refused with the challenge that makes the
// app ask again, and each one counts against the address as a wrong password
// does. A request with no credentials at all is challenged but not counted.
func TestPostgresAReadingAppSignsInOnlyWithItsOwnReadOnlyToken(t *testing.T) {
	pool := dbtest.Pool(t, "TRUNCATE users, settings, sign_in_failures CASCADE")
	q := dbq.New(pool)
	ctx := context.Background()
	s := New(pool, settings.New(q, slog.Default()), nil, slog.Default())

	mint := func(user dbq.User, scope string) (string, dbq.ApiToken) {
		t.Helper()
		raw, hash, err := NewAPIToken()
		if err != nil {
			t.Fatal(err)
		}
		tok, err := q.CreateAPIToken(ctx, dbq.CreateAPITokenParams{
			UserID: user.ID, Name: "Reading app", TokenHash: hash, Scope: scope,
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw, tok
	}
	newUser := func(name string) dbq.User {
		t.Helper()
		u, err := q.CreateUser(ctx, dbq.CreateUserParams{Username: name, DisplayName: name, PasswordHash: "x"})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	sam, ana := newUser("sam"), newUser("ana")
	read, _ := mint(sam, ScopeRead)
	full, _ := mint(sam, ScopeFull)
	revoked, tok := mint(sam, ScopeRead)
	if _, err := q.RevokeAPIToken(ctx, dbq.RevokeAPITokenParams{ID: tok.ID, UserID: sam.ID}); err != nil {
		t.Fatal(err)
	}
	anas, _ := mint(ana, ScopeRead)

	var served string
	h := s.RequireReadingApp(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := UserFrom(r.Context())
		served = u.Username
	}))
	get := func(user, pass string, basic bool) *httptest.ResponseRecorder {
		t.Helper()
		served = ""
		r := httptest.NewRequest(http.MethodGet, "/opds", nil)
		if basic {
			r.SetBasicAuth(user, pass)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	failures := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT COALESCE(sum(failures), 0) FROM sign_in_failures`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	if w := get("sam", read, true); w.Code != http.StatusOK || served != "sam" {
		t.Fatalf("sam's read-only token = %d, served %q; want 200 as sam", w.Code, served)
	}
	if w := get("SAM", "  "+read+" ", true); w.Code != http.StatusOK || served != "sam" {
		t.Fatalf("the username in another case, the token with spaces = %d; want 200", w.Code)
	}

	w := get("", "", false)
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("no credentials = %d, challenge %q; want 401 with a Basic challenge", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if n := failures(); n != 0 {
		t.Fatalf("a request with no credentials counted %d failures; an app asking first is not a guess", n)
	}

	for _, c := range []struct{ name, user, pass string }{
		{"a full-scope token", "sam", full},
		{"a revoked token", "sam", revoked},
		{"another reader's token under sam's name", "sam", anas},
		{"the right token under another name", "ana", read},
		{"the account password", "sam", "x"},
		{"nothing for a password", "sam", ""},
	} {
		w := get(c.user, c.pass, true)
		if w.Code != http.StatusUnauthorized || served != "" {
			t.Errorf("%s = %d, served %q; want 401 and nothing served", c.name, w.Code, served)
		}
		if !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
			t.Errorf("%s: no Basic challenge, so the app would not ask again", c.name)
		}
	}
	if n := failures(); n != 6 {
		t.Errorf("failed sign-ins counted = %d, want 6: each wrong one is a guess at a password", n)
	}
}

// A read-only token may only read, even here: the catalogue is GETs, and a
// method that writes is refused before any handler sees it.
func TestPostgresAReadingAppTokenCannotWrite(t *testing.T) {
	pool := dbtest.Pool(t, "TRUNCATE users, settings, sign_in_failures CASCADE")
	q := dbq.New(pool)
	ctx := context.Background()
	s := New(pool, settings.New(q, slog.Default()), nil, slog.Default())
	u, err := q.CreateUser(ctx, dbq.CreateUserParams{Username: "sam", DisplayName: "Sam", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	raw, hash, err := NewAPIToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateAPIToken(ctx, dbq.CreateAPITokenParams{UserID: u.ID, Name: "Reading app", TokenHash: hash, Scope: ScopeRead}); err != nil {
		t.Fatal(err)
	}
	reached := false
	h := s.RequireReadingApp(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	r := httptest.NewRequest(http.MethodPost, "/opds", nil)
	r.SetBasicAuth("sam", raw)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || reached {
		t.Fatalf("a POST with a read-only token = %d, reached %v; want 403 before the handler", w.Code, reached)
	}
}
