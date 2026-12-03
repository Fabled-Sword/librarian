package enrich

import (
	"context"
	"log/slog"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

type statusSource struct{ *source }

func (statusSource) Status() map[string]providers.Outcome {
	return map[string]providers.Outcome{"hardcover": {OK: true}}
}

// From the moment somebody presses "Look up now" the page must not say nothing
// is happening, even though the loop has not woken yet.
func TestAKickWaitingToBePickedUpCountsAsRunning(t *testing.T) {
	s := &Service{Source: &source{}}
	if s.Status().Running {
		t.Fatal("a fresh service reports a run")
	}
	s.Kick()
	if !s.Status().Running {
		t.Error("a queued kick reads as nothing happening")
	}
	if s.Status().Last != nil {
		t.Error("reported a last run before any finished")
	}
}

// The providers' own outcomes come through when the source keeps them.
func TestStatusCarriesTheProvidersOutcomes(t *testing.T) {
	s := &Service{Source: statusSource{&source{}}}
	if got := s.Status().Providers["hardcover"]; !got.OK {
		t.Errorf("providers = %+v", s.Status().Providers)
	}
}

// THE SCHEDULE FIRES ON ITS OWN. Without it the lookup runs only when somebody
// presses "Look up now" or a scan happens to finish, so the catalogue improves
// only when a person remembers to ask.
//
// THIS ASSERTS THE WIRING, not the ticker. internal/sched already pins that a
// Loop with a positive Interval runs unprompted at startup and again on each
// tick, and re-testing that here would mean either sleeping out a real hour or
// substituting the Pass — and a test that supplies its own Interval and its own
// Pass proves nothing about what StartBackground configured. What can actually
// regress is this function, so this reads what it set.
//
// The zero check is the one that matters: an Interval of zero is how
// internal/sched spells "this schedule is switched off", so a lookupInterval
// that ever became zero would restore kick-only behaviour in silence.
func TestStartBackgroundPutsTheLookupOnASchedule(t *testing.T) {
	s := &Service{Source: &source{}, Logger: slog.New(slog.DiscardHandler)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.StartBackground(ctx)

	if s.loop.Interval <= 0 {
		t.Errorf("loop.Interval = %v, which internal/sched reads as a schedule that never starts",
			s.loop.Interval)
	}
	if s.loop.Interval != lookupInterval {
		t.Errorf("loop.Interval = %v, want lookupInterval %v", s.loop.Interval, lookupInterval)
	}
	if s.loop.Pass == nil {
		t.Error("the loop started with nothing to run, so no tick will do anything")
	}
	// Enrich asks for its OWN bound rather than taking the package
	// default, because a bibliography pass over a large shelf legitimately
	// outruns sched.DefaultTimeout.
	if s.loop.Timeout != s.timeout() {
		t.Errorf("loop.Timeout = %v, want the service's own %v", s.loop.Timeout, s.timeout())
	}
}

// And the kick still works, because the schedule is the backstop and the kick is
// the promptness half — a scan that has just catalogued a book must not have to
// wait out the interval.
func TestTheScanKickStillAsksForARunImmediately(t *testing.T) {
	s := &Service{Source: &source{}, Logger: slog.New(slog.DiscardHandler)}
	if s.loop.Pending() {
		t.Fatal("a fresh service already has a run queued")
	}
	s.Kick()
	if !s.loop.Pending() {
		t.Error("Kick queued nothing, so a finished scan would wait out the interval")
	}
}
