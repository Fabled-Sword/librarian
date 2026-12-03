package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/hcsync"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// recordingHC is Hardcover for the sender: nothing held, and every write kept.
type recordingHC struct{ sets [][2]int } // {book, status}

func (f *recordingHC) HardcoverUserBookFor(context.Context, string, int, int) (providers.HardcoverUserBook, bool, error) {
	return providers.HardcoverUserBook{}, false, nil
}

func (f *recordingHC) HardcoverSetStatus(_ context.Context, _ string, _, book, _, status int) (int, error) {
	f.sets = append(f.sets, [2]int{book, status})
	return 1, nil
}

// A reader's reading reaches their Hardcover through the outbox: started once,
// finished, given up on — never for a reader who has not linked, never while
// they have turned it off, never for a book they keep off it.
func TestAReadersStatusIsQueuedForTheirHardcoverPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	readerID, reader := h.user(t, "hc-reader", "full")
	h.grant(t, readerID, lib, false)
	otherID, other := h.user(t, "hc-other", "full")
	h.grant(t, otherID, lib, false)

	work := h.filed(t, lib, "Tarzan of the Apes")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	h.exec(t, `INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how)
	           VALUES ($1, 'linked', 386446, 3134360, 'isbn')`, edition)
	h.exec(t, `INSERT INTO hardcover_accounts (user_id, method, access_token, hc_user_id, hc_username)
	           VALUES ($1, 'token', 'reader-token', 7, 'reader')`, readerID)

	path := "/books/" + edition
	send := func(method, path, token string, body any) {
		t.Helper()
		if rec := h.send(t, method, path, token, body); rec.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
		}
	}
	queued := func() []string {
		t.Helper()
		rows, err := h.pool.Query(t.Context(),
			`SELECT status_id::text || ':' || state FROM hardcover_outbox WHERE user_id = $1 ORDER BY id`, readerID)
		if err != nil {
			t.Fatalf("outbox: %v", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			out = append(out, s)
		}
		return out
	}
	hc := &recordingHC{}
	sender := &hcsync.Service{Q: h.q, HC: hc}

	// Someone who never linked Hardcover produces nothing at all.
	send(http.MethodPut, path+"/position", other, map[string]any{"seconds": 30})
	send(http.MethodPost, path+"/finished", other, nil)
	var otherRows int
	_ = h.pool.QueryRow(t.Context(), `SELECT count(*) FROM hardcover_outbox WHERE user_id = $1`, otherID).Scan(&otherRows)
	if otherRows != 0 {
		t.Errorf("a reader with no Hardcover queued %d sends", otherRows)
	}

	// Pressing play at the very start is not starting; past it is, once.
	send(http.MethodPut, path+"/position", reader, map[string]any{"seconds": 0})
	send(http.MethodPut, path+"/position", reader, map[string]any{"seconds": 12})
	send(http.MethodPut, path+"/position", reader, map[string]any{"seconds": 90})
	if got := queued(); len(got) != 1 || got[0] != "2:pending" {
		t.Fatalf("after starting = %v", got)
	}
	// Finished before it went: the unsent start is replaced, not sent too.
	send(http.MethodPost, path+"/finished", reader, nil)
	if got := queued(); len(got) != 1 || got[0] != "3:pending" {
		t.Fatalf("after finishing = %v", got)
	}
	sender.Pass(t.Context())
	if len(hc.sets) != 1 || hc.sets[0] != [2]int{386446, 3} {
		t.Errorf("sent = %v, want the book as read", hc.sets)
	}
	// A re-listen of a finished book is not news.
	send(http.MethodPut, path+"/position", reader, map[string]any{"seconds": 200})
	if got := queued(); len(got) != 1 {
		t.Errorf("a re-listen queued: %v", got)
	}

	// Taking back the finish puts it back to reading, where they are.
	send(http.MethodDelete, path+"/finished", reader, nil)
	// Then giving up on it.
	rec := h.send(t, http.MethodPost, path+"/dnf", reader, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("dnf: %d %s", rec.Code, rec.Body.String())
	}
	if got := queued(); len(got) != 2 || got[1] != "5:pending" {
		t.Errorf("after un-finishing and giving up = %v", got)
	}
	detail := func() book {
		t.Helper()
		rec := h.send(t, http.MethodGet, path, reader, nil)
		var b book
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
		}
		return b
	}
	if b := detail(); !b.DNF || b.HardcoverSync == nil || !b.HardcoverSync.Sending || b.HardcoverSync.LastState != "pending" {
		t.Errorf("detail after giving up = dnf %v sync %+v", b.DNF, b.HardcoverSync)
	}

	// Kept off Hardcover: the unsent one is dropped and nothing more queues.
	send(http.MethodPut, path+"/hardcover/skip", reader, nil)
	send(http.MethodPost, path+"/finished", reader, nil)
	if got := queued(); len(got) != 2 || got[1] != "5:skipped" {
		t.Errorf("after keeping it off = %v", got)
	}
	if b := detail(); b.DNF || !b.HardcoverSync.Skipped {
		t.Errorf("finishing clears did-not-finish; the book is kept off: dnf %v sync %+v", b.DNF, b.HardcoverSync)
	}
	send(http.MethodDelete, path+"/hardcover/skip", reader, nil)

	// The reader's switch, off: nothing is queued, and what was unsent goes.
	send(http.MethodDelete, path+"/finished", reader, nil) // queues "reading"
	send(http.MethodPut, "/account/hardcover/sync", reader, map[string]any{"send_status": false})
	send(http.MethodPost, path+"/finished", reader, nil)
	got := queued()
	if got[len(got)-1] != "2:skipped" {
		t.Errorf("after turning sending off = %v", got)
	}
	if rec := h.send(t, http.MethodPut, "/account/hardcover/sync", other, map[string]any{"send_status": true}); rec.Code != http.StatusNotFound {
		t.Errorf("switching sending for an unlinked account: %d", rec.Code)
	}

	// Another reader cannot give up on, or keep off, a book they cannot see.
	_, stranger := h.user(t, "hc-stranger", "full")
	if rec := h.send(t, http.MethodPost, path+"/dnf", stranger, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a stranger's did-not-finish: %d", rec.Code)
	}
	if rec := h.send(t, http.MethodPut, path+"/hardcover/skip", stranger, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a stranger's skip: %d", rec.Code)
	}
}

// progressHC is Hardcover for a progress send: the reader already reading the
// book, no read open, and every progress write kept.
type progressHC struct {
	recordingHC
	progress []int // seconds
}

func (f *progressHC) HardcoverUserBookFor(context.Context, string, int, int) (providers.HardcoverUserBook, bool, error) {
	return providers.HardcoverUserBook{ID: 77, StatusID: providers.HardcoverStatusReading}, true, nil
}

func (f *progressHC) HardcoverOpenRead(context.Context, string, int) (providers.HardcoverRead, bool, error) {
	return providers.HardcoverRead{}, false, nil
}

func (f *progressHC) HardcoverEditionPages(context.Context, string, int) (int, error) { return 0, nil }

func (f *progressHC) HardcoverSetProgress(_ context.Context, _ string, _, _, _ int, p providers.HardcoverReadProgress, _ string) (int, error) {
	f.progress = append(f.progress, *p.Seconds)
	return 501, nil
}

// A reader's position goes to their Hardcover a few minutes into listening and
// at once when they stop — the latest one, not every save.
func TestAReadersProgressIsDebouncedToTheirHardcoverPostgres(t *testing.T) {
	h := newHarness(t)
	var lib pgtype.UUID
	if err := h.pool.QueryRow(t.Context(),
		`INSERT INTO libraries (name, format) VALUES ('Audio', 'audiobook') RETURNING id`).Scan(&lib); err != nil {
		t.Fatalf("library: %v", err)
	}
	readerID, reader := h.user(t, "hc-listener", "full")
	h.grant(t, readerID, lib, false)
	work := h.filed(t, lib, "The Monster Men")
	var edition string
	if err := h.pool.QueryRow(t.Context(),
		`SELECT edition_id::text FROM edition_works WHERE work_id = $1`, work).Scan(&edition); err != nil {
		t.Fatalf("edition: %v", err)
	}
	// filed makes an ebook; this one is listened to.
	h.exec(t, `UPDATE editions SET format = 'audiobook' WHERE id = $1`, edition)
	h.exec(t, `INSERT INTO hardcover_links (edition_id, state, book_id, edition_hc_id, how)
	           VALUES ($1, 'linked', 467611, 30385446, 'asin')`, edition)
	h.exec(t, `INSERT INTO hardcover_accounts (user_id, method, access_token, hc_user_id, hc_username)
	           VALUES ($1, 'token', 'listener-token', 7, 'listener')`, readerID)

	pos := "/books/" + edition + "/position"
	save := func(secs int, stopped bool) {
		t.Helper()
		body := map[string]any{"seconds": secs, "progress_pct": 1}
		if stopped {
			body["stopped"] = true
		}
		if rec := h.send(t, http.MethodPut, pos, reader, body); rec.Code != http.StatusOK {
			t.Fatalf("save %d: %d %s", secs, rec.Code, rec.Body.String())
		}
	}
	dueIn := func() float64 {
		t.Helper()
		var secs *float64
		if err := h.pool.QueryRow(t.Context(),
			`SELECT extract(epoch FROM due_at - now())::float8 FROM hardcover_progress WHERE user_id = $1`,
			readerID).Scan(&secs); err != nil {
			t.Fatalf("progress row: %v", err)
		}
		if secs == nil {
			return -1e9
		}
		return *secs
	}

	// Listening: the first save is due a few minutes out, and the saves after
	// it do not push that back.
	save(10, false)
	first := dueIn()
	if first < 200 || first > 310 {
		t.Fatalf("first save due in %.0fs, want about five minutes", first)
	}
	save(20, false)
	save(30, false)
	if d := dueIn(); d > first+1 {
		t.Errorf("a later save pushed the send back: %.0fs after %.0fs", d, first)
	}

	// Nothing is due yet, so a pass sends only the start, no progress.
	hc := &progressHC{}
	sender := &hcsync.Service{Q: h.q, HC: hc}
	sender.Pass(t.Context())
	if len(hc.progress) != 0 {
		t.Errorf("progress went before it was due: %v", hc.progress)
	}

	// A stop is due now, and what goes is the latest position.
	save(45, true)
	if d := dueIn(); d > 1 {
		t.Errorf("a stop is due in %.0fs, want now", d)
	}
	sender.Pass(t.Context())
	if len(hc.progress) != 1 || hc.progress[0] != 45 {
		t.Fatalf("progress sent = %v, want [45]", hc.progress)
	}
	var sent, read int
	if err := h.pool.QueryRow(t.Context(),
		`SELECT sent_seconds, hc_read_id FROM hardcover_progress WHERE user_id = $1 AND due_at IS NULL`,
		readerID).Scan(&sent, &read); err != nil || sent != 45 || read != 501 {
		t.Errorf("after sending: sent %d read %d err %v", sent, read, err)
	}

	// Kept off Hardcover: saves leave nothing due.
	h.exec(t, `DELETE FROM hardcover_progress`)
	if rec := h.send(t, http.MethodPut, "/books/"+edition+"/hardcover/skip", reader, nil); rec.Code != http.StatusOK {
		t.Fatalf("skip: %d", rec.Code)
	}
	save(60, true)
	var n int
	_ = h.pool.QueryRow(t.Context(), `SELECT count(*) FROM hardcover_progress`).Scan(&n)
	if n != 0 {
		t.Errorf("a book kept off Hardcover had progress marked (%d rows)", n)
	}
}
