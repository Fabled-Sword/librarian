package auth

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// YOUR SESSIONS: where you are signed
// in, each one ended on its own or all but this one at once, and a password
// change that ends the rest. The phone's session is one of them; API tokens
// are listed and revoked on their own (TokenRoutes).
//
// RequireSession, as the token surface is: a leaked token must not be able to
// end its owner's sessions, or list where they sign in from.

// SessionRoutes returns the /api/sessions subtree.
func (s *Service) SessionRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.RequireSession)
	r.Get("/", s.handleListSessions)
	r.Delete("/{sessionID}", s.handleEndSession)
	r.Post("/end-others", s.handleEndOtherSessions)
	return r
}

// session is one place a person is signed in, as Account shows it.
type session struct {
	ID         string `json:"id"`
	UserAgent  string `json:"user_agent"`
	CreatedAt  string `json:"created_at"`
	LastSeenAt string `json:"last_seen_at"`
	ExpiresAt  string `json:"expires_at"`
	// IP is where it began, LastIP where it was last used from.
	IP     string `json:"ip"`
	LastIP string `json:"last_ip"`
	// Current is the session asking.
	Current bool `json:"current"`
}

func (s *Service) handleListSessions(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	rows, err := s.q.ListUserSessions(r.Context(), dbq.ListUserSessionsParams{
		CurrentHash: hashToken(tokenFrom(r)), UserID: user.ID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: list sessions", err)
		return
	}
	out := make([]session, 0, len(rows))
	for _, row := range rows {
		out = append(out, session{
			ID:         db.UUIDString(row.ID),
			UserAgent:  row.UserAgent,
			CreatedAt:  stampOf(row.CreatedAt),
			LastSeenAt: stampOf(row.LastSeenAt),
			ExpiresAt:  stampOf(row.ExpiresAt),
			IP:         row.Ip,
			LastIP:     row.LastIp,
			Current:    row.Current,
		})
	}
	httpx.WritePage(w, out, "")
}

// handleEndSession signs one of your sessions out. Somebody else's id, or one
// already gone, is 404: there is no session of yours by that name.
func (s *Service) handleEndSession(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	id, ok := db.ParseUUID(chi.URLParam(r, "sessionID"))
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such session.")
		return
	}
	n, err := s.q.DeleteUserSessionByID(r.Context(), dbq.DeleteUserSessionByIDParams{ID: id, UserID: user.ID})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: end session", err)
		return
	}
	if n == 0 {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such session.")
		return
	}
	s.logger.Info("auth: a session was ended by its owner", "user", user.Username)
	w.WriteHeader(http.StatusNoContent)
}

// handleEndOtherSessions signs out everywhere but here.
func (s *Service) handleEndOtherSessions(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	n, err := s.q.DeleteOtherUserSessions(r.Context(), dbq.DeleteOtherUserSessionsParams{
		UserID: user.ID, KeepHash: hashToken(tokenFrom(r)),
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: end other sessions", err)
		return
	}
	s.logger.Info("auth: a person signed out everywhere else", "user", user.Username, "ended", n)
	httpx.WriteJSON(w, http.StatusOK, map[string]int64{"ended": n})
}

type passwordChange struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// handleChangePassword sets a new password, given the current one, and signs
// out every other session. A password is changed because it may be
// known; a session started with the old one is exactly what should not
// survive. API tokens are left — they are listed beside the sessions, to be
// revoked on their own.
//
// A wrong current password counts as a failed sign-in from the address and
// meets the same block, answered the same way: a stolen session must
// not be a place to guess the password from.
func (s *Service) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	var req passwordChange
	if !readBody(w, r, &req) {
		return
	}
	if problem := passwordProblem(req.New); problem != "" {
		httpx.WriteFieldErrors(w, r, map[string]string{"new": problem})
		return
	}

	ctx := r.Context()
	address := s.ClientAddr(r)
	blocked, err := s.signInBlocked(ctx, address)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: block lookup", err)
		return
	}
	wrong := blocked
	if blocked {
		s.pauseLikeACompare(ctx)
	} else {
		wrong = bcryptCompare(user.PasswordHash, req.Current) != nil
	}
	if wrong {
		s.recordFailure(ctx, address, user.Username)
		httpx.WriteFieldErrors(w, r, map[string]string{"current": "That is not your current password."})
		return
	}

	hash, err := HashPassword(req.New)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: hash new password", err)
		return
	}
	if err := s.q.SetUserPassword(ctx, dbq.SetUserPasswordParams{PasswordHash: hash, UserID: user.ID}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: set password", err)
		return
	}
	ended, err := s.q.DeleteOtherUserSessions(ctx, dbq.DeleteOtherUserSessionsParams{
		UserID: user.ID, KeepHash: hashToken(tokenFrom(r)),
	})
	if err != nil {
		// The password is changed; the person must hear that, and that the
		// other sessions may still be open.
		s.logger.Error("auth: password changed but other sessions not ended", "err", err)
		httpx.WriteError(w, r, http.StatusInternalServerError, httpx.CodeInternal,
			"Your password is changed, but your other sessions could not be signed out. Sign out everywhere else from the list.")
		return
	}
	s.logger.Info("auth: a person changed their password", "user", user.Username, "sessions_ended", ended)
	httpx.WriteJSON(w, http.StatusOK, map[string]int64{"ended": ended})
}
