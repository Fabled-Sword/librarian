// Package providers asks metadata services outside the library what they know
// about a book.
//
// OPTIONAL BY CONSTRUCTION. A deployed instance with no outbound
// network is a normal way to run this, so nothing here may gate a scan, a
// start, or a page: every call carries a deadline, every failure is a typed
// error the caller can report as a state, and a provider that is switched off
// or missing its key is UNCONFIGURED — skipped in silence, never an error.
//
// Which providers, and why, was tested rather than chosen: for series,
// Hardcover answered about half the books nothing on disk could place and
// OpenLibrary very few.
package providers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/sched"
	"github.com/Fabled-Sword/librarian/internal/secret"
)

// ErrUnconfigured is a provider that is switched off, or needs a key it does
// not have. A configuration state, not a failure: callers skip it quietly.
var ErrUnconfigured = errors.New("provider is not configured")

// ErrUnreachable is a provider that could not be asked — no network, a timeout,
// a 5xx, a refused credential. Never cached, so the next run asks again.
var ErrUnreachable = errors.New("provider unreachable")

// Querier is the slice of dbq the client needs: its configuration, the
// response cache, and the ledger of its own calls.
type Querier interface {
	GetProvider(context.Context, string) (dbq.Provider, error)
	GetProviderCache(context.Context, dbq.GetProviderCacheParams) (dbq.ProviderCache, error)
	UpsertProviderCache(context.Context, dbq.UpsertProviderCacheParams) (dbq.ProviderCache, error)
	CountProviderCall(context.Context, dbq.CountProviderCallParams) error
	SetProviderDailyRemaining(context.Context, dbq.SetProviderDailyRemainingParams) error
	HoldProvider(context.Context, dbq.HoldProviderParams) error
}

// Client makes provider calls: configured, cached, paced and bounded.
type Client struct {
	Q Querier
	// HTTP is the transport. Nil uses a plain client; the per-call deadline
	// comes from the provider's own timeout_ms, not from here.
	HTTP *http.Client
	// Now and Sleep are the clock, replaceable so pacing is testable without
	// waiting for it. Nil means the real clock.
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error
	// Lanes is each host's turn and rest, shared with every other
	// part of the server that reaches the same hosts. A host that strained
	// is not asked until its rest ends; the pacing above decides how often,
	// this whether the host can take it now. Nil lets everything through.
	Lanes *courtesy.Lanes
	// APIKeys opens a provider's API key, which is stored sealed.
	APIKeys *secret.Box

	mu   sync.Mutex
	next map[string]time.Time
	// recordHTTP is publicHTTP, made once so its connections are reused.
	recordOnce sync.Once
	recordHTTP *http.Client
	// held is when each provider that answered 429 may be asked again.
	held map[string]time.Time
	// daily is what each provider last said is left of its day.
	daily  map[string]dailyQuota
	status map[string]Outcome
}

// Outcome is how the last real call to a provider went — cache hits and
// unconfigured providers do not count, because neither asked anybody anything.
//
// Kept in memory, so it says "since the server started". That is the question
// Settings asks — is this provider answering NOW — and a row in the database
// would mostly record how it was answering before a restart.
type Outcome struct {
	At    time.Time `json:"at"`
	OK    bool      `json:"ok"`
	Error string    `json:"error,omitempty"`
}

// Status is each provider's last outcome, by code.
func (c *Client) Status() map[string]Outcome {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]Outcome, len(c.status))
	for k, v := range c.status {
		out[k] = v
	}
	return out
}

func (c *Client) record(code string, err error) {
	o := Outcome{At: c.now(), OK: err == nil}
	if err != nil {
		o.Error = err.Error()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == nil {
		c.status = map[string]Outcome{}
	}
	c.status[code] = o
}

// UserAgent identifies us to services that are free and community-run, so an
// operator of one of them can tell what is calling and why.
const UserAgent = "FabledLibrarian (self-hosted library; metadata lookup)"

// request is one call a provider wants made. Build is given the provider's row
// so the base URL and key come from the database, never from a constant.
type request struct {
	provider string
	endpoint string
	key      string
	build    func(ctx context.Context, p dbq.Provider) (*http.Request, error)
	// judge reads a 2xx body. hit=false is a MISS, cached on the short negative
	// TTL so a book fixed on disk is looked up again tomorrow, not next month.
	// An error is a body that did not answer the question at all — GraphQL
	// reports a refused token as HTTP 200 with an `errors` array — and is
	// never cached, or one bad token would read as a day of "no series" for
	// every book it touched.
	judge func(body []byte) (hit bool, err error)
	// missOn are the statuses that mean "asked, and there is no answer for
	// this", beside the 404 every provider uses.
	//
	// Audnexus is why it exists: a value that is not an ASIN at all comes back
	// 400 `BAD_REQUEST` / "Bad ASIN", and the shelf HAS such values — an
	// ISBN-10 filed under `asin`, for one. Left as the default,
	// that 400 would read as ErrUnreachable: the provider would be reported as
	// failing when it is working perfectly, the miss would never be cached, and
	// every run would re-ask the same junk identifier for ever.
	//
	// A well-formed ASIN Audnexus does not hold answers 404 and needs nothing
	// here. Both cases are measured against the real API.
	missOn []int
	// nocache skips provider_cache for this request, both the read and the
	// write.
	//
	// For bodies that are CONTENT rather than answers — an author's portrait,
	// a cover — because provider_cache is a table of expiring HTTP responses
	// keyed by question, and a few hundred KB of JPEG per author is the wrong
	// thing in it twice over: it is not a question anybody re-asks, and
	// internal/assets already stores those bytes once, content-addressed and
	// permanently.
	nocache bool
	// recordURL marks a request whose URL came from a provider's record rather
	// than from the admin's settings — a cover or a portrait. It goes through
	// publicHTTP, which dials public addresses only.
	recordURL bool
}

// do returns the body for a request, from the cache or the provider.
//
// (nil, nil) is a cached or fresh miss: the provider was asked and knows
// nothing. Anything the caller should treat as "could not ask" is an error.
func (c *Client) do(ctx context.Context, r request) ([]byte, error) {
	if !r.nocache {
		cached, err := c.Q.GetProviderCache(ctx, dbq.GetProviderCacheParams{
			ProviderCode: r.provider, Endpoint: r.endpoint, CacheKey: r.key,
		})
		switch {
		case err == nil:
			// A NULL payload is a remembered miss — the three-way outcome
			// GetProviderCache documents.
			return cached.Payload, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, fmt.Errorf("read %s cache: %w", r.provider, err)
		}
	}

	p, err := c.Q.GetProvider(ctx, r.provider)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUnconfigured
		}
		return nil, fmt.Errorf("load provider %s: %w", r.provider, err)
	}
	if p.ApiKey, err = c.APIKeys.Open(p.ApiKey, p.Code); err != nil {
		// Said as a failure, not skipped quietly as unconfigured: the key is
		// set but this server cannot read it, most often because the key
		// file went with a lost data volume. It has to be entered again in
		// Settings.
		return nil, fmt.Errorf("provider %s: the stored API key does not open: %w", r.provider, err)
	}
	if !p.Enabled || p.BaseUrl == "" || (p.RequiresApiKey && p.ApiKey == "") {
		return nil, ErrUnconfigured
	}

	if err := c.pace(ctx, p); err != nil {
		return nil, err
	}

	callCtx, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutMs)*time.Millisecond)
	defer cancel()
	req, err := r.build(callCtx, p)
	if err != nil {
		return nil, fmt.Errorf("build %s request: %w", r.provider, err)
	}
	req.Header.Set("User-Agent", UserAgent)

	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	if r.recordURL {
		if err := publicScheme(req); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrUnreachable, r.provider, err)
		}
		httpc = c.recordClient()
	}
	// The host's turn, after the provider's pace: a resting host is not
	// asked, and that is "not answered this run" like any other miss.
	done, err := c.Lanes.Take(ctx, req.URL.Host)
	if err != nil {
		c.record(r.provider, err)
		return nil, fmt.Errorf("%w: %s: %w", ErrUnreachable, r.provider, err)
	}
	body, err := c.call(httpc, req, r, done)
	c.record(r.provider, err)
	if err != nil {
		return nil, err
	}

	// A cache write that fails does not unmake the answer. It costs one repeat
	// question on the next run, which is cheaper than throwing away what the
	// provider just told us.
	if !r.nocache {
		_, _ = c.Q.UpsertProviderCache(ctx, dbq.UpsertProviderCacheParams{
			ProviderCode: r.provider, Endpoint: r.endpoint, CacheKey: r.key, Payload: body,
		})
	}
	return body, nil
}

// recordClient is the client for a URL a provider's record named.
func (c *Client) recordClient() *http.Client {
	c.recordOnce.Do(func() { c.recordHTTP = publicHTTP() })
	return c.recordHTTP
}

// call makes the request and reads its answer: a body for a hit, nil for a
// miss, ErrUnreachable for anything that did not answer the question.
//
// done is the host's lane, told how it answered before anything else.
func (c *Client) call(httpc *http.Client, req *http.Request, r request, done func(courtesy.Answer)) ([]byte, error) {
	resp, err := httpc.Do(req)
	done(courtesy.Judge(resp, err))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrUnreachable, r.provider, err)
	}
	defer resp.Body.Close()
	c.tally(req, r, resp)
	// Bounded: a provider is not trusted to send a sane amount.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: read body: %v", ErrUnreachable, r.provider, err)
	}

	switch {
	case resp.StatusCode == http.StatusNotFound || slices.Contains(r.missOn, resp.StatusCode):
		body = nil
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		hit, err := r.judge(body)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrUnreachable, r.provider, err)
		}
		if !hit {
			body = nil
		}
	default:
		// 401, 429, 5xx: the question was not answered, so nothing is
		// remembered about it. A 429's hold was taken by tally.
		return nil, fmt.Errorf("%w: %s: HTTP %d", ErrUnreachable, r.provider, resp.StatusCode)
	}
	return body, nil
}

// pace holds a call until the provider's rate limit allows it.
//
// A spacing, not a burst bucket: these are free services, and a scan of a
// whole library arriving as sixty requests in the first second is exactly the
// load rate_limit_per_min exists to prevent.
func (c *Client) pace(ctx context.Context, p dbq.Provider) error {
	sleep := c.Sleep
	if sleep == nil {
		sleep = sched.Sleep
	}
	gap := time.Minute / time.Duration(max(p.RateLimitPerMin, 1))

	c.mu.Lock()
	t := c.now()
	// The hold this process took, or one a process before a restart wrote
	// down: whichever ends later.
	until := c.held[p.Code]
	if p.HeldUntil.Valid && p.HeldUntil.Time.After(until) {
		until = p.HeldUntil.Time
	}
	if until.After(t) {
		c.mu.Unlock()
		return fmt.Errorf("%w: %s asked to be left alone until %s (HTTP 429)",
			ErrUnreachable, p.Code, until.Format(time.RFC3339))
	}
	if q, ok := c.dailyFor(p); ok && q.resets.After(t) && q.left <= p.DailyReserve {
		c.mu.Unlock()
		return fmt.Errorf("%w: %s has %d calls left today and the last %d are kept for the account's own use, until %s",
			ErrUnreachable, p.Code, q.left, p.DailyReserve, q.resets.UTC().Format(time.RFC3339))
	}
	if c.next == nil {
		c.next = map[string]time.Time{}
	}
	at := c.next[p.Code]
	if at.Before(t) {
		at = t
	}
	c.next[p.Code] = at.Add(gap)
	c.mu.Unlock()

	if wait := at.Sub(t); wait > 0 {
		return sleep(ctx, wait)
	}
	return nil
}

// rateLimitHold is how long a provider that said 429 without a Retry-After is
// left alone, and holdCap the longest any Retry-After is taken at its word.
//
// A DAY, because quotas are daily. Hardcover's free tier is 5,000 calls a day
// beside its 60 a minute, and a spent day answers "Retry-After: 24057" — until
// midnight UTC. Capped at an hour, every hourly run and every restart would
// ask again, to be refused again, for the rest of the day.
const (
	rateLimitHold = time.Minute
	holdCap       = 24 * time.Hour
)

// holdFor keeps every call to a provider back for d after it answered 429
// ("Honour 429 and Retry-After literally" — backing off less than asked
// is the definition of a bad citizen). Never brought earlier by a later 429.
//
// HELD CALLS FAIL, THEY DO NOT WAIT. A Retry-After can be an hour, and a run
// that slept through it would hold every pass after it — filing included —
// for a provider that asked to be left alone. pace answers ErrUnreachable
// until the hold ends, which every caller already reads as "not answered this
// run".
//
// It returns the hold's end, which tally writes down so a restart keeps it.
func (c *Client) holdFor(code string, d time.Duration) time.Time {
	if d <= 0 {
		d = rateLimitHold
	}
	until := c.now().Add(min(d, holdCap))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held == nil {
		c.held = map[string]time.Time{}
	}
	if until.After(c.held[code]) {
		c.held[code] = until
	}
	return c.held[code]
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}
