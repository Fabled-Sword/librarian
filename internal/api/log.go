package api

import (
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// Settings → Log: each book earlier versions of Librarian moved into their own
// layout, newest first: from where to where, and what set it off. Nothing is
// added to it any more, and the daily tidy clears it with the rest of the
// history.

const logPageSize = 50

// logKinds are the kinds of entry the Log knows.
var logKinds = []string{"filing"}

// logBook is the book a row is about: the copy on the shelf when there is one,
// otherwise the title the book had when it moved.
type logBook struct {
	WorkID    string `json:"work_id,omitempty"`
	EditionID string `json:"edition_id,omitempty"`
	Title     string `json:"title"`
}

type logEntry struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
	// Key is unique within a kind: the row's id.
	Key  string   `json:"key"`
	Name string   `json:"name"`
	Book *logBook `json:"book"`

	// From and To are the folders a filing moved a book out of and into.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`

	// What set the filing off, and what it did besides the move.
	Occasion string `json:"occasion,omitempty"`
	Author   string `json:"author,omitempty"`
	Renamed  int32  `json:"renamed,omitempty"`
	Gathered int32  `json:"gathered,omitempty"`
}

type logCounts struct {
	Filing int64 `json:"filing"`
}

type logPage struct {
	Items      []logEntry `json:"items"`
	NextCursor string     `json:"next_cursor,omitempty"`
	// Counts come with the first page only, so the heading's number does not
	// move as the operator scrolls.
	Counts *logCounts `json:"counts,omitempty"`
}

func (s *service) handleLog(w http.ResponseWriter, r *http.Request) {
	kinds := logKinds
	if k := r.URL.Query().Get("kind"); k != "" {
		if !knownLogKind(k) {
			httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, "There is no such part of the log.")
			return
		}
		kinds = []string{k}
	}
	params := dbq.ListLogParams{Kinds: kinds, PageSize: logPageSize}
	raw := cursorParam(r)
	if raw != "" {
		at, kind, key, ok := decodeLogCursor(raw)
		if !ok {
			badCursor(w, r)
			return
		}
		params.BeforeAt = pgtype.Timestamptz{Time: at, Valid: true}
		params.BeforeKind, params.BeforeKey = &kind, &key
	}

	rows, err := s.q.ListLog(r.Context(), params)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list the log", err)
		return
	}
	body := logPage{Items: make([]logEntry, 0, len(rows))}
	for _, row := range rows {
		body.Items = append(body.Items, logJSON(row))
	}
	if len(rows) == logPageSize {
		last := rows[len(rows)-1]
		body.NextCursor = encodeLogCursor(last.At.Time, last.Kind, last.Key)
	}

	// The tally best-effort: a list that cannot count itself is still a list.
	if raw == "" {
		if c, err := s.q.CountLog(r.Context()); err != nil {
			s.logger.Warn("api: count the log", "err", err)
		} else {
			body.Counts = &logCounts{Filing: c}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

func knownLogKind(k string) bool {
	for _, known := range logKinds {
		if k == known {
			return true
		}
	}
	return false
}

func logJSON(row dbq.ListLogRow) logEntry {
	out := logEntry{
		Kind: row.Kind, At: row.At.Time, Key: row.Key, Name: row.Name,
		From: row.PlaceFrom, To: row.PlaceTo,
		Occasion: row.Occasion, Author: row.Author,
		Renamed: row.Renamed, Gathered: row.Gathered,
	}
	if row.WorkID.Valid || row.EditionID.Valid {
		title := row.WorkTitle
		if title == "" {
			// A filing keeps the title the book had when it moved, for a work
			// that has since gone.
			title = row.Name
		}
		out.Book = &logBook{Title: title}
		if row.WorkID.Valid {
			out.Book.WorkID = db.UUIDString(row.WorkID)
		}
		if row.EditionID.Valid {
			out.Book.EditionID = db.UUIDString(row.EditionID)
		}
	}
	return out
}

// THE CURSOR IS THE LAST ROW'S SORT KEY (paging.go's keyset cursor).
func encodeLogCursor(at time.Time, kind, key string) string {
	return encodeCursor(cursorTime(at), kind, key)
}

func decodeLogCursor(raw string) (time.Time, string, string, bool) {
	parts, ok := cursorParts(raw, 3)
	if !ok || !knownLogKind(parts[1]) {
		return time.Time{}, "", "", false
	}
	at, ok := parseCursorTime(parts[0])
	return at, parts[1], parts[2], ok
}
