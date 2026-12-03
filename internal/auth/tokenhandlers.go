package auth

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// maxTokenName bounds the label. Long enough to say what a credential is for,
// short enough that the revocation list stays readable.
const maxTokenName = 60

// TokenRoutes returns the /api/tokens subtree.
//
// RequireSession, not RequireUser: a token may not be used to mint or revoke
// tokens. Otherwise revoking a leaked credential would not end the access,
// because whoever holds it simply issues another.
//
// Per USER rather than admin-only. A token is how a person's own client
// authenticates as them, so anyone who can sign in can hold one,
// and every query here is scoped to the caller.
func (s *Service) TokenRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.RequireSession)
	r.Get("/", s.handleListTokens)
	r.Post("/", s.handleCreateToken)
	r.Delete("/{tokenID}", s.handleRevokeToken)
	return r
}

// apiToken is a token as the API describes one. NEVER the secret, except in
// the single response that creates it.
type apiToken struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Scope string `json:"scope"`
	// Token is set ONLY by the create response. It is the one moment the
	// value exists outside the caller's memory, which is why the UI has to
	// present it as such.
	Token      string `json:"token,omitempty"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
	RevokedAt  string `json:"revoked_at,omitempty"`
}

func stampOf(t pgtype.Timestamptz) string {
	if !t.Valid {
		return ""
	}
	return t.Time.UTC().Format(time.RFC3339)
}

func (s *Service) handleListTokens(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	rows, err := s.q.ListAPITokensForUser(r.Context(), user.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: list api tokens", err)
		return
	}
	out := make([]apiToken, 0, len(rows))
	for _, t := range rows {
		out = append(out, apiToken{
			ID: db.UUIDString(t.ID), Name: t.Name, Scope: t.Scope,
			CreatedAt:  stampOf(t.CreatedAt),
			LastUsedAt: stampOf(t.LastUsedAt),
			ExpiresAt:  stampOf(t.ExpiresAt),
			RevokedAt:  stampOf(t.RevokedAt),
		})
	}
	httpx.WritePage(w, out, "")
}

func (s *Service) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())

	var body struct {
		Name string `json:"name"`
		// Scope defaults to READ when unstated. The safe value is the default
		// rather than the one that has to be asked for — a client that forgets
		// the field gets the credential that can do less, not more.
		Scope string `json:"scope"`
		// ExpiresInDays 0 means no expiry, which is a choice rather than an
		// oversight: a token for a long-lived phone should not silently die.
		ExpiresInDays int `json:"expires_in_days"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, "That is not valid JSON.")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > maxTokenName {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeValidation,
			"Give the token a name, up to 60 characters, so it can be told apart later.")
		return
	}
	scope := body.Scope
	if scope == "" {
		scope = ScopeRead
	}
	if scope != ScopeRead && scope != ScopeFull {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeValidation,
			"Scope must be \"read\" or \"full\".")
		return
	}

	var expires pgtype.Timestamptz
	if body.ExpiresInDays > 0 {
		expires = pgtype.Timestamptz{
			Time:  time.Now().AddDate(0, 0, body.ExpiresInDays).UTC(),
			Valid: true,
		}
	}

	raw, hash, err := NewAPIToken()
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: generate api token", err)
		return
	}
	row, err := s.q.CreateAPIToken(r.Context(), dbq.CreateAPITokenParams{
		UserID: user.ID, Name: name, TokenHash: hash, Scope: scope, ExpiresAt: expires,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: create api token", err)
		return
	}

	// Named in the log, never valued. Issuing a credential is worth a record;
	// the record must not itself be one.
	s.logger.Info("auth: api token issued",
		"user", db.UUIDString(user.ID), "name", name, "scope", scope)

	httpx.WriteJSON(w, http.StatusCreated, apiToken{
		ID: db.UUIDString(row.ID), Name: row.Name, Scope: row.Scope,
		Token:     raw, // the only time
		CreatedAt: stampOf(row.CreatedAt),
		ExpiresAt: stampOf(row.ExpiresAt),
	})
}

func (s *Service) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	id, ok := db.ParseUUID(chi.URLParam(r, "tokenID"))
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such token.")
		return
	}
	n, err := s.q.RevokeAPIToken(r.Context(), dbq.RevokeAPITokenParams{ID: id, UserID: user.ID})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: revoke api token", err)
		return
	}
	if n == 0 {
		// Someone else's token and an already-revoked one answer identically,
		// and a token id that never existed does too. Distinguishing them would
		// let a caller enumerate other people's credentials.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such token.")
		return
	}
	s.logger.Info("auth: api token revoked", "user", db.UUIDString(user.ID), "token", db.UUIDString(id))
	w.WriteHeader(http.StatusNoContent)
}
