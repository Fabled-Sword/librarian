// Package tidy trims the history this server keeps, once a day, to the
// retention the operator set.
//
// Several tables gain a row per scan, filing, send or provider call, and
// nothing else ever removes one. This pass is what removes them.
//
// GENTLE ON THE DATABASE: each statement deletes at most a batch, and the pass
// rests between batches, so a first run over a large backlog never holds a big
// table's locks for long or starves the server's own queries.
//
// WHAT A LATER DECISION READS IS NEVER TRIMMED, whatever its age: a person's
// word (a dismissal, a settled review) and each folder's newest scan.
// queries/tidy.sql says which rows, query by query.
package tidy

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/sched"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// interval is how often the pass runs. Daily, because the shortest retention
// is a day and nothing here is urgent.
const interval = 24 * time.Hour

// passTimeout bounds one pass. A first run over months of history
// is a few hundred batches; half an hour is far more than that needs.
const passTimeout = 30 * time.Minute

// batch is the most one statement deletes, and rest the pause between
// statements. A thousand rows is a few milliseconds of work; the pause lets
// whatever else wants the table go first.
const (
	batch = 1000
	rest  = 200 * time.Millisecond
)

// Store is the slice of the database the pass deletes from.
type Store interface {
	TidyScans(ctx context.Context, arg dbq.TidyScansParams) (int64, error)
	TidyWithdrawnAlerts(ctx context.Context, arg dbq.TidyWithdrawnAlertsParams) (int64, error)
	TidyAutoReconciliations(ctx context.Context, arg dbq.TidyAutoReconciliationsParams) (int64, error)
	TidyFilingMoves(ctx context.Context, arg dbq.TidyFilingMovesParams) (int64, error)
	TidySentHardcover(ctx context.Context, arg dbq.TidySentHardcoverParams) (int64, error)
	TidyProviderCalls(ctx context.Context, arg dbq.TidyProviderCallsParams) (int64, error)
	TidyStrayWorks(ctx context.Context, arg dbq.TidyStrayWorksParams) (int64, error)
	TidyUnusedAssets(ctx context.Context, arg dbq.TidyUnusedAssetsParams) ([]string, error)
}

// Pictures removes a stored picture's file once its row is gone.
// *assets.Store.
type Pictures interface {
	Remove(contentHash string) error
}

// strayAge is how old a book nothing points at must be before it goes: a book
// being made is a row before its copy, record or want is written beside it.
const strayAge = 24 * time.Hour

// Durations reads a retention setting. *settings.Store.
type Durations interface {
	Duration(ctx context.Context, key string) (time.Duration, error)
}

// Swept is what one kind of history lost in a pass.
type Swept struct {
	// What is the page's words for it.
	What string `json:"what"`
	Rows int64  `json:"rows"`
}

// Status is the last pass, for the Maintenance page. A zero At is none yet.
type Status struct {
	At    time.Time `json:"at"`
	Swept []Swept   `json:"swept"`
	// Error is the first thing that went wrong, when something did. The rest
	// of the pass still ran.
	Error string `json:"error,omitempty"`
}

// Poller runs the pass once a day.
type Poller struct {
	Q        Store
	Settings Durations
	// Pictures is where pictures nothing uses are removed from. Nil leaves
	// them, rows and files both: removing the row and not the file would
	// leave bytes nothing can name.
	Pictures Pictures
	Logger   *slog.Logger
	// Sleep is the rest between batches, replaceable in tests.
	Sleep func(context.Context, time.Duration) error

	loop sched.Loop

	mu   sync.Mutex
	last Status
}

func (p *Poller) log() *slog.Logger {
	if p == nil || p.Logger == nil {
		return slog.Default()
	}
	return p.Logger
}

// Status reports the last pass. Nil-safe, for a page asked before anything ran.
func (p *Poller) Status() Status {
	if p == nil {
		return Status{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

// StartBackground begins the daily pass, and returns at once.
func (p *Poller) StartBackground(ctx context.Context) {
	// FIELD BY FIELD: sched.Loop holds a sync.Once.
	p.loop.Name = "tidy"
	p.loop.Interval = interval
	p.loop.Timeout = passTimeout
	p.loop.Logger = p.log()
	p.loop.Pass = func(ctx context.Context) { p.Pass(ctx) }
	p.loop.StartBackground(ctx)
}

// target is one kind of history: the setting that says how long it is kept,
// and the statement that deletes a batch of what is older. A target with no
// setting keeps its rows for the fixed keep instead.
type target struct {
	what string
	key  string
	keep time.Duration
	run  func(ctx context.Context, cutoff time.Time) (int64, error)
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func (p *Poller) targets() []target {
	q := p.Q
	out := []target{
		{what: "finished scans", key: settings.KeyTidyScans, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidyScans(ctx, dbq.TidyScansParams{Cutoff: ts(c), Batch: batch})
		}},
		{what: "withdrawn metadata alerts", key: settings.KeyTidySettled, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidyWithdrawnAlerts(ctx, dbq.TidyWithdrawnAlertsParams{Cutoff: ts(c), Batch: batch})
		}},
		{what: "grouping questions the server settled", key: settings.KeyTidySettled, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidyAutoReconciliations(ctx, dbq.TidyAutoReconciliationsParams{Cutoff: ts(c), Batch: batch})
		}},
		{what: "filing moves", key: settings.KeyTidyHistory, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidyFilingMoves(ctx, dbq.TidyFilingMovesParams{Cutoff: ts(c), Batch: batch})
		}},
		{what: "updates sent to Hardcover", key: settings.KeyTidyHardcover, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidySentHardcover(ctx, dbq.TidySentHardcoverParams{Cutoff: ts(c), Batch: batch})
		}},
		{what: "daily provider call counts", key: settings.KeyTidyCalls, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidyProviderCalls(ctx, dbq.TidyProviderCallsParams{
				Cutoff: pgtype.Date{Time: c, Valid: true}, Batch: batch})
		}},
		{what: "books nothing points at", keep: strayAge, run: func(ctx context.Context, c time.Time) (int64, error) {
			return q.TidyStrayWorks(ctx, dbq.TidyStrayWorksParams{Cutoff: ts(c), Batch: batch})
		}},
	}
	if p.Pictures != nil {
		// After the books: a book removed above leaves its pictures unused, and
		// they go in the same pass.
		out = append(out, target{what: "pictures nothing uses", keep: strayAge, run: p.unusedPictures})
	}
	return out
}

// unusedPictures removes a batch of pictures nothing shows or offers, row first
// and then file. The row is the record: a file whose removal fails is only
// bytes nothing names, and a picture stored again later adopts it.
func (p *Poller) unusedPictures(ctx context.Context, c time.Time) (int64, error) {
	hashes, err := p.Q.TidyUnusedAssets(ctx, dbq.TidyUnusedAssetsParams{Cutoff: ts(c), Batch: batch})
	for _, h := range hashes {
		if rmErr := p.Pictures.Remove(h); rmErr != nil {
			p.log().Warn("tidy: could not remove a picture's file", "hash", h, "error", rmErr)
		}
	}
	return int64(len(hashes)), err
}

// Pass trims every kind of history once. One that fails is reported and the
// rest still run: a table that cannot be read today is no reason to leave the
// others growing.
func (p *Poller) Pass(ctx context.Context) Status {
	st := Status{}
	now := time.Now()
	for _, t := range p.targets() {
		// A FAILED READ SKIPS THE TARGET rather than falling back to anything:
		// the one wrong direction for a retention is shorter than asked.
		keep := t.keep
		if t.key != "" {
			var err error
			if keep, err = p.Settings.Duration(ctx, t.key); err != nil {
				p.fail(&st, t.what, err)
				continue
			}
		}
		n, err := p.sweep(ctx, now.Add(-keep), t.run)
		st.Swept = append(st.Swept, Swept{What: t.what, Rows: n})
		if err != nil {
			p.fail(&st, t.what, err)
		}
		if ctx.Err() != nil {
			break
		}
	}
	st.At = time.Now()

	p.mu.Lock()
	p.last = st
	p.mu.Unlock()

	var total int64
	for _, s := range st.Swept {
		total += s.Rows
	}
	if total > 0 || st.Error != "" {
		p.log().Info("tidy: pass complete", "removed", total, "error", st.Error)
	}
	return st
}

// sweep repeats one statement until it deletes less than a batch.
func (p *Poller) sweep(ctx context.Context, cutoff time.Time,
	run func(context.Context, time.Time) (int64, error)) (int64, error) {
	var total int64
	for {
		n, err := run(ctx, cutoff)
		total += n
		if err != nil || n < batch {
			return total, err
		}
		if err := p.sleep(ctx, rest); err != nil {
			return total, err
		}
	}
}

func (p *Poller) fail(st *Status, what string, err error) {
	p.log().Warn("tidy: could not trim", "what", what, "error", err)
	if st.Error == "" {
		st.Error = "Could not trim " + what + ": " + err.Error()
	}
}

func (p *Poller) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	return sched.Sleep(ctx, d)
}
