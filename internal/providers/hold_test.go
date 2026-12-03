package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A provider that answers 429 is left alone for as long as it asked
// ("Honour 429 and Retry-After literally"), and a held call fails at once
// rather than sleeping through the hold — a run must not stall for an hour
// on a provider that asked for quiet.
func TestA429HoldsTheProviderForItsRetryAfter(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	slept := time.Duration(0)
	c := &Client{
		Now:   func() time.Time { return now },
		Sleep: func(_ context.Context, d time.Duration) error { slept += d; return nil },
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Retry-After", "120")
		rw.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, err := c.call(&http.Client{Timeout: 5 * time.Second}, req, request{provider: "hardcover"}, func(courtesy.Answer) {}); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("429 = %v, want ErrUnreachable", err)
	}

	p := dbq.Provider{Code: "hardcover", RateLimitPerMin: 60}
	now = now.Add(119 * time.Second)
	if err := c.pace(context.Background(), p); !errors.Is(err, ErrUnreachable) {
		t.Errorf("a call inside the hold = %v, want ErrUnreachable", err)
	}
	if slept != 0 {
		t.Errorf("slept %v inside the hold; a held call fails, it does not wait", slept)
	}
	// Another provider is not held by this one's 429.
	if err := c.pace(context.Background(), dbq.Provider{Code: "openlibrary", RateLimitPerMin: 60}); err != nil {
		t.Errorf("another provider was held: %v", err)
	}
	now = now.Add(2 * time.Second)
	if err := c.pace(context.Background(), p); err != nil {
		t.Errorf("a call after the hold = %v, want it asked", err)
	}

	// No Retry-After: a minute, the default. A later, shorter 429 never
	// brings an existing hold earlier.
	c.holdFor("audnexus", 0)
	c.holdFor("audnexus", time.Second)
	now = now.Add(59 * time.Second)
	if err := c.pace(context.Background(), dbq.Provider{Code: "audnexus", RateLimitPerMin: 60}); !errors.Is(err, ErrUnreachable) {
		t.Errorf("a 429 without Retry-After held for %v; want a minute", 59*time.Second)
	}
}

// A SPENT DAILY QUOTA is held until the day turns, not for an hour: Hardcover
// answers "Retry-After: 24057" with its 5,000 a day used, and an hour's hold
// would send every later run back to be refused. A
// Retry-After past a day is still taken as a day.
func TestADailyQuotaIsHeldUntilItResets(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	c := &Client{Now: func() time.Time { return now }}
	p := dbq.Provider{Code: "hardcover", RateLimitPerMin: 60}

	c.holdFor("hardcover", 24057*time.Second)
	now = now.Add(time.Hour + time.Second)
	if err := c.pace(context.Background(), p); !errors.Is(err, ErrUnreachable) {
		t.Errorf("an hour into a spent day = %v, want still held", err)
	}
	now = now.Add(24057*time.Second - time.Hour)
	if err := c.pace(context.Background(), p); err != nil {
		t.Errorf("after the quota reset = %v, want it asked", err)
	}

	c.holdFor("openlibrary", 72*time.Hour)
	now = now.Add(24*time.Hour + time.Second)
	if err := c.pace(context.Background(), dbq.Provider{Code: "openlibrary", RateLimitPerMin: 60}); err != nil {
		t.Errorf("a three-day Retry-After held past a day: %v", err)
	}
}

// A 5xx RESTS THE HOST. Before the lane, a provider that failed was
// asked again at its ordinary pace on every call of the pass, and a 429 was
// the only thing that held it. Now the host rests, and the next call of the
// pass is refused without reaching it.
func TestAFailingProviderIsRestedNotAskedAgainAtOnce(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		asked++
		rw.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	c := &Client{
		Lanes: &courtesy.Lanes{},
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
	call := func() error {
		done, err := c.Lanes.Take(context.Background(), courtesy.HostOf(srv.URL))
		if err != nil {
			return err
		}
		req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
		_, err = c.call(&http.Client{Timeout: 5 * time.Second}, req, request{provider: "hardcover"}, done)
		return err
	}
	if err := call(); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("a 503 = %v, want ErrUnreachable", err)
	}
	if err := call(); !errors.Is(err, courtesy.ErrResting) {
		t.Fatalf("asked again straight after a 503: %v", err)
	}
	if asked != 1 {
		t.Fatalf("the host was asked %d times, want once", asked)
	}
}
