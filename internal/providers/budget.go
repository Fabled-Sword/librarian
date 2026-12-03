package providers

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// THE DAILY BUDGET.
//
// Hardcover allows 5,000 calls a day per USER, across every app that user
// runs. Pacing per minute and honouring a 429 kept FL inside the
// rules and still spent a whole day's budget, twice: at 59 a minute the
// 5,000 go in under an hour and a half, and FL stopped only when refused.
//
// So the client keeps a ledger of its own calls and reads what the provider
// says is left. Hardcover sends it on every answer, and it counts the
// account's other use too, which no count of ours could. When what is left
// falls to the provider's daily_reserve, the client stops asking until the
// day resets and leaves the rest to the account's owner.

// ledgerTimeout bounds one write about a call. The call's own deadline may be
// all but spent by the time it answers.
const ledgerTimeout = 5 * time.Second

// dailyQuota is what a provider said is left of its day.
type dailyQuota struct {
	left   int32
	resets time.Time
}

// tally writes down a call that reached the provider: one more on today's
// count, what the answer says is left of the day, and the hold a 429 asks
// for, which a restart must remember.
//
// A URL a provider's record named (a cover, a portrait) is a file from its
// CDN, not a question to its API, so it is not counted, and a 429 from it
// rests the CDN's own lane rather than holding the API.
func (c *Client) tally(req *http.Request, r request, resp *http.Response) {
	refused := resp.StatusCode == http.StatusTooManyRequests && !r.recordURL
	var until time.Time
	if refused {
		until = c.holdFor(r.provider, courtesy.RetryAfter(resp.Header, c.now()))
	}
	q, hasDay := dailyLeft(resp.Header, c.now())
	if hasDay {
		c.mu.Lock()
		if c.daily == nil {
			c.daily = map[string]dailyQuota{}
		}
		c.daily[r.provider] = q
		c.mu.Unlock()
	}
	if c.Q == nil {
		return
	}

	// Writes that fail are dropped, as a cache write is: a count one short or
	// a hold forgotten at the next restart is cheaper than failing an answer
	// the provider has already given.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), ledgerTimeout)
	defer cancel()
	if !r.recordURL {
		_ = c.Q.CountProviderCall(ctx, dbq.CountProviderCallParams{
			ProviderCode: r.provider, Endpoint: r.endpoint, Refused: refused,
		})
	}
	if hasDay {
		_ = c.Q.SetProviderDailyRemaining(ctx, dbq.SetProviderDailyRemainingParams{
			Remaining: &q.left,
			ResetsAt:  pgtype.Timestamptz{Time: q.resets, Valid: true},
			Code:      r.provider,
		})
	}
	if refused {
		_ = c.Q.HoldProvider(ctx, dbq.HoldProviderParams{
			Until: pgtype.Timestamptz{Time: until, Valid: true},
			Code:  r.provider,
		})
	}
}

// countReader writes down a call made with a reader's own Hardcover token.
// It is counted because it spends the reader's daily quota, and the
// reader may be the operator; it is not budgeted, because what is left of
// THAT day is the reader's, not the instance key's.
func (c *Client) countReader(ctx context.Context, status int) {
	if c.Q == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), ledgerTimeout)
	defer cancel()
	_ = c.Q.CountProviderCall(ctx, dbq.CountProviderCallParams{
		ProviderCode: "hardcover", Endpoint: "reader", Refused: status == http.StatusTooManyRequests,
	})
}

// dailyFor is what is known to be left of p's day: this process's latest
// answer, or else what a process before a restart wrote down. Called with
// c.mu held.
func (c *Client) dailyFor(p dbq.Provider) (dailyQuota, bool) {
	if q, ok := c.daily[p.Code]; ok {
		return q, true
	}
	if p.DailyRemaining != nil && p.DailyResetsAt.Valid {
		return dailyQuota{left: *p.DailyRemaining, resets: p.DailyResetsAt.Time}, true
	}
	return dailyQuota{}, false
}

// dailyLeft reads what an answer says is left of the provider's daily quota.
// Hardcover sends x-ratelimit-daily-remaining and x-ratelimit-daily-reset, the
// reset in Unix seconds. A provider that
// says nothing about a day has no budget to keep.
func dailyLeft(h http.Header, now time.Time) (dailyQuota, bool) {
	left, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-Ratelimit-Daily-Remaining")), 10, 32)
	if err != nil || left < 0 {
		return dailyQuota{}, false
	}
	q := dailyQuota{left: int32(left)}
	if reset, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-Ratelimit-Daily-Reset")), 10, 64); err == nil && reset > 0 {
		q.resets = time.Unix(reset, 0)
	} else {
		// A day with no stated end ends at midnight UTC, as Hardcover's does.
		q.resets = now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	}
	return q, true
}
