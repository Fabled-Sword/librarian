package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// THE HARDCOVER SYNC LEDGER: what was sent to a reader's Hardcover,
// what Hardcover said, and what failed — theirs alone, on their Account page,
// with a retry for what failed. The admin sees counts across every reader and
// never whose reading they are (handleHardcoverCoverage).
//
// Pausing is the reader's existing switch (handleSetMyHardcoverSync): off
// drops what had not gone, and a retry never sends while it is off.

const hardcoverLedgerPageSize = 50

// hardcoverSend is one status queued for the reader's Hardcover.
type hardcoverSend struct {
	ID        string `json:"id"`
	EditionID string `json:"edition_id"`
	Title     string `json:"title"`
	// Status is what was sent: reading, read or did_not_finish.
	Status string `json:"status"`
	// State is pending, sent, unchanged, skipped or failed.
	State string `json:"state"`
	// Result is why it is waiting, or Hardcover's own words.
	Result    string     `json:"result,omitempty"`
	Attempts  int32      `json:"attempts"`
	QueuedAt  time.Time  `json:"queued_at"`
	DoneAt    *time.Time `json:"done_at,omitempty"`
	Retryable bool       `json:"retryable"`
}

// hardcoverProgressTrouble is a book whose progress did not go, or is waiting
// with a reason.
type hardcoverProgressTrouble struct {
	EditionID       string     `json:"edition_id"`
	Title           string     `json:"title"`
	Result          string     `json:"result"`
	Waiting         bool       `json:"waiting"`
	ProgressSeconds *int32     `json:"progress_seconds,omitempty"`
	ProgressPages   *int32     `json:"progress_pages,omitempty"`
	SentAt          *time.Time `json:"sent_at,omitempty"`
}

type hardcoverLedgerPage struct {
	Items      []hardcoverSend `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
	// The heading's numbers and the progress list come with the first page
	// only, so they do not move while the reader scrolls.
	Failed   *int64                     `json:"failed,omitempty"`
	Pending  *int64                     `json:"pending,omitempty"`
	Progress []hardcoverProgressTrouble `json:"progress,omitempty"`
}

var hardcoverStatusWords = map[int32]string{
	providers.HardcoverStatusReading: "reading",
	providers.HardcoverStatusRead:    "read",
	providers.HardcoverStatusDNF:     "did_not_finish",
}

func (s *service) handleMyHardcoverLedger(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	params := dbq.ListMyHardcoverLedgerParams{UserID: user.ID, PageSize: hardcoverLedgerPageSize}
	raw := cursorParam(r)
	if raw != "" {
		at, id, ok := decodeLedgerCursor(raw)
		if !ok {
			badCursor(w, r)
			return
		}
		params.BeforeAt = pgtype.Timestamptz{Time: at, Valid: true}
		params.BeforeID = &id
	}
	rows, err := s.q.ListMyHardcoverLedger(r.Context(), params)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list hardcover ledger", err)
		return
	}
	body := hardcoverLedgerPage{Items: make([]hardcoverSend, 0, len(rows))}
	for _, row := range rows {
		body.Items = append(body.Items, hardcoverSendJSON(row))
	}
	if len(rows) == hardcoverLedgerPageSize {
		last := rows[len(rows)-1]
		body.NextCursor = encodeLedgerCursor(last.QueuedAt.Time, last.ID)
	}

	// Best-effort, as the log's tallies are: a ledger that cannot count
	// itself is still a ledger.
	if raw == "" {
		if c, err := s.q.CountMyHardcoverLedger(r.Context(), user.ID); err != nil {
			s.logger.Warn("api: count hardcover ledger", "err", err)
		} else {
			body.Failed, body.Pending = &c.Failed, &c.Pending
		}
		if ps, err := s.q.ListMyHardcoverProgressTrouble(r.Context(), user.ID); err != nil {
			s.logger.Warn("api: list hardcover progress trouble", "err", err)
		} else {
			for _, p := range ps {
				body.Progress = append(body.Progress, hardcoverProgressTroubleJSON(p))
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

func hardcoverSendJSON(row dbq.ListMyHardcoverLedgerRow) hardcoverSend {
	out := hardcoverSend{
		ID: strconv.FormatInt(row.ID, 10), EditionID: db.UUIDString(row.EditionID),
		Title: row.Title, Status: hardcoverStatusWords[row.StatusID], State: row.State,
		Result: row.Result, Attempts: row.Attempts, QueuedAt: row.QueuedAt.Time,
		Retryable: row.Retryable,
	}
	if row.DoneAt.Valid {
		at := row.DoneAt.Time
		out.DoneAt = &at
	}
	return out
}

func hardcoverProgressTroubleJSON(row dbq.ListMyHardcoverProgressTroubleRow) hardcoverProgressTrouble {
	out := hardcoverProgressTrouble{
		EditionID: db.UUIDString(row.EditionID), Title: row.Title, Result: row.Result,
		Waiting: row.Waiting, ProgressSeconds: row.SentSeconds, ProgressPages: row.SentPages,
	}
	if row.SentAt.Valid {
		at := row.SentAt.Time
		out.SentAt = &at
	}
	return out
}

// handleRetryMyHardcoverSend sends a failed status again. Not found covers
// everything the statement refuses — someone else's send, one that did not
// fail, one a newer status replaced, sending off, the book kept off — since
// each is "there is nothing here for you to retry".
func (s *service) handleRetryMyHardcoverSend(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "sendID"), 10, 64)
	if err != nil {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "Nothing to send again.")
		return
	}
	n, err := s.q.RetryHardcoverSend(r.Context(), dbq.RetryHardcoverSendParams{ID: id, UserID: user.ID})
	if s.changedNothing(w, r, n, err, "Nothing to send again.", "api: retry hardcover send") {
		return
	}
	s.wakeHardcover()
	w.WriteHeader(http.StatusNoContent)
}

// handleRetryMyHardcoverProgress sends a book's progress again now.
func (s *service) handleRetryMyHardcoverProgress(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "Nothing to send again.")
	if !ok {
		return
	}
	n, err := s.q.RetryHardcoverProgress(r.Context(), dbq.RetryHardcoverProgressParams{UserID: user.ID, EditionID: id})
	if s.changedNothing(w, r, n, err, "Nothing to send again.", "api: retry hardcover progress") {
		return
	}
	s.wakeHardcover()
	w.WriteHeader(http.StatusNoContent)
}

// The cursor is the last row's sort key, as the log's is.
func encodeLedgerCursor(at time.Time, id int64) string {
	return encodeCursor(cursorTime(at), strconv.FormatInt(id, 10))
}

func decodeLedgerCursor(raw string) (time.Time, int64, bool) {
	parts, ok := cursorParts(raw, 2)
	if !ok {
		return time.Time{}, 0, false
	}
	t, ok := parseCursorTime(parts[0])
	if !ok {
		return time.Time{}, 0, false
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	return t, id, err == nil
}
