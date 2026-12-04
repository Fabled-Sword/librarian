package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// SIGNING IN TO HARDCOVER WITH A CODE.
//
// The OAuth device grant, driven by the page:
//
//  1. POST /account/hardcover/device — we ask Hardcover for a code, keep its
//     device_code server-side, and answer the reader's code and the link.
//  2. The reader enters the code at hardcover.app/link and approves.
//  3. The page calls POST /account/hardcover/device/poll every few seconds.
//     Each call asks Hardcover at most once, and not before Hardcover's own
//     interval, so a page polling fast cannot make us hammer it. Approved:
//     the tokens are checked with `me` and stored, and the account answers.
//  4. DELETE /account/hardcover/device gives up.
//
// No goroutine waits on the reader: a sign-in abandoned mid-way is a row that
// expires, not a loop that runs on.

// hardcoverOAuth is what signing in asks of the provider client.
type hardcoverOAuth interface {
	HardcoverDeviceStart(ctx context.Context, clientID string) (providers.HardcoverDevice, error)
	HardcoverDevicePoll(ctx context.Context, clientID, deviceCode string) (providers.HardcoverTokens, error)
	HardcoverRevoke(ctx context.Context, clientID, refreshToken string) error
}

// HardcoverClient is the provider client as the API uses it for readers'
// own accounts: who a token is, and signing in.
type HardcoverClient interface {
	hardcoverAccounts
	hardcoverOAuth
}

// hcAccounts is the client that answers `me`: the Hardcover dep, or the finder
// when it can.
func (s *service) hcAccounts() (hardcoverAccounts, bool) {
	if s.hardcover != nil {
		return s.hardcover, true
	}
	a, ok := s.finder.(hardcoverAccounts)
	return a, ok
}

// hardcoverClientID is this server's Hardcover app, or "" when none is set.
func (s *service) hardcoverClientID(ctx context.Context) string {
	if s.settings == nil {
		return ""
	}
	id, err := s.settings.Get(ctx, settings.KeyHardcoverClientID)
	if err != nil {
		return ""
	}
	return id
}

// deviceGrantView is a sign-in under way, as the page shows it. Never the
// device_code: that is what asks Hardcover for the reader's tokens.
type deviceGrantView struct {
	UserCode                string    `json:"user_code"`
	VerificationURI         string    `json:"verification_uri"`
	VerificationURIComplete string    `json:"verification_uri_complete,omitempty"`
	ExpiresAt               time.Time `json:"expires_at"`
	IntervalSeconds         int32     `json:"interval_seconds"`
}

func deviceGrantJSON(g dbq.HardcoverDeviceGrant) *deviceGrantView {
	return &deviceGrantView{
		UserCode: g.UserCode, VerificationURI: g.VerificationUri,
		VerificationURIComplete: g.VerificationUriComplete,
		ExpiresAt:               g.ExpiresAt.Time, IntervalSeconds: g.IntervalSeconds,
	}
}

// handleStartHardcoverDevice begins a sign-in.
func (s *service) handleStartHardcoverDevice(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	o, ok := s.hardcover.(hardcoverOAuth)
	clientID := s.hardcoverClientID(r.Context())
	if !ok || clientID == "" {
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"Signing in with Hardcover isn't set up on this server yet. An administrator adds Hardcover's app client ID in Settings.")
		return
	}
	d, err := o.HardcoverDeviceStart(r.Context(), clientID)
	if err != nil {
		s.writeHardcoverSignInTrouble(w, r, err)
		return
	}
	if err := s.q.StartHardcoverDeviceGrant(r.Context(), dbq.StartHardcoverDeviceGrantParams{
		UserID: user.ID, DeviceCode: d.DeviceCode, UserCode: d.UserCode,
		VerificationUri: d.VerificationURI, VerificationUriComplete: d.VerificationURIComplete,
		IntervalSeconds: int32(d.Interval / time.Second),
		ExpiresAt:       pgtype.Timestamptz{Time: time.Now().Add(d.ExpiresIn), Valid: true},
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: keep a hardcover sign-in", err)
		return
	}
	g, err := s.q.GetHardcoverDeviceGrant(r.Context(), user.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read a hardcover sign-in", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, deviceGrantJSON(g))
}

type devicePollJSON struct {
	// State is pending, linked, denied or expired.
	State   string                `json:"state"`
	Account *hardcoverAccountJSON `json:"account,omitempty"`
	Pending *deviceGrantView      `json:"pending,omitempty"`
}

// handlePollHardcoverDevice asks Hardcover, at most once and not before its
// interval, whether the reader has approved.
func (s *service) handlePollHardcoverDevice(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	g, err := s.q.GetHardcoverDeviceGrant(r.Context(), user.ID)
	if s.queryFailed(w, r, err, "No Hardcover sign-in is under way.", "api: read a hardcover sign-in") {
		return
	}
	end := func(state string) {
		if err := s.q.EndHardcoverDeviceGrant(r.Context(), user.ID); err != nil {
			s.logger.Warn("api: end a hardcover sign-in", "error", err)
		}
		httpx.WriteJSON(w, http.StatusOK, devicePollJSON{State: state})
	}
	now := time.Now()
	if g.ExpiresAt.Time.Before(now) {
		end("expired")
		return
	}
	if g.NextPollAt.Time.After(now) {
		httpx.WriteJSON(w, http.StatusOK, devicePollJSON{State: "pending", Pending: deviceGrantJSON(g)})
		return
	}
	o, ok := s.hardcover.(hardcoverOAuth)
	clientID := s.hardcoverClientID(r.Context())
	if !ok || clientID == "" {
		end("expired")
		return
	}
	tokens, err := o.HardcoverDevicePoll(r.Context(), clientID, g.DeviceCode)
	switch {
	case errors.Is(err, providers.ErrHardcoverPending), errors.Is(err, providers.ErrHardcoverSlowDown):
		interval := g.IntervalSeconds
		if errors.Is(err, providers.ErrHardcoverSlowDown) {
			interval += 5
		}
		if err := s.q.WaitHardcoverDeviceGrant(r.Context(), dbq.WaitHardcoverDeviceGrantParams{
			UserID: user.ID, IntervalSeconds: interval,
		}); err != nil {
			s.logger.Warn("api: pace a hardcover sign-in", "error", err)
		}
		g.IntervalSeconds = interval
		httpx.WriteJSON(w, http.StatusOK, devicePollJSON{State: "pending", Pending: deviceGrantJSON(g)})
		return
	case errors.Is(err, providers.ErrHardcoverDenied):
		end("denied")
		return
	case errors.Is(err, providers.ErrHardcoverExpired):
		end("expired")
		return
	case err != nil:
		s.writeHardcoverSignInTrouble(w, r, err)
		return
	}

	accounts, ok := s.hcAccounts()
	if !ok {
		hardcoverUnavailable(w, r)
		return
	}
	// The app's registered scopes cap what a reader can grant, and Hardcover
	// may quietly grant less than was asked rather than refuse. A sign-in
	// that could not do its job is not kept: it would link, then fail on the
	// first status it sent. Said to the reader in terms the operator can act on.
	if missing := providers.MissingHardcoverScopes(tokens.Scope); len(missing) > 0 {
		if o, ok := s.hardcover.(hardcoverOAuth); ok && tokens.RefreshToken != "" {
			_ = o.HardcoverRevoke(r.Context(), clientID, tokens.RefreshToken)
		}
		if err := s.q.EndHardcoverDeviceGrant(r.Context(), user.ID); err != nil {
			s.logger.Warn("api: end a hardcover sign-in", "error", err)
		}
		s.logger.Warn("api: hardcover granted fewer scopes than Fabled Librarian needs", "missing", missing)
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"Hardcover let Fabled Librarian have less than it needs ("+strings.Join(missing, ", ")+
				"). An administrator needs to tick these in the app's scopes on Hardcover; then connect again.")
		return
	}
	who, err := accounts.HardcoverMe(r.Context(), tokens.AccessToken)
	if err != nil {
		s.writeHardcoverSignInTrouble(w, r, err)
		return
	}
	// Stored before anything else can use it: the refresh token is good once.
	access, refresh, err := s.keys.SealHardcover(db.UUIDString(user.ID), tokens.AccessToken, tokens.RefreshToken)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: seal a hardcover sign-in", err)
		return
	}
	if err := s.q.UpsertHardcoverAccount(r.Context(), dbq.UpsertHardcoverAccountParams{
		UserID: user.ID, Method: "device", AccessToken: access, RefreshToken: refresh,
		ExpiresAt: pgtype.Timestamptz{Time: now.Add(tokens.ExpiresIn), Valid: true},
		HcUserID:  int32(who.ID), HcUsername: who.Username, Scope: tokens.Scope,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: store a hardcover sign-in", err)
		return
	}
	if err := s.q.EndHardcoverDeviceGrant(r.Context(), user.ID); err != nil {
		s.logger.Warn("api: end a hardcover sign-in", "error", err)
	}
	out, err := s.myHardcover(r.Context(), user)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read hardcover account", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, devicePollJSON{State: "linked", Account: &out})
}

// handleCancelHardcoverDevice gives up a sign-in under way.
func (s *service) handleCancelHardcoverDevice(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	if err := s.q.EndHardcoverDeviceGrant(r.Context(), user.ID); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: cancel a hardcover sign-in", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeHardcoverSignInTrouble answers a sign-in that Hardcover would not
// start or finish.
func (s *service) writeHardcoverSignInTrouble(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, providers.ErrHardcoverAppRefused):
		s.logger.Warn("api: hardcover refused this server's app", "error", err)
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"Hardcover didn't accept this server's app. An administrator should check the client ID in Settings, and that the app's type is \"Mobile, desktop, or CLI\".")
	default:
		s.hardcoverDown(w, r, err, "api: hardcover sign-in did not go through")
	}
}

// hardcoverAppChecker tests this server's Hardcover app without a reader.
type hardcoverAppChecker interface {
	HardcoverCheckApp(ctx context.Context, clientID string) (providers.HardcoverAppCheck, error)
}

type appCheckJSON struct {
	OK      bool     `json:"ok"`
	Problem string   `json:"problem,omitempty"`
	Refused []string `json:"refused_scopes,omitempty"`
	// Scopes is what Librarian asks readers for, so the page can list them.
	Scopes []string `json:"scopes"`
	// Extras are asked for too and not required: reviews and reading goals.
	Extras []string `json:"extra_scopes"`
	// ExtrasRefused is the extras the app may not ask for yet.
	ExtrasRefused []string `json:"extras_refused,omitempty"`
}

// handleCheckHardcoverApp is the administrator's "Test" beside the client ID:
// does Hardcover accept this app for signing readers in, before any reader
// finds out it does not.
func (s *service) handleCheckHardcoverApp(w http.ResponseWriter, r *http.Request) {
	out := appCheckJSON{
		Scopes: strings.Fields(providers.HardcoverScopes),
		Extras: strings.Fields(providers.HardcoverExtraScopes),
	}
	clientID := s.hardcoverClientID(r.Context())
	if clientID == "" {
		httpx.WriteFieldErrors(w, r, map[string]string{
			"hardcover.client_id": "Paste the app's client ID and save it first.",
		})
		return
	}
	c, ok := s.hardcover.(hardcoverAppChecker)
	if !ok {
		hardcoverUnavailable(w, r)
		return
	}
	check, err := c.HardcoverCheckApp(r.Context(), clientID)
	if err != nil {
		s.writeHardcoverSignInTrouble(w, r, err)
		return
	}
	out.OK, out.Problem, out.Refused, out.ExtrasRefused = check.OK, check.Problem, check.Refused, check.ExtrasRefused
	httpx.WriteJSON(w, http.StatusOK, out)
}
