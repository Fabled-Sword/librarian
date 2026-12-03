package scan

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

func scans(states ...string) []dbq.Scan {
	out := make([]dbq.Scan, 0, len(states))
	for _, st := range states {
		out = append(out, dbq.Scan{State: st})
	}
	return out
}

// runningCount is the whole of the concurrency cap, and it is counted from the
// LATEST scan per root rather than from a process-local number. These assert
// the reasoning that makes that sound.
func TestRunningCountIgnoresFinishedScans(t *testing.T) {
	cases := []struct {
		name string
		in   []dbq.Scan
		want int
	}{
		{"nothing has ever run", nil, 0},
		{"a history of finished scans holds no slots", scans(
			StateSucceeded, StateFailed, StateCancelled), 0},
		{"only the running ones count", scans(
			StateSucceeded, StateRunning, StateFailed, StateRunning), 2},
		// The interesting one. A row left 'running' by a killed process WOULD
		// count here — which is exactly why StartBackground sweeps them to
		// failed before anything can be started. Without that sweep the cap
		// would be consumed forever by scans that are not happening.
		{"a single live scan fills a cap of one", scans(StateRunning), 1},
	}

	for _, c := range cases {
		if got := runningCount(c.in); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

// The states this counts against must stay the ones the scans CHECK allows.
// Adding another needs a migration, and a new state that means "in flight" would
// have to be counted here too — this fails loudly if the set drifts.
func TestStateConstantsMatchTheMigration(t *testing.T) {
	for _, want := range []string{"running", "succeeded", "failed", "cancelled"} {
		found := false
		for _, got := range []string{StateRunning, StateSucceeded, StateFailed, StateCancelled} {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the schema allows %q and no constant carries it", want)
		}
	}
}

// requestedMode is what a queued rescan runs as, and why the mode is stored
// with the request: a full rescan that waits for a slot must not come back as
// an incremental walk, which re-derives nothing, reports clean counts, and
// leaves every book it was pressed to repair exactly as it was.
func TestAQueuedRescanKeepsItsMode(t *testing.T) {
	full, incremental, nonsense := ModeFull, ModeIncremental, "sideways"
	for _, c := range []struct {
		name  string
		asked *string
		want  string
	}{
		{"nothing recorded is a quick look", nil, ModeIncremental},
		{"a quick look stays quick", &incremental, ModeIncremental},
		{"a full rescan runs as one", &full, ModeFull},
		// A value the CHECK would refuse, in case one ever reaches this by
		// another route: anything unrecognised must read as the cheap walk,
		// never as the expensive one.
		{"an unknown mode is not taken for a full rescan", &nonsense, ModeIncremental},
	} {
		if got := requestedMode(c.asked); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
