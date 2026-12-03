package ingest

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"

	"github.com/jackc/pgx/v5/pgtype"
)

// TxBeginner is what the runner needs from a connection pool.
//
// An interface rather than *pgxpool.Pool so a test can drive the whole scan
// without a database, and so this package's dependency on pgx stays one method
// wide. *pgxpool.Pool satisfies it as written.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Runner walks a root folder, decides what is a book, and writes it.
//
// This is the SERVICE FUNCTION the whole pipeline hangs off — called from an
// admin-UI scan request, from the scheduled rescan, and from the queue the
// scheduler drains (scan.Service). There is deliberately no command-line entry
// point: every control in this product lives inside the running service.
//
// NO FSNOTIFY WATCHER. inotify reports what the LOCAL kernel wrote: writes Fabled Librarian
// makes itself it already knows about and can queue a scan for directly, and a
// book added from another machine over NFS produces no local event at all —
// which is the case that actually needs noticing. A watcher would work exactly
// where it is not needed. The schedule is the answer instead, and it is why the
// default interval is an hour rather than six.
type Runner struct {
	Pool   TxBeginner
	Target Target

	// ScanOptions is passed through to the walk. Format is overwritten from
	// Target so the two cannot disagree about what kind of library this is.
	ScanOptions scanner.Options

	// OnProgress, when set, is called after each directory and each
	// reconciliation with the report so far.
	//
	// Optional — nil means nobody is watching, which is the case in every test.
	// It is called ON THE SCANNING GOROUTINE, so an implementation that blocks
	// slows the walk: throttling belongs to the caller, not to this loop, and
	// the caller is the one that knows how often anyone is actually looking.
	//
	// Read the COUNTS from it. Results and Errors share backing arrays with the
	// live report and are appended to as the scan continues.
	OnProgress func(Report)

	// Covers collects cover art, or is nil. Passed to every Ingester this
	// runner makes rather than constructed here, because the store owns a
	// directory on disk and a scan should not be the thing that decides where
	// that is.
	Covers CoverStore

	// Logger reaches the Ingesters, which log a cover they could not read
	// rather than failing over it. Nil is fine.
	Logger *slog.Logger

	// Mode is "incremental" or "full".
	//
	// Incremental reuses the recorded hashes for files whose path, size and
	// mtime are unchanged, which skips reading the file through — the whole of
	// the saving, since hashing is ~99% of a scan's cost. Full re-reads
	// everything AND re-derives every grouping, which is what makes it the mode
	// that repairs a library after the engine learns something.
	Mode string

	// Known supplies the hashes already recorded under this root, keyed by
	// path. Loaded once by the caller; nil for a full rescan.
	Known map[string]KnownFile

	// TxTimeout bounds ONE directory's transaction. Zero means 2 minutes.
	//
	// A wait that can fail to answer carries a deadline. The scan
	// as a whole deliberately has none — hashing 38 GB legitimately takes hours
	// and the caller's context governs that — but a single transaction hanging
	// forever holds locks and blocks every other writer, which is a different
	// failure and wants its own bound.
	TxTimeout time.Duration

	// SeenSince is when this scan began, by the DATABASE's clock — the scan
	// row's started_at. It is what makes "not seen by this scan" a question the
	// catalogue can answer, which the pass for files rewritten in place needs
	// (see supersedeRewritten). Unset, that pass does not run.
	SeenSince pgtype.Timestamptz
}

func (r Runner) log() *slog.Logger {
	if r.Logger == nil {
		return slog.Default()
	}
	return r.Logger
}

// KnownFile is what a previous scan recorded about a file, enough to decide
// whether it needs reading again.
type KnownFile struct {
	SizeBytes   int64
	Mtime       time.Time
	ContentHash string
	StreamHash  string
}

// ModeFull re-reads and re-derives everything.
const ModeFull = "full"

// knownHashes adapts Known into what the scanner asks for.
//
// Returns not-ok for anything it has not seen at that exact path, size and
// mtime — so a new, changed or MOVED file is read normally. A move is the case
// worth stating: it lands here as a miss, gets hashed, and matches its existing
// row by hash, which is how the book survives being moved.
func (r Runner) knownHashes(path string, size int64, mtime time.Time) (string, string, bool) {
	k, ok := r.Known[path]
	if !ok || k.SizeBytes != size || !scanner.MtimeEqual(k.Mtime, mtime) {
		return "", "", false
	}
	if k.ContentHash == "" {
		return "", "", false
	}
	return k.ContentHash, k.StreamHash, true
}

func (r Runner) progress(rep Report) {
	if r.OnProgress != nil {
		r.OnProgress(rep)
	}
}

func (r Runner) txTimeout() time.Duration {
	if r.TxTimeout <= 0 {
		return 2 * time.Minute
	}
	return r.TxTimeout
}

// DirectoryError is one directory that failed, with the rest of the scan
// unaffected.
type DirectoryError struct {
	Dir string
	Err error
}

func (e DirectoryError) Error() string { return e.Dir + ": " + e.Err.Error() }
func (e DirectoryError) Unwrap() error { return e.Err }

// Report is what one scan did.
type Report struct {
	Root string
	// FilesSeen counts media files read and hashed. It is the only number that
	// moves during the walk, which is where a scan spends most of its life —
	// directories tick over slowly and everything else stays zero until the
	// walk has finished entirely.
	FilesSeen   int
	Directories int
	Confirmed   int
	NeedsReview int
	Skipped     int
	Proposals   int
	// Withdrawn counts open pair cards closed because this run walked both
	// books and never asked about them. Logged, not persisted: it is
	// the number that makes "the sweep ran and found nothing" distinguishable
	// from "the sweep never ran".
	Withdrawn int

	// ForgottenPaths counts path rows dropped because the disk no longer has
	// them while another copy of the same bytes is still on record.
	ForgottenPaths int

	// LeftFolderClaims counts "a file here is by a different author" cards
	// withdrawn because the book's files are no longer in that folder.
	LeftFolderClaims int
	// SplitCardsWithdrawn counts "two books in one folder" cards taken back
	// because their folder is one book again, or gone.
	SplitCardsWithdrawn int
	// FolderCardsWithdrawn counts "a folder holds a copy of this book" cards
	// taken back because no file of the book is recorded in two folders any
	// more.
	FolderCardsWithdrawn int
	// Rederived counts books a FULL scan re-decided in place; HeldByHuman
	// counts the ones it declined to touch because a person had answered.
	//
	// Surfaced because without them "the re-derive worked" is unfalsifiable
	// from outside: a scan that re-decided everything and one that silently did
	// nothing produce the same clean report, and the version of this feature
	// that was WITHDRAWN was precisely a flag that reported success and changed
	// nothing. A count is the difference between evidence and an absence of bad
	// news.
	//
	// Both zero on an incremental scan, which never re-derives.
	Rederived   int
	HeldByHuman int
	Results     []Result
	Errors      []DirectoryError
	Started     time.Time
	Finished    time.Time
}

// Duration is how long the scan took.
func (r Report) Duration() time.Duration { return r.Finished.Sub(r.Started) }

// Scan walks the root, ingests every directory, then reconciles across them.
//
// Two passes, not one, and the order is forced: a reconciliation references two
// grouping ids, so both must already be committed before the pair can be
// written.
//
// Each directory gets its OWN transaction. A single transaction spanning a
// whole library means one unreadable file discards hours of hashing, and it
// holds write locks for the duration. Per-directory means a scan that dies
// halfway leaves a smaller but entirely valid catalogue, and the next scan
// resumes rather than redoing — UpsertMediaFileByHash finds the committed files
// already there.
func (r Runner) Scan(ctx context.Context, root string) (rep Report, err error) {
	// A NAMED result, so the deferred stamp lands in what the caller gets:
	// with an unnamed one it wrote a copy already returned, and every scan
	// logged that it took -2562047h47m16.854775808s.
	rep = Report{Root: root, Started: time.Now()}
	defer func() { rep.Finished = time.Now() }()

	opt := r.ScanOptions
	opt.Format = r.Target.Format

	// A full rescan reads every byte again; an incremental one reuses what it
	// already knows. Nil means "hash everything", which is exactly what full
	// wants, so the mode is expressed by whether this is set at all.
	if r.Mode != ModeFull && len(r.Known) > 0 {
		opt.KnownHashes = r.knownHashes
	}

	// The walk is the silent half of a scan: ScanRoot hashes every file before
	// it returns, so without this the first progress a caller sees is after
	// hours of work and the scan is indistinguishable from a hang.
	//
	// Same goroutine as the walk, so writing rep here races nothing.
	opt.OnFile = func(files, dirs int) {
		rep.FilesSeen = files
		rep.Directories = dirs
		r.progress(rep)
	}

	dirs, err := scanner.ScanRoot(ctx, root, opt)
	if err != nil {
		return rep, fmt.Errorf("walk %s: %w", root, err)
	}
	rep.Directories = len(dirs)
	r.progress(rep)

	// Which top folders are collections rather than authors is a
	// question about every book under them, so it is asked of the whole walk
	// before any one directory is ingested.
	scanner.MarkCollections(dirs, r.knownAuthor(ctx))

	type ingested struct {
		subject grouping.Subject
		result  Result
	}
	done := make([]ingested, 0, len(dirs))

	// one catalogues one directory and counts what it did.
	one := func(d scanner.DirectoryScan) (Result, bool) {
		assembly := grouping.Assemble(d.Candidate())
		res, err := r.ingestOne(ctx, d, assembly)
		if err != nil {
			// One bad directory must not abandon the library. It is recorded
			// with its own name attached and the walk continues.
			rep.Errors = append(rep.Errors, DirectoryError{Dir: d.Dir, Err: err})
			r.progress(rep)
			return res, false
		}
		rep.Results = append(rep.Results, res)
		inPlace := len(res.OtherBooks) > 0 || len(res.Spares) > 0
		switch {
		case inPlace:
			// Not a skip: each book in the folder is catalogued just below.
		case res.Skipped:
			rep.Skipped++
		case res.Status == "confirmed":
			rep.Confirmed++
		default:
			rep.NeedsReview++
		}
		switch {
		case res.Rederived:
			rep.Rederived++
		case res.HeldByHuman:
			rep.HeldByHuman++
		}
		if !res.Skipped {
			subject := d.Subject(assembly)
			// From the RESULT, not from the Target: res.Format is what the
			// directory turned out to hold, which differs from the library's
			// format for a misfiled one. Stage B's format rule needs the files'
			// own answer, and the scanner cannot give it — a folder holding an
			// audiobook and a bonus PDF is an audiobook, and only contentOf
			// knows that.
			subject.Format = res.Format
			done = append(done, ingested{subject: subject, result: res})
		}
		r.progress(rep)
		return res, true
	}

	for _, d := range dirs {
		// Cancellation is checked between directories rather than swallowed:
		// an operator who stops a scan expects it to stop, and what has already
		// committed stays committed.
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		res, ok := one(d)
		if !ok || (len(res.OtherBooks) == 0 && len(res.Spares) == 0) {
			continue
		}
		// A folder holding other books: each is catalogued where it sits.
		// One level only — a book's own scan finds no other book in itself,
		// because its files are the ones its folder's name gives.
		for _, book := range booksInPlace(d, res.Root, res.OtherBooks, res.Spares) {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			one(book)
		}
	}

	// --- files rewritten in place, across the whole walk ---------------------
	//
	// Between the stages: only now is every folder scanned, so "not seen by this
	// scan" is finally true of a row, and a book this removes must be gone
	// before Stage B proposes pairs about it. See supersedeRewritten.
	absorbed, rewriteErrs := r.supersedeRewritten(ctx)
	rep.Errors = append(rep.Errors, rewriteErrs...)

	// --- paths the disk no longer has -------------------------------
	//
	// After the rewrite pass, which pairs an old row with a new one by a path
	// they share: a row it absorbs must still be there for it to find.
	forgot, goneErrs := r.forgetGonePaths(ctx, root)
	rep.ForgottenPaths = forgot
	rep.Errors = append(rep.Errors, goneErrs...)

	// --- Stage B, across directories ---------------------------------------
	subjects := make([]grouping.Subject, len(done))
	// The same order as `subjects`, so Stage C can name the grouping behind a
	// subject it decided to pair. `ingested` is local to this function, which
	// is why the two travel as parallel slices rather than as one.
	results := make([]Result, len(done))
	for i, x := range done {
		subjects[i] = x.subject
		results[i] = x.result
	}
	// absorbed maps a grouping that a merge removed to the one that survived —
	// seeded by the pass above, then extended by every merge below.
	//
	// asked is every pair this run put a question to, from either stage. What
	// it is for is the sweep at the end: a card between two books this run
	// walked, that the run never asked about, is a question the engine has
	// stopped asking.
	asked := pairSet{}
	for _, pair := range CandidatePairs(subjects) {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		a, b := done[pair[0]], done[pair[1]]
		proposal := grouping.Reconcile(a.subject, b.subject)
		// Point the pair at the groupings that still EXIST.
		//
		// `done` holds ids captured in Stage A, and an automatic merge earlier
		// in this very loop deletes the losing edition — which cascades to its
		// grouping and to every reconciliation naming it. The Monster Men has three
		// directories and therefore three pairs: merging the second into the
		// first left the third pair pointing at a grouping that no longer
		// existed, and the INSERT failed on a foreign key. A real scan hit it
		// several times.
		//
		// Re-pointed rather than skipped, because the RELATIONSHIP is still
		// true: if 2007 merged into 2012, then "2007 relates to GraphicAudio"
		// is really "2012 relates to GraphicAudio", and that is worth
		// recording. ProposeReconciliation's ON CONFLICT absorbs the case where
		// the re-pointed pair is one already written.
		ar, br := a.result, b.result
		ar.GroupingID = survivorOf(absorbed, ar.GroupingID)
		br.GroupingID = survivorOf(absorbed, br.GroupingID)
		asked.add(ar.GroupingID, br.GroupingID)

		gone, err := r.reconcileOne(ctx, ar, br, proposal)
		if err != nil {
			rep.Errors = append(rep.Errors, DirectoryError{
				Dir: a.result.Dir + " ~ " + b.result.Dir, Err: err,
			})
			continue
		}
		if gone.Valid {
			absorbed[gone] = survivorOf(absorbed, otherOf(gone, ar.GroupingID, br.GroupingID))
		}
		// A distinct pair still went through reconcileOne, which closes any
		// card left open for it, but it proposed nothing.
		if proposal.Relation == grouping.RelationDistinct {
			continue
		}
		rep.Proposals++
		r.progress(rep)
	}

	// --- Stage C, across root folders --------------------------------------
	if err := r.reconcileAcrossFormats(ctx, subjects, results, absorbed, asked, &rep); err != nil {
		return rep, err
	}

	// --- questions nobody is asking any more -------------------------------
	scanned := make([]pgtype.UUID, 0, len(results))
	for _, res := range results {
		if id := survivorOf(absorbed, res.GroupingID); id.Valid {
			scanned = append(scanned, id)
		}
	}
	withdrawn, err := r.withdrawUnasked(ctx, scanned, asked)
	if err != nil {
		rep.Errors = append(rep.Errors, DirectoryError{Dir: unaskedDir, Err: err})
	}
	rep.Withdrawn = withdrawn

	// --- claims about folders a book has left -----------------------
	//
	// Last, once every move this run made is recorded: a folder's
	// "different author" claim stands only while the book is still in it.
	if err := r.inTx(ctx, func(q *dbq.Queries) error {
		n, err := q.WithdrawAuthorAlertsForFoldersLeft(ctx, r.Target.LibraryID)
		rep.LeftFolderClaims = int(n)
		return err
	}); err != nil {
		rep.Errors = append(rep.Errors, DirectoryError{Dir: leftFoldersDir, Err: err})
	}
	// --- copies no longer anywhere else -----------------------------
	//
	// After forgetGonePaths, which this needs: a "folder holds a copy" claim
	// stands only while the book's bytes are recorded in two folders, and the
	// copy's folder being deleted is exactly what neither folder's scan sees.
	if err := r.inTx(ctx, func(q *dbq.Queries) error {
		n, err := q.WithdrawFolderCardsNoLongerShared(ctx, r.Target.LibraryID)
		rep.FolderCardsWithdrawn = int(n)
		return err
	}); err != nil {
		rep.Errors = append(rep.Errors, DirectoryError{Dir: folderCardsDir, Err: err})
	}
	// --- folders that are one book again, or gone ------------------
	//
	// A run walks its whole root, so a "two books in one folder" card this
	// run did not raise is about a folder that no longer splits. The folders
	// whose ingest failed keep theirs: this run does not know.
	keep := []string{}
	for _, res := range rep.Results {
		if res.Split {
			keep = append(keep, res.Dir)
		}
	}
	for _, e := range rep.Errors {
		keep = append(keep, e.Dir)
	}
	if err := r.inTx(ctx, func(q *dbq.Queries) error {
		n, err := q.WithdrawSplitCardsNotRaised(ctx, dbq.WithdrawSplitCardsNotRaisedParams{
			LibraryID: r.Target.LibraryID, RootFolderID: db.UUIDString(r.Target.RootFolderID), Keep: keep,
		})
		rep.SplitCardsWithdrawn = int(n)
		return err
	}); err != nil {
		rep.Errors = append(rep.Errors, DirectoryError{Dir: splitCardsDir, Err: err})
	}
	// --- merges no longer waiting ----------------------------------
	//
	// A deferred merge's card stays while its pair is open, and goes once the
	// pair is settled, by a person or by a later merge.
	if err := r.inTx(ctx, func(q *dbq.Queries) error {
		_, err := q.WithdrawSettledMergeCards(ctx, r.Target.LibraryID)
		return err
	}); err != nil {
		rep.Errors = append(rep.Errors, DirectoryError{Dir: mergeCardsDir, Err: err})
	}
	return rep, nil
}

// mergeCardsDir names that sweep's errors in the report.
const mergeCardsDir = "(merges no longer waiting)"

// folderCardsDir names the copies sweep's errors in the report.
const folderCardsDir = "(copies no longer anywhere else)"

// splitCardsDir names that sweep's errors in the report.
const splitCardsDir = "(folders that no longer hold two books)"

// leftFoldersDir names that sweep's errors in the report; it belongs to no
// one directory.
const leftFoldersDir = "(claims about folders a book has left)"

// unaskedDir names the sweep's errors in the report, the way rewrittenDir
// names the rewritten-file pass: it belongs to no one directory.
const unaskedDir = "(pairs no longer asked about)"

// pairSet is a set of reconciliation pairs, keyed the way the table stores
// them so that a pair named either way round is one entry.
type pairSet map[[2][16]byte]bool

func pairKeyOf(a, b pgtype.UUID) [2][16]byte {
	// bytes.Compare on the raw bytes is Postgres's uuid ordering, which is
	// what LEAST/GREATEST in ProposeReconciliation use. Anything else and a
	// pair asked as (b, a) would miss the row stored as (a, b).
	if bytes.Compare(a.Bytes[:], b.Bytes[:]) > 0 {
		a, b = b, a
	}
	return [2][16]byte{a.Bytes, b.Bytes}
}

func (s pairSet) add(a, b pgtype.UUID) {
	if a.Valid && b.Valid {
		s[pairKeyOf(a, b)] = true
	}
}

func (s pairSet) has(a, b pgtype.UUID) bool { return s[pairKeyOf(a, b)] }

// withdrawUnasked closes every open card between two books this run walked
// that this run never put a question to.
//
// WHY THIS IS NOT THE SAME AS RE-JUDGING A PAIR. That closes a pair a
// rescan re-judges `distinct`, and it relies on the pair still being a
// CANDIDATE so that Reconcile is called at all. A pair that stops being one —
// no shared title, identifier, runtime or first-file hash — never reaches
// Reconcile again, so nothing refreshes its evidence and nothing withdraws it.
// The card stays open for ever, describing files that are no longer there.
//
// For example: "Rilla of Ingleside" against "Sylvie and Bruno's Fairy
// Garden", two ebooks by two authors, proposed `same` at confidence 1.0 on
// "1 of 1 compared files share an audio fingerprint" and "file counts differ
// (2 vs 1)" — when each grouping holds exactly one file, no two files on disk
// match, and neither has audio. `same` is the destructive answer: a yes
// absorbs one book's files into the other and removes an edition.
//
// SCOPED TO WHAT THIS RUN SAW, on both sides. A run is one root folder, and a
// card with one side somewhere else — the other format's shelf, a folder that
// was skipped — is a question this run was never in a position to ask, so
// closing it would be closing someone else's card. Cards a person already
// ruled on are never read: the query only returns open rows.
//
// Resolved exactly as WithdrawReconciliation resolves: `distinct` by `auto`,
// which is what the engine now concludes about them by not asking.
func (r Runner) withdrawUnasked(ctx context.Context, scanned []pgtype.UUID, asked pairSet) (int, error) {
	if len(scanned) < 2 {
		return 0, nil
	}
	withdrawn := 0
	err := r.inTx(ctx, func(q *dbq.Queries) error {
		open, err := q.ListOpenReconciliationsAmong(ctx, scanned)
		if err != nil {
			return fmt.Errorf("list open pairs: %w", err)
		}
		for _, row := range open {
			if asked.has(row.LeftID, row.RightID) {
				continue
			}
			n, err := q.WithdrawReconciliation(ctx, dbq.WithdrawReconciliationParams{
				GroupingA: row.LeftID, GroupingB: row.RightID,
			})
			if err != nil {
				return fmt.Errorf("withdraw pair: %w", err)
			}
			withdrawn += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if withdrawn > 0 {
		r.log().Info("withdrew pair cards no scan asks about any more", "count", withdrawn)
	}
	return withdrawn, nil
}

// reconcileAcrossFormats pairs this run against the OTHER format's shelf.
//
// Stage B only ever saw what one run walked, and a run is one root folder whose
// format is audiobook or ebook — so an audiobook and an ebook of one book were
// never in the same subject set and the pair linking them as editions of one
// work was unreachable rather than merely unlikely. The Time
// Machine came out as two works for exactly that reason, and the
// audiobook then matched Hardcover's Japanese volume because the English record
// was already taken.
//
// A QUERY, not a second walk. The other root folder's files are already
// ingested; re-reading them would cost a full scan to learn what the database
// already knows.
//
// TWO KEYS. `works.sort_title` is `grouping.NormalizeTitle(title)` —
// the same key CandidatePairs buckets on — so the lookup asks only about the
// titles this run actually produced. An identifier is the second: a title is
// the weakest thing that can pair two books, and some pairs are
// filed under names that never normalise together, so an ISBN or an
// ASIN reaches a pair the title cannot. It is also stronger evidence, which
// Reconcile spends as confidence rather than as a different outcome.
//
// It proposes nothing same-format. Reconciling the whole existing corpus
// against itself is a different job with a different risk, and this pass
// deliberately does not do it.
func (r Runner) reconcileAcrossFormats(
	ctx context.Context,
	subjects []grouping.Subject,
	results []Result,
	absorbed map[pgtype.UUID]pgtype.UUID,
	asked pairSet,
	rep *Report,
) error {
	// TWO KEYS ONTO ONE INDEX. A candidate row comes back because it
	// shares this run's title OR one of its identifiers, and either way the
	// subjects it belongs to have to be found again — so both kinds of key
	// live in one map, namespaced so that a title can never be mistaken for an
	// identifier.
	//
	// One entry per key, so a title held twice in this run still asks once per
	// candidate rather than once per copy.
	byKey := map[string][]int{}
	var titles, ids []string
	add := func(key string, i int) {
		if _, seen := byKey[key]; !seen {
			switch key[0] {
			case 't':
				titles = append(titles, key[2:])
			case 'i':
				ids = append(ids, key[2:])
			}
		}
		byKey[key] = append(byKey[key], i)
	}
	for i, s := range subjects {
		if t := grouping.NormalizeTitle(s.Identity.Title); t != "" {
			add(titleKey(t), i)
		}
		// Folded to upper case on both sides of the comparison, here and in
		// the query, because an ASIN is stated upper case and an ISBN-10's
		// check digit can be a lower-case x.
		for _, id := range []string{s.Identity.ASIN, s.Identity.ISBN} {
			if len(id) >= minIdentifierLength {
				add(identifierKey(id), i)
			}
		}
	}
	// THE THIRD KEY: every open card this run's groupings are on. A
	// card whose two sides no longer share a title or an identifier is
	// reached by nothing above, so it is reached by its own grouping here.
	byGrouping := map[pgtype.UUID][]int{}
	var groupings []pgtype.UUID
	for i, res := range results {
		if !res.GroupingID.Valid {
			continue
		}
		if _, seen := byGrouping[res.GroupingID]; !seen {
			groupings = append(groupings, res.GroupingID)
		}
		byGrouping[res.GroupingID] = append(byGrouping[res.GroupingID], i)
	}
	if len(byKey) == 0 && len(groupings) == 0 {
		return nil
	}

	rows, err := r.crossFormatCandidates(ctx, titles, ids, groupings)
	if err != nil {
		rep.Errors = append(rep.Errors, DirectoryError{
			Dir: "cross-format candidates", Err: fmt.Errorf("list: %w", err),
		})
		// NOT fatal. Everything this run ingested is committed and correct; a
		// missing cross-format link is a book shown twice, which the next scan
		// can still fix. Failing the scan here would throw away a good walk.
		return nil
	}

	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		// EVERY SUBJECT THIS ROW COULD BE, by either key, each considered once.
		// A pair that shares both a title and an ISBN comes back as one row and
		// must be proposed once, not twice.
		seen := make(map[int]bool, 2)
		candidates := make([]int, 0, 2)
		keys := []string{titleKey(row.SortTitle)}
		for _, id := range row.Identifiers {
			keys = append(keys, identifierKey(id))
		}
		for _, key := range keys {
			for _, i := range byKey[key] {
				if seen[i] {
					continue
				}
				seen[i] = true
				candidates = append(candidates, i)
			}
		}
		for _, g := range row.OpenWith {
			for _, i := range byGrouping[g] {
				if seen[i] {
					continue
				}
				seen[i] = true
				candidates = append(candidates, i)
			}
		}
		for _, i := range candidates {
			other := grouping.Subject{
				ID:     fmt.Sprintf("%x", row.GroupingID.Bytes),
				Dir:    row.Title,
				Format: row.Format,
				Identity: grouping.Identity{
					Title: row.Title,
					// FILLED NOW, and it is what makes the second key
					// worth having: a row found by identifier under a different
					// title would otherwise reach Reconcile with nothing
					// shared, be answered RelationDistinct, and be dropped —
					// the lookup would have found the pair and thrown it away.
					//
					// PER CANDIDATE rather than per row, because which slot a
					// value belongs in depends on which slot the run holds it
					// in. The scan side fills these from the sidecar's FIELD
					// NAME while ingest files the value by its shape, so an
					// ISBN-10 in an asin field is Identity.ASIN on one side
					// and scheme isbn10 on this one. agreeingSlot puts the
					// shared value where Identity's slot-for-slot comparison
					// will actually find it, and falls back to what this
					// edition holds at that scheme.
					ASIN:    agreeingSlot(subjects[i].Identity.ASIN, row.Identifiers, row.Asin),
					ISBN:    agreeingSlot(subjects[i].Identity.ISBN, row.Identifiers, row.Isbn),
					Authors: row.Authors,
				},
			}
			res := results[i]
			res.GroupingID = survivorOf(absorbed, res.GroupingID)
			if res.GroupingID == row.GroupingID {
				continue
			}
			proposal := grouping.Reconcile(subjects[i], other)
			asked.add(res.GroupingID, row.GroupingID)
			// DISTINCT PAIRS GO THROUGH reconcileOne TOO, as they do in Stage B:
			// that is what withdraws a card an earlier rule raised. Skipping
			// them would leave open a cross-format card the engine had stopped
			// believing — and the sweep in
			// Scan cannot reach it, because its other side is on a shelf this
			// run did not walk.
			gone, err := r.reconcileOne(ctx, res, Result{
				GroupingID: row.GroupingID, EditionID: row.EditionID, Dir: row.Title,
				Format: row.Format,
			}, proposal)
			if err != nil {
				rep.Errors = append(rep.Errors, DirectoryError{
					Dir: res.Dir + " ~ " + row.Title, Err: err,
				})
				continue
			}
			if gone.Valid {
				absorbed[gone] = survivorOf(absorbed, otherOf(gone, res.GroupingID, row.GroupingID))
			}
			if proposal.Relation == grouping.RelationDistinct {
				continue
			}
			rep.Proposals++
			r.progress(*rep)
		}
	}
	return nil
}

// survivorOf follows a chain of merges to the grouping that is still there.
//
// A chain is not hypothetical: three copies of one recording merge pairwise, so
// C absorbs into B and B into A, and a pair naming C has to reach A rather than
// stopping at a B that is also gone.
//
// Bounded by the map's size, so a cycle — which should not exist and would mean
// two groupings absorbed each other — terminates instead of hanging a scan.
func survivorOf(absorbed map[pgtype.UUID]pgtype.UUID, id pgtype.UUID) pgtype.UUID {
	for range absorbed {
		next, ok := absorbed[id]
		if !ok {
			return id
		}
		id = next
	}
	return id
}

// otherOf names the half of a pair that is not the absorbed one.
func otherOf(gone, a, b pgtype.UUID) pgtype.UUID {
	if gone == a {
		return b
	}
	return a
}

// ingestOne runs a single directory inside one transaction.
func (r Runner) ingestOne(ctx context.Context, d scanner.DirectoryScan, a grouping.Assembly) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, r.txTimeout())
	defer cancel()

	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("begin: %w", err)
	}
	// Rollback on every path that is not an explicit commit. After a successful
	// Commit this is a no-op error pgx defines away, which is why it can sit in
	// a defer rather than being repeated at each return.
	defer func() { _ = tx.Rollback(ctx) }()

	// Rederive follows the mode: a full rescan revisits decisions, an
	// incremental one leaves settled books alone, which is what keeps it cheap.
	in := &Ingester{Q: dbq.New(tx), Target: r.Target, Rederive: r.Mode == ModeFull,
		Covers: r.Covers, Logger: r.Logger}
	res, err := in.IngestDirectory(ctx, d, a)
	if err != nil {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("commit: %w", err)
	}
	return res, nil
}

func (r Runner) reconcileOne(ctx context.Context, a, b Result, p grouping.Proposal) (pgtype.UUID, error) {
	ctx, cancel := context.WithTimeout(ctx, r.txTimeout())
	defer cancel()

	var absorbed pgtype.UUID
	err := db.InTx(ctx, r.Pool, func(q *dbq.Queries) error {
		// The applier shares this transaction, so a proven merge and the row
		// recording it commit together or not at all.
		in := &Ingester{Q: q, Target: r.Target, Applier: &Applier{Q: q},
			Covers: r.Covers, Logger: r.Logger}
		var err error
		absorbed, err = in.Reconcile(ctx, a, b, p)
		return err
	})
	return absorbed, err
}

// CandidatePairs returns the index pairs worth comparing.
//
// Comparing everything against everything is the obvious implementation and it
// does not scale: 73 directories is 2,628 pairs, but 5,000 directories is
// 12.5 million, each one running string normalisation. The pairing
// rules are all equality or proximity on a small number of keys, so bucketing
// on those keys finds the same pairs without the quadratic.
//
// The buckets mirror grouping.Reconcile's own pairing conditions exactly. If a
// condition is added there and not here, pairs silently stop being proposed —
// which is why the test asserts the two agree on the corpus.
func CandidatePairs(subjects []grouping.Subject) [][2]int {
	seen := map[[2]int]bool{}
	var out [][2]int
	add := func(i, j int) {
		if i == j {
			return
		}
		if i > j {
			i, j = j, i
		}
		k := [2]int{i, j}
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}

	// Exact-key buckets: a shared identifier or an equal normalised title.
	byKey := map[string][]int{}
	for i, s := range subjects {
		if s.Identity.ASIN != "" {
			byKey["asin:"+s.Identity.ASIN] = append(byKey["asin:"+s.Identity.ASIN], i)
		}
		if s.Identity.ISBN != "" {
			byKey["isbn:"+s.Identity.ISBN] = append(byKey["isbn:"+s.Identity.ISBN], i)
		}
		if t := grouping.NormalizeTitle(s.Identity.Title); t != "" {
			byKey["title:"+t] = append(byKey["title:"+t], i)
		}
	}
	for _, group := range byKey {
		for a := 0; a < len(group); a++ {
			for b := a + 1; b < len(group); b++ {
				add(group[a], group[b])
			}
		}
	}

	// Runtime proximity: sort once, then sweep a window forward. Only the
	// neighbours within tolerance are compared, so this is linear in the number
	// of pairs it actually yields rather than in the square of the library.
	type runtimeAt struct {
		idx int
		rt  float64
	}
	rts := make([]runtimeAt, 0, len(subjects))
	for i, s := range subjects {
		if s.StatedRuntimeSeconds > 0 {
			rts = append(rts, runtimeAt{i, s.StatedRuntimeSeconds})
		}
	}
	sort.Slice(rts, func(a, b int) bool { return rts[a].rt < rts[b].rt })
	for a := 0; a < len(rts); a++ {
		for b := a + 1; b < len(rts); b++ {
			if rts[b].rt > rts[a].rt*(1+grouping.PairTolerance) {
				break // sorted, so nothing further can be within tolerance
			}
			add(rts[a].idx, rts[b].idx)
		}
	}

	// Shared audio fingerprint. Bucketed on the FIRST file's hash rather than
	// on every file's: two directories holding one recording agree there, and
	// indexing every file would rebuild the quadratic inside the index.
	byHash := map[string][]int{}
	for i, s := range subjects {
		if len(s.Files) == 0 {
			continue
		}
		if h := s.Files[0].StreamHash; h != "" {
			byHash[h] = append(byHash[h], i)
		} else if h := s.Files[0].ContentHash; h != "" {
			byHash[h] = append(byHash[h], i)
		}
	}
	for _, group := range byHash {
		for a := 0; a < len(group); a++ {
			for b := a + 1; b < len(group); b++ {
				add(group[a], group[b])
			}
		}
	}

	sort.Slice(out, func(a, b int) bool {
		if out[a][0] != out[b][0] {
			return out[a][0] < out[b][0]
		}
		return out[a][1] < out[b][1]
	})
	return out
}

// crossFormatCandidates reads the other format's shelf in its own transaction.
//
// Its own, and read-only, because the reconciliations that follow each take one
// of their own: holding a transaction open across them would keep a snapshot
// and its locks for the length of the whole pass, and this query's answer does
// not need to be consistent with writes the pass itself makes.
// minIdentifierLength is the floor an identifier must clear to key a
// cross-format lookup: every ISBN-10 and ASIN is 10 characters and every
// ISBN-13 is 13. It is not a classifier — the scheme column says which kind a
// value is — but a guard, so a junk row carrying "1" cannot pair two unrelated
// books. The same floor is applied in SQL, because either side may hold the
// junk.
const minIdentifierLength = 10

// titleKey and identifierKey namespace the two kinds of key that find a
// subject again, so a normalised title can never be looked up as an identifier
// or the reverse. Folded to upper case for identifiers only: an ASIN is stated
// upper case, an ISBN-10's check digit can be a lower-case x, and a title's
// case was already settled by NormalizeTitle.
func titleKey(t string) string       { return "t:" + t }
func identifierKey(id string) string { return "i:" + strings.ToUpper(id) }

func (r Runner) crossFormatCandidates(ctx context.Context, titles, ids []string, groupings []pgtype.UUID) ([]dbq.ListCrossFormatCandidatesRow, error) {
	ctx, cancel := context.WithTimeout(ctx, r.txTimeout())
	defer cancel()

	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Never nil: `x = ANY(NULL)` is NULL rather than false, and a run with no
	// identifiers at all must narrow the query, not make its whole WHERE
	// clause unknown.
	if titles == nil {
		titles = []string{}
	}
	if ids == nil {
		ids = []string{}
	}
	if groupings == nil {
		groupings = []pgtype.UUID{}
	}
	return dbq.New(tx).ListCrossFormatCandidates(ctx, dbq.ListCrossFormatCandidatesParams{
		Format:      r.Target.Format,
		SortTitles:  titles,
		Identifiers: ids,
		GroupingIds: groupings,
	})
}

// agreeingSlot decides what to put in one of the candidate's identifier slots.
//
// `mine` is what the run holds there, `theirs` every identifier the candidate
// edition holds, `fallback` the value it holds at this slot's own scheme.
//
// If the run's value is one the candidate holds — under ANY of the three
// schemes — it goes in this slot, so grouping.Identity's slot-for-slot
// comparison finds the agreement that is really there. The two sides otherwise
// disagree about which slot a value belongs in: the scan reads the sidecar's
// field name and ingest files the value by its shape, and `Sylvie and Bruno: Two
// BBC Radio Full-Cast Dramas` is the recorded case — an ISBN-10 in an `asin`
// field. Failing that, the candidate's own value at this scheme, which is the
// honest answer when the two share no identifier at all.
func agreeingSlot(mine string, theirs []string, fallback string) string {
	if len(mine) >= minIdentifierLength {
		up := strings.ToUpper(mine)
		for _, t := range theirs {
			if t == up {
				return mine
			}
		}
	}
	return fallback
}

// knownAuthor answers whether the catalogue knows an author by a name — one
// with a provider's book to their name, which a collection's folder never has.
// Nil without a database, which knows nobody.
func (r Runner) knownAuthor(ctx context.Context) func(string) bool {
	db, ok := r.Pool.(dbq.DBTX)
	if !ok {
		return nil
	}
	q := dbq.New(db)
	return func(name string) bool {
		known, err := q.CatalogueKnowsAuthor(ctx, grouping.NormalizePerson(name))
		if err != nil {
			r.log().Warn("ingest: could not ask whether a folder is an author", "name", name, "err", err)
			// Unknown is read as an author: the folder keeps the standing it
			// always had.
			return true
		}
		return known
	}
}
