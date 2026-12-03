// Package sched is the one background loop this service has.
//
// WHY IT EXISTS: "every wait has a deadline" and "the next tick is armed in a
// finally" are two lines of code and several paragraphs of reasoning, and the
// reasoning is what gets lost when they are re-typed. Every background pass
// wants the same shape — tick, wake, run one pass, survive whatever that pass
// did — so it is written once.
//
// THE FOUR PROPERTIES, in one place:
//
//   - The next pass is the `for` continuing, and it is not contingent on this
//     one having gone well. A panic in a pass is recovered and
//     logged; a loop that died on one would stop silently for the life of the
//     process, with the page it feeds still showing rows that never change.
//   - Every pass carries a deadline. A wedged pass is otherwise a
//     loop that runs once and never again, because passes do not overlap.
//   - Ticker AND wake, answering different failures. The ticker is the
//     backstop: it asks again whatever happened, so nothing depends on a
//     notification having been delivered. The wake is promptness, for the
//     moments where somebody is watching.
//   - A wake that arrives before the loop starts is not lost, and never blocks
//     the caller.
//
// WHO IS ON IT: the scan scheduler and its reaper, the session
// sweeper, the health probe, and internal/enrich's provider lookup.
//
// An Interval of zero means "switched off", so a loop that only ever runs when
// kicked is not a caller this fits.
//
// WHAT IT DELIBERATELY DOES NOT OWN: what a pass means. No status, no report,
// no rebuilding of clients from settings. Those differ between callers and
// belong to them; folding them in here would make this the thing every
// scheduler has to be bent around.
package sched

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// DefaultTimeout bounds a pass that does not set its own.
//
// Generous, because this is not a latency budget — it is the line past which
// "slow" has become "never". A caller whose work is genuinely long (a
// cross-filesystem copy of a box set) sets its own and says why.
const DefaultTimeout = 30 * time.Minute

// Loop runs Pass on a schedule.
//
// Zero-value safe apart from Pass and Interval: a Loop with nothing to run, or
// an interval of zero, simply never starts, which is how a caller spells "this
// schedule is switched off" without a second flag.
type Loop struct {
	// Name prefixes this loop's log lines, so a panic says which scheduler
	// died. "importer", "wanted".
	Name string
	// Interval is how often a pass runs unprompted. Zero or less means the
	// loop does not start at all.
	Interval time.Duration
	// Timeout bounds one pass. Zero means DefaultTimeout.
	Timeout time.Duration
	Logger  *slog.Logger
	// SkipFirst suppresses the unprompted pass every loop otherwise runs at
	// startup. For the rare loop whose first tick is the first moment it can
	// learn anything — a reaper that looks for work gone quiet, immediately
	// after a startup sweep has just dealt with all of it.
	SkipFirst bool
	// Pass is the work. It must return when its context ends, and it must not
	// assume it is the only one that ever ran — a loop that has been woken
	// twice in a second runs it twice.
	Pass func(context.Context)

	// wake is the notify half of notify-and-drain. Lazily made, so a Wake
	// arriving before StartBackground is not a send on a nil channel.
	once sync.Once
	wake chan struct{}
}

func (l *Loop) log() *slog.Logger {
	if l == nil || l.Logger == nil {
		return slog.Default()
	}
	return l.Logger
}

func (l *Loop) name() string {
	if l == nil || l.Name == "" {
		return "sched"
	}
	return l.Name
}

func (l *Loop) timeout() time.Duration {
	if l == nil || l.Timeout <= 0 {
		return DefaultTimeout
	}
	return l.Timeout
}

func (l *Loop) wakeCh() chan struct{} {
	l.once.Do(func() { l.wake = make(chan struct{}, 1) })
	return l.wake
}

// Wake asks for a pass NOW rather than at the next tick.
//
// Never blocks and never queues more than one notification, because the
// notification carries no information: a pass re-reads whatever it works from
// either way, so a thousand wakes and one wake mean the same thing.
//
// Safe on a nil Loop and before StartBackground, because the callers are
// request handlers and a nil check at each of them is one somebody adding the
// next handler will forget.
func (l *Loop) Wake() {
	if l == nil {
		return
	}
	select {
	case l.wakeCh() <- struct{}{}:
	default:
	}
}

// StartBackground begins the loop and returns at once. Everything it starts
// stops with ctx.
//
// A Loop with no Pass, or an interval of zero or less, does not start — and
// says so at Info rather than silently, because "the schedule is off" is a
// thing an operator should be able to confirm from a log on a morning when
// nothing has happened.
func (l *Loop) StartBackground(ctx context.Context) {
	if l == nil || l.Pass == nil {
		return
	}
	if l.Interval <= 0 {
		l.log().Info(l.name() + ": the schedule is switched off")
		return
	}
	go l.run(ctx)
}

// Pending reports whether a wake is queued and has not been picked up yet.
//
// FOR A STATUS SURFACE, and it exists because a loop's own callers cannot see
// the channel: from the moment somebody presses the button, the page must not
// say nothing is happening merely because the loop has not woken. A scan asks
// the same question, and answering it differently in two places is how one of
// them ends up lying.
//
// Nil-safe and zero-value safe, as Wake is, and for the same reason — a status
// handler runs against whatever state the server is in.
func (l *Loop) Pending() bool {
	if l == nil {
		return false
	}
	return len(l.wakeCh()) > 0
}

func (l *Loop) run(ctx context.Context) {
	t := time.NewTicker(l.Interval)
	defer t.Stop()

	wake := l.wakeCh()
	// One unprompted pass. Whatever this loop exists to notice, a process that
	// has just started must not wait out the interval before noticing it —
	// unless the caller has said its first look would learn nothing.
	if !l.SkipFirst {
		l.Wake()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-wake:
		}
		l.Once(ctx)
	}
}

// Once runs a single bounded, panic-proof pass.
//
// Exported so a caller can run one directly — a test, or a handler that wants
// the work done now and synchronously — and get the same two guarantees the
// loop does rather than a bare call that can take the process down.
func (l *Loop) Once(ctx context.Context) {
	if l == nil || l.Pass == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			// ERROR, and it names the loop: this is a bug, and the next line
			// somebody needs is which scheduler it was in.
			l.log().Error(l.name()+": a pass panicked", "err", r)
		}
	}()

	ctx, cancel := context.WithTimeout(ctx, l.timeout())
	defer cancel()
	l.Pass(ctx)
}

// Sleep waits d, or until ctx ends, and then says which: nil after the full
// wait, ctx's error when it ended first. Every timed wait in the service goes
// through it, so stopping the service never waits out a pause.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
