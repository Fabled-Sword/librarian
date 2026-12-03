// Package courtesy is how every request to somebody else's server takes its
// turn.
//
// One lane per HOST, shared by every path that reaches it — a metadata lookup,
// a cover, a search — because the host carries the load whichever
// part of this server sent it. A lane lets a few requests through at once,
// starts them a moment apart, and when the host strains (no answer, a refused
// connection, a 429, a 5xx) rests it: thirty seconds, doubling on each strain
// to ten minutes, forgiven by the next good answer. A Retry-After is taken at
// its word, up to half an hour.
//
// A RESTING HOST IS REFUSED AT ONCE, not waited for. The callers are passes
// that come round again — a lookup, the search schedule, a sync — and one that
// slept through a ten-minute rest would hold everything queued behind it. The
// refusal says until when, so a caller can put the work back in line for then.
//
// It sits UNDER the pacing a caller already does (a provider's calls a minute,
// its daily budget): those decide how often to ask; this decides
// whether the host can take it now.
//
// Ported from FabledStash's sources.Courtesy, with Foyer's
// change: refuse a resting host at once rather than wait on the caller's
// deadline.
package courtesy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Fabled-Sword/librarian/internal/sched"
)

// The lane's shape. Width and gap are per host.
const (
	width     = 2
	gap       = time.Second
	firstRest = 30 * time.Second
	longest   = 10 * time.Minute
	// mostAsked is the longest a Retry-After is believed. Longer is the host
	// saying "go away for the day", and half an hour then asking again is
	// still polite; a host that means it says so again.
	mostAsked = 30 * time.Minute
)

// ErrResting is a request not sent because its host is resting.
var ErrResting = errors.New("courtesy: host is resting")

// Resting is ErrResting with when and why, for a caller that puts the work
// back in line for then and a page that says so.
type Resting struct {
	Host  string
	Until time.Time
	Why   string
}

func (r *Resting) Error() string {
	return fmt.Sprintf("%s is resting until %s: %s", r.Host, r.Until.UTC().Format(time.RFC3339), r.Why)
}

func (r *Resting) Is(target error) bool { return target == ErrResting }

// Answer is how a host answered one request.
type Answer struct {
	// Strained is a host that did not answer, refused, said 429 or failed
	// with a 5xx.
	Strained bool
	// RetryAfter is what the host asked for, zero when it did not say.
	RetryAfter time.Duration
	// Why is the strain in words, for the page that shows the rest.
	Why string
}

// Judge reads an HTTP exchange. A request the caller gave up on (its context
// cancelled) is no word about the host either way.
func Judge(resp *http.Response, err error) Answer {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return Answer{}
		}
		return Answer{Strained: true, Why: "did not answer: " + unwrap(err)}
	}
	if resp == nil {
		return Answer{}
	}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests:
		return Answer{Strained: true, RetryAfter: RetryAfter(resp.Header, time.Now()),
			Why: "asked to be left alone (HTTP 429)"}
	case resp.StatusCode >= 500:
		return Answer{Strained: true, RetryAfter: RetryAfter(resp.Header, time.Now()),
			Why: fmt.Sprintf("failed (HTTP %d)", resp.StatusCode)}
	}
	return Answer{}
}

// unwrap is the innermost message, so a page says "connection refused"
// rather than the whole Get "https://…" chain.
func unwrap(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timed out"
	}
	return err.Error()
}

// RetryAfter reads a Retry-After header: seconds, or an HTTP date. Zero when
// absent or unreadable — the caller's default applies then.
func RetryAfter(h http.Header, now time.Time) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// HostOf is the lane a URL takes: its host, port included, lower-cased.
func HostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// Lanes is every host's lane. A nil *Lanes lets everything through at once,
// which is what a test client wants.
type Lanes struct {
	// Now and Sleep are the clock, replaceable in tests.
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error
	// Log hears each rest as it begins: the host, until when, and why. Nil is
	// silent.
	Log *slog.Logger

	mu    sync.Mutex
	hosts map[string]*lane
}

type lane struct {
	busy int
	// next is when the next request may start.
	next time.Time
	// rest is the length of the last rest, doubled by the next strain;
	// until is when the current one ends, and why is what earned it.
	rest  time.Duration
	until time.Time
	why   string
	// freed is closed and replaced whenever a slot frees, so a waiter wakes.
	freed chan struct{}
}

func (l *Lanes) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Lanes) sleep(ctx context.Context, d time.Duration) error {
	if l.Sleep != nil {
		return l.Sleep(ctx, d)
	}
	return sched.Sleep(ctx, d)
}

func (l *Lanes) laneFor(host string) *lane {
	if l.hosts == nil {
		l.hosts = map[string]*lane{}
	}
	ln := l.hosts[host]
	if ln == nil {
		ln = &lane{freed: make(chan struct{})}
		l.hosts[host] = ln
	}
	return ln
}

// Take waits for host's turn and returns the function that reports how the
// host answered. Every Take that succeeds is followed by exactly one done.
//
// A resting host is refused at once with a *Resting. Otherwise the wait is
// bounded by ctx, and by nothing else: a turn comes within a gap
// of a slot freeing.
func (l *Lanes) Take(ctx context.Context, host string) (done func(Answer), err error) {
	if l == nil || host == "" {
		return func(Answer) {}, nil
	}
	for {
		l.mu.Lock()
		ln := l.laneFor(host)
		now := l.now()
		if now.Before(ln.until) {
			r := &Resting{Host: host, Until: ln.until, Why: ln.why}
			l.mu.Unlock()
			return nil, r
		}
		if ln.busy < width && !now.Before(ln.next) {
			ln.busy++
			ln.next = now.Add(gap)
			l.mu.Unlock()
			return l.doneFor(host), nil
		}
		// Not yet: wait for a slot to free, or for the gap to pass.
		var wait time.Duration
		if ln.busy < width {
			wait = ln.next.Sub(now)
		}
		freed := ln.freed
		l.mu.Unlock()

		if wait > 0 {
			if err := l.sleep(ctx, wait); err != nil {
				return nil, err
			}
			continue
		}
		select {
		case <-freed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (l *Lanes) doneFor(host string) func(Answer) {
	var once sync.Once
	return func(a Answer) {
		once.Do(func() { l.answered(host, a) })
	}
}

func (l *Lanes) answered(host string, a Answer) {
	l.mu.Lock()
	r, began := l.settle(host, a)
	l.mu.Unlock()
	if began && l.Log != nil {
		l.Log.Warn("courtesy: resting a host", "host", r.Host, "until", r.Until.UTC(), "why", r.Why)
	}
}

// settle frees host's slot and rests or forgives it by the answer. It reports
// the rest, and whether the host was not resting before. l.mu is held.
func (l *Lanes) settle(host string, a Answer) (Resting, bool) {
	ln := l.laneFor(host)
	ln.busy--
	close(ln.freed)
	ln.freed = make(chan struct{})

	now := l.now()
	if !a.Strained {
		// Forgiven: the next strain starts from the first rest again.
		ln.rest, ln.why = 0, ""
		ln.until = time.Time{}
		return Resting{}, false
	}
	began := !now.Before(ln.until)
	switch {
	case ln.rest == 0:
		ln.rest = firstRest
	default:
		ln.rest = min(ln.rest*2, longest)
	}
	rest := max(ln.rest, min(a.RetryAfter, mostAsked))
	if until := now.Add(rest); until.After(ln.until) {
		ln.until = until
	}
	ln.why = a.Why
	return Resting{Host: host, Until: ln.until, Why: ln.why}, began
}

// Resting is every host resting now, with until when and why: what a page
// shows beside the service that lives there.
func (l *Lanes) Resting() map[string]Resting {
	out := map[string]Resting{}
	if l == nil {
		return out
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for host, ln := range l.hosts {
		if now.Before(ln.until) {
			out[host] = Resting{Host: host, Until: ln.until, Why: ln.why}
		}
	}
	return out
}

// RestingAt is the rest on the host of a service's address, if any.
func (l *Lanes) RestingAt(address string) (Resting, bool) {
	r, ok := l.Resting()[HostOf(address)]
	return r, ok
}

// Transport sends every request through its host's lane: a client
// built on it cannot reach a host out of turn, whichever of its methods —
// a search, a cover, a redirect to another host — made the request. Each
// hop of a redirect takes the lane of the host it goes to.
//
// A refusal comes back as the client's error, wrapping the *Resting, so a
// caller reads it with errors.As whatever the client wrapped it in.
type Transport struct {
	Lanes *Lanes
	// Base is the transport underneath; nil is http.DefaultTransport.
	Base http.RoundTripper
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Host)
	done, err := t.Lanes.Take(req.Context(), host)
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil && callerGaveUp(req.Context()) {
		done(Answer{})
	} else {
		done(Judge(resp, err))
	}
	return resp, err
}

type hostsDeadline struct{}

// WithTimeout is context.WithTimeout for a request to a host, marking the
// deadline as the host's to meet. A request through a Transport that runs past
// it strains the host. A request cut short by an earlier deadline its caller
// set, such as a page's bound on a search, is the caller giving up and says
// nothing about the host.
func WithTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	at := time.Now().Add(d)
	return context.WithDeadline(context.WithValue(ctx, hostsDeadline{}, at), at)
}

// callerGaveUp is whether a request ended because its context did, and not at
// a deadline WithTimeout gave the host.
func callerGaveUp(ctx context.Context) bool {
	if ctx.Err() == nil {
		return false
	}
	own, marked := ctx.Value(hostsDeadline{}).(time.Time)
	at, _ := ctx.Deadline()
	return !marked || !at.Equal(own)
}

// Client is an http.Client whose requests take their turn. Nil from a nil
// *Lanes, which the clients that take one read as http.DefaultClient.
func (l *Lanes) Client() *http.Client {
	if l == nil {
		return nil
	}
	return &http.Client{Transport: &Transport{Lanes: l}}
}
