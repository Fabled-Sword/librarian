// Package scan turns "the operator pressed Scan" into a walk that is recorded,
// watchable and stoppable.
//
// It writes no catalogue rows itself. internal/ingest already owns that, and
// its Runner's own doc comment says it is meant to be called from an admin-UI
// scan request — this is that caller. No second walker lives here.
package scan

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/editions"
	"github.com/Fabled-Sword/librarian/internal/forget"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/scanner"
	"github.com/Fabled-Sword/librarian/internal/sched"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// Scan modes, mirroring the schema's CHECK.
const (
	// ModeIncremental reuses recorded hashes for unchanged files and leaves
	// settled groupings alone. The default, and what the schedule runs.
	ModeIncremental = "incremental"
	// ModeFull re-reads every file and re-derives every grouping. The mode that
	// repairs a library after the engine learns something.
	ModeFull = "full"
)

// States, mirroring the table's CHECK. Adding one needs a migration.
const (
	StateRunning   = "running"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

// What a caller can be told apart, so the API answers 404/409 rather than 500.
var (
	// ErrNotScannable covers "no such folder", "not a library root" and
	// "paused" as one answer on purpose: they are the same fact to the caller
	// — this is not a folder that gets walked — and the query deciding it is
	// the same predicate the scanner itself uses.
	ErrNotScannable = errors.New("scan: not a scannable folder")
	// ErrAlreadyRunning is the partial unique index doing its job.
	ErrAlreadyRunning = errors.New("scan: a scan of this folder is already running")
	// ErrNotRunning is returned by Cancel for a scan that already finished.
	ErrNotRunning = errors.New("scan: not running")
	// ErrNotStarted guards Begin against being called before StartBackground.
	ErrNotStarted = errors.New("scan: the scan service has not been started")
	// ErrAtCapacity is the concurrency cap, not a defect: another scan holds
	// the slot and this one was not started.
	ErrAtCapacity = errors.New("scan: too many scans are already running")
)

// progressInterval throttles the count updates written while a scan runs.
//
// Runner calls back after EVERY directory, and a library is thousands of them:
// writing each one would put a statement per directory on top of the
// transaction the ingest already takes, to move a number nobody reads that
// fast. Two seconds is under the UI's poll interval, so it still climbs
// smoothly on screen.
const progressInterval = 2 * time.Second

// finishTimeout bounds the write that records how a scan ended: a wait that
// can fail to answer carries a deadline, and
// it is short because at this point the work is done and only the row is left.
const finishTimeout = 15 * time.Second

// settlePassTimeout bounds the pass after a scan that makes a book holding
// its recording twice play once.
const settlePassTimeout = 10 * time.Minute

// forgetPassTimeout bounds letting go of the copies whose files are gone after
// a scan. The same deadline as the Integrity press: it stats every
// file of every copy the scan missed, over NFS.
const forgetPassTimeout = 30 * time.Minute

// How long a running scan may say nothing before it is presumed dead, and how
// often that is checked.
//
// The heartbeat is written by every progress update, and progress now fires per
// FILE during the walk — so a live scan beats constantly and only a wedged one
// goes quiet. Fifteen minutes is still generous against a single enormous file
// on a slow NFS mount, because the cost of being wrong is killing somebody's
// six-hour scan and the cost of being slow is waiting fifteen minutes.
//
// Not a Settings row: it is a safety net rather than a tuning knob, and an
// operator has no way to reason about the right value. If it ever bites, that
// is the moment it earns one.
const (
	stallTimeout   = 15 * time.Minute
	reaperInterval = time.Minute
)

// scheduleInterval is how often the scheduler ASKS what is due, which is not
// how often a scan runs — that is scan.interval, a Settings row.
//
// A minute keeps the question cheap and makes the setting feel immediate: an
// operator who shortens the interval sees it take effect within a minute rather
// than after the old one elapses.
const scheduleInterval = time.Minute

// Service runs scans and records them.
type Service struct {
	pool     *pgxpool.Pool
	q        *dbq.Queries
	settings *settings.Store
	covers   ingest.CoverStore
	logger   *slog.Logger

	// wg tracks running scans so shutdown can wait for them to record how they
	// ended. Without it the process closes the pool while a scan is still
	// trying to write its outcome, and the row is left claiming to be running.
	wg sync.WaitGroup

	// schedule and reaper are the two background loops, and internal/sched is
	// the ticker, the wake, the panic recovery and the deadline for both —
	// stated once there rather than re-typed here and in the import poll.
	schedule sched.Loop
	reaper   sched.Loop

	mu sync.Mutex
	// base is the PROCESS's context, held rather than passed because a scan
	// outlives by hours the request that asked for it. Nil until
	// StartBackground, which is what ErrNotStarted reports.
	base context.Context
	// running maps scan id -> its cancel func, for scans THIS process started.
	// The database, not this map, is the authority on what is running — which
	// is why Cancel writes there first.
	running map[string]context.CancelFunc

	// afterSucceeded is told when a scan finishes well. Set once, before
	// StartBackground; see OnSucceeded.
	afterSucceeded func()
}

// OnSucceeded registers what to tell when a scan finishes well — the provider
// lookup, which fills what the scan could not. Called before StartBackground.
//
// A NOTIFICATION, never a wait: fn must return at once (enrich.Service.Kick
// does), because the scan's goroutine is still releasing its folder when this
// runs, and nothing a provider does may hold that up.
func (s *Service) OnSucceeded(fn func()) {
	s.afterSucceeded = fn
}

// New builds the scan service. covers may be nil, in which case scans catalogue
// books without collecting their cover art — the same optionality ingest has,
// for the same reason: a missing picture must never stop a library being read.
func New(pool *pgxpool.Pool, store *settings.Store, covers ingest.CoverStore, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		pool:     pool,
		q:        dbq.New(pool),
		settings: store,
		covers:   covers,
		logger:   logger,
		running:  map[string]context.CancelFunc{},
	}
}

// runningCount is how many scans are in flight, ASKED OF THE DATABASE rather
// than counted in this process.
//
// Every running scan is the latest scan for its root — scans_one_running_per_root
// guarantees no root has two — so the latest-per-root list contains all of them
// and no others. That is why this needs no new query and no counter to keep in
// step.
//
// It also means the cap holds across a restart and across a second replica,
// which an in-process semaphore could not do.
func runningCount(latest []dbq.Scan) int {
	n := 0
	for _, sc := range latest {
		if sc.State == StateRunning {
			n++
		}
	}
	return n
}

// Wake asks the scheduler to look again NOW rather than at its next tick.
//
// Never blocks and never queues more than one notification, because the
// notification carries no information: the scheduler re-reads its predicates
// from the database either way, so a thousand wakes and one wake mean the same
// thing.
//
// Called when a scan finishes — that is the moment the concurrency cap frees a
// slot, and the moment a request refused for want of one can be honoured — and
// when a scan is queued, so the common case where nothing else is running does
// not wait out the minute.
func (s *Service) Wake() {
	s.schedule.Wake()
}

// Queue records that a folder is wanted and lets the scheduler start it.
//
// The answer to "another scan is already running": the request is kept as the
// watermark the scheduler already drains (RequestRescan) rather
// than refused, so pressing Scan while a slot is busy means "as soon as you
// can" instead of an error a person has to notice and repeat.
//
// The Wake is the promptness half: the slot frees when the running scan ends,
// and that scan's own completion wakes the scheduler.
func (s *Service) Queue(ctx context.Context, rootID pgtype.UUID, mode string) error {
	if mode != ModeFull {
		mode = ModeIncremental
	}
	if err := s.q.RequestRescan(ctx, dbq.RequestRescanParams{RootFolderID: rootID, Mode: mode}); err != nil {
		return err
	}
	s.Wake()
	return nil
}

// StartBackground adopts ctx as the lifetime of every scan, and clears the
// wreckage of the previous run.
//
// A row left 'running' by a killed process is indistinguishable from a live
// scan, and through scans_one_running_per_root it blocks that folder forever.
// Same shape as email.Outbox.FailStalePending and for the same reason: the
// honest state of interrupted work is failed, not still-going.
func (s *Service) StartBackground(ctx context.Context) {
	s.mu.Lock()
	s.base = ctx
	s.mu.Unlock()

	n, err := s.q.FailStaleRunningScans(ctx)
	if err != nil {
		s.logger.Error("scan: could not clear interrupted scans", "err", err)
		return
	}
	if n > 0 {
		// WARN, not Info: somebody's scan did not finish and that folder wants
		// scanning again.
		s.logger.Warn("scan: marked interrupted scans failed", "count", n)
	}

	// FIELD BY FIELD, never `s.schedule = sched.Loop{...}`: a Loop holds a
	// sync.Once, and assigning over it copies a lock.
	s.schedule.Name = "scan"
	s.schedule.Interval = scheduleInterval
	s.schedule.Timeout = passTimeout
	s.schedule.Logger = s.logger
	s.schedule.Pass = s.drain

	// UNPROMPTED FIRST PASS SUPPRESSED, which is the one way the reaper
	// differs. The startup sweep directly above has just failed every scan a
	// dead process left behind; a reaper pass now would look at rows written
	// seconds ago and find nothing, so its first useful look is a tick away.
	s.reaper.Name = "scan reaper"
	s.reaper.Interval = reaperInterval
	s.reaper.Timeout = passTimeout
	s.reaper.Logger = s.logger
	s.reaper.Pass = s.reapOnce
	s.reaper.SkipFirst = true

	s.reaper.StartBackground(ctx)
	s.schedule.StartBackground(ctx)
}

// passTimeout bounds one scheduler or reaper pass.
//
// NOT the time a scan may take. Both passes only ASK the database a question
// and, for the scheduler, hand the answer to goroutines that outlive them by
// hours; what is bounded here is a query that wedges, which — because passes do
// not overlap — would otherwise stop scheduling for the life of the process.
const passTimeout = 2 * time.Minute

// drain starts a scan for every root that wants one, by either predicate.
//
// TWO QUESTIONS, asked separately. "Somebody asked for this" is honoured
// whatever the interval says — that is the whole point of the watermark, and
// folding it into the interval query would mean an operator who turned the
// timer off silently lost every explicit request. "Overdue by the interval" is
// a schedule, and zero is a real answer to it: a library that only changes when
// its owner changes it should not have a timer touching the disks.
func (s *Service) drain(ctx context.Context) {
	// The mode travels with the request: a queued Full rescan runs as
	// one. Before that column a full rescan refused for want of a slot came
	// back as an incremental walk, which re-derives nothing and reports clean
	// counts — the repair a person asked for silently not done.
	type want struct {
		id   pgtype.UUID
		mode string
	}
	wanted := map[string]want{}

	requested, err := s.q.RootsWantingRescan(ctx)
	if err != nil {
		s.logger.Debug("scan: could not ask which roots were asked for", "err", err)
	}
	for _, root := range requested {
		wanted[db.UUIDString(root.ID)] = want{root.ID, requestedMode(root.RescanMode)}
	}

	interval, err := s.settings.Duration(ctx, settings.KeyScanInterval)
	if err != nil {
		s.logger.Debug("scan: could not read the scan interval", "err", err)
	} else if interval > 0 {
		cutoff := pgtype.Timestamptz{Time: time.Now().Add(-interval), Valid: true}
		due, err := s.q.RootsDueForScan(ctx, cutoff)
		if err != nil {
			s.logger.Debug("scan: could not ask which roots are due", "err", err)
		}
		for _, root := range due {
			// A root already wanted keeps the mode it was ASKED for: the timer
			// coming due must not turn a person's full rescan into a quick look.
			if _, asked := wanted[db.UUIDString(root.ID)]; !asked {
				wanted[db.UUIDString(root.ID)] = want{root.ID, ModeIncremental}
			}
		}
	}

	for _, w := range wanted {
		// A scan the TIMER wants is incremental; a scan a PERSON asked for runs
		// in the mode they asked for, which is what rescan_mode carries.
		//
		// byUser is the zero UUID even for a requested scan: the watermark does
		// not record who wrote it, and inventing an operator here would put
		// somebody's name on a walk the scheduler started.
		if _, err := s.Begin(ctx, w.id, pgtype.UUID{}, w.mode); err != nil {
			// At capacity, or already running. Both are ordinary here and the
			// root stays wanted, so this is not worth a warning every minute.
			s.logger.Debug("scan: wanted root not started",
				"root", db.UUIDString(w.id), "err", err)
		}
	}

	// The folders an import asked for, for a root no whole walk is
	// wanted of: a whole walk covers them, and clears them when it succeeds.
	targets, err := s.q.ListScanTargets(ctx)
	if err != nil {
		s.logger.Debug("scan: could not ask which folders were asked for", "err", err)
	}
	for _, t := range targets {
		if _, whole := wanted[db.UUIDString(t.RootFolderID)]; whole {
			continue
		}
		if _, err := s.begin(ctx, t.RootFolderID, pgtype.UUID{}, ModeIncremental, t.Paths); err != nil {
			s.logger.Debug("scan: wanted folders not started",
				"root", db.UUIDString(t.RootFolderID), "folders", len(t.Paths), "err", err)
		}
	}
}

// requestedMode reads the mode a queued rescan asked for.
//
// ONLY 'full' means full. NULL is every watermark written before the column
// existed, and anything else is a value nobody wrote deliberately — both read
// as the cheap walk, because guessing wrong towards `full` re-reads every byte
// of a library nobody asked to have re-read.
func requestedMode(asked *string) string {
	if asked != nil && *asked == ModeFull {
		return ModeFull
	}
	return ModeIncremental
}

// reapOnce fails scans that have stopped reporting.
//
// The startup sweep in StartBackground covers a process that DIED — a container
// restart, which is the common case and the one it does well. This covers the
// case it structurally cannot: a scan that stops while the service stays up,
// because a database blip ate the write that should have ended it or a read
// wedged. With nothing to restart, nothing sweeps, and the row keeps claiming to
// run — which through scans_one_running_per_root and the concurrency cap stops
// scanning altogether until somebody thinks to bounce the app.
func (s *Service) reapOnce(ctx context.Context) {
	cutoff := pgtype.Timestamptz{Time: time.Now().Add(-stallTimeout), Valid: true}
	failed, err := s.q.FailStalledScans(ctx, cutoff)
	if err != nil {
		// Not fatal and not loud: the database being briefly unavailable is the
		// very condition this exists to clean up after, and arming in a finally means the
		// next tick comes whatever this pass did.
		s.logger.Debug("scan: reaper pass failed", "err", err)
		return
	}
	if len(failed) == 0 {
		return
	}
	// A walk that went quiet may still be alive here, wedged on a read. Its row
	// now says failed, which frees the folder for a fresh Scan, so the walk is
	// stopped too: two walks of one folder at once would each act on what the
	// other is halfway through. A walk this process never started has nothing
	// to stop.
	s.mu.Lock()
	for _, id := range failed {
		if cancel := s.running[db.UUIDString(id)]; cancel != nil {
			cancel()
		}
	}
	s.mu.Unlock()
	s.logger.Warn("scan: failed scans that stopped reporting",
		"count", len(failed), "silent_for", stallTimeout)
}

// Wait blocks until every running scan has recorded how it ended, or until ctx
// expires — whichever comes first.
//
// Called during shutdown, and the reason is a race rather than tidiness: SIGTERM
// cancels the scan, the scan then writes `failed` on a fresh context, and main
// closes the pool as soon as the HTTP drain finishes. Without this the pool
// usually wins, the write fails, and the row is left saying `running` — which
// through scans_one_running_per_root blocks that folder until the NEXT start
// sweeps it. Recoverable, but it makes an ordinary restart look like damage.
//
// Bounded: a scan that will not let go must not stop the process
// exiting. Giving up is safe because the startup sweep is still there — this
// only decides whether the row is honest now or honest in a few seconds.
func (s *Service) Wait(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		s.logger.Warn("scan: gave up waiting for a scan to record its outcome; the next start will mark it failed")
	}
}

// Begin claims a folder and starts walking it in the background.
//
// The claim is the INSERT, not a mutex: scans_one_running_per_root rejects a
// second running scan of the same root. A mutex would be lost on restart and
// would not exist across a second replica, and this has to hold in both cases.
func (s *Service) Begin(ctx context.Context, rootFolderID, byUser pgtype.UUID, mode string) (dbq.Scan, error) {
	return s.begin(ctx, rootFolderID, byUser, mode, nil)
}

// begin is Begin for the whole root (paths nil) or for some folders of it.
func (s *Service) begin(ctx context.Context, rootFolderID, byUser pgtype.UUID, mode string, paths []string) (dbq.Scan, error) {
	if mode != ModeFull {
		mode = ModeIncremental
	}
	s.mu.Lock()
	base := s.base
	s.mu.Unlock()
	if base == nil {
		return dbq.Scan{}, ErrNotStarted
	}

	root, err := s.q.GetScannableRoot(ctx, rootFolderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return dbq.Scan{}, ErrNotScannable
	}
	if err != nil {
		return dbq.Scan{}, err
	}

	// AFTER the scannable check and before the claim, so "that folder is not
	// scanned" beats "we are busy" — the first is a mistake to correct, the
	// second is a state to wait out, and answering the wrong one sends the
	// operator looking in the wrong place.
	limit, err := s.settings.Int(ctx, settings.KeyScanConcurrency)
	if err != nil {
		return dbq.Scan{}, err
	}
	latest, err := s.q.ListLatestScanPerRoot(ctx)
	if err != nil {
		return dbq.Scan{}, err
	}
	if n := runningCount(latest); n >= limit {
		// Advisory, and deliberately not a lock: two requests arriving together
		// can both read the same count and both start, overshooting the cap by
		// one. The hard guarantee is scans_one_running_per_root, which stops the
		// thing that actually corrupts — the same folder walked twice. A brief
		// overshoot costs some disk contention and nothing else, and a lock
		// wide enough to prevent it would serialise every scan request behind
		// one row.
		s.logger.Info("scan: refused, at capacity", "running", n, "limit", limit)
		return dbq.Scan{}, ErrAtCapacity
	}

	row, err := s.q.StartScan(ctx, dbq.StartScanParams{
		RootFolderID:      root.ID,
		LibraryID:         root.LibraryID,
		RequestedByUserID: byUser,
		Mode:              mode,
		Paths:             paths,
	})
	if db.IsUniqueViolation(err) {
		return dbq.Scan{}, ErrAlreadyRunning
	}
	if err != nil {
		return dbq.Scan{}, err
	}

	// base, not ctx: the request is over in milliseconds and the walk is not.
	runCtx, cancel := context.WithCancel(base)
	s.mu.Lock()
	s.running[db.UUIDString(row.ID)] = cancel
	s.mu.Unlock()

	// Add BEFORE the goroutine starts. Adding inside it races Wait, which
	// could see a zero counter and return while this scan has not begun.
	s.wg.Add(1)
	go s.run(runCtx, cancel, row, root)

	s.logger.Info("scan: started",
		"scan", db.UUIDString(row.ID), "mode", mode, "path", root.Path,
		"folders", len(paths), "library", root.LibraryName, "format", root.LibraryFormat)
	return row, nil
}

// run walks one root and writes the outcome. It never returns an error, because
// there is nobody left to return one to: everything lands on the row.
func (s *Service) run(ctx context.Context, cancel context.CancelFunc, row dbq.Scan, root dbq.GetScannableRootRow) {
	// Releasing the claim must not be contingent on the scan
	// having gone well. A panic in the pipeline would otherwise leave the
	// cancel func registered and the row running forever.
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.running, db.UUIDString(row.ID))
		s.mu.Unlock()
		// A slot just came free, which is the only moment a request refused
		// for want of one can be honoured. In the defer so it happens however
		// the scan ended — a failed scan frees the slot exactly as a succeeded
		// one does.
		s.Wake()
		// Last, so Wait does not return until the outcome above is written.
		s.wg.Done()
	}()

	var (
		mu       sync.Mutex
		lastSent time.Time
	)
	// Every file already known under this root, read ONCE. An incremental scan
	// consults this instead of hashing; a full one is given nothing, which is
	// how the mode is expressed to the runner.
	//
	// A failure here is not a failed scan: the worst case is that everything
	// gets hashed, as in a full scan.
	var known map[string]ingest.KnownFile
	if row.Mode != ModeFull {
		rows, err := s.q.ListMediaFilesForRoot(ctx, root.ID)
		if err != nil {
			s.logger.Warn("scan: could not load known files; hashing everything",
				"scan", db.UUIDString(row.ID), "err", err)
		} else {
			known = make(map[string]ingest.KnownFile, len(rows))
			for _, f := range rows {
				k := ingest.KnownFile{
					SizeBytes:   f.SizeBytes,
					ContentHash: f.ContentHash,
				}
				if f.Mtime.Valid {
					k.Mtime = f.Mtime.Time
				}
				if f.StreamHash != nil {
					k.StreamHash = *f.StreamHash
				}
				known[f.CurrentPath] = k
			}
			s.logger.Info("scan: reusing known files where nothing changed",
				"scan", db.UUIDString(row.ID), "known", len(known))
		}
	}

	runner := ingest.Runner{
		Pool:   s.pool,
		Mode:   row.Mode,
		Known:  known,
		Covers: s.covers,
		Logger: s.logger,
		// The scan row's own start, so "unseen by this scan" is measured on
		// the clock that wrote last_seen.
		SeenSince: row.StartedAt,
		Target: ingest.Target{
			LibraryID:    root.LibraryID,
			RootFolderID: root.ID,
			Format:       root.LibraryFormat,
		},
		// The folders a targeted walk takes; nil walks the whole root.
		ScanOptions: scanner.Options{
			Format: root.LibraryFormat, Only: row.Paths,
			ArrivalSettle: scanner.DefaultArrivalSettle,
		},
		OnProgress: func(rep ingest.Report) {
			mu.Lock()
			if time.Since(lastSent) < progressInterval {
				mu.Unlock()
				return
			}
			lastSent = time.Now()
			mu.Unlock()

			// A failed progress write is not a failed scan. Logged, and the
			// walk continues — the counts are an observation of the work
			// rather than the work.
			if err := s.q.UpdateScanProgress(ctx, scanCounts(row.ID, rep)); err != nil {
				s.logger.Warn("scan: progress not recorded",
					"scan", db.UUIDString(row.ID), "err", err)
			}
		},
	}

	rep, err := runner.Scan(ctx, root.Path)

	// Files we knew about and did not find. Counted, never deleted: the query's
	// own comment says so, and an NFS mount that did not come back must not be
	// able to erase a catalogue. Only asked after a walk that finished, because
	// a cancelled scan has "not seen" everything it never reached.
	// A walk of some folders says nothing about the rest of the root,
	// so it counts nothing vanished and leaves letting go of gone copies to
	// the whole walks, whose "latest scan" it is not.
	targeted := len(row.Paths) > 0
	vanished := 0
	if err == nil && !targeted {
		stale, serr := s.q.ListStaleMediaFiles(ctx, dbq.ListStaleMediaFilesParams{
			RootFolderID:  root.ID,
			ScanStartedAt: row.StartedAt,
		})
		if serr != nil {
			s.logger.Warn("scan: could not check for vanished files",
				"scan", db.UUIDString(row.ID), "err", serr)
		} else {
			vanished = len(stale)
			if vanished > 0 {
				s.logger.Warn("scan: files are recorded but not on disk",
					"scan", db.UUIDString(row.ID), "count", vanished, "path", root.Path)
			}
		}
	}

	state, failure := StateSucceeded, ""
	if err != nil {
		state, failure = StateFailed, err.Error()
	}

	// A FRESH context. ctx is cancelled in exactly the cases whose outcome most
	// needs writing, and reusing it here would lose the row's ending — the same
	// mistake as passing a cancelled context to http.Server.Shutdown.
	writeCtx, stop := context.WithTimeout(context.Background(), finishTimeout)
	defer stop()

	// The final counts go through the progress statement, then FinishScan
	// writes the ending. Both match only a row still 'running'. No row from
	// FinishScan means Cancel got there first and already wrote the outcome;
	// the database is the authority on that, which is why no in-process flag
	// tracks it.
	if err := s.q.UpdateScanProgress(writeCtx, scanCounts(row.ID, rep)); err != nil {
		s.logger.Warn("scan: final counts not recorded",
			"scan", db.UUIDString(row.ID), "err", err)
	}
	if _, err := s.q.FinishScan(writeCtx, dbq.FinishScanParams{
		ScanID:   row.ID,
		State:    state,
		Vanished: int32(vanished),
		Errors:   encodeErrors(rep.Errors),
		Error:    failure,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.logger.Info("scan: stopped before it finished", "scan", db.UUIDString(row.ID))
			return
		}
		s.logger.Error("scan: could not record the outcome",
			"scan", db.UUIDString(row.ID), "err", err)
		return
	}

	// A BOOK HOLDING ITS OWN RECORDING TWICE plays one copy: the later is
	// marked 'duplicate' in the catalogue, and both stay on disk. Only after a
	// walk that finished and saw files — a share that did not mount sees none.
	settled := editions.Pass{}
	if state == StateSucceeded && rep.FilesSeen > 0 {
		passCtx, stopPass := context.WithTimeout(context.Background(), settlePassTimeout)
		got, err := editions.SettleCopiesWithin(passCtx, s.pool, s.logger, root.LibraryID)
		stopPass()
		if err != nil {
			s.logger.Warn("scan: could not look for books holding their recording twice",
				"scan", db.UUIDString(row.ID), "err", err)
		}
		settled = got
	}

	// A BOOK WHOSE FILES MOVED INTO ANOTHER LIBRARY follows them there, in
	// the catalogue: the program that files books may move a book between
	// libraries, and the walk records where each file is but not which library
	// its edition belongs to. Under the same guard as the pass above.
	followed := 0
	if state == StateSucceeded && rep.FilesSeen > 0 {
		passCtx, stopPass := context.WithTimeout(context.Background(), settlePassTimeout)
		got, err := editions.FollowIntoTheirLibrary(passCtx, s.pool, s.logger)
		stopPass()
		if err != nil {
			s.logger.Warn("scan: could not move books into the library their files are in",
				"scan", db.UUIDString(row.ID), "err", err)
		}
		followed = got
	}

	// A COPY WHOSE FILES ARE GONE IS LET GO OF. The scan counted what
	// it did not come across; this checks each such copy on disk and lets go
	// of the ones really gone — the copy, never the book: the work and its
	// readers' places are kept for when a copy comes back. Under the same
	// guard as the pass above, and forget refuses on its own while any library
	// folder looks unmounted.
	forgot := forget.Result{}
	if state == StateSucceeded && rep.FilesSeen > 0 && !targeted {
		passCtx, stopPass := context.WithTimeout(context.Background(), forgetPassTimeout)
		got, err := forget.Run(passCtx, s.pool, s.logger)
		stopPass()
		if err != nil {
			s.logger.Warn("scan: could not let go of copies whose files are gone",
				"scan", db.UUIDString(row.ID), "err", err)
		}
		forgot = got
	}

	// The folders this walk covered are done: every one asked for before it
	// started, for a whole walk, or the ones it took.
	if state == StateSucceeded {
		if err := s.q.ClearScanTargets(writeCtx, dbq.ClearScanTargetsParams{
			RootFolderID:  root.ID,
			ScanStartedAt: row.StartedAt,
			Paths:         row.Paths,
		}); err != nil {
			s.logger.Warn("scan: could not mark the folders asked for as walked; they will be walked again",
				"scan", db.UUIDString(row.ID), "err", err)
		}
	}

	if state == StateSucceeded && s.afterSucceeded != nil {
		s.afterSucceeded()
	}

	s.logger.Info("scan: finished",
		"scan", db.UUIDString(row.ID), "state", state, "path", root.Path,
		"files", rep.FilesSeen, "directories", rep.Directories, "confirmed", rep.Confirmed,
		"needs_review", rep.NeedsReview, "skipped", rep.Skipped,
		"proposals", rep.Proposals, "withdrawn", rep.Withdrawn,
		"forgotten_paths", rep.ForgottenPaths, "held_twice_settled", settled.Settled,
		"held_twice_left", settled.Left, "followed_into_library", followed,
		"gone_copies_forgotten", forgot.Forgotten, "gone_reading_set_aside", forgot.SetAside,
		"gone_files_forgotten", forgot.FilesForgotten, "gone_refused", forgot.Refused,
		"vanished", vanished, "errors", len(rep.Errors), "folders", len(row.Paths),
		"took", rep.Duration().String())
}

// Cancel stops a running scan.
//
// The database is written FIRST and the goroutine stopped second. The other
// order races: the walk would notice the cancellation and try to finish the row
// itself, and whichever write lost would leave the scan reporting the wrong
// ending. This way FinishScan simply matches nothing, which run expects.
func (s *Service) Cancel(ctx context.Context, scanID pgtype.UUID) (dbq.Scan, error) {
	row, err := s.q.CancelScan(ctx, scanID)
	if errors.Is(err, pgx.ErrNoRows) {
		return dbq.Scan{}, ErrNotRunning
	}
	if err != nil {
		return dbq.Scan{}, err
	}

	s.mu.Lock()
	cancel := s.running[db.UUIDString(scanID)]
	s.mu.Unlock()
	// Absent when another replica started it, or when this process has
	// restarted since. The row is cancelled either way, and the startup sweep
	// covers the orphaned walk.
	if cancel != nil {
		cancel()
	}

	s.logger.Info("scan: cancelled", "scan", db.UUIDString(scanID))
	return row, nil
}

// dirError is one failed directory as it is stored. Named fields rather than a
// flat string, so the UI can show the path and the reason separately.
type dirError struct {
	Dir   string `json:"dir"`
	Error string `json:"error"`
}

// encodeErrors renders the per-directory failures for the jsonb column.
//
// scanCounts is a scan's counts as its row stores them, for the progress
// writes while it walks and the last one before it finishes.
func scanCounts(id pgtype.UUID, rep ingest.Report) dbq.UpdateScanProgressParams {
	return dbq.UpdateScanProgressParams{
		ScanID:      id,
		FilesSeen:   int32(rep.FilesSeen),
		Directories: int32(rep.Directories),
		Confirmed:   int32(rep.Confirmed),
		NeedsReview: int32(rep.NeedsReview),
		Skipped:     int32(rep.Skipped),
		Proposals:   int32(rep.Proposals),
		Rederived:   int32(rep.Rederived),
		HeldByHuman: int32(rep.HeldByHuman),
	}
}

// Never returns nil: the column is NOT NULL, and an empty list must be `[]`
// rather than `null` — which a decoder on the way back out would hand the UI as
// a missing array rather than an empty one.
func encodeErrors(errs []ingest.DirectoryError) []byte {
	out := make([]dirError, 0, len(errs))
	for _, e := range errs {
		out = append(out, dirError{Dir: e.Dir, Error: e.Err.Error()})
	}
	b, err := json.Marshal(out)
	if err != nil {
		// Unreachable for a slice of two strings, and a scan must still be
		// able to record its ending if it somehow happens.
		return []byte("[]")
	}
	return b
}
