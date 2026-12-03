package providers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A reader's token is checked with `me`, sent as theirs and never as the
// instance's key, never cached, and a refusal is not recorded as Hardcover
// being down. Response shapes are Hardcover's own, read from the live API.
func TestHardcoverMeAsTheReader(t *testing.T) {
	var gotAuth []string
	status, body := http.StatusOK, `{"data":{"me":[{"id":52011,"username":"reader"}]}}`
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(body))
	}))
	t.Cleanup(hc.Close)
	q := &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, ApiKey: "instance-key",
			RequiresApiKey: true, RateLimitPerMin: 60, TimeoutMs: 2000},
	}}
	c := &Client{Sleep: noWait, Q: q}
	ctx := context.Background()

	who, err := c.HardcoverMe(ctx, "Bearer  reader-token ")
	if err != nil || who.ID != 52011 || who.Username != "reader" {
		t.Fatalf("me = %+v, %v", who, err)
	}
	if gotAuth[0] != "Bearer reader-token" {
		t.Errorf("Authorization = %q, want the reader's token, never the instance key", gotAuth[0])
	}
	if q.writes != 0 {
		t.Errorf("a reader's answer was cached (%d writes)", q.writes)
	}

	// A bad token: 401 invalid_token — refused, and not an outage.
	status, body = http.StatusUnauthorized, `{"error":"invalid_token","error_description":"The access token is invalid"}`
	if _, err := c.HardcoverMe(ctx, "stale"); !errors.Is(err, ErrHardcoverRefused) {
		t.Errorf("401 = %v, want ErrHardcoverRefused", err)
	}
	if o, seen := c.Status()["hardcover"]; seen && !o.OK {
		t.Errorf("one reader's refused token was recorded as Hardcover failing: %+v", o)
	}

	// A missing scope is refused the same way.
	status, body = http.StatusForbidden, `{"error":"insufficient_scope"}`
	if _, err := c.HardcoverMe(ctx, "narrow"); !errors.Is(err, ErrHardcoverRefused) {
		t.Errorf("403 = %v, want ErrHardcoverRefused", err)
	}

	// Accepted but naming nobody is no account to act as.
	status, body = http.StatusOK, `{"data":{"me":[]}}`
	if _, err := c.HardcoverMe(ctx, "nobody"); !errors.Is(err, ErrHardcoverRefused) {
		t.Errorf("empty me = %v, want ErrHardcoverRefused", err)
	}

	// Hardcover down is unreachable, which the caller must not read as the
	// reader's token going bad.
	status, body = http.StatusBadGateway, ``
	if _, err := c.HardcoverMe(ctx, "fine"); !errors.Is(err, ErrUnreachable) || errors.Is(err, ErrHardcoverRefused) {
		t.Errorf("502 = %v, want ErrUnreachable alone", err)
	}

	// Nothing pasted is never sent.
	calls := len(gotAuth)
	if _, err := c.HardcoverMe(ctx, "  "); !errors.Is(err, ErrHardcoverRefused) || len(gotAuth) != calls {
		t.Errorf("empty token = %v after %d calls", err, len(gotAuth)-calls)
	}

	// Switched off by the operator: not configured, whatever the token.
	q.providers["hardcover"] = dbq.Provider{Code: "hardcover", Enabled: false, BaseUrl: hc.URL}
	if _, err := c.HardcoverMe(ctx, "fine"); !errors.Is(err, ErrUnconfigured) {
		t.Errorf("disabled = %v, want ErrUnconfigured", err)
	}
}

// A new read is started, then its progress is set on it: Hardcover
// keeps an insert's dates and drops its progress, so the insert is followed by
// an update carrying the seconds. An existing read is one update.
func TestHardcoverProgressOnANewReadIsSetAfterItIsMade(t *testing.T) {
	var queries []string
	var vars []map[string]any
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		queries = append(queries, body.Query)
		vars = append(vars, body.Variables)
		if strings.Contains(body.Query, "insert_user_book_read") {
			_, _ = rw.Write([]byte(`{"data":{"insert_user_book_read":{"id":6978897,"error":null}}}`))
			return
		}
		_, _ = rw.Write([]byte(`{"data":{"update_user_book_read":{"id":6978897,"error":null}}}`))
	}))
	t.Cleanup(hc.Close)
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, ApiKey: "instance-key",
			RequiresApiKey: true, RateLimitPerMin: 60, TimeoutMs: 2000},
	}}}
	secs := 93

	id, err := c.HardcoverSetProgress(context.Background(), "reader", 555, 0, 32997114,
		HardcoverReadProgress{Seconds: &secs}, "2026-09-30")
	if err != nil || id != 6978897 {
		t.Fatalf("set progress = %d, %v", id, err)
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "insert_user_book_read") ||
		!strings.Contains(queries[1], "update_user_book_read") {
		t.Fatalf("calls = %q, want an insert then an update", queries)
	}
	update, _ := vars[1]["r"].(map[string]any)
	if vars[1]["id"] != float64(6978897) || update["progress_seconds"] != float64(93) {
		t.Errorf("the update = %v, want the new read's id and 93 seconds", vars[1])
	}
	if _, dated := update["started_at"]; dated {
		t.Error("the update restated started_at; it carries only the progress")
	}

	// An existing read: one update, nothing inserted.
	queries, vars = nil, nil
	if _, err := c.HardcoverSetProgress(context.Background(), "reader", 555, 6978897, 32997114,
		HardcoverReadProgress{Seconds: &secs}, "2026-09-30"); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "update_user_book_read") {
		t.Errorf("calls = %q, want one update", queries)
	}
}

// A reader's shelves are read by keyset, as theirs, and a row Hardcover leaves
// without an edition or a book title still comes back so the keyset moves past
// it.
func TestHardcoverShelfReadsAPageAfterARow(t *testing.T) {
	var vars map[string]any
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body struct {
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		vars = body.Variables
		_, _ = rw.Write([]byte(`{"data":{"user_books":[
			{"id":41,"book_id":445566,"edition_id":556677,"status_id":3,"rating":4.5,"book":{"title":"The Lad and the Lion"}},
			{"id":42,"book_id":990011,"edition_id":null,"status_id":1,"book":null}]}}`))
	}))
	t.Cleanup(hc.Close)
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, ApiKey: "instance-key",
			RequiresApiKey: true, RateLimitPerMin: 60, TimeoutMs: 2000},
	}}}

	got, err := c.HardcoverShelf(context.Background(), "reader", 9, 40, 100)
	if err != nil {
		t.Fatal(err)
	}
	if vars["after"] != float64(40) || vars["u"] != float64(9) || vars["l"] != float64(100) {
		t.Errorf("variables = %v", vars)
	}
	if len(got) != 2 || got[0].Title != "The Lad and the Lion" || got[0].EditionID != 556677 || got[0].StatusID != 3 ||
		got[0].Rating != 4.5 {
		t.Fatalf("shelf = %+v", got)
	}
	if got[1].UserBookID != 42 || got[1].EditionID != 0 || got[1].Title != "" {
		t.Errorf("a row with no edition or title = %+v", got[1])
	}
}

// The rating and review sender names its own fields: a nil is sent as
// null, which takes a rating back — leaving it out would change nothing — and
// a new row carries the book; an update names neither book nor anything else.
func TestHardcoverWriteUserBookSendsWhatItIsGiven(t *testing.T) {
	var vars []map[string]any
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		vars = append(vars, body.Variables)
		if strings.Contains(body.Query, "insert_user_book") {
			_, _ = rw.Write([]byte(`{"data":{"insert_user_book":{"id":31,"error":null}}}`))
			return
		}
		_, _ = rw.Write([]byte(`{"data":{"update_user_book":{"id":31,"error":null}}}`))
	}))
	t.Cleanup(hc.Close)
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, ApiKey: "instance-key",
			RequiresApiKey: true, RateLimitPerMin: 60, TimeoutMs: 2000},
	}}}

	fields := map[string]any{"rating": 4.5, "edition_id": 556688}
	if id, err := c.HardcoverWriteUserBook(context.Background(), "reader", 0, 445577, fields); err != nil || id != 31 {
		t.Fatalf("rate = %d, %v", id, err)
	}
	if _, named := fields["book_id"]; named {
		t.Error("the caller's fields were changed")
	}
	if _, err := c.HardcoverWriteUserBook(context.Background(), "reader", 31, 445577, map[string]any{"rating": nil}); err != nil {
		t.Fatal(err)
	}
	inserted, _ := vars[0]["o"].(map[string]any)
	if inserted["rating"] != 4.5 || inserted["book_id"] != float64(445577) || inserted["edition_id"] != float64(556688) {
		t.Errorf("the new row = %v, want the rating, the book and the edition", inserted)
	}
	if _, status := inserted["status_id"]; status {
		t.Error("a rating wrote a status")
	}
	updated, _ := vars[1]["o"].(map[string]any)
	cleared, has := updated["rating"]
	if vars[1]["id"] != float64(31) || !has || cleared != nil {
		t.Errorf("taking it back = %v, want rating: null on row 31", vars[1])
	}
	if _, named := updated["book_id"]; named {
		t.Error("an update named the book")
	}
}

// A missing scope is its own refusal — still a refusal, so "link again" holds
// everywhere, and also ErrHardcoverScope, so an optional ask can step around
// it.
func TestHardcoverScopeRefusalIsToldApart(t *testing.T) {
	answer := `{"error":"insufficient_scope"}`
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusForbidden)
		_, _ = rw.Write([]byte(answer))
	}))
	t.Cleanup(hc.Close)
	c := &Client{Sleep: noWait, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, TimeoutMs: 2000},
	}}}
	err := c.HardcoverAs(context.Background(), "reader", "query { me { id } }", nil, nil)
	if !errors.Is(err, ErrHardcoverRefused) || !errors.Is(err, ErrHardcoverScope) {
		t.Errorf("insufficient scope = %v, want both refused and scope", err)
	}
	answer = `{"error":"invalid_token"}`
	err = c.HardcoverAs(context.Background(), "reader", "query { me { id } }", nil, nil)
	if !errors.Is(err, ErrHardcoverRefused) || errors.Is(err, ErrHardcoverScope) {
		t.Errorf("a bad token = %v, want refused and not scope", err)
	}
}

// A READER'S 429 IS THEIRS: Hardcover's limit is per user, so it says
// how long that reader waits and does not rest Hardcover for everybody else.
// A 5xx is the host straining: it rests, and the error says until when, so a
// send waits that out without counting it as a failed try.
func TestAReadersSlowDownWaitsForThemAndAFailureRestsHardcover(t *testing.T) {
	status := http.StatusTooManyRequests
	asked := 0
	hc := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		asked++
		if status == http.StatusTooManyRequests {
			rw.Header().Set("Retry-After", "90")
		}
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(`{}`))
	}))
	t.Cleanup(hc.Close)
	lanes := &courtesy.Lanes{}
	c := &Client{Sleep: noWait, Lanes: lanes, Q: &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: hc.URL, TimeoutMs: 2000},
	}}}
	ctx := context.Background()

	err := c.HardcoverAs(ctx, "reader", "query { me { id } }", nil, nil)
	var r *courtesy.Resting
	if !errors.As(err, &r) || !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a reader's 429 = %v, want a rest that is also unreachable", err)
	}
	if d := time.Until(r.Until); d < 80*time.Second || d > 90*time.Second {
		t.Errorf("the reader waits %v, want the 90s Hardcover asked for", d)
	}
	if len(lanes.Resting()) != 0 {
		t.Fatalf("one reader's 429 rested Hardcover for everybody: %v", lanes.Resting())
	}

	status = http.StatusServiceUnavailable
	err = c.HardcoverAs(ctx, "reader", "query { me { id } }", nil, nil)
	if !errors.As(err, &r) || r.Host != courtesy.HostOf(hc.URL) {
		t.Fatalf("a 503 = %v, want Hardcover's own rest on it", err)
	}
	if err := c.HardcoverAs(ctx, "reader", "query { me { id } }", nil, nil); !errors.Is(err, courtesy.ErrResting) {
		t.Fatalf("asked a resting Hardcover again: %v", err)
	}
	if asked != 2 {
		t.Errorf("Hardcover was reached %d times, want 2", asked)
	}
}
