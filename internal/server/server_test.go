package server_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/api"
	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/server"
)

// spaMarker is what the stub SPA answers with. Any test that finds this in a
// response knows the request reached the catch-all.
const spaMarker = "<!doctype html><title>shell</title>"

func newTestServer(t *testing.T) http.Handler {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)

	// A nil pool throughout. Every assertion below is about ROUTING, and none
	// of these paths reaches a query — which is the point: the routing must be
	// verifiable without a database, or it only ever gets tested by accident.
	// nil mailer: email is optional everywhere, and these tests are about routing.
	authSvc := auth.New(nil, nil, nil, logger)

	return server.New(server.Deps{
		Logger:  logger,
		Version: "test",
		API:     api.New(api.Deps{Auth: authSvc, Logger: logger}),
		SPA: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, spaMarker)
		}),
	})
}

func do(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

// The assertion this whole subrouter exists for.
//
// Without a JSON NotFound under /api, an unknown API path falls through to the
// SPA catch-all, has no file extension, and is answered with the HTML shell at
// 200. A client parsing that as JSON reports a syntax error and names no
// endpoint — so a typo in a fetch URL costs an afternoon instead of a second.
func TestUnknownAPIPathIsJSON404AndNotTheShell(t *testing.T) {
	h := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/api/does-not-exist")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, spaMarker) {
		t.Fatal("an unknown /api path was answered with the SPA shell")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type %q, want application/json", ct)
	}

	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("the 404 body is not an error envelope: %v", err)
	}
	if env.Error.Code != "not_found" {
		t.Fatalf("code %q, want not_found", env.Error.Code)
	}
}

func TestWrongMethodOnAnAPIRouteIsJSON(t *testing.T) {
	h := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/api/auth/login") // login is POST-only

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("Content-Type %q, want application/json", ct)
	}
}

// A client route must reach the SPA, or the app works when clicked and 404s on
// reload, bookmark and shared link.
func TestAClientRouteGetsTheShell(t *testing.T) {
	h := newTestServer(t)
	for _, path := range []string{"/", "/login", "/settings/providers"} {
		rec := do(t, h, http.MethodGet, path)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status %d, want 200", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), spaMarker) {
			t.Errorf("%s: did not reach the SPA handler", path)
		}
	}
}

// Probes sit outside auth. A health check that can 401 reports the whole
// service dead the moment auth misbehaves.
func TestProbesAreReachableWithoutCredentials(t *testing.T) {
	h := newTestServer(t)

	if rec := do(t, h, http.MethodGet, "/healthz"); rec.Code != http.StatusOK {
		t.Errorf("/healthz: status %d, want 200", rec.Code)
	}
	// No pool configured, so readiness must say not-ready rather than panic.
	if rec := do(t, h, http.MethodGet, "/readyz"); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/readyz: status %d, want 503 with no database", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/version"); rec.Code != http.StatusOK {
		t.Errorf("/version: status %d, want 200", rec.Code)
	}
}

// The gate every later API subtree inherits.
func TestAnAuthedEndpointRefusesAnonymously(t *testing.T) {
	h := newTestServer(t)

	// The reader-facing surfaces. Not admin-gated — reading the catalogue is
	// what most users are here for — so their protection is RequireUser, and
	// these assert it is actually mounted.
	for _, path := range []string{
		"/api/libraries",
		"/api/books",
		"/api/books/3f2504e0-4f89-11d3-9a0c-0305e82c3301",
		"/api/review",
		"/api/review/groupings/3f2504e0-4f89-11d3-9a0c-0305e82c3301/files",
	} {
		rec := do(t, h, http.MethodGet, path)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401 — an unauthenticated caller must not reach the ACL query", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), spaMarker) {
			t.Errorf("%s: an API refusal was answered with the SPA shell", path)
		}
	}
}

// Every admin surface, enumerated.
//
// A table rather than one representative case: the failure this guards is
// someone adding a route to the wrong chi.Group and it silently inheriting no
// middleware at all. That mistake is invisible in review — the route works —
// and only shows up as an anonymous caller reading the provider list.
//
// The assertion is 401 specifically. RequireAdmin answers 403 for a signed-in
// non-admin and 401 for anonymous, and collapsing those would tell an attacker
// whether their session is valid.
func TestEveryAdminSurfaceRefusesAnonymously(t *testing.T) {
	h := newTestServer(t)

	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/libraries"},
		{http.MethodPatch, "/api/libraries/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodDelete, "/api/libraries/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodGet, "/api/libraries/3f2504e0-4f89-11d3-9a0c-0305e82c3301/access"},

		{http.MethodGet, "/api/root-folders"},
		{http.MethodPost, "/api/root-folders"},
		{http.MethodPatch, "/api/root-folders/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodDelete, "/api/root-folders/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodPost, "/api/root-folders/3f2504e0-4f89-11d3-9a0c-0305e82c3301/scan"},

		{http.MethodPost, "/api/libraries/3f2504e0-4f89-11d3-9a0c-0305e82c3301/scan"},

		// Review queue mutations. RequireUser rather than RequireAdmin, but an
		// anonymous caller must still be refused before the handler — which is
		// what this asserts, since a nil pool makes any handler that ran panic
		// into a 500.
		{http.MethodPost, "/api/review/groupings/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodPost, "/api/review/pairs/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodPost, "/api/review/alerts/3f2504e0-4f89-11d3-9a0c-0305e82c3301/dismiss"},
		// Not a mutation, but the history of decisions about a library, which an
		// anonymous caller has no more business reading than the queue itself.
		{http.MethodGet, "/api/review/alerts/resolved"},
		// Reading state is per-user and must never be writable anonymously —
		// an unauthenticated POST here would file a finished record against
		// nobody.
		{http.MethodGet, "/api/series/3f2504e0-4f89-11d3-9a0c-0305e82c3301/books"},
		{http.MethodPost, "/api/books/3f2504e0-4f89-11d3-9a0c-0305e82c3301/finished"},
		{http.MethodDelete, "/api/books/3f2504e0-4f89-11d3-9a0c-0305e82c3301/finished"},

		{http.MethodGet, "/api/scans"},
		{http.MethodGet, "/api/scans/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodDelete, "/api/scans/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},

		{http.MethodGet, "/api/providers"},
		{http.MethodPatch, "/api/providers/openlibrary"},
		{http.MethodPut, "/api/providers/openlibrary/api-key"},
		{http.MethodDelete, "/api/providers/openlibrary/api-key"},

		{http.MethodGet, "/api/settings"},
		{http.MethodPut, "/api/settings/auth.session_ttl"},
		{http.MethodDelete, "/api/settings/auth.session_ttl"},
		// Names the admin's own address and the proxies' chain.
		{http.MethodGet, "/api/settings/forwarding"},

		{http.MethodGet, "/api/email/status"},
		{http.MethodGet, "/api/email/deliveries"},
		{http.MethodPost, "/api/email/test"},

		// Unscoped counts across every library, so an anonymous caller must not
		// learn even that a defect exists.
		{http.MethodGet, "/api/maintenance/integrity"},

		{http.MethodGet, "/api/users"},
		{http.MethodGet, "/api/users/3f2504e0-4f89-11d3-9a0c-0305e82c3301/libraries"},
		{http.MethodGet, "/api/invites"},
		{http.MethodPost, "/api/invites"},
		{http.MethodDelete, "/api/invites/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},

		// Names addresses and the accounts tried from them.
		{http.MethodGet, "/api/sign-in-blocks"},

		// Your sessions and your password: RequireSession, which
		// refuses anonymously before it asks about the credential.
		{http.MethodGet, "/api/sessions"},
		{http.MethodDelete, "/api/sessions/3f2504e0-4f89-11d3-9a0c-0305e82c3301"},
		{http.MethodPost, "/api/sessions/end-others"},
		{http.MethodPut, "/api/auth/password"},
		{http.MethodDelete, "/api/sign-in-blocks/203.0.113.7"},
	}

	for _, route := range routes {
		rec := do(t, h, route.method, route.path)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: status %d, want 401", route.method, route.path, rec.Code)
		}
		// A nil pool means any handler that actually ran would panic and the
		// Recoverer would turn it into a 500. Seeing 401 therefore proves the
		// middleware refused BEFORE the handler, not merely that the response
		// looked right.
		if rec.Code == http.StatusInternalServerError {
			t.Errorf("%s %s: reached the handler", route.method, route.path)
		}
	}
}

// The one public auth route that is not a POST, and the SPA must not swallow it.
func TestSetupStatusIsPublic(t *testing.T) {
	h := newTestServer(t)
	rec := do(t, h, http.MethodGet, "/api/auth/setup")

	// A nil pool makes CountUsers fail, so this is a 500 rather than a 200 —
	// which is fine and is the point: it proves the request REACHED the
	// handler instead of being refused by auth or absorbed by the SPA.
	if rec.Code == http.StatusUnauthorized {
		t.Fatal("the setup probe requires auth — a fresh instance could never be set up")
	}
	if strings.Contains(rec.Body.String(), spaMarker) {
		t.Fatal("the setup probe was answered with the SPA shell")
	}
}

// No middleware may rewrite where a request came from. chi's RealIP
// did, from headers anyone can send, which let a guesser give every login
// attempt a fresh address. internal/auth reads the forwarding headers by the
// trusted hop count instead, and only where it needs to.
func TestNoMiddlewareRewritesTheRemoteAddress(t *testing.T) {
	var seen string
	h := server.New(server.Deps{
		Logger: slog.New(slog.DiscardHandler),
		SPA: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			seen = r.RemoteAddr
		}),
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.2:41234"
	req.Header.Set("X-Forwarded-For", "6.6.6.6")
	req.Header.Set("X-Real-IP", "7.7.7.7")
	req.Header.Set("True-Client-IP", "8.8.8.8")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if seen != "10.0.0.2:41234" {
		t.Fatalf("RemoteAddr became %q — a client's header chose its own address", seen)
	}
}

// Every answer carries the protective headers: the page, the API, and
// a path nothing claims. An /api answer also carries a policy that runs
// nothing if it is ever opened as a page, and the shell keeps its own.
func TestEveryResponseCarriesTheSecurityHeaders(t *testing.T) {
	h := newTestServer(t)
	for _, path := range []string{"/", "/books/b1/read", "/api/nope", "/api/auth/me"} {
		rec := do(t, h, http.MethodGet, path)
		for header, want := range map[string]string{
			"X-Content-Type-Options": "nosniff",
			"Referrer-Policy":        "strict-origin-when-cross-origin",
			"Permissions-Policy":     "camera=()",
		} {
			if got := rec.Header().Get(header); !strings.Contains(got, want) {
				t.Errorf("%s: %s is %q, want it to carry %q", path, header, got, want)
			}
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if strings.HasPrefix(path, "/api/") && !strings.Contains(csp, "default-src 'none'") {
			t.Errorf("%s: an API answer opened as a page could run something: %q", path, csp)
		}
		if cc := rec.Header().Get("Cache-Control"); strings.HasPrefix(path, "/api/") && cc != "no-store" {
			t.Errorf("%s: an API answer may be kept by a cache in front: Cache-Control %q", path, cc)
		}
	}
}

// A form on another site — a sibling subdomain included — cannot make a
// signed-in browser write. The app and token clients send neither
// header and pass.
func TestAWriteFromAnotherSiteIsRefused(t *testing.T) {
	h := newTestServer(t)
	send := func(headers map[string]string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for name, headers := range map[string]map[string]string{
		"cross-site":          {"Sec-Fetch-Site": "cross-site"},
		"a sibling subdomain": {"Sec-Fetch-Site": "same-site"},
		"an origin elsewhere": {"Origin": "https://evil.example"},
	} {
		if code := send(headers); code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", name, code)
		}
	}
	for name, headers := range map[string]map[string]string{
		"the page itself": {"Sec-Fetch-Site": "same-origin"},
		"the Android app": {},
		"this origin":     {"Origin": "http://example.com"},
	} {
		if code := send(headers); code == http.StatusForbidden {
			t.Errorf("%s was refused as cross-origin", name)
		}
	}
}

// A whole file held to the bandwidth ceiling takes minutes. The request bound
// must not reach those routes, or the pacer's wait ends — and the download
// with it — when the bound does. Every other route keeps it.
func TestOnlyTheWholeFileRoutesOutliveTheRequestBound(t *testing.T) {
	left := map[string]time.Duration{}
	h := server.New(server.Deps{
		Logger: slog.New(slog.DiscardHandler),
		API: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			left[r.URL.Path] = -1
			if at, has := r.Context().Deadline(); has {
				left[r.URL.Path] = time.Until(at)
			}
		}),
	})
	const none, short = 0, 1
	for path, want := range map[string]int{
		"/api/media/f1/stream":   none,
		"/api/media/f1/download": none,
		"/api/client/apk":        none,
		"/api/cast/f1.m4a":       none,
		"/api/cast/f1.wav":       none,
		"/api/cast/links":        short,
		"/api/client/version":    short,
		"/api/books":             short,
	} {
		do(t, h, http.MethodGet, path)
		d, ok := left[path]
		got := none
		if d > 0 {
			got = short
		}
		if !ok || got != want {
			t.Errorf("%s: bound %v (reached=%v), want kind %d", path, d, ok, want)
		}
	}
}
