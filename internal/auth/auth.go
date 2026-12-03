// Package auth answers two questions for every request: who is this, and may
// they do this.
//
// One credential system, two presentations. A browser sends a session cookie; a
// native client sends the same token as `Authorization: Bearer`. Both resolve
// through the same `sessions` row, so revoking a session logs out every device
// holding it and there is no second token type to expire, audit or forget.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/sched"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

const (
	// SessionCookie is the browser's credential. Prefixed so it cannot collide
	// with anything else on a shared hostname.
	SessionCookie = "fl_session"

	// tokenBytes is the entropy in a session or invite token. 256 bits, which
	// is not a guessing target under any threat model — the tokens are stored
	// only as SHA-256, so the database is not a credential store either.
	tokenBytes = 32

	// setupWindow is how long after startup the very first account may be
	// created without an invite.
	//
	// HARDCODED, and deliberately not a Settings row though most tuning is, and
	// the reason is structural rather than a preference. This window only has
	// meaning while NO USERS EXIST, and while no users exist nobody can sign in
	// to change it. A control whose value can never be edited during the only
	// period it governs is a control in name only.
	//
	// It is also the one knob whose wrong value is a security problem rather
	// than an inconvenience: "24h", set by someone who then walked away, is an
	// unauthenticated admin-creation endpoint left open all day.
	//
	// Fifteen minutes is enough to open a browser and choose a password, and
	// missing it costs a restart rather than anything irreversible — which is
	// why it needs no escape hatch.
	setupWindow = 15 * time.Minute

	// bcryptCost is deliberately above bcrypt.DefaultCost (10). 10 dates from
	// hardware two decades old; 12 costs roughly a quarter-second per attempt,
	// which is invisible to a person signing in and multiplies the cost of an
	// offline attack on a stolen hash by four.
	//
	// It also makes the login endpoint a CPU-exhaustion primitive, which is why
	// login and register are rate-limited before the compare rather than after.
	bcryptCost = 12

	// touchInterval bounds how often an active session writes to the database.
	// Without it every authenticated request is a write, which turns a read-only
	// page view into a row update and makes the sessions table the busiest one
	// in the schema for no benefit — the value only needs to be accurate enough
	// to expire idle sessions.
	touchInterval = time.Minute

	// maxBodyBytes bounds an auth request body. These endpoints are
	// unauthenticated by definition, so an unbounded decode is a memory
	// exhaustion primitive reachable by anyone who can reach the port.
	maxBodyBytes = 4 << 10

	// bootstrapLockKey namespaces the advisory lock that serialises first-user
	// registration. Arbitrary, but must never be reused for another lock in
	// this database — see the LockBootstrap query.
	bootstrapLockKey int64 = 7314209551207
)

// Mailer is the whole of what this package needs from email delivery, and it
// is an interface rather than the concrete outbox for two reasons: internal/auth
// must not depend on how a message is rendered, and a nil Mailer has to be a
// supported state rather than a special case.
//
// NIL MEANS NO EMAIL, which is the default and always works. The copy link is
// the floor; this only ever makes it nicer.
type Mailer interface {
	Configured(ctx context.Context) (bool, error)
	QueueInvite(ctx context.Context, to, url string, expires time.Time)
}

// Service carries everything the auth surface needs.
type Service struct {
	pool     *pgxpool.Pool
	q        *dbq.Queries
	settings *settings.Store
	mailer   Mailer
	logger   *slog.Logger

	// startedAt is half of the setup window's condition. Process uptime rather
	// than a stored timestamp, precisely so a restart reopens the window — that
	// is the documented recovery when the operator misses it.
	startedAt time.Time

	// sweeper deletes expired sessions and invites on a fixed cadence.
	// internal/sched owns the ticker, the deadline and the panic recovery.
	sweeper sched.Loop

	// registerLimit is per address, like the sign-in block, but a 429 is
	// right here: nothing about an account is hidden by refusing a form.
	// Sign-in has no limiter of this kind any more — see blocks.go.
	registerLimit *limiter

	dummyOnce sync.Once
	dummyHash []byte
	// compareCost is how long one bcrypt compare took on this machine, timed
	// when the dummy hash is made. A blocked sign-in waits this long.
	compareCost time.Duration
}

// New builds the service. mailer may be nil — see Mailer.
func New(pool *pgxpool.Pool, store *settings.Store, mailer Mailer, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		pool:      pool,
		q:         dbq.New(pool),
		settings:  store,
		mailer:    mailer,
		logger:    logger,
		startedAt: time.Now(),
		// Per address. Looser than sign-in's block because a legitimate
		// person may genuinely retry a form several times over a username
		// collision.
		registerLimit: newLimiter(20, time.Minute),
	}
}

// ---------- tokens ----------

// newToken returns the token to hand the client and the hash to store.
//
// The hash is taken over the ENCODED string, because that is what arrives back
// on the next request. Hashing the raw bytes instead would work equally well
// right up until someone changed the encoding, at which point every session in
// the database would stop resolving with no error anywhere.
func newToken() (raw string, hash []byte, err error) {
	return mintToken("", "token")
}

// mintToken is tokenBytes of randomness, encoded after prefix, and the hash of
// the whole string. Sessions and API tokens are both made here, so the two
// cannot come to differ in entropy or in what is hashed.
func mintToken(prefix, what string) (raw string, hash []byte, err error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("auth: generate %s: %w", what, err)
	}
	raw = prefix + base64.RawURLEncoding.EncodeToString(b)
	return raw, hashToken(raw), nil
}

// hashToken is SHA-256, not bcrypt, and that is not an oversight. bcrypt exists
// to make a LOW-ENTROPY secret expensive to guess. These tokens carry 256 bits
// of entropy, so there is nothing to guess; the hash exists only so that a
// database dump is not a set of live sessions. A slow KDF here would add a
// quarter-second to every authenticated request to defend against an attack
// that cannot be mounted.
func hashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// ---------- passwords ----------

// HashPassword is the only place a password becomes a stored value.
func HashPassword(password string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("auth: hash password: %w", err)
	}
	return string(h), nil
}

// equaliseTiming burns the same work a real password check would, so that
// "no such user" and "wrong password" take indistinguishable time. Without it
// the login endpoint enumerates usernames by stopwatch.
//
// The dummy hash is computed once, lazily, rather than written here as a
// constant. A hardcoded bcrypt string that is subtly malformed makes
// CompareHashAndPassword return ErrHashTooShort immediately — turning the
// defence into exactly the timing signal it was added to remove, and doing it
// silently.
func (s *Service) equaliseTiming() {
	_ = bcrypt.CompareHashAndPassword(s.dummy(), []byte("not-the-password"))
}

// dummy is the hash a no-such-user compare runs against, made once, with the
// cost of one compare timed on the way (compareCost).
func (s *Service) dummy() []byte {
	s.dummyOnce.Do(func() {
		h, err := bcrypt.GenerateFromPassword([]byte("fabled-librarian-timing-equaliser"), bcryptCost)
		if err != nil {
			// Cannot happen for a fixed valid input; if it somehow does, the
			// nil hash still costs a comparison attempt below.
			s.logger.Error("auth: could not build timing-equaliser hash", "err", err)
			return
		}
		s.dummyHash = h
		start := time.Now()
		_ = bcrypt.CompareHashAndPassword(h, []byte("not-the-password"))
		s.compareCost = time.Since(start)
	})
	return s.dummyHash
}

// ---------- sessions ----------

// startSession mints a token, stores its hash, and returns the token and its
// expiry. The caller sets the cookie or hands the token to a native client.
func (s *Service) startSession(ctx context.Context, r *http.Request, userID pgtype.UUID, remember bool) (string, time.Time, error) {
	key := settings.KeySessionTTL
	if remember {
		key = settings.KeySessionTTLExtended
	}
	ttl, err := s.settings.Duration(ctx, key)
	if err != nil {
		return "", time.Time{}, err
	}

	raw, hash, err := newToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expires := time.Now().Add(ttl)

	if _, err := s.q.CreateSession(ctx, dbq.CreateSessionParams{
		TokenHash: hash,
		UserID:    userID,
		ExpiresAt: pgtype.Timestamptz{Time: expires, Valid: true},
		UserAgent: truncate(r.UserAgent(), 512),
		Ip:        s.ClientAddr(r),
	}); err != nil {
		return "", time.Time{}, fmt.Errorf("auth: create session: %w", err)
	}
	return raw, expires, nil
}

// renew slides an active session forward by its ORIGINAL span rather than by
// the current TTL setting.
//
// The session row does not record whether "remember me" was ticked, so the
// setting alone cannot say which of the two lifetimes applies — and renewing a
// 90-day session with the 7-day value would quietly downgrade it on its next
// request. Using the span the session was granted also keeps the settings table
// off the per-request path.
//
// It also records where the session was last used from, which is why
// it takes the request: the address is a settings read, and this runs at most
// once a minute per session, not on every request.
func (s *Service) renew(r *http.Request, hash []byte, createdAt, expiresAt time.Time) {
	span := expiresAt.Sub(createdAt)
	if span <= 0 {
		return
	}
	err := s.q.TouchSession(r.Context(), dbq.TouchSessionParams{
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(span), Valid: true},
		LastIp:    s.ClientAddr(r),
		TokenHash: hash,
	})
	if err != nil {
		// Not fatal: the request is authenticated either way, and the only
		// consequence of a failed touch is that the session expires on its
		// original schedule.
		s.logger.Warn("auth: could not renew session", "err", err)
	}
}

// ---------- cookies ----------

func (s *Service) setSessionCookie(w http.ResponseWriter, r *http.Request, raw string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    raw,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		// Lax, not Strict. Strict would drop the cookie on any cross-site
		// navigation — following a shared link to a book would land the reader
		// on the login page despite being signed in. Lax still withholds it
		// from cross-site POSTs, which is the CSRF case that matters.
		SameSite: http.SameSiteLaxMode,
		// Secure when the request came over HTTPS, by the trusted
		// proxy's word, and never forced — plain HTTP on a LAN keeps working.
		Secure: s.HTTPS(r),
	})
}

func (s *Service) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.HTTPS(r),
	})
}

// ---------- helpers ----------

// truncate bounds a value taken from a request header before it reaches a text
// column. User-Agent is attacker-controlled and unbounded.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// bcryptCompare is the real password check, wrapped so the call site reads as
// an intent rather than as a library call with reversed argument order — the
// hash comes first, and getting that backwards fails open in some libraries.
func bcryptCompare(hash, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}
