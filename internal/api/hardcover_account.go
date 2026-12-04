package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A READER'S OWN HARDCOVER ACCOUNT.
//
// Every route here is the signed-in person's own: the account comes from the
// credential, never from the path or body, so there is no id for a caller to
// change and no way to read or unlink anyone else's.
//
// NO RESPONSE CARRIES THE TOKEN, and none may. What comes back is who
// Hardcover says it belongs to and whether it still works; has_token is all a
// page needs to know about the secret itself.

// hardcoverAccounts is what linking asks of the provider client.
type hardcoverAccounts interface {
	HardcoverMe(ctx context.Context, token string) (providers.HardcoverUser, error)
}

type hardcoverAccountJSON struct {
	Linked     bool   `json:"linked"`
	HasToken   bool   `json:"has_token"`
	Method     string `json:"method,omitempty"`
	UserID     int32  `json:"hardcover_user_id,omitempty"`
	Username   string `json:"username,omitempty"`
	ProfileURL string `json:"profile_url,omitempty"`
	State      string `json:"state,omitempty"`
	Problem    string `json:"problem,omitempty"`
	// SendStatus is the reader's switch for sending their reading.
	SendStatus bool `json:"send_status"`
	// PullShelves reads their Hardcover shelves back. Theirs, and off until
	// they turn it on.
	PullShelves bool       `json:"pull_shelves"`
	PulledAt    *time.Time `json:"pulled_at,omitempty"`
	PullResult  string     `json:"pull_result,omitempty"`
	PulledBooks int32      `json:"pulled_books"`
	// PullAsked: "Read now" was pressed and the pull has not run yet.
	PullAsked bool       `json:"pull_asked"`
	LinkedAt  *time.Time `json:"linked_at,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// OAuth says this server can sign readers in to Hardcover with a code —
	// its app's client id is set. Without it, only pasting works.
	OAuth bool `json:"oauth_available"`
	// Pending is a sign-in under way: the code to enter and where.
	Pending *deviceGrantView `json:"pending,omitempty"`
	// MissingExtras is the extra scopes their sign-in did not grant —
	// write:reviews, read:goals — so the page can say that connecting again
	// would allow reviews and their reading goal.
	MissingExtras []string `json:"missing_extras,omitempty"`
}

// myHardcover is the signed-in person's link as the API shows it.
func (s *service) myHardcover(ctx context.Context, user dbq.User) (hardcoverAccountJSON, error) {
	row, err := s.q.GetMyHardcoverAccount(ctx, user.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return hardcoverAccountJSON{OAuth: s.hardcoverClientID(ctx) != ""}, nil
	}
	if err != nil {
		return hardcoverAccountJSON{}, err
	}
	out := hardcoverAccountJSON{
		Linked: true, HasToken: true, Method: row.Method,
		UserID: row.HcUserID, Username: row.HcUsername,
		State: row.State, Problem: row.Problem, SendStatus: row.SyncStatus,
		PullShelves: row.PullShelves,
		PullResult:  row.PullResult, PulledBooks: row.PulledBooks, PullAsked: row.PullAsked,
		OAuth: s.hardcoverClientID(ctx) != "",
	}
	if row.HcUsername != "" {
		out.ProfileURL = "https://hardcover.app/@" + row.HcUsername
	}
	if row.LinkedAt.Valid {
		out.LinkedAt = &row.LinkedAt.Time
	}
	if row.CheckedAt.Valid {
		out.CheckedAt = &row.CheckedAt.Time
	}
	if row.PulledAt.Valid {
		out.PulledAt = &row.PulledAt.Time
	}
	for _, extra := range strings.Fields(providers.HardcoverExtraScopes) {
		if !providers.HardcoverGrantAllows(row.Scope, extra) {
			out.MissingExtras = append(out.MissingExtras, extra)
		}
	}
	return out, nil
}

// writeMyHardcover answers with the reader's account as it now stands, which
// is how every change to the link reports itself.
func (s *service) writeMyHardcover(w http.ResponseWriter, r *http.Request, user dbq.User) {
	out, err := s.myHardcover(r.Context(), user)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read hardcover account", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// hardcoverUnavailable is the answer when this server was built without a
// Hardcover client to talk through.
func hardcoverUnavailable(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.CodeConflict, "Hardcover isn't available on this server.")
}

func (s *service) handleGetMyHardcover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	out, err := s.myHardcover(r.Context(), user)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read hardcover account", err)
		return
	}
	if g, err := s.q.GetHardcoverDeviceGrant(r.Context(), user.ID); err == nil {
		out.Pending = deviceGrantJSON(g)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleLinkMyHardcover links a pasted token, once Hardcover has said whose it
// is. A token Hardcover refuses is never stored.
func (s *service) handleLinkMyHardcover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &body) {
		return
	}
	// People paste what Hardcover's page shows, which may carry the scheme.
	token := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(body.Token), "Bearer "))
	if token == "" {
		httpx.WriteFieldErrors(w, r, map[string]string{"token": "Paste your Hardcover API token."})
		return
	}
	accounts, ok := s.hcAccounts()
	if !ok {
		hardcoverUnavailable(w, r)
		return
	}
	who, err := accounts.HardcoverMe(r.Context(), token)
	if err != nil {
		s.writeHardcoverTrouble(w, r, err)
		return
	}
	sealed, _, err := s.keys.SealHardcover(db.UUIDString(user.ID), token, "")
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: seal hardcover token", err)
		return
	}
	if err := s.q.UpsertHardcoverAccount(r.Context(), dbq.UpsertHardcoverAccountParams{
		UserID: user.ID, Method: "token", AccessToken: sealed,
		HcUserID: int32(who.ID), HcUsername: who.Username,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: store hardcover account", err)
		return
	}
	s.writeMyHardcover(w, r, user)
}

// handleCheckMyHardcover asks Hardcover again whether the stored token works.
// A refusal is recorded as "re-link needed" and answered 200 — the check
// worked, and its answer is on the account. Hardcover not answering changes
// nothing stored: an outage says nothing about the token.
func (s *service) handleCheckMyHardcover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	token, err := s.q.GetHardcoverAccountToken(r.Context(), user.ID)
	if s.queryFailed(w, r, err, "No Hardcover account is linked.", "api: read hardcover token") {
		return
	}
	accounts, ok := s.hcAccounts()
	if !ok {
		hardcoverUnavailable(w, r)
		return
	}
	// A signed-in reader's token is renewed here if it is near its end, so
	// the check is of the token the sender would use.
	if s.hcTokens != nil {
		token, err = s.hcTokens.For(r.Context(), user.ID)
	} else {
		token, _, err = s.keys.OpenHardcover(db.UUIDString(user.ID), token, "")
	}
	var who providers.HardcoverUser
	if err == nil {
		who, err = accounts.HardcoverMe(r.Context(), token)
	}
	params := dbq.SetHardcoverAccountStateParams{UserID: user.ID, State: "ok"}
	switch {
	case err == nil:
		params.HcUsername = who.Username
	case errors.Is(err, providers.ErrHardcoverRefused):
		params.State, params.Problem = "relink", relinkProblem
	default:
		s.writeHardcoverTrouble(w, r, err)
		return
	}
	if err := s.q.SetHardcoverAccountState(r.Context(), params); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: record hardcover check", err)
		return
	}
	s.writeMyHardcover(w, r, user)
}

// relinkProblem is what a refused token reads as. Hardcover's own reason
// stays out of it: "invalid_token" tells a reader nothing they can act on.
const relinkProblem = "Hardcover no longer accepts this token. It may have expired or been revoked — link again with a new one."

// handleUnlinkMyHardcover forgets the reader's token. A pasted token is
// theirs to revoke on Hardcover; a device sign-in is revoked here too. Either
// way, forgetting it here is the part that is ours. Unlinking twice is not an
// error.
func (s *service) handleUnlinkMyHardcover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	// Signed in with the device grant: tell Hardcover the sign-in is over.
	// Best effort — it is forgotten here either way.
	if auth, err := s.q.GetHardcoverAccountAuth(r.Context(), user.ID); err == nil &&
		auth.Method == "device" && auth.RefreshToken != "" {
		_, refresh, openErr := s.keys.OpenHardcover(db.UUIDString(user.ID), auth.AccessToken, auth.RefreshToken)
		o, ok := s.hardcover.(hardcoverOAuth)
		if openErr == nil && ok {
			if clientID := s.hardcoverClientID(r.Context()); clientID != "" {
				if err := o.HardcoverRevoke(r.Context(), clientID, refresh); err != nil {
					s.logger.Info("api: hardcover did not take back a sign-in", "error", err)
				}
			}
		}
	}
	if _, err := s.q.DeleteHardcoverAccount(r.Context(), user.ID); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: unlink hardcover account", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeHardcoverTrouble answers a failed `me`: a refused token is the
// person's field to fix; anything else is Hardcover or this server.
func (s *service) writeHardcoverTrouble(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, providers.ErrHardcoverRefused):
		httpx.WriteFieldErrors(w, r, map[string]string{
			"token": "Hardcover didn't accept this token. Copy it again from hardcover.app/account/api.",
		})
	default:
		s.hardcoverDown(w, r, err, "api: hardcover did not answer")
	}
}

// hardcoverDown answers what every call to Hardcover can meet: switched off on
// this server, or no answer. A caller's own refusals come first.
func (s *service) hardcoverDown(w http.ResponseWriter, r *http.Request, err error, doing string) {
	if errors.Is(err, providers.ErrUnconfigured) {
		httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.CodeConflict,
			"Hardcover is switched off on this server. Ask whoever runs it to turn it on.")
		return
	}
	s.logger.Warn(doing, "error", err)
	httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.CodeConflict,
		"Hardcover didn't answer. Try again in a minute.")
}
