package auth

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// PublicUser is a user as the API returns one. A hand-written projection rather
// than the dbq row, so password_hash cannot reach a response body by someone
// adding a field to the table.
type PublicUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	IsAdmin     bool   `json:"is_admin"`
	// ManagesAny is whether this person holds can_manage on any library.
	//
	// ON THE SESSION USER because the CATALOGUE'S LABEL DEPENDS ON IT:
	// the same control reads "Want" for somebody who may write one and
	// "Request" for somebody whose press goes to an owner, and a page that
	// guessed from is_admin would label a non-admin manager wrong — which is a
	// real account, since can_manage is per-library and separate from admin.
	//
	// A BOOLEAN, NOT THE LIST OF LIBRARIES. What the catalogue needs to know is
	// "may I write a want at all", and the catalogue layer has no library to
	// scope to — a catalogue book has none, which is what makes it a catalogue
	// book. Sending the list would invite a page to answer a
	// per-library question the server does not ask.
	ManagesAny bool `json:"manages_any"`
	// Languages this person reads, first one primary. Their shelves are
	// filtered by it.
	Languages []string  `json:"languages"`
	CreatedAt time.Time `json:"created_at"`
}

// publicUser projects the row. managesAny is passed in rather than read here
// because this function has no querier and no context, and giving it both to
// answer one boolean would make every caller pay for a lookup some do not need.
func publicUser(u dbq.User, managesAny bool) PublicUser {
	return PublicUser{
		ManagesAny:  managesAny,
		ID:          db.UUIDString(u.ID),
		Username:    u.Username,
		DisplayName: u.DisplayName,
		IsAdmin:     u.IsAdmin,
		Languages:   u.Languages,
		CreatedAt:   u.CreatedAt.Time,
	}
}

// Routes returns the /api/auth subtree.
// readBody decodes a JSON request into into, answering 400 when it cannot be
// read. False means the answer is written and the handler is done.
func readBody(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := httpx.DecodeJSON(w, r, maxBodyBytes, into); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"That request could not be read.")
		return false
	}
	return true
}

func (s *Service) Routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/setup", s.handleSetupStatus)
	r.Post("/login", s.handleLogin)
	r.Post("/logout", s.handleLogout)
	r.Post("/register", s.handleRegister)
	r.With(s.RequireUser).Get("/me", s.handleMe)
	// A signed-in session, never a token: a leaked token must not be able to
	// take the account by changing its password.
	r.With(s.RequireSession).Put("/password", s.handleChangePassword)
	return r
}

// InviteRoutes returns the admin-only /api/invites subtree.
func (s *Service) InviteRoutes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.RequireAdmin)
	r.Get("/", s.handleListInvites)
	r.Post("/", s.handleCreateInvite)
	r.Delete("/{inviteID}", s.handleRevokeInvite)
	return r
}

// ---------- setup status ----------

type setupStatus struct {
	// Open says the very first account can be created right now, without an
	// invite. The login screen reads this to decide whether to show a sign-in
	// form or a "create the first account" form.
	Open bool `json:"open"`
	// ClosesAt is when the window lapses. Null once it has, or once anybody has
	// registered — the two ways it ends.
	ClosesAt *time.Time `json:"closes_at"`
}

func (s *Service) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	open, closesAt, err := s.setupWindow(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: setup status", err)
		return
	}
	st := setupStatus{Open: open}
	if open {
		st.ClosesAt = &closesAt
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

// setupWindow evaluates the operator's two conditions: no users exist AND the
// process has been up less than the configured window.
//
// BOTH, which is what makes the window unable to reopen. Uptime alone would
// mean a restart of a long-running instance briefly accepting an
// unauthenticated admin creation; an empty-users check alone would leave a
// never-used instance permanently open.
func (s *Service) setupWindow(ctx context.Context) (open bool, closesAt time.Time, err error) {
	n, err := s.q.CountUsers(ctx)
	if err != nil {
		return false, time.Time{}, err
	}
	if n > 0 {
		return false, time.Time{}, nil
	}
	deadline := s.startedAt.Add(setupWindow)
	return time.Now().Before(deadline), deadline, nil
}

// ---------- login ----------

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) {
	s.markHTTPS(w, r)

	var req loginRequest
	if !readBody(w, r, &req) {
		return
	}
	ctx := r.Context()
	address := s.ClientAddr(r)

	blocked, err := s.signInBlocked(ctx, address)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: block lookup", err)
		return
	}

	user, err := s.q.GetUserByUsername(ctx, strings.TrimSpace(req.Username))
	found := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteInternal(w, r, s.logger, "auth: user lookup", err)
		return
	}
	account := ""
	if found {
		account = user.Username
	}

	// Blocked: the password is never checked — the right one gets no
	// further than a wrong one — and the answer is a wrong password's, after
	// as long as checking one takes. Only this sign-in is refused; sessions
	// and tokens already held from this address are never asked.
	if blocked {
		s.pauseLikeACompare(ctx)
		s.recordFailure(ctx, address, account)
		s.failLogin(w, r)
		return
	}

	if !found {
		// No such user. Burn the same work a real check would before answering,
		// or the response time answers "does this username exist" for free.
		s.equaliseTiming()
		s.recordFailure(ctx, address, "")
		s.failLogin(w, r)
		return
	}

	if err := bcryptCompare(user.PasswordHash, req.Password); err != nil {
		s.recordFailure(ctx, address, account)
		s.failLogin(w, r)
		return
	}
	s.forgetFailures(ctx, address)

	// Asked BEFORE the session is started, so that a database failure here is a
	// plain 500 on a sign-in that did not happen, rather than a 500 holding a
	// live session cookie the client was never told about.
	manages, err := s.q.UserManagesAnyLibrary(r.Context(), user.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: manage check", err)
		return
	}

	raw, expires, err := s.startSession(r.Context(), r, user.ID, req.Remember)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: start session", err)
		return
	}
	s.setSessionCookie(w, r, raw, expires)

	// The token is in the body as well as the cookie, for the native client —
	// which has no cookie jar and needs the bearer form. A browser ignores it.
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"user":       publicUser(user, manages),
		"token":      raw,
		"expires_at": expires,
	})
}

// failLogin answers every credential failure identically.
//
// One message for "no such user" and "wrong password", because two messages is
// a username oracle that no amount of timing equalisation can close.
func (s *Service) failLogin(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeInvalidLogin,
		"That username and password do not match.")
}

func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) {
	if raw := tokenFrom(r); raw != "" {
		if err := s.q.DeleteSession(r.Context(), hashToken(raw)); err != nil {
			s.logger.Warn("auth: could not delete session on logout", "err", err)
		}
	}
	// The cookie is cleared regardless of whether the delete worked, and the
	// response is 204 regardless of whether there was a session. Logging out
	// must never fail: a client that cannot clear its own credential is stuck.
	s.clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	s.markHTTPS(w, r)
	user, ok := UserFrom(r.Context())
	if !ok {
		// Unreachable behind RequireUser; handled rather than asserted because
		// a panic here would be a 500 on the endpoint the whole client depends
		// on to decide whether it is signed in.
		httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeUnauthorized, "Sign in to continue.")
		return
	}
	s.learnPublicURL(r, user)
	manages, err := s.q.UserManagesAnyLibrary(r.Context(), user.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: manage check", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, publicUser(user, manages))
}

// ---------- registration ----------

type registerRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
	// Invite is required once the setup window has closed, and ignored during
	// it — the first account is the one that hands out invites, so it cannot
	// need one.
	Invite string `json:"invite"`
}

func (s *Service) handleRegister(w http.ResponseWriter, r *http.Request) {
	s.markHTTPS(w, r)
	if !s.checkRate(w, r, s.registerLimit) {
		return
	}

	var req registerRequest
	if !readBody(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.DisplayName == "" {
		req.DisplayName = req.Username
	}
	if fields := validateRegistration(req); len(fields) > 0 {
		httpx.WriteFieldErrors(w, r, fields)
		return
	}

	hash, err := HashPassword(req.Password)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: hash password", err)
		return
	}

	user, isBootstrap, err := s.createUser(r.Context(), req, hash)
	switch {
	case errors.Is(err, errRegistrationClosed):
		httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeRegistrationOff,
			"Registration is closed. You need an invite link to create an account.")
		return
	case errors.Is(err, errBadInvite):
		httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden,
			"That invite is not valid — it may have expired or already been used.")
		return
	case errors.Is(err, errUsernameTaken):
		httpx.WriteFieldErrors(w, r, map[string]string{"username": "That username is already taken."})
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "auth: create user", err)
		return
	}

	if isBootstrap {
		// The one unauthenticated account creation the service ever performs.
		// Logged at INFO with the username, because an operator reviewing logs
		// after exposing the port needs to be able to see whether it was them.
		s.logger.Info("auth: first account created — this instance now has an administrator",
			"username", user.Username)
	}

	// Sign the new account in immediately. Making someone type the password
	// they just chose adds a failure point and no security.
	raw, expires, err := s.startSession(r.Context(), r, user.ID, false)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: start session", err)
		return
	}
	s.setSessionCookie(w, r, raw, expires)
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		// false, not a lookup: an account created a moment ago has no
		// library_access row, and the bootstrap admin has no library to hold
		// one on. The next /me answers for real.
		"user":       publicUser(user, false),
		"token":      raw,
		"expires_at": expires,
	})
}

var (
	errRegistrationClosed = errors.New("auth: registration closed")
	errBadInvite          = errors.New("auth: invite not valid")
	errUsernameTaken      = errors.New("auth: username taken")
)

// createUser runs the whole registration decision inside ONE transaction,
// holding the bootstrap advisory lock for its duration.
//
// The lock is taken on every registration, not only the first. The condition
// being evaluated is "are there no users yet", and reading that outside the
// lock is what allows two simultaneous requests to both see zero and both
// become admin.
func (s *Service) createUser(ctx context.Context, req registerRequest, hash string) (dbq.User, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return dbq.User{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.q.WithTx(tx)

	if err := q.LockBootstrap(ctx, bootstrapLockKey); err != nil {
		return dbq.User{}, false, err
	}

	n, err := q.CountUsers(ctx)
	if err != nil {
		return dbq.User{}, false, err
	}

	bootstrap := n == 0 && time.Since(s.startedAt) < setupWindow

	// An invite still works during the setup window if one somehow exists, but
	// the bootstrap path does not require one.
	if !bootstrap && req.Invite == "" {
		return dbq.User{}, false, errRegistrationClosed
	}

	user, err := q.CreateUser(ctx, dbq.CreateUserParams{
		Username:     req.Username,
		DisplayName:  req.DisplayName,
		PasswordHash: hash,
		IsAdmin:      bootstrap,
	})
	if err != nil {
		if db.IsUniqueViolation(err) {
			return dbq.User{}, false, errUsernameTaken
		}
		return dbq.User{}, false, err
	}

	if !bootstrap {
		// Claim AFTER the insert, because used_by_user_id needs an id that does
		// not exist until now. The transaction is what stops a failed claim
		// leaving an orphan account behind.
		inv, err := q.ClaimInvite(ctx, dbq.ClaimInviteParams{
			UsedByUserID: user.ID,
			TokenHash:    hashToken(req.Invite),
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return dbq.User{}, false, errBadInvite
			}
			return dbq.User{}, false, err
		}
		// The libraries the invite grants, in the same transaction: the new
		// account's first page shows the shelf they were invited to.
		if err := q.GrantInviteLibraries(ctx, dbq.GrantInviteLibrariesParams{
			UserID:   user.ID,
			InviteID: inv.ID,
		}); err != nil {
			return dbq.User{}, false, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return dbq.User{}, false, err
	}
	return user, bootstrap, nil
}

// validateRegistration returns per-field problems, all of them at once. A form
// that reveals one problem per submission is a form people fill in four times.
func validateRegistration(req registerRequest) map[string]string {
	fields := map[string]string{}

	switch {
	case len(req.Username) < 3:
		fields["username"] = "Pick a username of at least 3 characters."
	case len(req.Username) > 32:
		fields["username"] = "Usernames are at most 32 characters."
	case !validUsername(req.Username):
		fields["username"] = "Use letters, numbers, dots, dashes and underscores only."
	}

	if problem := passwordProblem(req.Password); problem != "" {
		fields["password"] = problem
	}

	if req.DisplayName == "" {
		fields["display_name"] = "Give a name to show other people."
	} else if len([]rune(req.DisplayName)) > 64 {
		fields["display_name"] = "Display names are at most 64 characters."
	}

	return fields
}

// passwordProblem is what is wrong with a new password, or "". One rule for
// registering and for changing it.
//
// A length floor and nothing else. Composition rules (an uppercase, a digit, a
// symbol) measurably push people toward "Password1!" and are not worth the
// friction; length is the property that actually costs an attacker anything.
func passwordProblem(password string) string {
	if len(password) > 72 {
		// bcrypt silently truncates at 72 BYTES. Refusing is the honest answer:
		// accepting means a password whose tail does nothing, which nobody
		// would guess from the outside.
		return "That password is too long — 72 characters is the maximum."
	}
	if len([]rune(password)) < 10 {
		return "Use a password of at least 10 characters. A short phrase works well."
	}
	return ""
}

func validUsername(s string) bool {
	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// ---------- invites ----------

type inviteResponse struct {
	ID        string    `json:"id"`
	Email     string    `json:"email,omitempty"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	// What registering with it grants. Always a list, empty when it grants
	// nothing, so the page can say so rather than test for a missing key.
	Libraries []inviteLibrary `json:"libraries"`
}

// inviteLibrary is one library an invite grants: whoever registers with it
// sees the library, and manages it when CanManage is set.
type inviteLibrary struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	CanManage bool   `json:"can_manage"`
}

type createInviteRequest struct {
	Email     string          `json:"email"`
	Note      string          `json:"note"`
	Libraries []inviteLibrary `json:"libraries"`
}

func (s *Service) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	admin, _ := UserFrom(r.Context())

	var req createInviteRequest
	if !readBody(w, r, &req) {
		return
	}

	ttl, err := s.settings.Duration(r.Context(), settings.KeyInviteTTL)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: invite ttl", err)
		return
	}
	raw, hash, err := newToken()
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: mint invite", err)
		return
	}
	expires := time.Now().Add(ttl)

	inv, granted, err := s.createInvite(r.Context(), dbq.CreateInviteParams{
		TokenHash:       hash,
		CreatedByUserID: admin.ID,
		Email:           strings.TrimSpace(req.Email),
		Note:            strings.TrimSpace(req.Note),
		ExpiresAt:       pgtype.Timestamptz{Time: expires, Valid: true},
	}, req.Libraries)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: create invite", err)
		return
	}

	public := s.publicURL(r.Context())
	url := inviteURL(r, s.proxyHops(r.Context()), public, raw)

	// Email is a CONVENIENCE laid on top, never a precondition. The invite
	// already exists and its link is in the response below; if there is no
	// mailer, no SMTP host, or no address to send to, nothing here runs and
	// nothing is lost.
	//
	// Queued rather than sent inline: an SMTP dial in this handler would make
	// creating an invite as slow and as failure-prone as the mail server, for
	// a step that has already succeeded.
	emailed, notEmailed := false, ""
	if s.mailer != nil && inv.Email != "" {
		if ok, err := s.mailer.Configured(r.Context()); err != nil {
			s.logger.Warn("auth: could not check email configuration", "err", err)
		} else if ok && public == "" {
			// AN EMAILED LINK COMES FROM THE OPERATOR, NEVER FROM THE REQUEST.
			// The admin sees the link below before sharing it; the
			// person reading an email cannot tell where it was built from.
			notEmailed = "Not emailed: this server's public address is not known yet. It is filled in the first time an admin opens this site at its public https address, or set it under Behind a proxy. Send the link below yourself."
		} else if ok {
			// context.Background(), NOT the request's: the request's context is
			// cancelled the moment the response is written, which would abort
			// the send and record it as a cancellation the admin caused.
			s.mailer.QueueInvite(context.Background(), inv.Email, url, expires)
			emailed = true
		}
	}

	// The ONLY response that ever carries the token. It is not retrievable
	// afterwards — the database holds a hash — so the UI must show it now and
	// say so, WHETHER OR NOT the email was queued. Hiding the link because a
	// message is on its way would lose the invite when delivery fails.
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"invite": inviteResponse{
			ID:        db.UUIDString(inv.ID),
			Email:     inv.Email,
			Note:      inv.Note,
			CreatedAt: inv.CreatedAt.Time,
			ExpiresAt: inv.ExpiresAt.Time,
			CreatedBy: admin.DisplayName,
			Libraries: granted,
		},
		"token":       raw,
		"url":         url,
		"emailed":     emailed,
		"not_emailed": notEmailed,
	})
}

// createInvite makes the invite and the libraries it grants in one
// transaction, so an invite never exists granting less than the admin chose.
// It answers the grants as written: an id that names no library, or is not an
// id at all, is left out rather than failing the invite.
func (s *Service) createInvite(ctx context.Context, params dbq.CreateInviteParams, libraries []inviteLibrary) (dbq.Invite, []inviteLibrary, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return dbq.Invite{}, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.q.WithTx(tx)

	inv, err := q.CreateInvite(ctx, params)
	if err != nil {
		return dbq.Invite{}, nil, err
	}
	for _, l := range libraries {
		id, ok := db.ParseUUID(l.ID)
		if !ok {
			continue
		}
		if err := q.AddInviteLibrary(ctx, dbq.AddInviteLibraryParams{
			InviteID:  inv.ID,
			LibraryID: id,
			CanManage: l.CanManage,
		}); err != nil {
			return dbq.Invite{}, nil, err
		}
	}
	rows, err := q.ListPendingInviteLibraries(ctx)
	if err != nil {
		return dbq.Invite{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return dbq.Invite{}, nil, err
	}
	return inv, invitesLibraries(rows).of(db.UUIDString(inv.ID)), nil
}

// inviteGrants is what each pending invite grants, by the invite's id.
type inviteGrants map[string][]inviteLibrary

// of is one invite's grants: an empty list, never nil, when it grants nothing.
func (g inviteGrants) of(id string) []inviteLibrary {
	if l := g[id]; l != nil {
		return l
	}
	return []inviteLibrary{}
}

// invitesLibraries groups what each pending invite grants by the invite's id,
// every invite's list in the order the query gave (by library name).
func invitesLibraries(rows []dbq.ListPendingInviteLibrariesRow) inviteGrants {
	out := inviteGrants{}
	for _, row := range rows {
		id := db.UUIDString(row.InviteID)
		out[id] = append(out[id], inviteLibrary{
			ID:        db.UUIDString(row.LibraryID),
			Name:      row.Name,
			CanManage: row.CanManage,
		})
	}
	return out
}

// inviteURL builds the link the admin pastes to somebody: from the configured
// public address when there is one, and otherwise from the request.
//
// Without one, the admin is looking at this instance through whatever hostname
// they would share, and sees the link before sending it. A trusted proxy's
// X-Forwarded-Host and X-Forwarded-Proto are honoured because the proxy in
// front is the only thing that knows the public name — and only a trusted
// one's, or anyone could hand the admin a link to somewhere else. A
// link that goes out by email is never built this way.
func inviteURL(r *http.Request, hops int, public, token string) string {
	if public != "" {
		return public + "/register?invite=" + token
	}
	scheme := "http"
	if viaHTTPS(r, hops) {
		scheme = "https"
	}
	return scheme + "://" + publicHost(r, hops) + "/register?invite=" + token
}

func (s *Service) handleListInvites(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListPendingInvites(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: list invites", err)
		return
	}
	grants, err := s.q.ListPendingInviteLibraries(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: list invite libraries", err)
		return
	}
	granted := invitesLibraries(grants)
	out := make([]inviteResponse, 0, len(rows))
	for _, row := range rows {
		id := db.UUIDString(row.ID)
		item := inviteResponse{
			ID:        id,
			Email:     row.Email,
			Note:      row.Note,
			CreatedAt: row.CreatedAt.Time,
			ExpiresAt: row.ExpiresAt.Time,
			Libraries: granted.of(id),
		}
		if row.CreatedByName != nil {
			item.CreatedBy = *row.CreatedByName
		}
		out = append(out, item)
	}
	httpx.WritePage(w, out, "")
}

func (s *Service) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := db.ParseUUID(chi.URLParam(r, "inviteID"))
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such invite.")
		return
	}
	if err := s.q.RevokeInvite(r.Context(), id); err != nil {
		httpx.WriteInternal(w, r, s.logger, "auth: revoke invite", err)
		return
	}
	// 204 whether or not a row matched. An invite claimed a moment ago is gone
	// for the same reason the admin wanted it gone, and reporting 404 there
	// would make a successful outcome look like a failure.
	w.WriteHeader(http.StatusNoContent)
}

// ---------- shared ----------

func (s *Service) checkRate(w http.ResponseWriter, r *http.Request, l *limiter) bool {
	ok, retryIn := l.allow(s.ClientAddr(r))
	if ok {
		return true
	}
	w.Header().Set("Retry-After", retryAfterSeconds(retryIn))
	httpx.WriteError(w, r, http.StatusTooManyRequests, httpx.CodeRateLimited,
		"Too many attempts. Try again in a minute.")
	return false
}

func retryAfterSeconds(d time.Duration) string {
	secs := int(d.Seconds())
	if secs < 1 {
		secs = 1
	}
	return strconv.Itoa(secs)
}
