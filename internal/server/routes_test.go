package server_test

import (
	"log/slog"
	"net/http"
	"regexp"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/Fabled-Sword/librarian/internal/api"
	"github.com/Fabled-Sword/librarian/internal/auth"
)

// EVERY ROUTE'S GATE. The tables above name the routes someone
// thought of; this walks the routes the router actually has, so a route added
// to the wrong group — which works, and looks fine in review — cannot reach
// the public internet unguarded.
//
// The only answers an anonymous caller may get from /api are a refusal, or
// one of these, each public because it is how a person becomes signed in —
// or, for /cast, because a signed link is the credential.
var publicRoutes = map[string]bool{
	"GET /auth/setup":     true, // whether the first account may be made
	"POST /auth/login":    true,
	"POST /auth/logout":   true, // ends whatever credential came with it, if any
	"POST /auth/register": true, // invite-only after the setup window
	// A speaker's fetch: it has no session, and is let in by the link's own
	// signature (internal/api cast tests refuse an altered one).
	"GET /cast/{name}":  true,
	"HEAD /cast/{name}": true,
}

var routeParam = regexp.MustCompile(`\{[^}]*\}`)

func TestNoAPIRouteIsOpenOutsideTheAllowlist(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	routes, ok := api.New(api.Deps{Auth: auth.New(nil, nil, nil, logger), Logger: logger}).(chi.Routes)
	if !ok {
		t.Fatal("the API is not a chi router, so its routes cannot be walked")
	}
	h := newTestServer(t)

	seen := map[string]bool{}
	walked := 0
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		walked++
		key := method + " " + route
		seen[key] = true
		if publicRoutes[key] {
			return nil
		}
		path := "/api" + routeParam.ReplaceAllString(route, "3f2504e0-4f89-11d3-9a0c-0305e82c3301")
		rec := do(t, h, method, path)
		// A nil pool: a handler that ran would panic into a 500, so 401 here
		// means the guard refused BEFORE the handler.
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s answered an anonymous caller %d — guard it, or name it in publicRoutes", key, rec.Code)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The walk must have found the API, or every route above passed by not
	// being asked about.
	if walked < 100 {
		t.Fatalf("walked only %d routes", walked)
	}
	// An allowlist entry for a route that no longer exists is how a list like
	// this rots into something nobody can trust.
	for key := range publicRoutes {
		if !seen[key] {
			t.Errorf("publicRoutes names %s, which the router does not have", key)
		}
	}
}
