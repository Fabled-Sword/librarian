package api

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// OFFSET PAGES. A list read a page at a time by number: the
// page asked for, and the next one to ask for. Ten handlers wrote the second
// out, and two the strict form of the first. A keyset list (the log, the
// Hardcover ledger, the unmatched books) has a cursor instead; see below.

// pageParam reads a zero-based page number, clamped at zero.
//
// A bad value is page 0 rather than a 400. This is a nav control, not a
// command: the worst reading of "?alerts_page=banana" is that somebody
// hand-edited a URL, and showing them the first page is a kinder answer than
// an error page.
func pageParam(r *http.Request, name string) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 0 {
		return 0
	}
	// A page far past the end costs one empty query, which is cheap and
	// truthful. Capping it would silently show page N for a request for N+50.
	return n
}

// pageNumber is pageParam's strict reading of ?page=, for the shelf lists
// (the catalogue's books, the series shelf): a bad value is a 400 rather than
// page 0. False means the response is written.
func pageNumber(w http.ResponseWriter, r *http.Request) (int, bool) {
	v := r.URL.Query().Get("page")
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, "That is not a page number.")
		return 0, false
	}
	return n, true
}

// nextPage is the page after `page`, sent as next_page: 0 once a page came
// back short, which is how a list says it has ended. A full last page costs
// one empty request, which is cheaper than a count.
func nextPage(page, got, size int) int {
	if got < size {
		return 0
	}
	return page + 1
}

// writeRowCountedPage writes one page of a list whose total rides on every
// row as a window count. A page past the end has no row to carry it, and is
// answered without a number rather than with a wrong one; the first page's
// empty answer is a real zero. total is asked only when the page has rows.
func writeRowCountedPage[T any](w http.ResponseWriter, out []T, page, size int, total func() int64) {
	next := nextPage(page, len(out), size)
	switch {
	case len(out) > 0:
		httpx.WriteNumberedPageTotal(w, out, next, total())
	case page == 0:
		httpx.WriteNumberedPageTotal(w, out, next, 0)
	default:
		httpx.WriteNumberedPage(w, out, next)
	}
}

// KEYSET CURSORS. The cursor is the last row's sort key, its
// parts joined by \x1f and base64'd so it survives a query string. The log,
// the Hardcover ledger and the unmatched books each wrote this codec out; each
// keeps its own typed encode/decode, built from these.

// cursorParam is the ?cursor= value, "" for the first page.
func cursorParam(r *http.Request) string {
	return strings.TrimSpace(r.URL.Query().Get("cursor"))
}

func encodeCursor(parts ...string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strings.Join(parts, "\x1f")))
}

// cursorParts splits a cursor into exactly n parts; the last keeps any \x1f
// of its own. False for anything we did not write.
func cursorParts(raw string, n int) ([]string, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, false
	}
	parts := strings.SplitN(string(decoded), "\x1f", n)
	return parts, len(parts) == n
}

// cursorTime keeps every digit of the microseconds Postgres stores, so the
// next page starts exactly after the last row.
func cursorTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseCursorTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

func badCursor(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, "That cursor is not one of ours.")
}
