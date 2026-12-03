package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/crypto/bcrypt"

	"github.com/Fabled-Sword/librarian/internal/settings"
)

// GUESSING A PASSWORD, end to end against a real database: the
// shape is a hard block on NEW sign-ins from an address, answered
// exactly like a wrong password, with sessions and tokens left alone and the
// admin able to let the address back in.

const blockPassword = "correct horse battery staple"

// blockHarness is the API with a signing-in user, a limit of three, and no
// failures left over from another test.
func blockHarness(t *testing.T) (*harness, pgtype.UUID) {
	t.Helper()
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.pool.Exec(ctx, `TRUNCATE sign_in_failures`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(blockPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var id pgtype.UUID
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO users (username, display_name, password_hash, is_admin)
		 VALUES ('alice', 'Alice', $1, true) RETURNING id`, string(hash)).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	store := settings.New(h.q, nil)
	if err := store.Set(ctx, settings.KeyBlockAfter, "3", id); err != nil {
		t.Fatalf("set limit: %v", err)
	}
	t.Cleanup(func() {
		_, _ = h.pool.Exec(context.Background(), `DELETE FROM settings WHERE key LIKE 'auth.block%'`)
	})
	return h, id
}

// signIn tries a password from an address, and returns the status and body.
func signIn(t *testing.T, h *harness, from, username, password string) (int, []byte) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.2:41234" // the proxy
	req.Header.Set("X-Forwarded-For", from)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

func TestABlockedAddressIsAnsweredLikeAWrongPasswordPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	const guesser = "203.0.113.7"

	wrongCode, wrongBody := signIn(t, h, guesser, "alice", "wrong")
	if wrongCode != http.StatusUnauthorized {
		t.Fatalf("a wrong password: status %d, want 401", wrongCode)
	}
	signIn(t, h, guesser, "alice", "wrong")
	signIn(t, h, guesser, "alice", "wrong") // the third: blocked from here

	code, body := signIn(t, h, guesser, "alice", blockPassword)
	if code != wrongCode || !bytes.Equal(body, wrongBody) {
		t.Fatalf("the right password from a blocked address: %d %s — want exactly a wrong password's %d %s",
			code, body, wrongCode, wrongBody)
	}

	// Another address is not the guesser.
	if code, body := signIn(t, h, "198.51.100.4", "alice", blockPassword); code != http.StatusOK {
		t.Fatalf("another address was refused: %d %s", code, body)
	}
}

func TestABlockLeavesSessionsAndTokensAlonePostgres(t *testing.T) {
	h, _ := blockHarness(t)
	const shared = "203.0.113.8"
	_, token := h.user(t, "bob", "full")

	for range 3 {
		signIn(t, h, shared, "alice", "wrong")
	}
	if code, _ := signIn(t, h, shared, "alice", blockPassword); code == http.StatusOK {
		t.Fatal("the address was not blocked")
	}

	req := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	req.RemoteAddr = "10.0.0.2:41234"
	req.Header.Set("X-Forwarded-For", shared)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("a token already held, from the blocked address: %d %s", rec.Code, rec.Body)
	}
}

func TestAWorkingSignInStartsTheCountAgainPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	const forgetful = "203.0.113.9"
	signIn(t, h, forgetful, "alice", "wrong")
	signIn(t, h, forgetful, "alice", "wrong")
	if code, _ := signIn(t, h, forgetful, "alice", blockPassword); code != http.StatusOK {
		t.Fatal("two wrong passwords blocked the address with a limit of three")
	}
	signIn(t, h, forgetful, "alice", "wrong")
	signIn(t, h, forgetful, "alice", "wrong")
	if code, _ := signIn(t, h, forgetful, "alice", blockPassword); code != http.StatusOK {
		t.Fatal("failures from before a working sign-in were still counted")
	}
}

func TestTheAdminSeesTheBlockAndCanLiftItPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	const guesser = "203.0.113.10"
	adminID, adminToken := h.user(t, "root", "full")
	if _, err := h.pool.Exec(context.Background(), `UPDATE users SET is_admin = true WHERE id = $1`, adminID); err != nil {
		t.Fatal(err)
	}

	signIn(t, h, guesser, "alice", "wrong")
	// A name that is no account may be a password typed in the wrong box.
	signIn(t, h, guesser, "my-secret-password", "wrong")
	signIn(t, h, guesser, "alice", "wrong")

	list := func() []signInBlockRow {
		req := httptest.NewRequest(http.MethodGet, "/sign-in-blocks", nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("list: %d %s", rec.Code, rec.Body)
		}
		var page struct{ Items []signInBlockRow }
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page.Items
	}

	items := list()
	if len(items) != 1 || items[0].Address != guesser || !items[0].Active {
		t.Fatalf("the admin's list: %+v, want %s blocked now", items, guesser)
	}
	got := items[0]
	if len(got.Usernames) != 1 || got.Usernames[0] != "alice" || got.UnknownNames != 1 {
		t.Fatalf("names: %v and %d unknown — want the account and a count of the rest", got.Usernames, got.UnknownNames)
	}
	if raw, _ := json.Marshal(items); strings.Contains(string(raw), "my-secret-password") {
		t.Fatal("a name that is no account was written down")
	}

	req := httptest.NewRequest(http.MethodDelete, "/sign-in-blocks/"+guesser, nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unblock: %d %s", rec.Code, rec.Body)
	}
	if code, body := signIn(t, h, guesser, "alice", blockPassword); code != http.StatusOK {
		t.Fatalf("an unblocked address was still refused: %d %s", code, body)
	}
}

func TestABlockEndsByItselfPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	const guesser = "203.0.113.11"
	for range 3 {
		signIn(t, h, guesser, "alice", "wrong")
	}
	if _, err := h.pool.Exec(context.Background(),
		`UPDATE sign_in_failures SET blocked_until = now() - interval '1 second' WHERE address = $1`,
		guesser); err != nil {
		t.Fatal(err)
	}
	if code, body := signIn(t, h, guesser, "alice", blockPassword); code != http.StatusOK {
		t.Fatalf("a block that has run out still refused: %d %s", code, body)
	}
}

// signInBlockRow is the list's row as the client reads it.
type signInBlockRow struct {
	Address      string   `json:"address"`
	Usernames    []string `json:"usernames"`
	UnknownNames int      `json:"unknown_names"`
	Active       bool     `json:"active"`
}
