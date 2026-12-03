package server_test

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/Fabled-Sword/librarian/internal/api"
	"github.com/Fabled-Sword/librarian/internal/auth"
)

// FABLED LIBRARIAN READS ITS LIBRARY FOLDERS AND NOTHING ELSE. It does not
// search for books, fetch them or keep a list of books to get: a book arrives
// by being put in a library folder. The router has no route that wants,
// requests or fetches a book, and none that lists, adds or follows books that
// are not on the shelf.

// isAcquisitionRoute is a route that searches for, fetches, wants or requests
// a book, or that keeps a catalogue of books beyond the shelf: lists them,
// adds them, or follows the authors who wrote them.
func isAcquisitionRoute(route string) bool {
	for _, prefix := range []string{"/acquisition", "/requests", "/my/requests", "/catalogue"} {
		if route == prefix || strings.HasPrefix(route, prefix+"/") {
			return true
		}
	}
	for _, suffix := range []string{"/wanted", "/auto-approve", "/follow", "/trending"} {
		if strings.HasSuffix(route, suffix) {
			return true
		}
	}
	return false
}

func TestTheAcquisitionRouteCheckCatchesEachKind(t *testing.T) {
	for _, route := range []string{
		"/acquisition", "/acquisition/search", "/requests/", "/my/requests/{id}",
		"/catalogue/works/{workID}/wanted", "/users/{userID}/auto-approve",
		"/catalogue/authors", "/authors/{personID}/follow", "/books/trending",
	} {
		if !isAcquisitionRoute(route) {
			t.Errorf("%s is not recognised as an acquisition route", route)
		}
	}
	for _, route := range []string{"/books/{editionID}", "/requestsx", "/cataloguex", "/authors/{personID}"} {
		if isAcquisitionRoute(route) {
			t.Errorf("%s is taken for an acquisition route", route)
		}
	}
}

func TestNoAPIRouteSearchesFetchesOrWantsABook(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	routes, ok := api.New(api.Deps{Auth: auth.New(nil, nil, nil, logger), Logger: logger}).(chi.Routes)
	if !ok {
		t.Fatal("the API is not a chi router, so its routes cannot be walked")
	}
	walked := 0
	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		walked++
		if isAcquisitionRoute(route) {
			t.Errorf("%s %s is a route for getting books; the library is read from its folders", method, route)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if walked == 0 {
		t.Fatal("walked no routes, so none was checked")
	}
}
