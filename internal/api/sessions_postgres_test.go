package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// YOUR SESSIONS, end to end: where you are signed in, ending one or
// all the others, and a password change that ends the rest.

// session signs alice in from an address and returns the session token.
func sessionFor(t *testing.T, h *harness, from string) string {
	t.Helper()
	code, body := signIn(t, h, from, "alice", blockPassword)
	if code != http.StatusOK {
		t.Fatalf("sign in from %s: %d %s", from, code, body)
	}
	var out struct{ Token string }
	if err := json.Unmarshal(body, &out); err != nil || out.Token == "" {
		t.Fatalf("no token in %s", body)
	}
	return out.Token
}

// as sends a request with a bearer credential and returns the recorder.
func as(t *testing.T, h *harness, token, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.RemoteAddr = "10.0.0.2:41234"
	req.Header.Set("X-Forwarded-For", "198.51.100.20")
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

type sessionRow struct {
	ID      string `json:"id"`
	IP      string `json:"ip"`
	Current bool   `json:"current"`
}

func sessionsOf(t *testing.T, h *harness, token string) []sessionRow {
	t.Helper()
	rec := as(t, h, token, http.MethodGet, "/sessions", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list sessions: %d %s", rec.Code, rec.Body)
	}
	var page struct{ Items []sessionRow }
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func TestYourSessionsAreListedAndEndedPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	laptop := sessionFor(t, h, "203.0.113.30")
	phone := sessionFor(t, h, "203.0.113.31")

	list := sessionsOf(t, h, laptop)
	if len(list) != 2 || !list[0].Current || list[0].IP != "203.0.113.30" || list[1].IP != "203.0.113.31" {
		t.Fatalf("sessions: %+v — want this one first and marked, each with its real address", list)
	}

	if rec := as(t, h, laptop, http.MethodDelete, "/sessions/"+list[1].ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("end the phone's session: %d %s", rec.Code, rec.Body)
	}
	if rec := as(t, h, phone, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("an ended session still signs in: %d", rec.Code)
	}
	if rec := as(t, h, laptop, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusOK {
		t.Fatalf("ending another session ended this one: %d", rec.Code)
	}
}

func TestSomebodyElsesSessionIsNotYoursToEndPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	alice := sessionFor(t, h, "203.0.113.32")
	theirs := sessionsOf(t, h, alice)[0].ID

	_, token := h.user(t, "mallory", "full")
	// A token may not manage sessions at all.
	if rec := as(t, h, token, http.MethodDelete, "/sessions/"+theirs, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("a token reached the sessions surface: %d %s", rec.Code, rec.Body)
	}
	if rec := as(t, h, alice, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusOK {
		t.Fatalf("alice's session was ended by someone else: %d", rec.Code)
	}
	if rec := as(t, h, alice, http.MethodDelete, "/sessions/3f2504e0-4f89-11d3-9a0c-0305e82c3301", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("no such session: %d, want 404", rec.Code)
	}
}

func TestSigningOutEverywhereElseKeepsThisOnePostgres(t *testing.T) {
	h, _ := blockHarness(t)
	here := sessionFor(t, h, "203.0.113.33")
	there := sessionFor(t, h, "203.0.113.34")
	also := sessionFor(t, h, "203.0.113.35")

	if rec := as(t, h, here, http.MethodPost, "/sessions/end-others", nil); rec.Code != http.StatusOK {
		t.Fatalf("end others: %d %s", rec.Code, rec.Body)
	}
	for _, gone := range []string{there, also} {
		if rec := as(t, h, gone, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("another session survived: %d", rec.Code)
		}
	}
	if rec := as(t, h, here, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusOK {
		t.Fatalf("this session was ended too: %d", rec.Code)
	}
}

func TestChangingThePasswordEndsTheOtherSessionsPostgres(t *testing.T) {
	h, _ := blockHarness(t)
	here := sessionFor(t, h, "203.0.113.36")
	stolen := sessionFor(t, h, "203.0.113.37")
	const fresh = "a whole new phrase entirely"

	if rec := as(t, h, here, http.MethodPut, "/auth/password",
		map[string]string{"current": "not it", "new": fresh}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a wrong current password: %d %s, want 422", rec.Code, rec.Body)
	}
	if rec := as(t, h, here, http.MethodPut, "/auth/password",
		map[string]string{"current": blockPassword, "new": "short"}); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a too-short new password: %d, want 422", rec.Code)
	}

	rec := as(t, h, here, http.MethodPut, "/auth/password",
		map[string]string{"current": blockPassword, "new": fresh})
	if rec.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", rec.Code, rec.Body)
	}
	if rec := as(t, h, stolen, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("a session from before the change survived it: %d", rec.Code)
	}
	if rec := as(t, h, here, http.MethodGet, "/auth/me", nil); rec.Code != http.StatusOK {
		t.Fatalf("the session that changed it was ended: %d", rec.Code)
	}
	if code, _ := signIn(t, h, "203.0.113.38", "alice", blockPassword); code == http.StatusOK {
		t.Fatal("the old password still signs in")
	}
	if code, body := signIn(t, h, "203.0.113.39", "alice", fresh); code != http.StatusOK {
		t.Fatalf("the new password does not sign in: %d %s", code, body)
	}
}
