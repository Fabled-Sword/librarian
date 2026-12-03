package tidy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// The pass's own shape: a big backlog goes a batch at a time with a
// rest between, a retention it cannot read is skipped rather than guessed, and
// one kind failing does not stop the rest.

type store struct {
	backlog int64   // filing moves waiting to go
	calls   []int64 // what each filing-moves statement removed
	broken  error   // returned by the scans statement
	cutoffs map[string]time.Time
}

func (s *store) TidyScans(context.Context, dbq.TidyScansParams) (int64, error) { return 0, s.broken }
func (s *store) TidyWithdrawnAlerts(context.Context, dbq.TidyWithdrawnAlertsParams) (int64, error) {
	return 0, nil
}
func (s *store) TidyAutoReconciliations(context.Context, dbq.TidyAutoReconciliationsParams) (int64, error) {
	return 0, nil
}
func (s *store) TidyFilingMoves(_ context.Context, a dbq.TidyFilingMovesParams) (int64, error) {
	n := min(s.backlog, int64(a.Batch))
	s.backlog -= n
	s.calls = append(s.calls, n)
	s.cutoffs["filing"] = a.Cutoff.Time
	return n, nil
}
func (s *store) TidySentHardcover(_ context.Context, a dbq.TidySentHardcoverParams) (int64, error) {
	s.cutoffs["hardcover"] = a.Cutoff.Time
	return 0, nil
}
func (s *store) TidyProviderCalls(context.Context, dbq.TidyProviderCallsParams) (int64, error) {
	return 0, nil
}
func (s *store) TidyStrayWorks(_ context.Context, a dbq.TidyStrayWorksParams) (int64, error) {
	s.cutoffs["stray"] = a.Cutoff.Time
	return 0, nil
}
func (s *store) TidyUnusedAssets(context.Context, dbq.TidyUnusedAssetsParams) ([]string, error) {
	return nil, nil
}

type durations map[string]time.Duration

func (d durations) Duration(_ context.Context, key string) (time.Duration, error) {
	v, ok := d[key]
	if !ok {
		return 0, errors.New("could not read " + key)
	}
	return v, nil
}

func every(d time.Duration) durations {
	return durations{
		settings.KeyTidyScans: d, settings.KeyTidySettled: d, settings.KeyTidyHistory: d,
		settings.KeyTidyHardcover: d, settings.KeyTidyCalls: d,
	}
}

func TestABacklogGoesABatchAtATimeWithARestBetween(t *testing.T) {
	s := &store{backlog: 2500, cutoffs: map[string]time.Time{}}
	rests := 0
	p := &Poller{Q: s, Settings: every(30 * 24 * time.Hour),
		Sleep: func(context.Context, time.Duration) error { rests++; return nil }}

	st := p.Pass(context.Background())
	if len(s.calls) != 3 || s.calls[0] != batch || s.calls[2] != 500 {
		t.Fatalf("statements removed %v, want two full batches and the 500 left", s.calls)
	}
	if rests != 2 {
		t.Errorf("rested %d times, want between each full batch (2)", rests)
	}
	var filed int64
	for _, sw := range st.Swept {
		if sw.What == "filing moves" {
			filed = sw.Rows
		}
	}
	if filed != 2500 || st.At.IsZero() {
		t.Errorf("status = %+v, want 2500 filing moves and a time", st)
	}
	if got := time.Since(s.cutoffs["filing"]); got < 29*24*time.Hour || got > 31*24*time.Hour {
		t.Errorf("cutoff %v ago, want the 30 days set", got)
	}
}

func TestARetentionThatCannotBeReadIsSkippedNotGuessed(t *testing.T) {
	s := &store{cutoffs: map[string]time.Time{}, broken: errors.New("scans: deadlock")}
	d := every(30 * 24 * time.Hour)
	delete(d, settings.KeyTidyHistory)
	p := &Poller{Q: s, Settings: d, Sleep: func(context.Context, time.Duration) error { return nil }}

	st := p.Pass(context.Background())
	if len(s.calls) != 0 {
		t.Fatalf("filing moves were trimmed with no retention read: %v", s.calls)
	}
	// One failing kind does not stop the others.
	if _, ok := s.cutoffs["hardcover"]; !ok {
		t.Error("a failed read stopped the rest of the pass")
	}
	if st.Error == "" {
		t.Error("the failure is not said")
	}
}

// A book nothing points at waits a fixed day, whatever the retentions say: a
// book being made is a row before anything is written beside it.
func TestAStrayBookWaitsADayWhateverTheRetentions(t *testing.T) {
	s := &store{cutoffs: map[string]time.Time{}}
	p := &Poller{Q: s, Settings: every(90 * 24 * time.Hour), Sleep: func(context.Context, time.Duration) error { return nil }}

	p.Pass(context.Background())
	got, ok := s.cutoffs["stray"]
	if !ok {
		t.Fatal("books nothing points at were never swept")
	}
	if age := time.Since(got); age < 23*time.Hour || age > 25*time.Hour {
		t.Errorf("stray cutoff %v ago, want a day", age)
	}
}
