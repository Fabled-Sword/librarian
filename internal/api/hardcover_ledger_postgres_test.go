package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
)

type ledgerRead struct {
	Items    []hardcoverSend            `json:"items"`
	Failed   *int64                     `json:"failed"`
	Pending  *int64                     `json:"pending"`
	Progress []hardcoverProgressTrouble `json:"progress"`
}

// The Hardcover ledger: a reader sees their own sends and nobody
// else's, can send a failed one again — once, and only while it is the latest
// for its book and sending is on — and the admin sees counts, not readers.
func TestTheHardcoverLedgerIsTheReadersOwnPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "ledger-reader", "full")
	h.grant(t, readerID, lib, false)
	otherID, other := h.user(t, "ledger-other", "full")
	h.grant(t, otherID, lib, false)

	work := h.filed(t, lib, "The Monster Men")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	for i, id := range []any{readerID, otherID} {
		h.exec(t, `INSERT INTO hardcover_accounts (user_id, method, access_token, hc_user_id)
		           VALUES ($1, 'token', 'a-token', $2)`, id, 100+i)
	}
	// The reader's: a start that went, then a finish that failed.
	h.exec(t, `INSERT INTO hardcover_outbox (user_id, edition_id, status_id, state, queued_at, done_at, result)
	           VALUES ($1, $2, 2, 'sent', now() - interval '2 hours', now() - interval '2 hours', ''),
	                  ($1, $2, 3, 'failed', now() - interval '1 hour', now() - interval '1 hour', 'HTTP 500')`,
		readerID, edition)
	// The other reader's failure, which the reader must never see or touch.
	var otherSend int64
	if err := h.pool.QueryRow(t.Context(),
		`INSERT INTO hardcover_outbox (user_id, edition_id, status_id, state, done_at, result)
		 VALUES ($1, $2, 5, 'failed', now(), 'HTTP 502') RETURNING id`, otherID, edition).Scan(&otherSend); err != nil {
		t.Fatalf("other's send: %v", err)
	}
	h.exec(t, `INSERT INTO hardcover_progress (user_id, edition_id, result)
	           VALUES ($1, $2, 'Hardcover has you further along.')`, readerID, edition)

	read := func(token string) ledgerRead {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/account/hardcover/ledger", token, nil)
		var out ledgerRead
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("ledger: %d %s", rec.Code, rec.Body.String())
		}
		return out
	}

	got := read(reader)
	if len(got.Items) != 2 || got.Items[0].State != "failed" || got.Items[1].State != "sent" {
		t.Fatalf("the reader's ledger = %+v, want their failure above their send", got.Items)
	}
	failed := got.Items[0]
	if !failed.Retryable || failed.Status != "read" || failed.Result != "HTTP 500" || failed.Title != "The Monster Men" {
		t.Errorf("the failure reads %+v", failed)
	}
	if got.Items[1].Retryable {
		t.Error("a send that went is offered again")
	}
	if got.Failed == nil || *got.Failed != 1 {
		t.Errorf("failed = %v, want 1", got.Failed)
	}
	if len(got.Progress) != 1 || got.Progress[0].Result == "" {
		t.Errorf("progress trouble = %+v", got.Progress)
	}
	for _, it := range read(other).Items {
		if it.Status != "did_not_finish" {
			t.Errorf("another reader sees %+v", it)
		}
	}

	retry := func(token, id string) int {
		t.Helper()
		return h.send(t, http.MethodPost, "/account/hardcover/ledger/"+id+"/retry", token, nil).Code
	}
	// Someone else's send is not theirs to retry.
	if code := retry(reader, strconv.FormatInt(otherSend, 10)); code != http.StatusNotFound {
		t.Errorf("retrying another reader's send = %d, want 404", code)
	}
	if code := retry(reader, failed.ID); code != http.StatusNoContent {
		t.Fatalf("retry = %d", code)
	}
	// The failure stays on the ledger; a pending send sits above it, and the
	// failure is no longer the latest, so it is not offered twice.
	got = read(reader)
	if len(got.Items) != 3 || got.Items[0].State != "pending" || got.Items[0].Status != "read" {
		t.Fatalf("after the retry = %+v", got.Items)
	}
	if got.Items[1].Retryable {
		t.Error("a failure already sent again is offered again")
	}
	if code := retry(reader, failed.ID); code != http.StatusNotFound {
		t.Errorf("a second retry = %d, want 404", code)
	}

	// Off means off: a retry never sends while the switch is off.
	h.exec(t, `UPDATE hardcover_outbox SET state = 'failed', done_at = now()
	           WHERE user_id = $1 AND state = 'pending'`, readerID)
	h.exec(t, `UPDATE hardcover_accounts SET sync_status = false WHERE user_id = $1`, readerID)
	if code := retry(reader, read(reader).Items[0].ID); code != http.StatusNotFound {
		t.Errorf("a retry with sending off = %d, want 404", code)
	}
	h.exec(t, `UPDATE hardcover_accounts SET sync_status = true WHERE user_id = $1`, readerID)

	// Progress: once, and then it is due.
	progress := "/account/hardcover/progress/" + edition + "/retry"
	if code := h.send(t, http.MethodPost, progress, other, nil).Code; code != http.StatusNotFound {
		t.Errorf("another reader retrying this reader's progress = %d, want 404", code)
	}
	if code := h.send(t, http.MethodPost, progress, reader, nil).Code; code != http.StatusNoContent {
		t.Fatalf("progress retry = %d", code)
	}
	if n := h.count(t, `SELECT count(*) FROM hardcover_progress
	                    WHERE user_id = $1 AND due_at IS NOT NULL`, readerID); n != 1 {
		t.Errorf("progress due = %d, want 1", n)
	}
	if code := h.send(t, http.MethodPost, progress, reader, nil).Code; code != http.StatusNotFound {
		t.Errorf("a second progress retry = %d, want 404", code)
	}

	// The admin's view is counts. Nothing in it names a reader or a book.
	_, admin := h.adminFull(t, "ledger-admin")
	rec := h.send(t, http.MethodGet, "/providers/hardcover/coverage", admin, nil)
	var cov hardcoverCoverage
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &cov) != nil || cov.Sync == nil {
		t.Fatalf("coverage = %d %s", rec.Code, rec.Body.String())
	}
	if cov.Sync.Readers < 2 || cov.Sync.FailedWeek < 2 {
		t.Errorf("sync health = %+v", *cov.Sync)
	}
	if code := h.send(t, http.MethodGet, "/providers/hardcover/coverage", reader, nil).Code; code != http.StatusForbidden {
		t.Errorf("a reader reading the health = %d, want 403", code)
	}
}
