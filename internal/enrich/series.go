// Package enrich fills what the files could not say from providers outside the
// library, on a schedule we own.
//
// It never runs inside a scan and nothing waits on it. A scan that finishes
// KICKS it and moves on; an instance with no network gets a run that reports
// its providers unreachable and stops, and the catalogue is exactly as the scan
// left it.
//
// TICKER AND KICK, not kick alone. A catalogue that only improves when somebody remembers to
// ask is not a system that runs itself. The scan kick stays as the promptness
// half — a book catalogued a moment ago should not wait out the interval.
package enrich

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/sched"
)

// SeriesSource is what the pass asks. *providers.Client satisfies it; a test
// substitutes a table of answers.
type SeriesSource interface {
	SeriesFor(context.Context, providers.Book) (providers.Series, bool, error)
}

// Report is what one run did.
type Report struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// Considered is how many works a provider could still improve when the run
	// began: every work but those a person set and those the most trusted
	// provider already answered.
	Considered int `json:"considered"`
	// Filled had no series and were placed in one from a provider's answer.
	Filled int `json:"filled"`
	// Replaced had a series from a less trusted source — the folder, the
	// sidecar, a lesser provider — and now carry the provider's.
	Replaced int `json:"replaced"`
	// Confirmed already sat in exactly the series the provider named; only
	// where the answer came from was recorded.
	Confirmed int `json:"confirmed"`
	// Unanswered were asked and no provider knew — most are standalones.
	Unanswered int `json:"unanswered"`
	// Unreachable could not be asked at all. Never counted as unanswered:
	// "nobody knows" is a fact about the book, "nobody could be reached" is not.
	Unreachable int `json:"unreachable"`
	// Stopped says the run gave up early because no provider could be reached.
	Stopped bool   `json:"stopped"`
	Error   string `json:"error,omitempty"`
}

// giveUpAfter is how many books in a row may find every provider unreachable
// before a run stops. On an instance with no network, asking about every book is
// a timeout per book for the same answer; a few in a row is enough to know, and the
// next scan's kick tries again.
const giveUpAfter = 5

// Service runs the series pass in the background.
type Service struct {
	Pool   ingest.TxBeginner
	Q      *dbq.Queries
	Source SeriesSource
	// Catalogue is the bibliography source. Nil skips the bibliography pass,
	// which leaves the series pass exactly as it was.
	Catalogue CatalogueSource
	// Portraits stores author pictures. Nil skips them, and nothing else
	// changes — a catalogue with no faces in it is still a catalogue.
	Portraits Portraits
	// Images fetches the catalogue's covers, which a matched ebook takes as
	// its own and stores through Portraits. Nil skips that pass.
	Images Images
	// Audio answers about one recording, keyed by ASIN. Nil skips the
	// audio pass, and audnexus's first place for narrator and chapters then has
	// nothing to ask.
	Audio AudioSource
	// Hardcover links each edition to its Hardcover book and edition, the
	// ground any reading sync stands on. Nil skips the pass.
	Hardcover HardcoverLinker
	Logger    *slog.Logger
	Timeout   time.Duration // bounds one run; zero means an hour

	// loop is the ticker, the kick, the panic recovery and the deadline.
	loop sched.Loop

	mu            sync.Mutex
	last          *Report
	lastCatalogue *CatalogueReport
	lastAdoption  *AdoptionReport
	lastAudio     *AudioReport
	lastFileTitle *FileTitleReport
	lastHardcover *HardcoverReport
	running       bool
}

// Status is what Settings shows: whether a run is going, how the last one went,
// and how each provider answered most recently.
type Status struct {
	Running bool    `json:"running"`
	Last    *Report `json:"last"`
	// Catalogue is the last bibliography run, nil before the first.
	Catalogue *CatalogueReport `json:"catalogue"`
	// Adoption is the last run's matching of the shelf to the catalogue, nil
	// before the first.
	Adoption *AdoptionReport `json:"adoption"`
	// Audio is the last run's pass over the recordings — the narrators and
	// chapters only Audnexus holds. Nil before the first, and on an
	// instance with no audio source configured.
	Audio *AudioReport `json:"audio"`
	// FileTitles is the last run's check of matched books against their own
	// files. Nil before the first.
	FileTitles *FileTitleReport `json:"file_titles"`
	// Hardcover is the last run's linking of editions to Hardcover.
	Hardcover *HardcoverReport             `json:"hardcover"`
	Providers map[string]providers.Outcome `json:"providers"`
}

// Status reads the current state. Providers is empty when the source keeps no
// record of its calls.
func (s *Service) Status() Status {
	st := Status{Last: s.Last(), Providers: map[string]providers.Outcome{}}
	s.mu.Lock()
	// A kick waiting to be picked up counts as running: from the moment
	// someone presses "Look up now", the page should not say nothing is
	// happening just because the loop has not woken yet.
	st.Running = s.running || s.loop.Pending()
	if s.lastCatalogue != nil {
		c := *s.lastCatalogue
		st.Catalogue = &c
	}
	if s.lastAdoption != nil {
		a := *s.lastAdoption
		st.Adoption = &a
	}
	if s.lastAudio != nil {
		a := *s.lastAudio
		st.Audio = &a
	}
	if s.lastFileTitle != nil {
		f := *s.lastFileTitle
		st.FileTitles = &f
	}
	if s.lastHardcover != nil {
		h := *s.lastHardcover
		st.Hardcover = &h
	}
	s.mu.Unlock()
	if src, ok := s.Source.(interface {
		Status() map[string]providers.Outcome
	}); ok {
		st.Providers = src.Status()
	}
	return st
}

func (s *Service) log() *slog.Logger {
	if s.Logger == nil {
		return slog.Default()
	}
	return s.Logger
}

// Kick asks for a run NOW rather than at the next tick. It never blocks: a run
// already pending absorbs the request (notify and drain): the pass reads the
// worklist from the database, so two kicks and one run miss nothing.
func (s *Service) Kick() {
	if s == nil {
		return
	}
	s.loop.Wake()
}

// Last is the most recent finished run, or nil before the first.
func (s *Service) Last() *Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		return nil
	}
	r := *s.last
	return &r
}

// lookupInterval is how often the lookup runs unprompted.
//
// CHOSEN AGAINST THE CADENCES IT SITS BESIDE, which is the only way to choose
// one. Three DB-backed values already govern how often a provider
// is actually ASKED anything, and all three are editable in the Metadata tab:
//
//   - providers.ttl_days, default 30 — an author's bibliography is not re-read
//     inside it, so FillCatalogue does nothing at all on most ticks.
//   - providers.negative_ttl_hours, default 24 — a remembered "not found" is
//     not re-asked inside it, which is what bounds the series pass.
//   - providers.rate_limit_per_min, 30 for Hardcover — the shared client paces
//     itself, so a tick cannot burst past it however often it fires.
//
// An hour sits under the 24-hour negative cache, so a miss that becomes
// eligible is retried within an hour of becoming eligible rather than a day
// later; and far above the rate limit's horizon. Shorter would buy nothing — the
// two provider-facing passes would decline to ask — and longer would mean the
// negative cache expiring long before anything acts on it.
//
// SO THIS IS NOT A KNOB, deliberately, and Settings already have it: the
// values an operator would actually want to tune are the three above, in the UI,
// and a fourth setting for "how often to look" would duplicate their meaning
// while only changing latency. Every other loop in this service is a constant
// tick over DB-backed policy for the same reason.
const lookupInterval = time.Hour

// StartBackground begins the schedule and returns at once. Everything it starts
// stops with ctx. One run at a time by construction: there is one loop.
//
// THE UNPROMPTED FIRST PASS IS KEPT. A process that has just started should not
// wait out the interval before noticing a book it could name, and the cost is
// bounded by the caches above — on a converged library the boot pass asks no
// provider anything and does one sweep of local SQL.
func (s *Service) StartBackground(ctx context.Context) {
	// FIELD BY FIELD, never `s.loop = sched.Loop{...}`: a Loop holds a
	// sync.Once, and assigning over it copies a lock.
	s.loop.Name = "enrich"
	s.loop.Interval = lookupInterval
	s.loop.Timeout = s.timeout()
	s.loop.Logger = s.log()
	s.loop.Pass = s.runOnce
	s.loop.StartBackground(ctx)
}

func (s *Service) timeout() time.Duration {
	if s.Timeout <= 0 {
		return time.Hour
	}
	return s.Timeout
}

// runOnce is one run. The deadline and the panic recovery are internal/sched's —
// the guarantee that the next run is the loop continuing lives there now,
// in one place, rather than in a copy of it here.
func (s *Service) runOnce(runCtx context.Context) {
	s.mu.Lock()
	s.running = true
	s.mu.Unlock()
	// In a defer, so a panic in the pass cannot leave Settings saying a run is
	// going for the life of the process.
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()

	// Answers that have aged out, gone before this run fills the cache again.
	// GetProviderCache already hides them, so nothing depends on this
	// for correctness, but without it the table grows by every lookup ever
	// made. Best-effort: a
	// sweep that fails costs disk, never a run.
	if err := s.Q.DeleteExpiredProviderCache(runCtx); err != nil {
		s.log().Warn("enrich: could not sweep the expired provider answers", "err", err)
	}

	// Every author findable by their own name before anything looks one up.
	s.repairPersonKeys(runCtx)

	// Pictures whose files left the data folder, released before the passes
	// below so they fetch them again this run.
	if n := s.RecoverMissingPictures(runCtx); n > 0 {
		s.log().Info("enrich: pictures missing from the data folder, fetching again", "missing", n)
	}

	// Adoption first, from the records already stored: a scan kicks this run,
	// and the books it just catalogued take their catalogue records now rather
	// than after every due author has been asked about.
	adoption := s.AdoptCatalogue(runCtx)
	s.recordAdoption(adoption)

	// Bibliographies next: a run then places the shelf's series with the
	// catalogue already current. Neither depends on the other succeeding.
	if s.Catalogue != nil {
		cat := s.FillCatalogue(runCtx)
		s.mu.Lock()
		s.lastCatalogue = &cat
		s.mu.Unlock()
		s.log().Info("enrich: bibliography pass finished",
			"authors", cat.Authors, "matched", cat.Matched, "unmatched", cat.Unmatched,
			"unreachable", cat.Unreachable, "books", cat.Books, "linked", cat.Linked,
			"unconfigured", cat.Unconfigured, "stopped", cat.Stopped, "err", cat.Error)

		// Pen names, once that pass has matched every author it could: a row
		// is joined to the author whose Hardcover record lists its exact name.
		// Before adoption runs again, so the books it moves are
		// adopted under the author they now belong to.
		pn := s.joinPenNames(runCtx)
		s.log().Info("enrich: pen names checked",
			"authors", pn.Authors, "joined", pn.Joined, "refused", pn.Refused,
			"unreachable", pn.Unreachable, "err", pn.Error)

		// A shelf book on a thin record moves to the better-read record of
		// the same book, from the records that pass just stored.
		// Before adoption, which writes the moved record onto the book.
		better := s.MoveToBetterRecords(runCtx)
		s.log().Info("enrich: better-read records checked",
			"considered", better.Considered, "moved", better.Moved, "err", better.Error)

		// And adoption again, for the records that pass just stored: the retry
		// for a book nothing matched before.
		adoption.add(s.AdoptCatalogue(runCtx))
		s.recordAdoption(adoption)
	}
	s.log().Info("enrich: adoption finished",
		"considered", adoption.Considered, "adopted", adoption.Adopted, "joined", adoption.Joined,
		"held", adoption.Held, "applied", adoption.Applied, "err", adoption.Error)

	// THE RECORDINGS, after the catalogue and before the series.
	//
	// After, because a book that just took its Hardcover record may have had a
	// narrator written from it, and this pass only asks about editions that
	// still have none — so asking first would spend calls on books the step
	// above was about to answer. Before the series pass for no reason beyond
	// order of arrival; neither depends on the other.
	if s.Audio != nil {
		aud := s.FillAudio(runCtx)
		s.mu.Lock()
		s.lastAudio = &aud
		s.mu.Unlock()
		s.log().Info("enrich: audio pass finished",
			"considered", aud.Considered, "narrated", aud.Narrated,
			"chaptered", aud.Chaptered, "chapters", aud.Chapters, "unknown", aud.Unknown,
			"unreachable", aud.Unreachable, "unconfigured", aud.Unconfigured,
			"stopped", aud.Stopped, "err", aud.Error)
	}

	// Each edition's Hardcover book and edition, after the catalogue
	// has matched what it can: the link reads the work's Hardcover id that
	// adoption just wrote.
	if s.Hardcover != nil {
		hc := s.LinkHardcover(runCtx)
		s.mu.Lock()
		s.lastHardcover = &hc
		s.mu.Unlock()
		s.log().Info("enrich: hardcover links",
			"considered", hc.Considered, "linked", hc.Linked, "with_edition", hc.WithEdition,
			"unmatched", hc.Unmatched, "ambiguous", hc.Ambiguous, "unreachable", hc.Unreachable,
			"unconfigured", hc.Unconfigured, "stopped", hc.Stopped, "err", hc.Error)
	}

	// An identifier two editions claim, settled by the book Hardcover says it
	// names — after the links, which it leaves due a fresh look
	// whenever it moves an identifier.
	if s.Hardcover != nil {
		ids := s.SettleIdentifierCollisions(runCtx)
		s.log().Info("enrich: identifier cards",
			"considered", ids.Considered, "settled", ids.Settled, "given", ids.Given,
			"unreachable", ids.Unreachable, "err", ids.Error)
	}

	// The catalogue's cover on each matched ebook, once this run has
	// matched what it can.
	if s.Images != nil {
		cov := s.CatalogueCovers(runCtx)
		s.log().Info("enrich: catalogue covers",
			"considered", cov.Considered, "covered", cov.Covered, "unfetched", cov.Unfetched,
			"stopped", cov.Stopped, "err", cov.Error)
	}

	// A reader's place in a forgotten book, back on it once it is catalogued
	// again. After the Hardcover links, which give a book just scanned
	// in the identifiers that find it.
	s.restoreSetAsideReading(runCtx)

	rep := s.FillSeries(runCtx)
	s.mu.Lock()
	s.last = &rep
	s.mu.Unlock()
	s.log().Info("enrich: series pass finished",
		"considered", rep.Considered, "filled", rep.Filled, "replaced", rep.Replaced,
		"confirmed", rep.Confirmed, "unanswered", rep.Unanswered,
		"unreachable", rep.Unreachable, "stopped", rep.Stopped, "err", rep.Error)

	// The series' gaps, once the series pass has placed every book it can:
	// a slot is a place in a series the shelf has no book at.
	slots := s.FillSeriesSlots(runCtx)
	s.log().Info("enrich: series slots",
		"series", slots.Series, "slots", slots.Slots, "covered", slots.Covered,
		"unfetched", slots.Unfetched, "stopped", slots.Stopped, "err", slots.Error)

	// The shelf against its own files, once every record this run could
	// change has changed. Before filing, so a card is already open on
	// a book the moment a person looks at why it filed where it did.
	ft := s.CheckFileTitles(runCtx)
	s.mu.Lock()
	s.lastFileTitle = &ft
	s.mu.Unlock()
	s.log().Info("enrich: file titles checked",
		"checked", ft.Checked, "raised", ft.Raised, "unread", ft.Unread, "kept", ft.Kept, "reread", ft.Reread, "err", ft.Error)

}

func (s *Service) recordAdoption(rep AdoptionReport) {
	s.mu.Lock()
	s.lastAdoption = &rep
	s.mu.Unlock()
}

// FillSeries gives every work the series the most trusted provider that knows
// states, under the trust ranking: it fills a work with none, and
// REPLACES a series the folder, the sidecar or a less trusted provider gave. A
// person's series is never asked about.
//
// Provider calls happen OUTSIDE any transaction — one can take seconds, and a
// transaction held open across the network holds its locks against every scan.
// Each answer is written in a short transaction of its own that asks again
// whether the answering provider may still write the field: a person may have
// set the series in the minutes the provider took to answer.
//
// A NAMED result, and that is load-bearing: the deferred Finished stamp writes
// to the value being returned. With an unnamed one, `return rep` copies the
// report before the defer runs, and every run reported finishing in year 1 —
// which is exactly what the status showed.
func (s *Service) FillSeries(ctx context.Context) (rep Report) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()

	works, err := s.Q.ListWorksWantingSeries(ctx, pgtype.UUID{})
	if err != nil {
		rep.Error = fmt.Sprintf("list works: %v", err)
		return rep
	}
	rep.Considered = len(works)

	unreachableInARow := 0
	for _, w := range works {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}
		answer, ok, err := s.Source.SeriesFor(ctx, providers.Book{Title: w.Title, Authors: w.Authors, ISBNs: w.Isbns})
		switch {
		case ok:
			unreachableInARow = 0
		case err != nil && errors.Is(err, providers.ErrUnreachable):
			rep.Unreachable++
			unreachableInARow++
			if unreachableInARow >= giveUpAfter {
				rep.Stopped = true
				rep.Error = err.Error()
				return rep
			}
			continue
		default:
			unreachableInARow = 0
			rep.Unanswered++
			continue
		}

		outcome, err := s.place(ctx, w.WorkID, answer)
		if err != nil {
			s.log().Warn("enrich: could not place a work in its series", "work", w.Title, "err", err)
			continue
		}
		switch outcome {
		case placedNew:
			rep.Filled++
		case placedOver:
			rep.Replaced++
		case placedSame:
			rep.Confirmed++
		}
	}
	return rep
}

// placement is what writing one answer did.
type placement int

const (
	placedNothing placement = iota // refused: the field is no longer the provider's to write
	placedNew                      // the work had no series
	placedOver                     // a less trusted series was replaced
	placedSame                     // the work was already in exactly this series
)

// place writes one answer, if the provider may still write the work's series.
func (s *Service) place(ctx context.Context, workID pgtype.UUID, answer providers.Series) (placement, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return placedNothing, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := dbq.New(tx)

	allowed, err := q.FieldWriteAllowed(ctx, dbq.FieldWriteAllowedParams{
		EntityKind: "work", EntityID: workID, FieldName: "series",
		SourceKind: "provider", SourceRef: answer.Provider,
	})
	if err != nil {
		return placedNothing, err
	}
	if !allowed {
		return placedNothing, nil
	}

	current, err := q.ListSeriesForWork(ctx, workID)
	if err != nil {
		return placedNothing, err
	}
	outcome := placedNew
	switch {
	case len(current) == 1 && current[0].Series.SortName == grouping.NormalizeTitle(answer.Name) &&
		current[0].Position == answer.Position:
		outcome = placedSame
	case len(current) > 0:
		outcome = placedOver
		// The series it had, kept as a candidate from whoever gave it, so what
		// the provider replaced can still be seen and taken back — the ranking
		// decides which value is SHOWN, it does not destroy the others.
		kind, ref := "filetag", ""
		if prov, err := q.GetFieldProvenance(ctx, dbq.GetFieldProvenanceParams{
			EntityKind: "work", EntityID: workID, FieldName: "series",
		}); err == nil {
			kind = prov.SourceKind
			if prov.SourceRef != nil {
				ref = *prov.SourceRef
			}
		} else if !ingest.NoRows(err) {
			return placedNothing, fmt.Errorf("read provenance: %w", err)
		}
		was := make([]string, 0, len(current))
		for _, c := range current {
			was = append(was, c.Series.Name+" #"+c.Position)
		}
		value := strings.Join(was, "; ")
		if _, err := q.UpsertFieldCandidate(ctx, dbq.UpsertFieldCandidateParams{
			EntityKind: "work", EntityID: workID, FieldName: "series",
			SourceKind: kind, SourceRef: ref, Value: &value,
		}); err != nil {
			return placedNothing, fmt.Errorf("keep replaced series: %w", err)
		}
		if err := q.ClearWorkSeriesAll(ctx, workID); err != nil {
			return placedNothing, fmt.Errorf("clear series: %w", err)
		}
	}
	if outcome != placedSame {
		if err := ingest.PlaceInSeries(ctx, q, workID, answer.Name, answer.Position); err != nil {
			return placedNothing, err
		}
	}
	// Where the value came from, so the provenance UI can say "Hardcover says"
	// and a person can lock or correct it — and so the worklist stops asking
	// about a work the most trusted provider has answered.
	ref := answer.Provider
	if _, err := q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
		EntityKind: "work", EntityID: workID, FieldName: "series",
		SourceKind: "provider", SourceRef: &ref,
	}); err != nil {
		return placedNothing, fmt.Errorf("record provenance: %w", err)
	}
	value := answer.Name + " #" + answer.Position
	if _, err := q.UpsertFieldCandidate(ctx, dbq.UpsertFieldCandidateParams{
		EntityKind: "work", EntityID: workID, FieldName: "series",
		SourceKind: "provider", SourceRef: answer.Provider, Value: &value,
	}); err != nil {
		return placedNothing, fmt.Errorf("record candidate: %w", err)
	}
	return outcome, tx.Commit(ctx)
}
