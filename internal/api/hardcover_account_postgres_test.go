package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/secret"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// HardcoverMe stands in for Hardcover's `me`: a token in hcTokens is that
// user, any other is refused, and hcDown makes Hardcover not answer at all.
func (f *fakeFinder) HardcoverMe(_ context.Context, token string) (providers.HardcoverUser, error) {
	if f.hcDown {
		return providers.HardcoverUser{}, fmt.Errorf("%w: hardcover: HTTP 502", providers.ErrUnreachable)
	}
	if who, ok := f.hcTokens[token]; ok {
		return who, nil
	}
	return providers.HardcoverUser{}, fmt.Errorf("%w: invalid_token", providers.ErrHardcoverRefused)
}

// A reader links their own Hardcover account, sees who it is linked as and
// never the token, is told when it stops working, and unlinks it — and none of
// it is anybody else's to see or undo.
func TestAReaderLinksTheirOwnHardcoverAccountPostgres(t *testing.T) {
	h := sealingHarness(t)
	h.finder.hcTokens = map[string]providers.HardcoverUser{
		"hc-secret-alice": {ID: 101, Username: "alice"},
	}
	aliceID, alice := h.user(t, "alice", "full")
	_, bob := h.user(t, "bob", "full")
	const path = "/account/hardcover"

	mine := func(token string) (hardcoverAccountJSON, string) {
		t.Helper()
		rec := h.send(t, http.MethodGet, path, token, nil)
		var a hardcoverAccountJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &a); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
		}
		return a, rec.Body.String()
	}
	if a, _ := mine(alice); a.Linked {
		t.Errorf("before linking = %+v", a)
	}

	// Refused tokens are never stored, and nothing pasted is a field error.
	if rec := h.send(t, http.MethodPut, path, alice, map[string]string{"token": "  "}); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("empty token: %d", rec.Code)
	}
	if rec := h.send(t, http.MethodPut, path, alice, map[string]string{"token": "wrong"}); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "token") {
		t.Errorf("refused token: %d %s", rec.Code, rec.Body.String())
	}
	if a, _ := mine(alice); a.Linked {
		t.Errorf("a refused token was stored: %+v", a)
	}

	// Linked, with the scheme people paste stripped; shown as who, never what.
	rec := h.send(t, http.MethodPut, path, alice, map[string]string{"token": "Bearer hc-secret-alice"})
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "hc-secret") {
		t.Fatalf("link: %d %s", rec.Code, rec.Body.String())
	}
	a, raw := mine(alice)
	if !a.Linked || !a.HasToken || a.Username != "alice" || a.UserID != 101 || a.State != "ok" ||
		a.Method != "token" || a.ProfileURL != "https://hardcover.app/@alice" {
		t.Errorf("linked = %+v", a)
	}
	if strings.Contains(raw, "hc-secret") {
		t.Errorf("the token came back out: %s", raw)
	}
	// Stored sealed: the table alone does not give the token away.
	var stored string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT access_token FROM hardcover_accounts WHERE user_id = $1`, aliceID).Scan(&stored); err != nil ||
		!secret.Sealed(stored) || strings.Contains(stored, "hc-secret") {
		t.Errorf("stored token = %q %v, want it sealed", stored, err)
	}

	// Bob sees his own account — none — and his unlink touches only his.
	if b, _ := mine(bob); b.Linked {
		t.Errorf("bob sees alice's link: %+v", b)
	}
	if rec := h.send(t, http.MethodDelete, path, bob, nil); rec.Code != http.StatusNoContent {
		t.Errorf("bob's unlink: %d", rec.Code)
	}
	if a, _ := mine(alice); !a.Linked {
		t.Error("bob's unlink removed alice's link")
	}
	if rec := h.send(t, http.MethodPost, path+"/check", bob, nil); rec.Code != http.StatusNotFound {
		t.Errorf("bob checks an account he has not linked: %d", rec.Code)
	}

	// Hardcover down: the check fails and the account is untouched.
	h.finder.hcDown = true
	if rec := h.send(t, http.MethodPost, path+"/check", alice, nil); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("check while down: %d", rec.Code)
	}
	if a, _ := mine(alice); a.State != "ok" {
		t.Errorf("an outage marked the token bad: %+v", a)
	}
	h.finder.hcDown = false

	// Revoked on Hardcover: the check answers, and the answer is "re-link".
	delete(h.finder.hcTokens, "hc-secret-alice")
	if rec := h.send(t, http.MethodPost, path+"/check", alice, nil); rec.Code != http.StatusOK {
		t.Fatalf("check: %d %s", rec.Code, rec.Body.String())
	}
	if a, _ := mine(alice); a.State != "relink" || a.Problem == "" || !a.Linked {
		t.Errorf("after revocation = %+v", a)
	}

	// Linking again with a good token clears it.
	h.finder.hcTokens["hc-secret-new"] = providers.HardcoverUser{ID: 101, Username: "alice2"}
	if rec := h.send(t, http.MethodPut, path, alice, map[string]string{"token": "hc-secret-new"}); rec.Code != http.StatusOK {
		t.Fatalf("relink: %d", rec.Code)
	}
	if a, _ := mine(alice); a.State != "ok" || a.Problem != "" || a.Username != "alice2" {
		t.Errorf("after relinking = %+v", a)
	}

	// A read-only credential can see the link but not change it.
	_, aliceRead := h.user(t, "alice-reader", "read")
	if rec := h.send(t, http.MethodPut, path, aliceRead, map[string]string{"token": "hc-secret-new"}); rec.Code < 400 {
		t.Errorf("a read-scope token linked an account: %d", rec.Code)
	}

	// Unlinked: gone, and unlinking again is fine.
	for range 2 {
		if rec := h.send(t, http.MethodDelete, path, alice, nil); rec.Code != http.StatusNoContent {
			t.Errorf("unlink: %d", rec.Code)
		}
	}
	if a, _ := mine(alice); a.Linked {
		t.Errorf("after unlinking = %+v", a)
	}

	// Deleting the person deletes their token with them.
	if rec := h.send(t, http.MethodPut, path, alice, map[string]string{"token": "hc-secret-new"}); rec.Code != http.StatusOK {
		t.Fatalf("link again: %d", rec.Code)
	}
	h.exec(t, `DELETE FROM users WHERE id = $1`, aliceID)
	var left int
	if err := h.pool.QueryRow(t.Context(), `SELECT count(*) FROM hardcover_accounts`).Scan(&left); err != nil || left != 0 {
		t.Errorf("tokens left after the person was deleted: %d %v", left, err)
	}
}

func (f *fakeFinder) HardcoverDeviceStart(_ context.Context, clientID string) (providers.HardcoverDevice, error) {
	if clientID == "" {
		return providers.HardcoverDevice{}, providers.ErrHardcoverAppRefused
	}
	return providers.HardcoverDevice{
		DeviceCode: "secret-device-code", UserCode: "WDJB-MJHT",
		VerificationURI: "https://hardcover.app/link", VerificationURIComplete: "https://hardcover.app/link?code=WDJB-MJHT",
		ExpiresIn: 15 * time.Minute, Interval: 0,
	}, nil
}

func (f *fakeFinder) HardcoverDevicePoll(context.Context, string, string) (providers.HardcoverTokens, error) {
	f.hcPolled++
	if len(f.hcPolls) == 0 {
		return providers.HardcoverTokens{}, providers.ErrHardcoverPending
	}
	err := f.hcPolls[0]
	if len(f.hcPolls) > 1 {
		f.hcPolls = f.hcPolls[1:]
	}
	if err != nil {
		return providers.HardcoverTokens{}, err
	}
	// Approved: the access token is one `me` knows.
	return providers.HardcoverTokens{AccessToken: "hc_at_device", RefreshToken: "hc_rt_device",
		ExpiresIn: 7 * 24 * time.Hour, Scope: f.hcGranted}, nil
}

func (f *fakeFinder) HardcoverCheckApp(_ context.Context, clientID string) (providers.HardcoverAppCheck, error) {
	if clientID != "client-1" {
		return providers.HardcoverAppCheck{Problem: "Hardcover doesn't know this client ID."}, nil
	}
	return providers.HardcoverAppCheck{OK: true}, nil
}

func (f *fakeFinder) HardcoverRevoke(_ context.Context, _, refresh string) error {
	f.hcRevoked = append(f.hcRevoked, refresh)
	return nil
}

// A reader signs in to Hardcover with a code rather than a pasted token: the
// server keeps the device code, the page sees only the code to enter, polls
// are paced by Hardcover's interval, and approval stores a renewable
// sign-in — which unlinking hands back to Hardcover.
func TestAReaderSignsInToHardcoverWithACodePostgres(t *testing.T) {
	h := sealingHarness(t)
	h.finder.hcTokens = map[string]providers.HardcoverUser{"hc_at_device": {ID: 202, Username: "coder"}}
	readerID, reader := h.user(t, "hc-coder", "full")
	const path = "/account/hardcover"

	// Not set up: the page is told, and starting is refused plainly.
	rec := h.send(t, http.MethodGet, path, reader, nil)
	if strings.Contains(rec.Body.String(), `"oauth_available":true`) {
		t.Errorf("no client id, yet OAuth offered: %s", rec.Body.String())
	}
	if rec := h.send(t, http.MethodPost, path+"/device", reader, nil); rec.Code != http.StatusConflict {
		t.Errorf("start with no client id: %d", rec.Code)
	}

	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := settings.New(h.q, quiet).Set(t.Context(), settings.KeyHardcoverClientID, "client-1", pgtype.UUID{}); err != nil {
		t.Fatalf("set client id: %v", err)
	}
	if rec := h.send(t, http.MethodGet, path, reader, nil); !strings.Contains(rec.Body.String(), `"oauth_available":true`) {
		t.Errorf("client id set, OAuth not offered: %s", rec.Body.String())
	}

	// Started: the code and the link, never the device code.
	rec = h.send(t, http.MethodPost, path+"/device", reader, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "WDJB-MJHT") ||
		strings.Contains(rec.Body.String(), "secret-device-code") {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	poll := func() devicePollJSON {
		t.Helper()
		// Hardcover's interval is honoured server-side; the test makes it due.
		h.exec(t, `UPDATE hardcover_device_grants SET next_poll_at = now() - interval '1 second' WHERE user_id = $1`, readerID)
		rec := h.send(t, http.MethodPost, path+"/device/poll", reader, nil)
		var p devicePollJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &p); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("poll: %d %s", rec.Code, rec.Body.String())
		}
		return p
	}

	// Not yet, then asked to slow down: the interval grows by five seconds.
	h.finder.hcPolls = []error{providers.ErrHardcoverPending, providers.ErrHardcoverSlowDown, nil}
	if p := poll(); p.State != "pending" || p.Pending == nil || strings.Contains(fmt.Sprint(p), "secret-device-code") {
		t.Errorf("first poll = %+v", p)
	}
	if p := poll(); p.State != "pending" || p.Pending.IntervalSeconds != 5 {
		t.Errorf("after slow_down = %+v", p.Pending)
	}
	// A page polling faster than the interval does not reach Hardcover.
	before := h.finder.hcPolled
	if rec := h.send(t, http.MethodPost, path+"/device/poll", reader, nil); rec.Code != http.StatusOK || h.finder.hcPolled != before {
		t.Errorf("an early poll asked Hardcover (%d -> %d)", before, h.finder.hcPolled)
	}

	// Approved: signed in as who `me` says, renewable, and the grant gone.
	p := poll()
	if p.State != "linked" || p.Account == nil || p.Account.Username != "coder" || p.Account.Method != "device" {
		t.Fatalf("approved = %+v", p)
	}
	var access, refresh string
	var expires time.Time
	if err := h.pool.QueryRow(t.Context(),
		`SELECT access_token, refresh_token, expires_at FROM hardcover_accounts WHERE user_id = $1`, readerID).
		Scan(&access, &refresh, &expires); err != nil || time.Until(expires) < 6*24*time.Hour {
		t.Errorf("stored sign-in: %v %v", expires, err)
	}
	// Both tokens stored sealed, and they open to the pair Hardcover gave.
	if !secret.Sealed(access) || !secret.Sealed(refresh) {
		t.Errorf("stored in the clear: %q %q", access, refresh)
	}
	if a, r, err := h.keys.OpenHardcover(db.UUIDString(readerID), access, refresh); err != nil ||
		a != "hc_at_device" || r != "hc_rt_device" {
		t.Errorf("stored pair opens as %q %q %v", a, r, err)
	}
	var grants int
	_ = h.pool.QueryRow(t.Context(), `SELECT count(*) FROM hardcover_device_grants`).Scan(&grants)
	if grants != 0 {
		t.Errorf("%d sign-ins left over", grants)
	}
	if rec := h.send(t, http.MethodPost, path+"/device/poll", reader, nil); rec.Code != http.StatusNotFound {
		t.Errorf("poll after the sign-in ended: %d", rec.Code)
	}

	// Declined: the sign-in ends and nothing is linked.
	_, other := h.user(t, "hc-decliner", "full")
	if rec := h.send(t, http.MethodPost, path+"/device", other, nil); rec.Code != http.StatusOK {
		t.Fatalf("second start: %d", rec.Code)
	}
	h.exec(t, `UPDATE hardcover_device_grants SET next_poll_at = now() - interval '1 second'`)
	h.finder.hcPolls = []error{providers.ErrHardcoverDenied}
	rec = h.send(t, http.MethodPost, path+"/device/poll", other, nil)
	if !strings.Contains(rec.Body.String(), `"state":"denied"`) {
		t.Errorf("declined: %s", rec.Body.String())
	}

	// Granted less than Fabled Librarian needs: refused, handed back, and said why.
	_, short := h.user(t, "hc-short", "full")
	if rec := h.send(t, http.MethodPost, path+"/device", short, nil); rec.Code != http.StatusOK {
		t.Fatalf("third start: %d", rec.Code)
	}
	h.exec(t, `UPDATE hardcover_device_grants SET next_poll_at = now() - interval '1 second'`)
	h.finder.hcPolls = []error{nil}
	h.finder.hcGranted = "read:me:content read:catalog read:library"
	rec = h.send(t, http.MethodPost, path+"/device/poll", short, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "write:library") {
		t.Errorf("short grant: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.send(t, http.MethodGet, path, short, nil); strings.Contains(rec.Body.String(), `"linked":true`) {
		t.Errorf("a short grant was kept: %s", rec.Body.String())
	}
	h.finder.hcGranted = ""
	revokedBefore := len(h.finder.hcRevoked)

	// The administrator's Test of the app: theirs alone, and its answer.
	if rec := h.send(t, http.MethodPost, "/providers/hardcover/app-check", reader, nil); rec.Code != http.StatusForbidden {
		t.Errorf("a reader tested the app: %d", rec.Code)
	}
	h.exec(t, `UPDATE users SET is_admin = true WHERE id = $1`, readerID)
	rec = h.send(t, http.MethodPost, "/providers/hardcover/app-check", reader, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) ||
		!strings.Contains(rec.Body.String(), "write:library") {
		t.Errorf("app check: %d %s", rec.Code, rec.Body.String())
	}

	// Unlinking a code sign-in hands it back to Hardcover.
	if rec := h.send(t, http.MethodDelete, path, reader, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unlink: %d", rec.Code)
	}
	if len(h.finder.hcRevoked) != revokedBefore+1 || h.finder.hcRevoked[revokedBefore] != "hc_rt_device" {
		t.Errorf("revoked = %v", h.finder.hcRevoked)
	}
}
