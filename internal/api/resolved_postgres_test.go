package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// The resolved-alert history against a real database: who it names, what it
// leaves out, and who may read it.

func (h *harness) resolvedAlerts(t *testing.T, token string) []resolvedAlert {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/review/alerts/resolved", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items []resolvedAlert `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return page.Items
}

// alert files one alert about the book. Timestamps are written as SQL, inside
// the statement, never bound as parameters — a bound "now() - interval" is a
// string the database refuses (the lesson of a574393).
func (h *harness) alert(t *testing.T, b misfiledBook, field, resolution string, resolver *pgtype.UUID, resolvedAt string) {
	t.Helper()
	if resolution == "" {
		h.exec(t, `INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
		           VALUES ($1, 'edition', $2, $3, 'scan_warning', 'warning', '{"message": "still open"}')`,
			b.SrcLib, b.Edition, field)
		return
	}
	h.exec(t, `INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail,
		                                        resolved_at, resolution, resolved_by_user_id)
		           VALUES ($1, 'edition', $2, $3, 'scan_warning', 'warning', '{"message": "a finding"}',
		                   `+resolvedAt+`, $4, $5)`,
		b.SrcLib, b.Edition, field, resolution, resolver)
}

func TestTheResolvedHistorySaysWhoDecidedAndWhenPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	manager, token := h.user(t, "manager", "read")
	h.grant(t, manager, b.SrcLib, true)

	h.alert(t, b, "grouping_members", "", nil, "")
	h.alert(t, b, "scan", "dismissed", &manager, "now() - interval '1 hour'")
	h.alert(t, b, "language", "withdrawn", nil, "now()")

	got := h.resolvedAlerts(t, token)
	if len(got) != 2 {
		t.Fatalf("history holds %d alerts, want 2 — the open one must not be in it: %+v", len(got), got)
	}

	// Newest resolution first.
	withdrawn, dismissed := got[0], got[1]
	if withdrawn.Resolution != "withdrawn" || dismissed.Resolution != "dismissed" {
		t.Fatalf("order = %q, %q; want the withdrawal (newer) before the dismissal",
			withdrawn.Resolution, dismissed.Resolution)
	}
	if withdrawn.ResolvedBy != "" {
		t.Errorf("a withdrawal names %q as its resolver; no person made it", withdrawn.ResolvedBy)
	}
	if dismissed.ResolvedBy != "manager" {
		t.Errorf("the dismissal names %q, want the person who dismissed it", dismissed.ResolvedBy)
	}
	if dismissed.ResolvedAt == "" || dismissed.BookTitle != "Driftwood" {
		t.Errorf("dismissal = %+v, want a resolution time and the book it was about", dismissed)
	}
}

// The history of a library's decisions is its managers' business, as the queue
// is. A reader of the library sees none of it.
func TestTheResolvedHistoryIsForManagersOnlyPostgres(t *testing.T) {
	h := newHarness(t)
	b := h.book(t, "audiobook")
	manager, _ := h.user(t, "manager", "read")
	h.grant(t, manager, b.SrcLib, true)
	reader, readerToken := h.user(t, "reader", "read")
	h.grant(t, reader, b.SrcLib, false)

	h.alert(t, b, "scan", "dismissed", &manager, "now()")

	if got := h.resolvedAlerts(t, readerToken); len(got) != 0 {
		t.Errorf("a reader without manage saw %d resolved alerts: %+v", len(got), got)
	}
}
