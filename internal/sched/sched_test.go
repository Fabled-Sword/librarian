package sched

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// The one background loop.
//
// THE GUARD THIS FILE EXISTS FOR is that the loop keeps running. Every
// scheduler in this service is this one, so a defect here stops every
// background pass at once — and silently: a loop that has died looks exactly
// like a loop with nothing to do.

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// counter is a Pass that records how often it ran and what context it got.
type counter struct {
	mu       sync.Mutex
	runs     int
	deadline bool
	panics   bool
	block    chan struct{}
}

func (c *counter) pass(ctx context.Context) {
	c.mu.Lock()
	c.runs++
	_, c.deadline = ctx.Deadline()
	boom, block := c.panics, c.block
	c.mu.Unlock()

	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
		}
	}
	if boom {
		panic("the pass fell over")
	}
}

func (c *counter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs
}

func (c *counter) set(f func(*counter)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

// waitFor polls cond until it holds, with a deadline: a guard
// that can hang turns a named assertion into a CI job that stalls to its own
// timeout, which is far more expensive to read than a failure.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%s did not happen within 5s", what)
}

func TestAPassThatPanicsDoesNotStopTheLoop(t *testing.T) {
	c := &counter{panics: true}
	l := &Loop{Name: "test", Interval: 5 * time.Millisecond, Logger: quiet(), Pass: c.pass}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.StartBackground(ctx)

	// A PANIC IS CONTAINED. Without the recover, one panic takes the whole schedule down for
	// the life of the process — silently, because a dead loop and an idle loop
	// look identical from outside.
	waitFor(t, "a second pass after a panic", func() bool { return c.count() >= 2 })
}

func TestEveryPassCarriesADeadline(t *testing.T) {
	c := &counter{}
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet(), Pass: c.pass}

	// EVERY WAIT HAS A DEADLINE. Passes do not overlap, so a wedged one is a loop that ran once
	// and never again.
	l.Once(context.Background())
	if c.count() != 1 {
		t.Fatalf("Once ran %d times", c.count())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.deadline {
		t.Fatal("a pass ran with no deadline; a wedged one would stop the schedule for good")
	}
}

func TestADeadlineCutsAPassShortRatherThanHangingForever(t *testing.T) {
	c := &counter{block: make(chan struct{})}
	l := &Loop{Name: "test", Interval: time.Hour, Timeout: 20 * time.Millisecond, Logger: quiet(), Pass: c.pass}

	done := make(chan struct{})
	go func() { l.Once(context.Background()); close(done) }()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a pass that never returns was not cut short; the deadline does nothing")
	}
}

func TestTheLoopRunsOnceWithoutWaitingForTheFirstTick(t *testing.T) {
	c := &counter{}
	// An hour, so a pass happening at all can only be the unprompted one.
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet(), Pass: c.pass}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.StartBackground(ctx)

	// Whatever this loop exists to notice, a process that has just started must
	// not wait out the interval before noticing it.
	waitFor(t, "the unprompted first pass", func() bool { return c.count() >= 1 })
}

func TestSkipFirstWaitsForTheTickButStillAnswersAWake(t *testing.T) {
	c := &counter{}
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet(), Pass: c.pass, SkipFirst: true}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.StartBackground(ctx)

	// Suppressing the first pass must not also suppress the loop: this is opt
	// out of ONE pass, not out of the schedule or the wake.
	time.Sleep(50 * time.Millisecond)
	if c.count() != 0 {
		t.Fatalf("SkipFirst still ran %d unprompted passes", c.count())
	}
	l.Wake()
	waitFor(t, "a pass after a wake on a SkipFirst loop", func() bool { return c.count() >= 1 })
}

func TestAWakeIsAnsweredWithoutWaitingOutTheInterval(t *testing.T) {
	c := &counter{}
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet(), Pass: c.pass}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.StartBackground(ctx)
	waitFor(t, "the first pass", func() bool { return c.count() >= 1 })

	first := c.count()
	l.Wake()
	waitFor(t, "a pass after a wake", func() bool { return c.count() > first })
}

func TestTheWakeChannelIsMadeOnce(t *testing.T) {
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet(), Pass: func(context.Context) {}}

	// A wake during boot lands on a loop that has not started. It must be the
	// SAME channel the loop later reads from — a fresh one per call would drop
	// the notification on the floor.
	first := l.wakeCh()
	l.Wake()

	if second := l.wakeCh(); second != first {
		t.Fatal("wakeCh made a second channel; a wake sent before the loop started would go nowhere")
	}
	if len(first) != 1 {
		t.Fatalf("the wake is not queued on the channel the loop will read (len=%d)", len(first))
	}
}

func TestWakingNeverBlocksHoweverOftenItIsAsked(t *testing.T) {
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet(), Pass: func(context.Context) {}}

	// Nothing is draining the channel. The notification carries no information,
	// so a thousand wakes and one wake mean the same thing — and neither may
	// block the request handler that sent them.
	done := make(chan struct{})
	go func() {
		for range 1000 {
			l.Wake()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wake blocked; the handler that called it would hang")
	}
}

func TestWakingANilLoopIsHarmless(t *testing.T) {
	// The callers are request handlers on services that may not be configured,
	// and a nil check at each of them is one somebody adding the next handler
	// will forget.
	var l *Loop
	l.Wake()
	l.Once(context.Background())
	l.StartBackground(context.Background())
	if l.Pending() {
		t.Error("a nil loop reports a pending wake")
	}
}

func TestTheLoopStopsWithItsContext(t *testing.T) {
	c := &counter{}
	l := &Loop{Name: "test", Interval: 5 * time.Millisecond, Logger: quiet(), Pass: c.pass}

	ctx, cancel := context.WithCancel(context.Background())
	l.StartBackground(ctx)
	waitFor(t, "the first pass", func() bool { return c.count() >= 1 })

	cancel()
	time.Sleep(20 * time.Millisecond)
	settled := c.count()
	time.Sleep(60 * time.Millisecond)
	if now := c.count(); now > settled+1 {
		t.Fatalf("the loop kept running after its context ended: %d -> %d", settled, now)
	}
}

func TestAnIntervalOfZeroIsASwitchedOffSchedule(t *testing.T) {
	c := &counter{}
	// Zero must not become a ticker with a zero period, which panics, nor a
	// loop with no wait, which would spin. It is how a caller spells "off".
	l := &Loop{Name: "test", Interval: 0, Logger: quiet(), Pass: c.pass}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.StartBackground(ctx)

	time.Sleep(50 * time.Millisecond)
	if c.count() != 0 {
		t.Fatalf("a switched-off schedule ran %d passes", c.count())
	}
}

func TestALoopWithNothingToRunDoesNotStart(t *testing.T) {
	l := &Loop{Name: "test", Interval: time.Millisecond, Logger: quiet()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The test is that this returns rather than starting a goroutine that
	// dereferences a nil func on its first tick.
	l.StartBackground(ctx)
	time.Sleep(20 * time.Millisecond)
}

func TestThePassTimeoutDefaultsRatherThanBeingUnbounded(t *testing.T) {
	l := &Loop{}
	if got := l.timeout(); got != DefaultTimeout {
		t.Fatalf("timeout() = %v, want %v", got, DefaultTimeout)
	}
}

// Pending is what a status surface reads, so the three states it distinguishes
// are pinned: nothing asked, asked and not yet picked up, picked up.
func TestPendingReportsAWakeNobodyHasPickedUpYet(t *testing.T) {
	l := &Loop{Name: "test", Interval: time.Hour, Logger: quiet()}
	if l.Pending() {
		t.Error("a loop nobody has woken reports a pending wake")
	}
	l.Wake()
	if !l.Pending() {
		t.Error("a queued wake reads as nothing pending")
	}
	// Draining is what the loop does when it picks the wake up.
	<-l.wakeCh()
	if l.Pending() {
		t.Error("a wake that has been picked up still reads as pending")
	}
}
