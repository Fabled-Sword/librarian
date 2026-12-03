// Package httpx holds the JSON conventions every handler in this service
// shares: how a success looks, how a failure looks, and how a client ties a
// response back to a log line.
//
// It exists as its own package because the alternative is deciding these
// things once per package and discovering three months later that /api/auth
// returns {"error": "..."} while /api/libraries returns {"message": "..."} and
// the web client has two error paths. Cheap to settle once; expensive to
// unify across thirty endpoints.
//
// THE CONVENTIONS
//
//   - A success is the resource itself, unwrapped. No {"data": ...} envelope —
//     it adds a level of nesting to every client access to carry no
//     information, since the HTTP status already says whether this is data.
//   - A failure is always an ErrorEnvelope, at every status, from every
//     handler. A client that can parse one failure can parse all of them.
//   - A list is a Page, always, even when nothing is paginated yet. Adding a
//     cursor later then changes no client code; returning a bare array first
//     means every list endpoint breaks the day it grows.
//   - Timestamps are RFC 3339. This is encoding/json's default for time.Time,
//     so it needs no code — but it needs saying, because a custom MarshalJSON
//     somewhere would silently break it.
package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"
)

// ErrorBody is the failure payload.
type ErrorBody struct {
	// Code is a stable machine-readable token — "invalid_credentials",
	// "registration_closed". Clients branch on this; they must never branch on
	// Message, which is prose and will be reworded.
	Code string `json:"code"`
	// Message is for a person. Written to be shown as-is.
	Message string `json:"message"`
	// Fields carries per-field validation problems, keyed by the field name the
	// client sent. Omitted when the failure is not about a form.
	Fields map[string]string `json:"fields,omitempty"`
}

// ErrorEnvelope wraps ErrorBody with the request id.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
	// RequestID is echoed so an operator reading a screenshot of an error can
	// find the matching server log line. This is the entire reason the chi
	// RequestID middleware is mounted.
	RequestID string `json:"request_id,omitempty"`
}

// Page is the shape of every list response.
type Page[T any] struct {
	// Items is never null in JSON: an empty result is [], because a client
	// iterating a null crashes and a client iterating an empty array does the
	// right thing. WritePage enforces it.
	Items []T `json:"items"`
	// A list continues one of two ways, and says which by the field it sets.
	// NextCursor continues a keyset list: the opaque position after this
	// page's last row, empty when there is nothing more.
	NextCursor string `json:"next_cursor,omitempty"`
	// NextPage continues a list read by page number: the zero-based page to
	// ask for next, absent when there is nothing more. The page after any
	// page is at least 1, so absent never means "ask for page 0".
	NextPage int `json:"next_page,omitempty"`
	// Total is how many items the whole result holds across every page, on the
	// endpoints that can say. A pointer so an endpoint that does not count
	// omits the field rather than claiming zero.
	Total *int64 `json:"total,omitempty"`
}

// Common error codes. Handlers use these constants so the set stays
// enumerable — a client cannot branch on tokens it has no way to discover.
const (
	CodeBadRequest      = "bad_request"
	CodeUnauthorized    = "unauthorized"
	CodeForbidden       = "forbidden"
	CodeNotFound        = "not_found"
	CodeConflict        = "conflict"
	CodeRateLimited     = "rate_limited"
	CodeInternal        = "internal_error"
	CodeValidation      = "validation_failed"
	CodeInvalidLogin    = "invalid_credentials"
	CodeRegistrationOff = "registration_closed"
)

// WriteJSON writes a success response.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// WritePage writes a list response, normalising a nil slice to []: a keyset
// list's page, or a list that is not paged at all ("").
func WritePage[T any](w http.ResponseWriter, items []T, nextCursor string) {
	if items == nil {
		items = []T{}
	}
	WriteJSON(w, http.StatusOK, Page[T]{Items: items, NextCursor: nextCursor})
}

// WritePageTotal is WritePage for a result that knows its own size.
func WritePageTotal[T any](w http.ResponseWriter, items []T, nextCursor string, total int64) {
	if items == nil {
		items = []T{}
	}
	WriteJSON(w, http.StatusOK, Page[T]{Items: items, NextCursor: nextCursor, Total: &total})
}

// WriteNumberedPage writes a page of a list read by page number; nextPage 0
// is the last page.
func WriteNumberedPage[T any](w http.ResponseWriter, items []T, nextPage int) {
	if items == nil {
		items = []T{}
	}
	WriteJSON(w, http.StatusOK, Page[T]{Items: items, NextPage: nextPage})
}

// WriteNumberedPageTotal is WriteNumberedPage for a result that knows its own
// size.
func WriteNumberedPageTotal[T any](w http.ResponseWriter, items []T, nextPage int, total int64) {
	if items == nil {
		items = []T{}
	}
	WriteJSON(w, http.StatusOK, Page[T]{Items: items, NextPage: nextPage, Total: &total})
}

// WriteError writes a failure response with the request id attached.
func WriteError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	WriteJSON(w, status, ErrorEnvelope{
		Error:     ErrorBody{Code: code, Message: message},
		RequestID: middleware.GetReqID(r.Context()),
	})
}

// WriteFieldErrors writes a 422 with per-field messages, for a form the client
// can correct and resubmit.
func WriteFieldErrors(w http.ResponseWriter, r *http.Request, fields map[string]string) {
	WriteJSON(w, http.StatusUnprocessableEntity, ErrorEnvelope{
		Error: ErrorBody{
			Code:    CodeValidation,
			Message: "Some fields need attention.",
			Fields:  fields,
		},
		RequestID: middleware.GetReqID(r.Context()),
	})
}

// WriteInternal logs the real error and returns a generic one.
//
// The split is the point: err may name a table, a host, a query or a
// constraint, and none of that belongs in a response body reachable by anyone
// who can reach the port. The request id in the envelope is what connects the
// two halves back together for the operator.
//
// A failure that is only the client hanging up — a search superseded by the
// next keystroke, a page left mid-load — is not a server error: it is logged
// at debug and answered StatusClientClosed, so a log read for real 500s does
// not have to sort these out.
func WriteInternal(w http.ResponseWriter, r *http.Request, logger *slog.Logger, msg string, err error) {
	if logger == nil {
		logger = slog.Default()
	}
	if ClientGone(r) && errors.Is(err, context.Canceled) {
		logger.Debug(msg+": the client left", "request_id", middleware.GetReqID(r.Context()),
			"method", r.Method, "path", r.URL.Path)
		WriteClientGone(w)
		return
	}
	logger.Error(msg, "err", err, "request_id", middleware.GetReqID(r.Context()),
		"method", r.Method, "path", r.URL.Path)
	WriteError(w, r, http.StatusInternalServerError, CodeInternal,
		"Something went wrong on the server.")
}

// StatusClientClosed is the status logged for a request whose client hung up
// before it was answered: nginx's 499, which no client is there to read.
const StatusClientClosed = 499

// ClientGone reports whether the client has hung up on r. Only a cancelled
// context counts: a deadline the server set running out is the server's own
// failure, and stays one.
func ClientGone(r *http.Request) bool {
	return errors.Is(r.Context().Err(), context.Canceled)
}

// WriteClientGone answers a request whose client has gone. There is nobody to
// read a body, so it has none; the status is what the request log records.
func WriteClientGone(w http.ResponseWriter) {
	w.WriteHeader(StatusClientClosed)
}

// DecodeJSON reads a JSON request body into dst, rejecting the shapes that
// cause confusing downstream failures rather than letting them through.
//
// maxBytes bounds the read: an unauthenticated endpoint that will decode an
// unbounded body is a memory-exhaustion primitive, and every auth endpoint here
// is unauthenticated by definition.
//
// DisallowUnknownFields is on deliberately. A client that misspells a field
// otherwise gets a 200 and a silently ignored value — "remember" vs
// "remember_me" would mean sessions quietly not being extended, with nothing
// anywhere to indicate why.
func DecodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// FirstLine keeps an error to one sentence for a person to read.
//
// A wrapped error chain is the right thing in a log and the wrong thing in a
// toast: by the time it has passed through three packages it names all three,
// and the operator needs the first clause — "connection refused" — not the
// route it travelled to get here.
//
// Here rather than in each package that wants it, because two copies of "take
// the first line" is two things to change the day it should also strip a
// trailing full stop.
func FirstLine(s string) string {
	if at := strings.IndexByte(s, '\n'); at >= 0 {
		s = s[:at]
	}
	return strings.TrimSpace(s)
}
