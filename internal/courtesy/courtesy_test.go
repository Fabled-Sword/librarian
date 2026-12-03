package courtesy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A host's lane: a few at once, a moment apart, rested when it
// strains, the rest growing and forgiven by the next good answer.

// clock is a Lanes' time, moved only by the sleeps it is asked for and by
// the test.
type clock struct{ at time.Time }

func (c *clock) lanes() *Lanes {
	return &Lanes{
		Now: func() time.Time { return c.at },
		Sleep: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.at = c.at.Add(d)
			return nil
		},
	}
}

func start() *clock { return &clock{at: time.Date(2026, 10, 19, 22, 0, 0, 0, time.UTC)} }

const host = "api.hardcover.app"

// take is a Take that must succeed.
func take(t *testing.T, l *Lanes) func(Answer) {
	t.Helper()
	done, err := l.Take(context.Background(), host)
	if err != nil {
		t.Fatalf("take: %v", err)
	}
	return done
}

var strain = Answer{Strained: true, Why: "failed (HTTP 503)"}

func TestAStrainedHostRestsAndSaysUntilWhenAndWhy(t *testing.T) {
	c := start()
	l := c.lanes()
	take(t, l)(strain)

	_, err := l.Take(context.Background(), host)
	var r *Resting
	if !errors.As(err, &r) || !errors.Is(err, ErrResting) {
		t.Fatalf("a strained host was asked again at once: %v", err)
	}
	if want := c.at.Add(firstRest); !r.Until.Equal(want) || r.Why != strain.Why {
		t.Fatalf("resting until %s for %q, want %s for %q", r.Until, r.Why, want, strain.Why)
	}
	if got, ok := l.RestingAt("https://" + host + "/v1/graphql"); !ok || !got.Until.Equal(r.Until) {
		t.Fatalf("the page sees no rest for the host: %+v %v", got, ok)
	}
}

func TestTheRestDoublesToItsLongestAndTheNextGoodAnswerForgivesIt(t *testing.T) {
	c := start()
	l := c.lanes()
	var rests []time.Duration
	for range 7 {
		take(t, l)(strain)
		r := l.Resting()[host]
		rests = append(rests, r.Until.Sub(c.at))
		c.at = r.Until // the rest passes
	}
	want := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute,
		8 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	if fmt.Sprint(rests) != fmt.Sprint(want) {
		t.Fatalf("rests %v, want %v", rests, want)
	}

	take(t, l)(Answer{}) // a good answer
	c.at = c.at.Add(gap)
	take(t, l)(strain)
	if got := l.Resting()[host].Until.Sub(c.at); got != firstRest {
		t.Fatalf("after a good answer the next rest is %v, want it forgiven back to %v", got, firstRest)
	}
}

func TestARetryAfterIsTakenAtItsWordUpToHalfAnHour(t *testing.T) {
	for _, tc := range []struct {
		asked, want time.Duration
	}{
		{0, firstRest},                     // said nothing: the lane's own rest
		{5 * time.Minute, 5 * time.Minute}, // longer than the lane's: the host's
		{24 * time.Hour, mostAsked},        // "go away for the day": half an hour
	} {
		c := start()
		l := c.lanes()
		take(t, l)(Answer{Strained: true, RetryAfter: tc.asked, Why: "asked to be left alone (HTTP 429)"})
		if got := l.Resting()[host].Until.Sub(c.at); got != tc.want {
			t.Errorf("Retry-After %v rested %v, want %v", tc.asked, got, tc.want)
		}
	}
}

// A rest is logged once as it begins, with until when and why: a strain while
// the host already rests lengthens the rest without a second line.
func TestARestIsLoggedWhenItBegins(t *testing.T) {
	c := start()
	l := c.lanes()
	var buf bytes.Buffer
	l.Log = slog.New(slog.NewTextHandler(&buf, nil))

	a, b := take(t, l), take(t, l)
	a(strain)
	b(strain)
	if n := strings.Count(buf.String(), "resting a host"); n != 1 {
		t.Fatalf("logged %d rests, want 1:\n%s", n, buf.String())
	}
	for _, want := range []string{"host=" + host, "until=", `why="failed (HTTP 503)"`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log %q does not say %s", buf.String(), want)
		}
	}

	buf.Reset()
	c.at = l.Resting()[host].Until // the rest passes
	take(t, l)(Answer{})           // nothing to log for a good answer
	if buf.Len() != 0 {
		t.Errorf("a good answer logged: %s", buf.String())
	}
}

func TestAtMostTwoRequestsGoToOneHostAtOnce(t *testing.T) {
	c := start()
	l := c.lanes()
	first := take(t, l)
	c.at = c.at.Add(gap)
	take(t, l)
	c.at = c.at.Add(gap)

	// The third waits for a slot, on its own deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.Take(ctx, host); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a third request went while two were out: %v", err)
	}

	// A slot frees and the next goes.
	first(Answer{})
	got := make(chan error, 1)
	go func() {
		_, err := l.Take(context.Background(), host)
		got <- err
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a freed slot was not taken")
	}
}

func TestRequestsStartAMomentApart(t *testing.T) {
	c := start()
	l := c.lanes()
	began := c.at
	take(t, l)(Answer{})
	take(t, l)(Answer{})
	if got := c.at.Sub(began); got != gap {
		t.Fatalf("the second request started %v after the first, want %v", got, gap)
	}
}

func TestOtherHostsHaveTheirOwnLanes(t *testing.T) {
	c := start()
	l := c.lanes()
	take(t, l)(strain)
	if _, err := l.Take(context.Background(), "covers.example"); err != nil {
		t.Fatalf("a resting host held back another: %v", err)
	}
}

func TestNilLanesLetEverythingThrough(t *testing.T) {
	var l *Lanes
	for range 5 {
		done, err := l.Take(context.Background(), host)
		if err != nil {
			t.Fatal(err)
		}
		done(strain)
	}
	if len(l.Resting()) != 0 {
		t.Fatal("a nil lane rested something")
	}
}

// A client on the Transport: a 503 rests the host, and the next
// request is refused before it leaves, readable through the client's wrapping.
func TestAClientOnTheTransportCannotAskAStrainedHostAgain(t *testing.T) {
	asked := 0
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		asked++
		rw.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	httpc := (&Lanes{}).Client()

	resp, err := httpc.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	_, err = httpc.Get(srv.URL + "/again")
	var r *Resting
	if !errors.As(err, &r) || r.Why != "failed (HTTP 503)" {
		t.Fatalf("asked a strained host again: %v", err)
	}
	if asked != 1 {
		t.Fatalf("the host was reached %d times, want once", asked)
	}
}

// A slow host is blamed for missing its own deadline, and not for a caller
// that stopped waiting sooner: a page's bound on a search ending is no word
// about the host it was waiting on.
func TestAHostIsBlamedOnlyForMissingItsOwnDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	ask := func(caller, own time.Duration) bool {
		t.Helper()
		l := &Lanes{}
		ctx, cancel := context.WithTimeout(context.Background(), caller)
		defer cancel()
		ctx, stop := WithTimeout(ctx, own)
		defer stop()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		if resp, err := l.Client().Do(req); err == nil {
			_ = resp.Body.Close()
			t.Fatal("a slow host answered in time")
		}
		_, resting := l.RestingAt(srv.URL)
		return resting
	}
	if ask(50*time.Millisecond, time.Minute) {
		t.Error("the host rests for a deadline its caller set")
	}
	if !ask(time.Minute, 50*time.Millisecond) {
		t.Error("the host does not rest after missing its own deadline")
	}
}

// A host is rested only for an answer that shows it strained: a refusal or a
// miss is an answer, and a caller that gave up is not the host's fault.
func TestOnlyAnAnswerThatShowsStrainRestsAHost(t *testing.T) {
	resp := func(code int, retryAfter string) *http.Response {
		h := http.Header{}
		if retryAfter != "" {
			h.Set("Retry-After", retryAfter)
		}
		return &http.Response{StatusCode: code, Header: h}
	}
	for _, tc := range []struct {
		name       string
		resp       *http.Response
		err        error
		strained   bool
		retryAfter time.Duration
	}{
		{"ok", resp(200, ""), nil, false, 0},
		{"a miss is an answer", resp(404, ""), nil, false, 0},
		{"refused", resp(401, ""), nil, false, 0},
		{"429", resp(429, "120"), nil, true, 2 * time.Minute},
		{"503", resp(503, ""), nil, true, 0},
		{"no answer", nil, errors.New("dial tcp: connection refused"), true, 0},
		{"timed out", nil, context.DeadlineExceeded, true, 0},
		{"the caller gave up", nil, context.Canceled, false, 0},
	} {
		got := Judge(tc.resp, tc.err)
		if got.Strained != tc.strained || got.RetryAfter != tc.retryAfter {
			t.Errorf("%s: %+v, want strained=%v retryAfter=%v", tc.name, got, tc.strained, tc.retryAfter)
		}
		if got.Strained && got.Why == "" {
			t.Errorf("%s: a strain with no reason to show", tc.name)
		}
	}
}

func TestRetryAfterReadsSecondsAndDates(t *testing.T) {
	now := time.Date(2026, 10, 19, 22, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"", 0},
		{"90", 90 * time.Second},
		{now.Add(10 * time.Minute).Format(http.TimeFormat), 10 * time.Minute},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{"soon", 0},
	} {
		h := http.Header{}
		h.Set("Retry-After", tc.header)
		if got := RetryAfter(h, now); got != tc.want {
			t.Errorf("Retry-After %q = %v, want %v", tc.header, got, tc.want)
		}
	}
}
