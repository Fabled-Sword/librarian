// Package server assembles the HTTP surface: middleware, probes, and the routes
// later steps mount onto it.
//
// Everything the operator can do reaches the product through here — there is no
// command-line entry point and there will not be one. That is why
// this package is the assembly point rather than a detail of main().
package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// requestTimeout bounds any single request.
//
// A wait that can fail to answer carries a deadline. 30s is generous
// for a JSON call and deliberately not applied to the routes that stream a book
// or run a scan — those get their own bounds when they are added, because a
// blanket timeout tuned for an audiobook download is no timeout at all for an
// API.
const requestTimeout = 30 * time.Second

// LongLived is the routes requestTimeout is not applied to: the ones that send
// a whole file. Held to the bandwidth ceiling, a 500 MB book takes
// minutes, and a deadline on its context would end the pacer's wait — and the
// download with it — thirty seconds in. Their bound is the listener: a client
// that goes away cancels the request.
//
// A speaker's stream is one of them: /api/cast/ sends a whole part, or renders
// one through ffmpeg on the request's context, for as long as the speaker plays
// it. A speaker that goes away cancels it like any other client.
//
// An e-reader's download is one too: /api/opds/media/ is the same handler as
// /api/media/, mounted again behind the reading apps' sign-in.
//
// internal/api's TestEveryPacedRouteIsExemptFromTheRequestTimeout reads the
// routes held to the bandwidth ceiling out of the code and fails until this
// list covers every one.
var LongLived = []string{"/api/media/", "/api/opds/media/", "/api/client/apk", "/api/cast/"}

// castLinks is under /api/cast/ but is an ordinary call: it signs links and
// answers, so it keeps the bound.
const castLinks = "/api/cast/links"

// bounded is middleware.Timeout for every route but the long-lived ones.
func bounded(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		withTimeout := middleware.Timeout(timeout)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, prefix := range LongLived {
				if strings.HasPrefix(r.URL.Path, prefix) && r.URL.Path != castLinks {
					next.ServeHTTP(w, r)
					return
				}
			}
			withTimeout.ServeHTTP(w, r)
		})
	}
}

// readyTimeout bounds the readiness probe's database check. Short on purpose: a
// probe that hangs is a probe that never reports unhealthy, which is the exact
// failure it exists to catch.
const readyTimeout = 2 * time.Second

// Deps are what the server needs. A nil Pool is allowed and makes /readyz
// report not-ready rather than panicking — useful in tests, and honest.
type Deps struct {
	Pool    *pgxpool.Pool
	Logger  *slog.Logger
	Version string
	// SPA serves the embedded web client at every path the API does not claim.
	// Injected as a plain http.Handler rather than imported, so this package
	// stays independent of the frontend embed and can be tested without one.
	// A nil SPA leaves unknown paths 404ing, which is what the Go tests want.
	SPA http.Handler
	// API serves the whole /api subtree, including its own JSON NotFound.
	// Injected as a plain http.Handler for the same reason SPA is: this
	// package assembles the server, it does not decide what the API contains.
	// Nil leaves /api unmounted, which the probe-only tests want.
	API http.Handler
}

type server struct {
	pool    *pgxpool.Pool
	logger  *slog.Logger
	version string
}

// New returns the root handler.
func New(deps Deps) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &server{pool: deps.Pool, logger: logger, version: deps.Version}

	r := chi.NewRouter()

	// Outermost first: recover from a panic before anything else sees it, tag
	// the request so a log line and an error response can be correlated, log,
	// then bound the request.
	r.Use(middleware.Recoverer)
	r.Use(securityHeaders)
	r.Use(middleware.RequestID)
	r.Use(sameOriginWrites())
	// NO RealIP. It rewrote RemoteAddr from the left-most
	// X-Forwarded-For entry, or True-Client-IP, from anyone — so every login
	// attempt could arrive from a fresh address of the guesser's choosing.
	// Where a request came from is internal/auth's ClientAddr, by the trusted
	// hop count in Settings, read where it is used. The request log below
	// names the connection's peer, which behind a proxy is the proxy.
	r.Use(middleware.Logger)
	r.Use(bounded(requestTimeout))

	// Probes sit OUTSIDE any auth that later steps add. An orchestrator has no
	// credentials, and a health check that can 401 is a health check that
	// reports the whole service dead the moment auth misbehaves.
	r.Get("/healthz", s.handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	r.Get("/version", s.handleVersion)

	// /api is claimed BEFORE the SPA catch-all, and carries its own JSON
	// NotFound (see internal/api). That ordering is what stops an unknown API
	// path being answered with the HTML shell at 200 — a client then reports a
	// JSON parse error naming no endpoint, and a typo in a fetch URL costs an
	// afternoon instead of a second.
	if deps.API != nil {
		r.Mount("/api", deps.API)
	}

	// The SPA takes every path the routes above do not, and answers a client
	// route with the app shell — see web.Handler for why that is not an
	// http.FileServer.
	//
	// It is mounted LAST and /api is claimed above it, which is what keeps an
	// unknown API path out of this handler. Do not add an API route outside the
	// /api subtree.
	if deps.SPA != nil {
		r.Handle("/*", deps.SPA)
	}

	return r
}

// handleHealthz answers whether the process is alive. It deliberately touches
// nothing: liveness failing means "restart me", and restarting a healthy
// process because Postgres is down is how a database blip becomes an outage.
func (s *server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReadyz answers whether the service can actually serve, and therefore
// ACTUALLY CHECKS POSTGRES.
//
// The distinction from /healthz is the whole point. An assertion that cannot
// fail is not an assertion — the same argument the migrate job's
// EXPECTED_TABLES comment makes — and "the process is up" is not "the service
// works". Swarm gates rolling updates on this, so a version of it that always
// returns 200 would report a broken deploy as successful.
func (s *server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.pool == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "not_ready", "reason": "no database configured",
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		// Logged rather than returned: the reason may name the host, the user
		// or the failure mode, and a probe endpoint is reachable by anything
		// that can reach the port.
		s.logger.Warn("readyz: database unreachable", "err", err)
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "not_ready", "reason": "database unreachable",
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"version": s.version})
}

// apiPolicy is the Content-Security-Policy on every /api answer. Nothing under
// /api is a page: the app fetches it, and a fetched response's policy binds
// nothing. It matters only if an answer is OPENED — a book's file, a cover or
// an SVG someone put in a library, navigated to directly — and then it runs
// nothing, loads nothing and cannot be framed. The page's own policy is the
// shell's (web/embed.go).
const apiPolicy = "default-src 'none'; frame-ancestors 'none'; sandbox"

// securityHeaders goes on every response. Set before the handler runs, so a
// handler that knows better — the shell, with its own policy — overrides it
// rather than racing it.
//
//   - nosniff: a file is what its Content-Type says, never what its bytes look
//     like, so a book's file cannot be taken for a script.
//   - Referrer-Policy: another site is told the origin a link came from and
//     never the path, which names the book.
//   - Permissions-Policy: nothing here uses the camera, microphone, location,
//     payments or USB, so no page may ask.
//
// HSTS is not here. It needs the trusted hop count, which is a settings read,
// and settings stay off the per-request path; internal/auth sends it from
// sign-in and /me instead.
// sameOriginWrites refuses a state-changing request a browser says came from
// another site — Go's own CrossOriginProtection, which reads
// Sec-Fetch-Site and falls back to comparing Origin with Host.
//
// SameSite=Lax on the session cookie already keeps a cross-SITE form post
// from carrying it. This closes what Lax leaves: a sibling subdomain is the
// same site, and on a host shared with other apps that is the attacker's
// easiest seat. A request with neither header — the Android app, a script
// with a token — is not a browser's and passes; it carries its credential
// explicitly, which is what CSRF cannot forge.
func sameOriginWrites() func(http.Handler) http.Handler {
	guard := http.NewCrossOriginProtection()
	guard.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden,
			"This request came from another site, and was refused.")
	}))
	return guard.Handler
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Content-Security-Policy", apiPolicy)
			// Nothing an API answers is anybody else's to keep: it is one
			// person's library behind their credential, and a cache in front
			// (Cloudflare, a corporate proxy) holding it could hand it to the
			// next person through. A handler that may be cached says so
			// itself, and privately — covers and audio set `private`, which
			// replaces this.
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
