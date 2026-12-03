package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// quotaWorld is a Hardcover that answers every question and says, on each
// answer, how much of its day is left — the way the real one does — and a
// client with a 1,000-call reserve pointed at it.
type quotaWorld struct {
	q    *fakeQ
	c    *Client
	now  time.Time
	hits int
	// left is what the next answer says remains; status what it answers.
	left   int
	status int
	reset  time.Time
}

func newQuotaWorld(t *testing.T) *quotaWorld {
	t.Helper()
	w := &quotaWorld{now: time.Date(2026, 10, 6, 15, 0, 0, 0, time.UTC), status: http.StatusOK}
	w.reset = time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		w.hits++
		w.left--
		rw.Header().Set("X-Ratelimit-Daily-Remaining", strconv.Itoa(w.left))
		rw.Header().Set("X-Ratelimit-Daily-Reset", strconv.FormatInt(w.reset.Unix(), 10))
		if w.status == http.StatusTooManyRequests {
			rw.Header().Set("Retry-After", strconv.Itoa(int(w.reset.Sub(w.now).Seconds())))
		}
		rw.WriteHeader(w.status)
		_, _ = rw.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	w.q = &fakeQ{providers: map[string]dbq.Provider{
		"hardcover": {Code: "hardcover", Enabled: true, BaseUrl: srv.URL, ApiKey: "hc-token", RequiresApiKey: true,
			RateLimitPerMin: 60, TimeoutMs: 2000, DailyReserve: 1000},
	}}
	w.c = w.client()
	return w
}

// client is a fresh client on the same database: a restart.
func (w *quotaWorld) client() *Client {
	return &Client{Q: w.q, Sleep: noWait, Now: func() time.Time { return w.now }}
}

// ask asks a question nobody has asked before, so the cache cannot answer it.
func (w *quotaWorld) ask(c *Client, n int) error {
	_, err := c.hardcoverGraphQL(context.Background(), "search/book", strconv.Itoa(n), "query", nil,
		func([]byte) (bool, error) { return true, nil })
	return err
}

// FL KEEPS THE LAST OF A SHARED DAY FOR THE ACCOUNT. Hardcover's 5,000
// a day are the account's, across every app, and FL alone can spend them
// all. Once an answer says only the reserve is left, FL stops asking — no
// refused call needed to find out — until the day resets.
func TestTheLastOfTheDayIsLeftForTheAccount(t *testing.T) {
	w := newQuotaWorld(t)
	w.left = 1002

	for i := range 2 {
		if err := w.ask(w.c, i); err != nil {
			t.Fatalf("call %d with %d left over a reserve of 1,000 = %v", i, w.left, err)
		}
	}
	// The second answer said 1,000 are left: that is the reserve.
	if err := w.ask(w.c, 2); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a call into the reserve = %v, want it kept back", err)
	}
	if w.hits != 2 {
		t.Errorf("Hardcover was asked %d times; the reserve must stop the call before it is sent", w.hits)
	}
	if got := w.q.calls["hardcover|search/book"]; got != 2 {
		t.Errorf("ledger counted %d calls, want the 2 that reached Hardcover", got)
	}

	// A restart remembers what was left: the reserve still holds.
	if err := w.ask(w.client(), 3); !errors.Is(err, ErrUnreachable) || w.hits != 2 {
		t.Errorf("after a restart = %v (%d asked), want the reserve kept", err, w.hits)
	}

	// The day turns: Hardcover is asked again.
	w.now = w.reset.Add(time.Second)
	w.left = 5000
	if err := w.ask(w.c, 4); err != nil || w.hits != 3 {
		t.Errorf("after the reset = %v (%d asked), want it asked", err, w.hits)
	}
}

// A HOLD OUTLIVES A RESTART. It lived in memory, so each of 10-06's five
// deploys asked Hardcover again only to be refused again.
func TestARefusalIsRememberedAcrossARestart(t *testing.T) {
	// Plenty left of the day, so it is the hold and not the reserve that keeps
	// the next call back.
	w := newQuotaWorld(t)
	w.left, w.status = 5000, http.StatusTooManyRequests

	if err := w.ask(w.c, 0); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a 429 = %v, want ErrUnreachable", err)
	}
	if w.q.refused["hardcover|search/book"] != 1 {
		t.Errorf("the refusal was not counted: %v", w.q.refused)
	}
	w.status = http.StatusOK
	w.left = 5000
	if err := w.ask(w.client(), 1); !errors.Is(err, ErrUnreachable) || w.hits != 1 {
		t.Errorf("after a restart = %v (%d asked), want the hold kept until the reset", err, w.hits)
	}
	w.now = w.reset.Add(time.Second)
	if err := w.ask(w.client(), 2); err != nil || w.hits != 2 {
		t.Errorf("after the reset = %v (%d asked), want it asked", err, w.hits)
	}
}

// A file from a record's URL — a cover — is not a question to the API, and is
// not counted as one.
func TestACoverFetchIsNotCountedAsAQuestion(t *testing.T) {
	w := newQuotaWorld(t)
	c := w.client()
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}}
	req, _ := http.NewRequest(http.MethodGet, "https://assets.example/cover.jpg", nil)
	c.tally(req, request{provider: "hardcover", endpoint: "image", recordURL: true}, resp)
	c.tally(req, request{provider: "hardcover", endpoint: "books"}, resp)
	if w.q.calls["hardcover|image"] != 0 || w.q.calls["hardcover|books"] != 1 {
		t.Errorf("ledger = %v, want the API call counted and the cover not", w.q.calls)
	}
}

func TestDailyLeftReadsWhatHardcoverSays(t *testing.T) {
	now := time.Date(2026, 10, 6, 15, 0, 0, 0, time.UTC)
	h := http.Header{}
	if _, ok := dailyLeft(h, now); ok {
		t.Error("an answer that says nothing about a day was read as having one")
	}
	// As Hardcover sends them, with the reset in Unix seconds.
	h.Set("X-Ratelimit-Daily-Remaining", "0")
	h.Set("X-Ratelimit-Daily-Reset", "1791331200")
	q, ok := dailyLeft(h, now)
	if !ok || q.left != 0 || !q.resets.Equal(time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("dailyLeft = %+v %v, want 0 left until 2026-10-07 00:00Z", q, ok)
	}
	// No stated reset: the day ends at midnight UTC.
	h.Del("X-Ratelimit-Daily-Reset")
	h.Set("X-Ratelimit-Daily-Remaining", "4321")
	q, _ = dailyLeft(h, now)
	if q.left != 4321 || !q.resets.Equal(time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("dailyLeft without a reset = %+v, want 4321 until midnight UTC", q)
	}
}
