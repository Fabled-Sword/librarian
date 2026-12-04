package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// Querier is the slice of dbq the ingester uses. Named as an interface so a
// test can substitute one without a database, and so the surface this package
// depends on is visible rather than "all of dbq".
type Querier interface {
	UpsertMediaFileByHash(context.Context, dbq.UpsertMediaFileByHashParams) (dbq.MediaFile, error)
	UpsertFileFingerprint(context.Context, dbq.UpsertFileFingerprintParams) error
	RecordMediaFilePath(context.Context, dbq.RecordMediaFilePathParams) ([]string, error)
	RefreshEditionRuntimeIfUnlocked(context.Context, dbq.RefreshEditionRuntimeIfUnlockedParams) (int64, error)
	// Same shape, same reason: a field CreateEdition wrote once and nothing
	// ever revisited. See recordLanguage.
	RefreshEditionLanguageIfUnlocked(context.Context, dbq.RefreshEditionLanguageIfUnlockedParams) (int64, error)
	RederiveBookGrouping(context.Context, dbq.RederiveBookGroupingParams) (int64, error)
	GetPrimaryWorkForEdition(context.Context, pgtype.UUID) (pgtype.UUID, error)
	RefreshEditionNamingIfUnlocked(context.Context, dbq.RefreshEditionNamingIfUnlockedParams) (int64, error)
	RefreshWorkTitleIfUnlocked(context.Context, dbq.RefreshWorkTitleIfUnlockedParams) (int64, error)
	// The other four fields CreateWork wrote once and nothing ever revisited.
	// Separate from the title's because it FILLS AND IMPROVES but
	// never blanks — see the statement.
	RefreshWorkFieldsFromFilesIfUnlocked(context.Context, dbq.RefreshWorkFieldsFromFilesIfUnlockedParams) (int64, error)
	// Contributors are a SET, and the Add* statements below upsert one row at
	// a time — so a re-derive can only ever ADD unless it is allowed to empty
	// the list first. That is why a clear and a lock question exist for each.
	WorkAuthorshipIsLocked(context.Context, pgtype.UUID) (bool, error)
	ClearDerivedWorkAuthorsIfUnlocked(context.Context, pgtype.UUID) (int64, error)
	EditionNarrationIsLocked(context.Context, pgtype.UUID) (bool, error)
	ClearDerivedEditionNarratorsIfUnlocked(context.Context, pgtype.UUID) (int64, error)
	CreateWork(context.Context, dbq.CreateWorkParams) (dbq.Work, error)
	CreateEdition(context.Context, dbq.CreateEditionParams) (dbq.Edition, error)
	AddEditionWork(context.Context, dbq.AddEditionWorkParams) error
	UpsertBookGrouping(context.Context, dbq.UpsertBookGroupingParams) (dbq.BookGrouping, error)
	AddGroupingMember(context.Context, dbq.AddGroupingMemberParams) error
	// Role only, and it cannot insert — the sole write allowed against a
	// grouping a person decided. See refreshHeldRoles.
	SetGroupingMemberRole(context.Context, dbq.SetGroupingMemberRoleParams) (int64, error)
	// Where a book's members are filed relative to one folder, and the one
	// removal that answer licenses. See placeFolder and dropVanishedMembers.
	ListGroupingMemberPlacement(context.Context, dbq.ListGroupingMemberPlacementParams) ([]dbq.ListGroupingMemberPlacementRow, error)
	RemoveGroupingMember(context.Context, dbq.RemoveGroupingMemberParams) error
	ProposeReconciliation(context.Context, dbq.ProposeReconciliationParams) (dbq.GroupingReconciliation, error)
	// A pair the engine now judges distinct: the card an older rule raised is
	// the engine's to close. See Reconcile.
	WithdrawReconciliation(context.Context, dbq.WithdrawReconciliationParams) (int64, error)
	// Which side of a proven duplicate carries a person's correction, so an
	// automatic merge keeps that side. See keepForAutoMerge.
	GroupingHandEdited(context.Context, pgtype.UUID) (bool, error)
	// What a person last answered about a pair, so an automatic link never
	// overrules it. See Reconcile.
	PersonRuledOnPair(context.Context, dbq.PersonRuledOnPairParams) (string, error)
	// A pair already one work has its open card answered. See Reconcile.
	SettleOpenPairAsOneWork(context.Context, dbq.SettleOpenPairAsOneWorkParams) (int64, error)
	RaiseMetadataAlert(context.Context, dbq.RaiseMetadataAlertParams) (dbq.MetadataAlert, error)
	// And the other half of it: a derived alert whose condition is gone is the
	// engine's to take back, not a card for somebody to dismiss.
	WithdrawScanAlert(context.Context, dbq.WithdrawScanAlertParams) (int64, error)
	UpsertPersonByName(context.Context, dbq.UpsertPersonByNameParams) (dbq.UpsertPersonByNameRow, error)
	// Series is path-derived — no sidecar in either library fills its own
	// `series` field. UpsertSeriesByName is a REAL upsert on sort_name's unique
	// index, so three spellings of one series name converge on one row.
	UpsertSeriesByName(context.Context, dbq.UpsertSeriesByNameParams) (dbq.Series, error)
	AddWorkSeries(context.Context, dbq.AddWorkSeriesParams) error
	// What a tag writer's placeholder echo filed, taken back. Matched on the
	// placeholder names alone; see dropPlaceholders.
	RemovePlaceholderWorkSeries(context.Context, dbq.RemovePlaceholderWorkSeriesParams) (int64, error)
	DeleteUnusedPlaceholderSeries(context.Context, []string) error
	ClearPlaceholderWorkSubtitleIfUnlocked(context.Context, dbq.ClearPlaceholderWorkSubtitleIfUnlockedParams) (int64, error)
	// What a book is about, verbatim from whatever said so, never mapped onto
	// a controlled vocabulary.
	UpsertSubject(context.Context, dbq.UpsertSubjectParams) (dbq.Subject, error)
	AddWorkSubject(context.Context, dbq.AddWorkSubjectParams) error
	AddWorkContributor(context.Context, dbq.AddWorkContributorParams) error
	AddEditionContributor(context.Context, dbq.AddEditionContributorParams) error
	// Returns the edition that OWNS this (scheme, value) — ours, or another's.
	// It cannot raise a unique violation, which is the point: a raise aborts
	// the transaction and the next statement then fails with 25P02, reporting
	// the wrong error.
	AddEditionIdentifier(context.Context, dbq.AddEditionIdentifierParams) (pgtype.UUID, error)
	// An identifier this edition's claim to was settled,
	// and whether two editions are copies of one book.
	IdentifierRefused(context.Context, dbq.IdentifierRefusedParams) (bool, error)
	EditionsShareWork(context.Context, dbq.EditionsShareWorkParams) (bool, error)
	ListGroupingsForContentHash(context.Context, string) ([]dbq.ListGroupingsForContentHashRow, error)
	// Cover art. SetEditionCoverIfUnlocked returns rows affected rather than
	// nothing, so a cover the operator has locked reads as "refused" instead
	// of as success.
	SetEditionCoverIfUnlocked(context.Context, dbq.SetEditionCoverIfUnlockedParams) (int64, error)
	UpsertFieldProvenance(context.Context, dbq.UpsertFieldProvenanceParams) (dbq.FieldProvenance, error)
	// Every image found beside a book, offered rather than chosen.
	// ListFieldCandidates doubles as the "have we already looked at this
	// book" question, which is what keeps an incremental scan from re-reading
	// every jacket in the library.
	UpsertFieldCandidate(context.Context, dbq.UpsertFieldCandidateParams) (dbq.FieldCandidate, error)
	ListFieldCandidates(context.Context, dbq.ListFieldCandidatesParams) ([]dbq.FieldCandidate, error)
	ListEditionFileCoverHashes(context.Context, pgtype.UUID) ([]string, error)
	// Chapters. CountChapters keeps a rescan from rewriting a list that is
	// already there; FieldWriteAllowed is what keeps it from overwriting a
	// BETTER one — a person's, or Audnexus's real chapter names, which outrank
	// a file tag for this field. The provenance row this writes is what
	// makes that ranking mean anything: an unrecorded source cannot be
	// outranked, and for a while a filename's list quietly could not be.
	CountChapters(context.Context, pgtype.UUID) (int64, error)
	FieldWriteAllowed(context.Context, dbq.FieldWriteAllowedParams) (bool, error)
	InsertChapter(context.Context, dbq.InsertChapterParams) (dbq.Chapter, error)
}

// CoverStore is the slice of internal/assets this package uses.
//
// An interface, and nil is a supported value: an ingest with no store still
// catalogues books, it just does not collect their pictures. That is what lets
// the existing tests run untouched and what makes covers a feature rather than
// a precondition.
type CoverStore interface {
	Put(ctx context.Context, data []byte) (dbq.Asset, error)
	// Has says whether a picture's file is in the data folder.
	Has(contentHash string) bool
}

// Target says where a scan is landing.
type Target struct {
	LibraryID    pgtype.UUID
	RootFolderID pgtype.UUID
	Format       string // 'audiobook' or 'ebook'
}

// Result is what one directory's ingest produced.
type Result struct {
	Dir        string
	EditionID  pgtype.UUID
	GroupingID pgtype.UUID
	Status     string
	Confidence float64
	FileIDs    []pgtype.UUID
	StreamHash map[string]string // media file id -> audio stream hash
	Warnings   []string
	Skipped    bool
	SkipReason string
	// Split says the folder was skipped because its files belong to two
	// books, and its card raised.
	Split bool

	// Format is what this directory turned out to hold, which is the library's
	// format unless Misfiled.
	Format string
	// Misfiled says the directory sits under a root of the other format. The
	// book is catalogued either way; this is what raises the alert that tells
	// the operator to move it.
	Misfiled bool

	// AlreadyKnown is set when these files were already decided into a book.
	// On an INCREMENTAL scan the grouping is not re-derived and nothing is
	// rewritten — that invariant is what stops a rescan re-splitting a book,
	// and what makes an applied merge survive the next scan instead of being
	// undone by it. A FULL scan sets Rederive and revisits the decision in
	// place; see rederive for what it may and may not touch.
	AlreadyKnown bool
	// OtherBooks is every file in this EBOOK folder that is a different book
	// from the folder's own, by its name and its metadata both, and Spares the
	// files that are copies of another book already in that book's own folder.
	// When either is set the folder is skipped and the Runner catalogues each
	// book in place (booksInPlace). Root is the library folder it is in.
	OtherBooks []OtherBook
	Spares     []string
	Root       string

	// LaterCopies is every second copy of this folder's own book in a format
	// it already holds, proven the same book by its own metadata: kept out of
	// the book and left where it is. See laterCopiesOf.
	LaterCopies []LaterCopy

	// Rederived says a full scan re-decided this book. HeldByHuman says it
	// declined to, because a person had already answered.
	//
	// Two fields rather than one tri-state, because a scan report wants to
	// COUNT them separately: "412 re-decided, 6 left to a person's answer"
	// is a sentence, and a tri-state would have to be unpacked into it anyway.
	Rederived   bool
	HeldByHuman bool
}

// Ingester writes a scan into the catalogue.
type Ingester struct {
	Q      Querier
	Target Target

	// Rederive re-decides a book that is already catalogued, IN PLACE.
	//
	// It never leaves the "already decided" branch, which is the only thing
	// stopping CreateWork and CreateEdition running again; outside it, every
	// full rescan would build a second copy of the library. Nothing is created; the work, the
	// edition and the grouping row all stay, and only what was DERIVED from the
	// files and the folder name is rewritten. See rederive.
	//
	// Without it the only way to re-evaluate anything is to erase the catalogue
	// and scan again, which costs every reading position in the library.
	Rederive bool

	// Applier, when set, settles pairs the engine PROVED rather than inferred.
	// Optional so an ingest can be run in propose-only mode, which is what a
	// dry run or a first look at an unfamiliar library wants.
	Applier *Applier

	// Covers, when set, collects cover art. Optional for the reason on
	// CoverStore: a missing picture is never a reason to fail an ingest.
	Covers CoverStore

	// Logger is where a cover that could not be read goes. Nil is fine.
	Logger *slog.Logger
}

func (in *Ingester) log() *slog.Logger {
	if in.Logger == nil {
		return slog.Default()
	}
	return in.Logger
}

// IngestDirectory persists one scanned directory: its files, their
// fingerprints, the work and edition, and the grouping decision with its
// evidence.
//
// The whole thing is expected to run inside ONE transaction supplied by the
// caller through Q. A half-written book — files present, grouping absent — is
// a book the catalogue cannot show and the next scan will not fix, because
// UpsertMediaFileByHash will find the files already there and change nothing.
func (in *Ingester) IngestDirectory(ctx context.Context, d scanner.DirectoryScan, a grouping.Assembly) (Result, error) {
	res := Result{Dir: d.Dir, Warnings: d.Warnings, StreamHash: map[string]string{}}

	files, format, misfiled := contentOf(d, in.Target.Format)
	if len(files) == 0 {
		// A ghost entry: a directory with a sidecar or a jacket and no book at
		// all. Inventing an edition for it would put an empty row on the shelf,
		// as other catalogues do when they trust the folder over its files.
		res.Skipped, res.SkipReason = true, "no content files"
		return res, nil
	}
	res.Format, res.Misfiled = format, misfiled

	// --- files whose own metadata names a different AUTHOR ----------
	//
	// HERE, above the known/new branch, because `a` is a value parameter: every
	// path below — rederive, both writeMembers call sites, refreshHeldRoles —
	// takes its roles from this scope, so one call corrects all of them. Doing
	// it inside either branch would fix newly scanned books and leave every
	// already-catalogued one choosing its read copy by alphabet.
	//
	// AUTHOR, NOT TITLE. Comparing the
	// folder's title against the file's own title cannot tell a SERIES folder
	// from a wrong book: `Zenda` holding a file titled "Rupert of Hentzau" is a Zenda
	// novel, and `Voyages Extraordinaires` holding "Michael Strogoff" is a
	// Voyages Extraordinaires novel. Most of that check's findings were false. Reading
	// the series out of the package document does not rescue it either — most
	// EPUBs state no series at all.
	//
	// A series folder does not change the AUTHOR. A wrong book almost always
	// does: when this fires, it is almost always a file by somebody else
	// entirely.
	//
	// The alert itself waits for an edition to hang off, so the files are kept
	// and reported further down. An empty list is meaningful too: it is what
	// withdraws a card that has stopped being true.
	wrongAuthor, wrongAuthorFiles := misfiledByAuthor(d, files)
	grouping.DemoteMisfiled(&a, wrongAuthor)

	// --- files, keyed on content hash --------------------------------------
	//
	// elsewhere collects every OTHER directory this book's bytes are also
	// filed in. Gathered here and alerted after the edition exists, because an
	// alert needs something to hang off.
	elsewhere := map[string]bool{}
	byHash := map[string]pgtype.UUID{}
	pathsOf := map[string][]string{}
	for _, f := range files {
		if f.ContentHash == "" {
			res.Warnings = append(res.Warnings,
				fmt.Sprintf("%s: no content hash, cannot be identified", f.RelPath))
			continue
		}
		row, err := in.Q.UpsertMediaFileByHash(ctx, dbq.UpsertMediaFileByHashParams{
			ContentHash:  f.ContentHash,
			CurrentPath:  f.Path,
			RootFolderID: in.Target.RootFolderID,
			SizeBytes:    f.SizeBytes,
			Mtime:        ts(f.ModTime),
			Container:    pointer.NonZero(strings.TrimPrefix(strings.ToLower(filepath.Ext(f.RelPath)), ".")),
			Codec:        pointer.NonZero(f.Probe.Codec),
			// numeric, not float: durations are summed against a stated
			// runtime and a float round-trip would drift the total.
			DurationSeconds: db.Numeric(f.Probe.DurationSeconds, 3),
			Bitrate:         int32Ptr(f.Probe.Bitrate),
			Channels:        int32Ptr(f.Probe.Channels),
			SampleRate:      int32Ptr(f.Probe.SampleRate),
		})
		if err != nil {
			return res, fmt.Errorf("upsert media file %s: %w", f.RelPath, err)
		}
		byHash[f.ContentHash] = row.ID
		res.FileIDs = append(res.FileIDs, row.ID)

		// Where else these exact bytes live. content_hash is UNIQUE, so two
		// directories holding identical files share ONE media_files row and
		// current_path can only remember whichever was scanned last — which is
		// how a Burroughs title came to sit above a L. M. Montgomery path.
		paths, err := in.Q.RecordMediaFilePath(ctx, dbq.RecordMediaFilePathParams{
			MediaFileID: row.ID, RootFolderID: in.Target.RootFolderID, Path: f.Path,
		})
		if err != nil {
			return res, fmt.Errorf("record path %s: %w", f.RelPath, err)
		}
		pathsOf[f.ContentHash] = paths
		here := filepath.Dir(f.Path)
		for _, p := range paths {
			if dir := filepath.Dir(p); dir != here {
				elsewhere[dir] = true
			}
		}
		if f.StreamHash != "" {
			res.StreamHash[f.ContentHash] = f.StreamHash
		}
		for kind, value := range f.Fingerprints() {
			if err := in.Q.UpsertFileFingerprint(ctx, dbq.UpsertFileFingerprintParams{
				MediaFileID: row.ID, Kind: kind, Value: value,
			}); err != nil {
				return res, fmt.Errorf("fingerprint %s/%s: %w", f.RelPath, kind, err)
			}
		}
	}
	if len(byHash) == 0 {
		res.Skipped, res.SkipReason = true, "no identifiable files"
		return res, nil
	}

	// --- other books in this book's folder ---------------------
	//
	// BEFORE anything is decided about the folder, because nothing about it is
	// true while they are counted in it: a folder holding hundreds of books is not
	// one book, and the giant edition cataloguing it would found is what the
	// catalogue would then have to take apart. So the folder is skipped as one
	// book, and the Runner catalogues each book in it where it sits.
	//
	// A copy of another book whose bytes are already in that book's folder is
	// kept out of this folder's book. The same bytes filed twice are listed
	// in Settings → Maintenance, and the copy here stays where it is.
	other, err := in.otherBooks(ctx, d, format, files, pathsOf)
	if err != nil {
		return res, err
	}
	if len(other.books) > 0 || len(other.spare) > 0 {
		res.OtherBooks, res.Spares, res.Root = other.books, other.spare, other.root
		res.Skipped = true
		res.SkipReason = fmt.Sprintf("holds %d file(s) of other books, each catalogued as its own book",
			len(other.books)+len(other.spare))
		return res, nil
	}

	// --- has this already been decided? ------------------------------------
	//
	// A grouping is decided ONCE and persisted, never re-derived. Without this
	// check every rescan called CreateWork and CreateEdition again and produced
	// a second copy of the entire library, and any merge an operator applied
	// would be undone by the next scan re-creating what it had joined.
	//
	// Keyed on content hash, so a renamed or relocated file finds its existing
	// book rather than founding a new one.
	known, err := in.existingGrouping(ctx, d, files)
	// A book folded from disc folders whose discs were catalogued as books of
	// their own before the scan knew to fold them: joined, and then
	// re-decided below as the one book it is.
	joined := false
	var split *ErrSplitDirectory
	if errors.As(err, &split) && d.Discs {
		if joined, err = in.joinDiscs(ctx, d, files); err != nil {
			return res, err
		}
		known, err = in.existingGrouping(ctx, d, files)
	}
	if err != nil {
		// A directory whose files belong to two books is not a scan failure —
		// it is a question only a person can answer, and it was being reported
		// as an error carrying two UUIDs. Raise it where decisions are made
		// and SKIP the directory: cataloguing it would mean choosing one of
		// the two titles, which is the guess this refusal exists to avoid.
		if errors.As(err, &split) {
			split.Discs = d.Discs
			if aerr := in.raiseSplitDirectoryAlert(ctx, split); aerr != nil {
				return res, aerr
			}
			res.Skipped, res.SkipReason, res.Split = true, split.Error(), true
			return res, nil
		}
		return res, err
	}
	// A NEW BOOK STILL ARRIVING waits for a later scan. Decided now, it would
	// be decided on the files that happened to have landed, and every file
	// after them would sit beside it as an addition waiting on a person.
	if known == nil && d.Arriving {
		res.Skipped, res.SkipReason = true, "files are still arriving in this folder"
		return res, nil
	}
	if known != nil {
		res.AlreadyKnown = true
		res.GroupingID = known.BookGrouping.ID
		res.EditionID = known.BookGrouping.EditionID
		// The status AS STORED, which a re-derive may be about to change — see
		// the correction after in.rederive below.
		res.Status = known.BookGrouping.Status
		// AN OPEN QUESTION IS ASKED AGAIN ON EVERY SCAN, not only a full one.
		// A book the engine left at needs_review is its own
		// unanswered question, and a better reader — "01 of 44" as one
		// release, a book's parts as one album — should answer it on the next
		// scan rather than wait for somebody to ask for a full one: live, 11
		// cards sat on signals read before the fix that settles 7 of them.
		// An incremental scan skips only the hashing, never the tags and
		// probes the signals read (scanner.ScanOptions.KnownHashes), so its
		// answer is a full scan's. A person's answer is never this: the
		// engine's own decision only, and RederiveBookGrouping refuses the
		// rest besides.
		redecide := in.Rederive ||
			(known.BookGrouping.Status == "needs_review" && known.BookGrouping.DecidedBy == "auto")
		// Whether this folder IS that book or only shares bytes with it, asked
		// before anything below writes to the book, since everything below
		// assumes the answer is yes. See placeFolder.
		place, err := in.placeFolder(ctx, d, known, files)
		if err != nil {
			return res, err
		}
		// New files sitting beside an already-decided book are a PROPOSED
		// addition, never an automatic one — the same asymmetry as everywhere
		// else here. Raising it as an alert is how it reaches a human until the
		// review queue can offer the choice directly.
		// DISTINCT PAYLOADS, not raw file count. known.members is keyed on
		// content hash, so comparing it against len(files) counts a
		// byte-identical pair as one new arrival: `Journey to the Center of the Earth.epub`
		// and `Jules Verne - Journey to the Center of the Earth.epub` are two names for one
		// row, and counting files would raise "1 file(s) appeared beside an
		// already-decided book" about a file that has been catalogued all
		// along. An alert nobody can act on is worse than no alert.
		//
		// Raised on a full scan too when this folder is not the book's: there
		// writeMembers does not run, so "were not added" is true again.
		// Another format of this book, carried in beside it, joins it before
		// anything counts what is new here.
		if place.owns {
			if err := in.joinOtherFormats(ctx, d, format, known, files, byHash); err != nil {
				return res, err
			}
		}
		// A second copy of this book in a format it already holds stays on
		// disk, and nothing below may add it to the book or count it as an
		// arrival waiting on a person.
		if place.owns && format == "ebook" {
			later, err := laterCopiesHere(d, known, files, byHash)
			if err != nil {
				return res, err
			}
			res.LaterCopies = later
			files, byHash = withoutLaterCopies(files, byHash, later)
		}
		if n := countNewPayloads(files, known.members); n > 0 && (!redecide || !place.owns) {
			if err := in.raiseScanAlert(ctx, res.EditionID, fieldArrival,
				fmt.Sprintf("%d file(s) appeared beside an already-decided book and were not added to it", n)); err != nil {
				return res, err
			}
		} else {
			// NOTHING NEW BESIDE THIS BOOK — so take back the claim that there
			// was. An alert the engine can raise and cannot lower is an alert
			// that accumulates.
			//
			// Also the right thing on a full scan, where writeMembers is about
			// to add whatever arrived: "were not added to it" is then false by
			// construction, which is why the raise above is gated on !Rederive.
			in.withdrawScanAlert(ctx, res.EditionID, fieldArrival)
		}
		// A cover is NOT part of the grouping decision, so collecting one here
		// does not violate the invariant this branch exists to protect. It is
		// also the whole backfill: every book catalogued before covers existed
		// picks one up on the next ordinary scan, and every book catalogued
		// before ALTERNATIVES existed gets offered its choices — with no wipe
		// and no second mechanism.
		in.coversIfNotYetOffered(ctx, d, res.EditionID)
		// Chapters are not part of the grouping decision either, and
		// CountChapters makes this a no-op for a book that already has them —
		// so this is the backfill for every book catalogued before chapters
		// were ever written.
		in.chapters(ctx, d, a, res.EditionID)
		// The runtime, RE-MEASURED. It was written once by CreateEdition and
		// never again, so a book already in the catalogue kept whatever the
		// probe said the first time it was seen — for ever. `The Monster Men` still
		// read 54h 52m against a real 27h 34m after probeMP3 was fixed,
		// because this branch updated covers and chapters and nothing else.
		//
		// Not a violation of the invariant this branch protects. A runtime is
		// a MEASUREMENT of the files, not a decision about which files are the
		// book — the same argument the cover and chapter backfills above
		// already make for themselves.
		//
		// Only from the book's own folder. From one part of a merged book this
		// would restate the whole book's runtime as that part's alone.
		if place.owns {
			in.refreshRuntime(ctx, res.EditionID, d.Dir, a)
			// From the book's own folder only, for the same reason: one part of
			// a merged book cannot speak for what the whole book holds.
			in.reportUnplayable(ctx, res.EditionID, a)
			// Same gate, same reason. A folder that merely shares this book's
			// bytes holds a different set of files, so it cannot say which of
			// them disagree with the book's name — and letting it answer would
			// let it WITHDRAW a card the book's own folder raised.
			in.reportMisfiledAuthors(ctx, res.EditionID, d.Dir, wrongAuthorFiles)
			// AND THE LANGUAGE, which never reached a catalogued book at all.
			// Its only call site was in the new-edition branch below,
			// and existingGrouping matches on content hash — so a book already
			// in the catalogue is "already known" on every scan, incremental
			// and full alike, and the check never ran on an
			// existing library. A feature unreachable from the rows it was
			// written for is not a feature.
			//
			// Belongs in this family and under the same gate: it re-states a
			// DERIVED fact about a book we already have, from that book's own
			// files, which is exactly what reportUnplayable and
			// reportMisfiledAuthors above do. A folder that merely shares this
			// book's bytes holds a different set of files and cannot speak for
			// what the book is written in.
			in.recordLanguage(ctx, d, files, res.EditionID)
			// And a placeholder series or subtitle, which nothing else on this
			// branch could ever take back. Same gate: only the book's own folder
			// can say which series it is really filed in.
			in.dropPlaceholders(ctx, d, res.EditionID)
		}
		// And only the book's own folder may re-decide it. A folder that merely
		// shares its bytes would otherwise rewrite it: the title of whichever
		// folder sorted last, both folders' files at ordinal 0.
		if (redecide || joined) && place.owns {
			stands := confirmationStands(known, a, joined, place, files)
			redecided, err := in.rederive(ctx, d, a, known, byHash, files, stands)
			if err != nil {
				return res, err
			}
			res.Rederived, res.HeldByHuman = redecided, !redecided
			// AND THE NEW STATUS. res.Status was read off the existing row a
			// few lines up, before any of this ran, and the scan report counts
			// Confirmed and NeedsReview from it — so without this a full scan
			// reports what the library WAS rather than what it just decided.
			//
			// Otherwise a full rescan that confirmed every book would report the
			// cards it had just cleared as needing review, and send a person
			// looking for cards that are not there.
			//
			// Only when the re-derive actually happened. A book a person had
			// answered keeps their status, which is the entire point of
			// HeldByHuman — overwriting it here with the engine's opinion would
			// report their decision as the engine's.
			if redecided {
				res.Status = groupingStatus(a.Disposition)
				if stands {
					res.Status = known.BookGrouping.Status
				}
				if err := in.dropVanishedMembers(ctx, known, place, files); err != nil {
					return res, err
				}
			}
		}
		if !place.owns && len(elsewhere) > 0 {
			// THIS is the half a person can answer, and it is why the other half
			// left the queue. "One file, so one book" is exactly what is not
			// true of a folder holding a different set of files — so that
			// sentence became a maintenance check
			// (contents_in_several_folders), and what stays here is the question
			// with an answer: this folder is not this book's, and one of the two
			// names is mislabeled.
			if err := in.raiseFolderAlert(ctx, res.EditionID, d, files, known, elsewhere); err != nil {
				return res, err
			}
			return res, nil
		}
		if place.owns && len(elsewhere) == 0 {
			// Nothing in this folder is filed anywhere else, so whatever a
			// sharing folder once said about this book has stopped being true.
			in.withdrawScanAlert(ctx, res.EditionID, fieldFolders)
		}
		return res, nil
	}

	// --- work and edition --------------------------------------------------
	title, sortTitle := titleFor(d)
	// The directory name, taken apart once and read from here on. Parsing it
	// twice is how two callers come to disagree about what a name says.
	named := d.BookName()
	partIndex, partCount := named.PartNumbers()
	// What the ebook says about itself, for the fields the sidecar left blank.
	// Zero for an audiobook, so every fallback below is a no-op there.
	meta := scanner.OPFTags(files)

	// The work is made from what the folder and its files say.
	subtitle, description, language, pubDate := workFieldsFromFiles(d, meta)
	work, err := in.Q.CreateWork(ctx, dbq.CreateWorkParams{
		Title: title, SortTitle: sortTitle,
		Subtitle: subtitle, Description: description, Language: language,
		OriginalPublicationDate: pubDate,
	})
	if err != nil {
		return res, fmt.Errorf("create work: %w", err)
	}
	if err := in.series(ctx, d, work.ID); err != nil {
		return res, err
	}
	if err := in.subjects(ctx, d, files, work.ID); err != nil {
		return res, err
	}

	ed, err := in.Q.CreateEdition(ctx, dbq.CreateEditionParams{
		LibraryID: in.Target.LibraryID,
		// The CONTENT's format, which is the library's in every ordinary case.
		// They differ only for a directory filed under the wrong root, and
		// there the files on disk are the fact — see contentOf.
		Format: format,
		// title/sort_title stay NULL for an ordinary single-work edition, which
		// then renders under its work's name. A collection sets them; this is
		// the only place an omnibus name can live without overwriting a work.
		Publisher: orFile(
			sidecarPtr(d, func(s *scanner.Sidecar) string { return s.Publisher }),
			meta.Publisher),
		// The same year on the EDITION. The schema keeps the two apart — when a
		// provider arrives, a 1979 novel reissued as a 2005 audiobook will have
		// both dates and they will differ. Until then this is the only one
		// stated and it goes in both places rather than in neither.
		ReleaseDate: orDate(sidecarDate(d), meta.Year),
		Language: orFile(sidecarPtr(d, scanner.StatedLanguage),
			grouping.NormalizeLanguage(meta.Language)),
		Abridged:       d.Sidecar != nil && d.Sidecar.Abridged,
		RuntimeSeconds: int32Ptr(int(summedRuntime(a) + 0.5)),
		// From the same parse the title came from. `1 - The Monster Men -
		// GraphicAudio (2007)` gives the title "The Monster Men" and the marker
		// "GraphicAudio" — which is what lets three editions of one book share
		// a title and still be told apart.
		EditionMarker: pointer.NonZero(named.Edition),
		PartIndex:     int32Ptr(partIndex),
		PartCount:     int32Ptr(partCount),
	})
	if err != nil {
		return res, fmt.Errorf("create edition: %w", err)
	}
	res.EditionID = ed.ID

	if err := in.Q.AddEditionWork(ctx, dbq.AddEditionWorkParams{
		EditionID: ed.ID, WorkID: work.ID, Ordinal: 0,
	}); err != nil {
		return res, fmt.Errorf("attach work: %w", err)
	}

	if err := in.contributors(ctx, d, files, work.ID, ed.ID); err != nil {
		return res, err
	}
	if err := in.identifiers(ctx, d, files, ed.ID); err != nil {
		return res, err
	}
	in.covers(ctx, d, ed.ID)
	in.chapters(ctx, d, a, ed.ID)
	// CreateEdition above set language from the sidecar-or-file claim. This
	// re-states it from the book's own prose where the prose disagrees, rather
	// than CreateEdition's argument being rewritten: the refresh is a no-op when
	// the value has not moved, and one derivation used by both branches cannot
	// drift the way two would.
	in.recordLanguage(ctx, d, files, ed.ID)

	// --- the grouping decision, STORED -------------------------------------
	signals, err := signalsJSON(a)
	if err != nil {
		return res, fmt.Errorf("render signals: %w", err)
	}
	g, err := in.Q.UpsertBookGrouping(ctx, dbq.UpsertBookGroupingParams{
		EditionID:  ed.ID,
		Status:     groupingStatus(a.Disposition),
		Confidence: db.Numeric(a.Confidence, 4),
		Signals:    signals,
		DecidedBy:  "auto",
	})
	if err != nil {
		return res, fmt.Errorf("write grouping: %w", err)
	}
	res.GroupingID = g.ID
	res.Status = g.Status
	res.Confidence = a.Confidence

	// Members in PLAYBACK order, taken from the assembly rather than from the
	// directory listing: the engine already natural-sorted them, and reordering
	// here would silently disagree with the confidence it computed.
	if err := in.writeMembers(ctx, g.ID, a, byHash, files); err != nil {
		return res, err
	}

	// ONE alert carrying every warning: they share a single row, so one alert
	// per warning would show the last and silently drop the others.
	if len(res.Warnings) > 0 {
		if err := in.raiseScanAlert(ctx, ed.ID, fieldScan,
			strings.Join(res.Warnings, "; ")); err != nil {
			return res, err
		}
	}
	if misfiled {
		if err := in.raiseMisfiledAlert(ctx, ed.ID, d, format, len(files)); err != nil {
			return res, err
		}
	}
	in.reportUnplayable(ctx, ed.ID, a)
	in.reportMisfiledAuthors(ctx, ed.ID, d.Dir, wrongAuthorFiles)
	return res, nil
}

// refreshRuntime re-states an already-catalogued book's runtime from its files.
//
// Best-effort and logged rather than fatal: a rescan that abandoned a whole
// library because one duration could not be written would be a worse outcome
// than a stale number. The query is a no-op when the value has not moved, so
// an unchanged library writes nothing.
func (in *Ingester) refreshRuntime(ctx context.Context, editionID pgtype.UUID, dir string, a grouping.Assembly) {
	secs := int32Ptr(int(summedRuntime(a) + 0.5))
	if secs == nil {
		// Nothing measured. Leaving the stored value alone is right: an
		// unprobed scan must not erase a runtime a probed one established.
		return
	}
	if _, err := in.Q.RefreshEditionRuntimeIfUnlocked(ctx, dbq.RefreshEditionRuntimeIfUnlockedParams{
		EditionID: editionID, RuntimeSeconds: secs,
	}); err != nil {
		in.log().Warn("ingest: could not re-measure the runtime", "dir", dir, "err", err)
	}
}

// rederive re-decides an already-catalogued book without creating anything.
//
// Everything here is DERIVED — from the files on disk and from the folder name
// — so all of it can be recomputed. What is not derived, and is never touched:
// a decision a human made, and any field they locked.
//
// Reports whether the grouping was actually re-decided. A `false` is not a
// failure: it means a person had answered this one, and their answer stands.
//
// stands keeps the stored decision in place of the new one (see
// confirmationStands). Everything else here — the members' order, the name,
// the title, the people — is still restated, because none of that is the
// question of which files are the book.
func (in *Ingester) rederive(
	ctx context.Context, d scanner.DirectoryScan, a grouping.Assembly,
	known *knownGrouping, byHash map[string]pgtype.UUID, files []scanner.MediaFile,
	stands bool,
) (bool, error) {
	signals, err := signalsJSON(a)
	if err != nil {
		return false, fmt.Errorf("render signals: %w", err)
	}
	decision := dbq.RederiveBookGroupingParams{
		EditionID:  known.BookGrouping.EditionID,
		Status:     groupingStatus(a.Disposition),
		Confidence: db.Numeric(a.Confidence, 4),
		Signals:    signals,
	}
	if stands {
		in.log().Info("ingest: a confirmed book's files are unchanged, so its confirmation stands",
			"dir", d.Dir, "would_be", decision.Status, "confidence", a.Confidence)
		decision.Status = known.BookGrouping.Status
		decision.Confidence = known.BookGrouping.Confidence
		decision.Signals = known.BookGrouping.Signals
	}
	n, err := in.Q.RederiveBookGrouping(ctx, decision)
	if err != nil {
		return false, fmt.Errorf("rederive grouping: %w", err)
	}
	// A human decided this one. Their answer outranks every signal, so nothing
	// below runs either — re-filing the members of a book somebody said was NOT
	// one book would undo the half of their answer the status does not carry.
	//
	// Except which copy a reader opens, which is not part of what they
	// answered. See refreshHeldRoles.
	if n == 0 {
		if err := in.refreshHeldRoles(ctx, known, a, byHash); err != nil {
			return false, err
		}
		return false, nil
	}

	// A decision that stands keeps its members as they were decided, roles
	// with them: the assembly that would have lowered it is the one that lost
	// sight of which copy is read — a book whose formats no longer share a name
	// comes back with every format as content, and filing numbered them as
	// parts. Only which copy is read may still improve, as for a person's
	// answer.
	if stands {
		if err := in.refreshHeldRoles(ctx, known, a, byHash); err != nil {
			return true, err
		}
	} else if err := in.writeMembers(ctx, known.BookGrouping.ID, a, byHash, files); err != nil {
		return true, err
	}

	// What the folder NAME says. The whole reason a parser change could not
	// reach an existing row.
	named := d.BookName()
	partIndex, partCount := named.PartNumbers()
	if _, err := in.Q.RefreshEditionNamingIfUnlocked(ctx, dbq.RefreshEditionNamingIfUnlockedParams{
		EditionID:     known.BookGrouping.EditionID,
		EditionMarker: pointer.NonZero(named.Edition),
		PartIndex:     int32Ptr(partIndex),
		PartCount:     int32Ptr(partCount),
	}); err != nil {
		return true, fmt.Errorf("refresh edition naming: %w", err)
	}

	// And the title, which lives on the work.
	//
	// Through the GetPrimaryWorkForEdition that already exists rather than a
	// second one of my own — a duplicate query name is a build failure, and a
	// duplicate query that COMPILED would be two answers to one question.
	workID, err := in.Q.GetPrimaryWorkForEdition(ctx, known.BookGrouping.EditionID)
	if err != nil {
		if NoRows(err) {
			return true, nil
		}
		return true, fmt.Errorf("find work for rederive: %w", err)
	}
	title, sortTitle := titleFor(d)
	if _, err := in.Q.RefreshWorkTitleIfUnlocked(ctx, dbq.RefreshWorkTitleIfUnlockedParams{
		WorkID: workID, Title: title, SortTitle: sortTitle,
	}); err != nil {
		return true, fmt.Errorf("refresh work title: %w", err)
	}

	// And the four the title's refresh left behind: the subtitle, the blurb,
	// the language and the original publication date.
	//
	// The SAME expressions the create path uses, through the same helper, so a
	// book scanned today and a book scanned last year end up with the same
	// answer from the same files. Where they differ is in what a silence means:
	// CreateWork is writing into empty columns, and this one is writing over an
	// existing record shared with the OTHER FORMAT of the same book, so a
	// quiet audiobook folder must not take the EPUB's blurb away. The statement
	// carries that rule, not this call site.
	meta := scanner.OPFTags(files)
	subtitle, description, language, pubDate := workFieldsFromFiles(d, meta)
	if _, err := in.Q.RefreshWorkFieldsFromFilesIfUnlocked(ctx, dbq.RefreshWorkFieldsFromFilesIfUnlockedParams{
		WorkID: workID, Subtitle: subtitle, Description: description,
		Language: language, OriginalPublicationDate: pubDate,
	}); err != nil {
		return true, fmt.Errorf("refresh work fields: %w", err)
	}

	// And who wrote it, which is the other thing the folder name decides.
	//
	// Without this the GraphicAudio correction reaches new books only: a
	// studio already sitting in work_contributors stays there, because an
	// upsert-only path cannot take it back out. Same shape as the title
	// and the marker above — recompute, honour the lock, write nothing when
	// nothing changed.
	if err := in.refreshContributors(ctx, d, files, workID, known.BookGrouping.EditionID); err != nil {
		return true, err
	}
	return true, nil
}

// confirmationStands says a re-derive may not take a confirmed book's
// confirmation away, because nothing about which files it is has changed.
//
// The invariant Book identity & grouping exists for: a grouping is decided once
// and kept, so moving or renaming files can never re-split a book. Re-deriving
// every automatic grouping on a full scan would break it: renamed files can
// read as two releases, and books confirmed before the press would be in the
// review queue after it, with every byte where it was.
//
// Only the same files, by content hash: none new beside the book, none gone,
// no disc folders joined, and every file hashed so the scan saw the folder
// whole. A book whose files changed is a new question and is asked again. A
// re-derive that confirms, or a book that was not confirmed, goes through.
func confirmationStands(
	known *knownGrouping, a grouping.Assembly, joined bool, p placement, files []scanner.MediaFile,
) bool {
	if known.BookGrouping.Status != "confirmed" || a.Disposition == grouping.DispositionConfirm {
		return false
	}
	if joined || len(p.vanished) > 0 {
		return false
	}
	for _, f := range files {
		if f.ContentHash == "" {
			return false
		}
	}
	return countNewPayloads(files, known.members) == 0
}

// refreshContributors restates a catalogued book's people from what is on disk.
//
// The clear-then-write that `contributors` cannot do, because the create path
// writes into an empty list and this one writes over an existing answer.
//
// EMPTY IS NOT AN ANSWER. When the recompute yields nobody, the stored list is
// left exactly as it is rather than being emptied — a sidecar that got quieter,
// a tag that stopped being read, or a bug in the parse would otherwise strip a
// book of the only authorship it has, and that loss looks identical to the
// truth. Only a list with somebody in it may replace one.
func (in *Ingester) refreshContributors(
	ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile,
	workID, editionID pgtype.UUID,
) error {
	if names := authors(d); len(names) > 0 {
		locked, err := in.Q.WorkAuthorshipIsLocked(ctx, workID)
		if err != nil {
			return fmt.Errorf("check authorship lock: %w", err)
		}
		if !locked {
			if _, err := in.Q.ClearDerivedWorkAuthorsIfUnlocked(ctx, workID); err != nil {
				return fmt.Errorf("clear derived authors: %w", err)
			}
			if err := AddAuthors(ctx, in.Q, workID, names); err != nil {
				return err
			}
		}
	}

	names := narrators(d, files)
	if len(names) == 0 {
		return nil
	}
	locked, err := in.Q.EditionNarrationIsLocked(ctx, editionID)
	if err != nil {
		return fmt.Errorf("check narration lock: %w", err)
	}
	if locked {
		return nil
	}
	if _, err := in.Q.ClearDerivedEditionNarratorsIfUnlocked(ctx, editionID); err != nil {
		return fmt.Errorf("clear derived narrators: %w", err)
	}
	if err := AddNarrators(ctx, in.Q, editionID, names); err != nil {
		return err
	}
	return nil
}

// refreshHeldRoles restates the reading copy of a book a PERSON decided.
//
// The one thing the human-held branch above is allowed to write, and the
// argument is the same one the cover, chapter and runtime backfills in the
// already-known branch make for themselves: a role is not part of what the
// person answered. They answered "are these files one book?" — membership. Which
// of several containers a reader opens is a derived presentation detail over
// that settled membership, and a person may have answered before the roles
// they would now get existed.
//
// A rescan re-derives every directory but a human-held one. Without this, a
// held book can keep an EPUB and a PDF both marked `content` — two reading
// copies, one of them wrong — with no way to fix them short of undoing the
// person's decision.
//
// Three properties keep this from being a hole in the guarantee:
//
//   - SetGroupingMemberRole is an UPDATE. It cannot add a member, so a file the
//     person excluded stays excluded.
//   - a.Roles is nil for anything but a set of format siblings, so an
//     audiobook's parts are never touched and a part can never be demoted to a
//     download.
//   - the whole refresh is abandoned unless some member ends up `content`. If
//     the assembly's read copy is a file the person removed, applying the rest
//     would leave a book whose every member is an alternate of nothing.
func (in *Ingester) refreshHeldRoles(
	ctx context.Context, known *knownGrouping, a grouping.Assembly,
	byHash map[string]pgtype.UUID,
) error {
	if a.Roles == nil {
		return nil
	}
	type target struct {
		id   pgtype.UUID
		role string
	}
	var targets []target
	seen := map[string]bool{}
	content := false
	for i, gf := range a.Ordered {
		// Deduped on content hash for the same reason writeMembers is: two
		// names for one payload arrive as two entries sharing one hash and
		// resolve to one media_files row, and the second write would land on
		// the first's row with the other's role.
		if gf.ContentHash == "" || seen[gf.ContentHash] {
			continue
		}
		seen[gf.ContentHash] = true
		// Members only. Everything else in the directory is a file this person
		// declined to include, and it is not this function's business.
		if !known.members[gf.ContentHash] {
			continue
		}
		id, ok := byHash[gf.ContentHash]
		if !ok {
			continue
		}
		role := grouping.RoleContent
		if i < len(a.Roles) && a.Roles[i] != "" {
			role = a.Roles[i]
		}
		if role == grouping.RoleContent {
			content = true
		}
		targets = append(targets, target{id: id, role: role})
	}
	if !content {
		return nil
	}
	for _, t := range targets {
		if _, err := in.Q.SetGroupingMemberRole(ctx, dbq.SetGroupingMemberRoleParams{
			GroupingID:  known.BookGrouping.ID,
			MediaFileID: t.id,
			Role:        t.role,
		}); err != nil {
			return fmt.Errorf("set held member role: %w", err)
		}
	}
	return nil
}

// writeMembers files every content file against the grouping.
//
// Shared by the create path and the re-derive path deliberately: two loops
// writing the same rows are two chances to disagree about what a book contains,
// and the whole reason re-deriving exists is that the two must agree.
//
// AddGroupingMember upserts on (grouping_id, media_file_id), so calling this
// over an existing grouping rewrites ordinals to the fresh assembly order and
// adds whatever appeared since — which is what re-deriving means.
func (in *Ingester) writeMembers(
	ctx context.Context, groupingID pgtype.UUID, a grouping.Assembly,
	byHash map[string]pgtype.UUID, files []scanner.MediaFile,
) error {
	// ONE ROW, ONE MEMBER, and `filed` is keyed on the content hash because
	// that is what a media_files row IS. Two names for one payload arrive as
	// two entries of a.Ordered sharing a hash, and byHash sends both at the
	// same row: AddGroupingMember upserts on (grouping_id, media_file_id), so
	// the second write would overwrite the first's ordinal AND its role,
	// leaving one file at ordinal 1 and no ordinal 0 in the grouping at all.
	//
	// The ordinal is a RUNNING COUNT rather than the index into a.Ordered, or
	// skipping a duplicate would leave a gap.
	filed := map[string]bool{}
	ordinal := 0
	for i, gf := range a.Ordered {
		if gf.ContentHash == "" || filed[gf.ContentHash] {
			continue
		}
		id, ok := byHash[gf.ContentHash]
		if !ok {
			continue
		}
		// The assembly's own answer where it has one. a.Roles is nil for
		// everything but a set of format siblings, and nil means all content —
		// so an audiobook's parts are unaffected and cannot be demoted.
		//
		// AddGroupingMember upserts on (grouping_id, media_file_id) and this
		// function is shared with the re-derive path, so a book already
		// catalogued as four content files is corrected in place rather than
		// only newly scanned ones. That was the trap the GraphicAudio fix hit
		// and it is not worth hitting twice.
		role := grouping.RoleContent
		if i < len(a.Roles) && a.Roles[i] != "" {
			role = a.Roles[i]
		}
		if err := in.Q.AddGroupingMember(ctx, dbq.AddGroupingMemberParams{
			GroupingID: groupingID, MediaFileID: id, Ordinal: int32(ordinal), Role: role,
		}); err != nil {
			return fmt.Errorf("add grouping member %d: %w", i, err)
		}
		filed[gf.ContentHash] = true
		ordinal++
	}

	// EVERY stored file gets a member row, whether the assembly named it or
	// not. This is not defensive tidying — it is the invariant.
	//
	// A file with a media_files row and no member row is joined to nothing:
	// ListGroupingsForContentHash cannot see it, so the next scan believes the
	// directory is new and creates a second work and a second edition for it.
	// That is not a cosmetic duplicate — it is the catalogue growing by a
	// whole library every time it is scanned, and it went unnoticed because
	// each individual scan looked like it had worked.
	//
	// It happened because two functions decided "which files are the content
	// of this directory" independently — contentOf here and Candidate in the
	// scanner — and disagreed for ebooks, which Candidate did not look at.
	// Both have been fixed. This loop makes the agreement stop being load-
	// bearing: the store is the authority on what it stored.
	//
	// Ordinals continue after the assembly's, so playback order is unchanged
	// for everything the engine did place.
	for _, f := range files {
		if f.ContentHash == "" || filed[f.ContentHash] {
			continue
		}
		id, ok := byHash[f.ContentHash]
		if !ok {
			continue
		}
		// CONTENT, deliberately, even in a directory whose other files got
		// roles. A file down here is one the assembly never saw, so there is no
		// basis for calling it an alternate of anything — and the failure this
		// loop exists to prevent is a file with no member row at all.
		if err := in.Q.AddGroupingMember(ctx, dbq.AddGroupingMemberParams{
			GroupingID: groupingID, MediaFileID: id, Ordinal: int32(ordinal), Role: grouping.RoleContent,
		}); err != nil {
			return fmt.Errorf("add unassembled grouping member %s: %w", f.RelPath, err)
		}
		filed[f.ContentHash] = true
		ordinal++
	}

	return nil
}

// raiseSplitDirectoryAlert puts a split directory in front of a person.
//
// Hung off the FIRST book's edition, because an alert needs somewhere to live
// and either of the two would serve. Which one it is attached to matters far
// less than the message naming both, which is the whole point of the change:
// "two different books (a1b2… and c3d4…)" is a fact about the database, and
// the operator cannot act on it without going and looking the ids up.
func (in *Ingester) raiseSplitDirectoryAlert(ctx context.Context, e *ErrSplitDirectory) error {
	advice := "The folder was left out of the catalogue rather than filed under one " +
		"of them — the engine cannot tell which book it is, and either guess " +
		"would put files under a title they do not belong to. Split the folder " +
		"so each book has its own, then scan again."
	if e.Discs {
		advice = "The folder holds one book on several discs, and its discs were " +
			"catalogued as books of their own. They were not joined automatically " +
			"because one of them has files outside this folder or a person's " +
			"correction, which joining would lose. Merge them from the review queue."
	}
	// The folder and its root travel with the card, so the scan that next
	// walks the root can take it back once the folder is one book or gone
	// (WithdrawSplitCardsNotRaised).
	detail, err := json.Marshal(struct {
		Message      string `json:"message"`
		Source       string `json:"source"`
		Dir          string `json:"dir"`
		RootFolderID string `json:"root_folder_id"`
	}{fmt.Sprintf("%s. %s", e.Error(), advice), "scanner", e.Dir, db.UUIDString(in.Target.RootFolderID)})
	if err != nil {
		return err
	}
	if _, err := in.Q.RaiseMetadataAlert(ctx, dbq.RaiseMetadataAlertParams{
		LibraryID:  in.Target.LibraryID,
		EntityKind: "edition",
		EntityID:   e.EditionID,
		FieldName:  "grouping",
		Kind:       "split_directory",
		Severity:   "warning",
		Detail:     detail,
	}); err != nil {
		return fmt.Errorf("raise split directory alert: %w", err)
	}
	return nil
}

// One payload filed under several folder names is NOT a review card, and used
// to be one. The sentence it raised was true — there is one file, so there is
// one book, and the other names promise books the operator does not have — but
// a review card asks a question a person ANSWERS, and there is no answer to
// give here: only a download to go and look at. Contents spanning different folders
// are common, so they were unanswerable cards in a queue that was otherwise
// emptying.
//
// It is now a maintenance check instead — `contents_in_several_folders` in
// internal/api/integrity.go, marked housekeeping because a number there is a
// fact about the disk rather than a defect. `elsewhere` is still gathered above: it
// feeds raiseFolderAlert, which asks a genuinely different question.

// keepForAutoMerge picks the side of a proven duplicate an automatic merge
// keeps: the one carrying a person's correction, because the other side's
// record is deleted and a corrected title or series cannot be re-derived from
// the files. Neither corrected, the left as before; both corrected, no merge
// (ok=false). The same rung survivorBook has, asked through the same
// edition_hand_edited, so the two merges cannot disagree about what counts.
func (in *Ingester) keepForAutoMerge(ctx context.Context, row dbq.GroupingReconciliation) (pgtype.UUID, bool, error) {
	left, err := in.Q.GroupingHandEdited(ctx, row.LeftID)
	if err != nil {
		return pgtype.UUID{}, false, fmt.Errorf("check corrections: %w", err)
	}
	right, err := in.Q.GroupingHandEdited(ctx, row.RightID)
	if err != nil {
		return pgtype.UUID{}, false, fmt.Errorf("check corrections: %w", err)
	}
	switch {
	case left && right:
		return pgtype.UUID{}, false, nil
	case right:
		return row.RightID, true, nil
	default:
		return row.LeftID, true, nil
	}
}

// Reconcile records what two ingested directories are to each other.
//
// It writes a row for EVERY relation including an automatic one, so the ledger
// answers "why is this one book?" later. A `distinct` verdict raises nothing —
// the pair was never a question — and CLOSES any card still open for the pair,
// because a card raised under an older rule, or about files that have since
// changed, is otherwise open for ever.
// Returns the grouping id an automatic merge ABSORBED, or the zero UUID. The
// caller needs it: after a merge that id references nothing, and any later pair
// still pointing at it will fail on a foreign key.
func (in *Ingester) Reconcile(ctx context.Context, a, b Result, p grouping.Proposal) (pgtype.UUID, error) {
	if !a.GroupingID.Valid || !b.GroupingID.Valid {
		return pgtype.UUID{}, nil
	}
	// The same grouping is not a pair.
	//
	// Two directories resolve to ONE grouping whenever identity has already
	// merged them — identical content hashes, or a matching audio-stream
	// fingerprint. There is nothing left to reconcile at that point: the
	// question "are these the same book?" has been answered by them being the
	// same book.
	//
	// Without this the pair reached ProposeReconciliation, where LEAST and
	// GREATEST of one id are equal and the CHECK (left_id < right_id) rejects
	// the row. That was dozens of failed inserts per scan, mostly
	// in ebook libraries, where duplicate files are common — each
	// one a ledger entry silently not written, and each one an error attached
	// to a scan that otherwise reported success.
	if a.GroupingID == b.GroupingID {
		return pgtype.UUID{}, nil
	}
	// No longer a question: take back the card if one is open.
	//
	// When the engine stops asking about a kind of pair, the cards it already
	// raised for that kind would otherwise stay open, each printing its old
	// evidence. A rule that changes has to be able to close what the old rule
	// opened, or every improvement to the engine leaves its mistakes behind.
	if p.Relation == grouping.RelationDistinct || len(p.Paired) == 0 {
		if _, err := in.Q.WithdrawReconciliation(ctx, dbq.WithdrawReconciliationParams{
			GroupingA: a.GroupingID, GroupingB: b.GroupingID,
		}); err != nil {
			return pgtype.UUID{}, fmt.Errorf("withdraw reconciliation: %w", err)
		}
		return pgtype.UUID{}, nil
	}
	// ALREADY ONE WORK, so there is nothing left to propose.
	//
	// Without this the ledger grows on every scan, and only for the relation
	// this one is about. The open-pair unique index is partial — `WHERE
	// resolved_at IS NULL` — so ProposeReconciliation conflicts with an OPEN
	// row and inserts a fresh one beside a RESOLVED one. For `same` that can
	// never happen twice: the merge deletes the losing edition and the pair
	// stops existing. A variant link deletes nothing, both editions survive,
	// and both come back on the next walk — so every full rescan appended
	// another resolved row per cross-format pair, for ever.
	//
	// Asked here rather than inside linkAsVariant, which already returns early
	// on the same condition: by the time it is reached the row has been written
	// and resolved, so the cheap exit is before the INSERT, not after it.
	if p.Relation == grouping.RelationVariant {
		same, err := in.shareOneWork(ctx, a.EditionID, b.EditionID)
		if err != nil {
			return pgtype.UUID{}, err
		}
		if same {
			// And the card an older rule raised for it is answered: they are
			// one work, which is what a variant link would have made them.
			// Without this the early return left it open for ever — All
			// Systems Red and its Dramatized Adaptation, one work since a
			// provider match, still asked about on the Review page.
			if _, err := in.Q.SettleOpenPairAsOneWork(ctx, dbq.SettleOpenPairAsOneWorkParams{
				GroupingA: a.GroupingID, GroupingB: b.GroupingID,
			}); err != nil {
				return pgtype.UUID{}, fmt.Errorf("settle a pair already one work: %w", err)
			}
			return pgtype.UUID{}, nil
		}
	}
	// A PERSON'S ANSWER STANDS AGAINST AN AUTOMATIC LINK. Two copies
	// of one title by one author are linked without asking, and somebody may
	// already have looked at that pair and said they are different books. A
	// resolved row does not stop ProposeReconciliation writing a fresh one, so
	// without this the next scan would link what a person kept apart.
	//
	// Nothing is proposed at all, rather than a card: the question was asked
	// and answered.
	if p.Auto && p.Relation == grouping.RelationVariant {
		ruled, err := in.Q.PersonRuledOnPair(ctx, dbq.PersonRuledOnPairParams{
			GroupingA: a.GroupingID, GroupingB: b.GroupingID,
		})
		if err != nil && !NoRows(err) {
			return pgtype.UUID{}, fmt.Errorf("read a person's ruling on the pair: %w", err)
		}
		if ruled != "" && ruled != string(grouping.RelationVariant) {
			return pgtype.UUID{}, nil
		}
	}
	evidence, err := evidenceJSON(p)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("render evidence: %w", err)
	}
	// GroupingA/GroupingB rather than left/right: the query normalises the pair
	// with LEAST/GREATEST, so these cannot be passed the wrong way round.
	row, err := in.Q.ProposeReconciliation(ctx, dbq.ProposeReconciliationParams{
		GroupingA:  a.GroupingID,
		GroupingB:  b.GroupingID,
		Proposed:   string(p.Relation),
		Confidence: db.Numeric(p.Confidence, 4),
		Evidence:   evidence,
	})
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("propose reconciliation: %w", err)
	}
	// A PROVEN pair is not a question. p.Auto is set only when every file
	// matched its counterpart in order on a complete file list, which is a fact
	// rather than an inference — leaving it in the queue asks an operator to
	// confirm something the engine already established, and most collision
	// groups are exactly that.
	//
	// The row is still written and still resolved, never skipped: a decision
	// the engine made without asking is still a decision, and the ledger is
	// what answers "why is this one book?" afterwards.
	if p.Auto && in.Applier != nil {
		keep, ok, err := in.keepForAutoMerge(ctx, row)
		if err != nil {
			return pgtype.UUID{}, err
		}
		if !ok {
			// Both records carry a person's correction, and merging would
			// delete one of them. The pair stays open: it is exactly the
			// decision the queue exists for.
			return pgtype.UUID{}, nil
		}
		applied, err := in.Applier.Apply(ctx, row.ID, p.Relation, keep, "auto", pgtype.UUID{})
		if err != nil {
			// A merge that cannot be applied — somebody is reading the losing
			// edition — leaves the pair OPEN for a human rather than failing
			// the scan. The queue is the right place for a decision the engine
			// is not allowed to make.
			return pgtype.UUID{}, in.raiseScanAlert(ctx, a.EditionID, fieldReconcile,
				fmt.Sprintf("automatic merge deferred to review: %v", err))
		}
		// WHICH GROUPING NO LONGER EXISTS, reported so the caller can stop
		// pointing later pairs at it.
		//
		// A merge removes the losing edition, book_groupings cascades from it,
		// and grouping_reconciliations cascades from that. So after this the
		// absorbed id references nothing — and Stage B holds ids captured
		// before any of this ran. The Monster Men has three directories and therefore
		// three pairs; merging the second into the first left the third pair
		// pointing at a grouping that had just been deleted, and the INSERT
		// failed on a foreign key. Four such failures in one scan.
		if applied.MembersAbsorbed {
			if applied.KeptGrouping == row.LeftID {
				return row.RightID, nil
			}
			return row.LeftID, nil
		}
	}
	return pgtype.UUID{}, nil
}

// ---------------------------------------------------------------- helpers

// contributors records the people, split by what they attach to.
//
// There is no early return on a missing sidecar: BOTH lists have a second
// source — the folder the book was filed under, and the composer tag — and
// bailing out here would throw away a directory's only statement of either.
func (in *Ingester) contributors(ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile, workID, editionID pgtype.UUID) error {
	// Authors hang off the WORK, narrators off the EDITION. Two tables because
	// they attach to different things: authorship is a property of the book,
	// narration a property of the recording. The same person can hold both
	// with one identity and nothing to reconcile.
	if err := AddAuthors(ctx, in.Q, workID, authors(d)); err != nil {
		return err
	}
	return AddNarrators(ctx, in.Q, editionID, narrators(d, files))
}

// authors is who wrote the book, with the sidecar's own mistake taken back out.
//
// The sidecar is a CLAIM (see scanner.Sidecar), and this is the claim it gets
// wrong in a way that shows on the shelf. `1 - The Monster Men - GraphicAudio (2007)`
// is catalogued with `authors: ["GraphicAudio"]`, because Audiobookshelf split
// that directory name the same way we do and read what followed the last " - "
// as a person. GraphicAudio is a studio. It sat in the catalogue
// beside Edgar Rice Burroughs as though it had written the book.
//
// Two rules, and neither of them invents anybody:
//
//   - An author the EDITION VOCABULARY recognises is not a person — it is the
//     decoration ParseName lifts off the folder, arriving by a second route.
//     Checked against a real catalogue rather than assumed: across its
//     author names the vocabulary matches only studio names such as
//     GraphicAudio.
//   - When that leaves nothing — or the sidecar named nobody to begin with —
//     fall back to the folder the book was FILED under. Three books in the
//     library have no other source for it: The Call of the Wild, The Story Girl and
//     The Blue Castle are all authorless today, and all three are filed under the
//     author who wrote them.
//
// A FILL, not an override, WHERE THE TWO ARE TALKING ABOUT THE SAME PERSON. A
// sidecar naming a real person keeps them even where the folder spells them
// differently — the sidecar has a metadata provider behind it and the folder
// has whatever the operator typed. But see credits: a sidecar naming somebody
// ELSE entirely is a third case, and it does not win.
func authors(d scanner.DirectoryScan) []string {
	stand, _ := credits(d)
	return stand
}

// firstAuthor is the book's first credited author, or "" when none stands.
func firstAuthor(d scanner.DirectoryScan) string {
	if a := authors(d); len(a) > 0 {
		return a[0]
	}
	return ""
}

// credits settles the authors of a book against the tree it is filed under,
// and reports whom the tree overruled.
//
// A narrator must not become an author. Riley Shaw, Arthur Conan Doyle's NARRATOR,
// would hold a card of his own, credited with The Valley of Fear, because a real
// `The Valley of Fear/metadata.json` says, verbatim:
//
//	"authors": ["Riley Shaw"], "narrators": []
//
// Audiobookshelf mapped the MP3 `artist` tag into `authors`, and on an
// audiobook rip that tag is the narrator or the studio. The sidecar is simply
// WRONG, so it cannot have the decision alone.
//
// Grounded in a real audiobook library's sidecars, not assumed. Nearly all
// agree with the directory they sit beneath. The few that disagree split
// cleanly in two, and the split is what this function is built on:
//
//	Arthur Conan Doyle        │ Riley Shaw           │ narrators: []      │ WRONG
//	Jack London        │ Morgan Blake           │ narrators: []      │ WRONG
//	John Cooke    │ John Esten Cooke   │ Ira Lowe    │ better
//	John Cooke    │ John Esten Cooke   │ Sol Bennett         │ better
//	Harriet Stowe       │ Harriet E. Beecher Stowe │ Dana Brooks     │ better
//	Edgar Rice Burroughs  │ GraphicAudio          │ narrators: []      │ studio
//
// So: THE TREE DECIDES WHO, THE SIDECAR DECIDES SPELLING. Where anybody in the
// sidecar could be the person the book is filed under, the sidecar's whole list
// stands — it carries the middle names the folder drops, and co-authors the
// folder cannot hold. Where NOBODY in it could be, it is discussing somebody
// else and the folder is read instead.
//
// (GraphicAudio never reaches that test: the edition vocabulary above drops it
// first.)
//
// The overruled names are returned rather than dropped, because they are
// evidence: see narrators, which takes them as a last resort.
func credits(d scanner.DirectoryScan) (stand, overruled []string) {
	var sidecar []string
	if d.Sidecar != nil {
		// The directory's own marker as well as the vocabulary, because a
		// [bracketed] edition is taken on its position rather than its words
		// and can therefore be something the word list has never heard of.
		edition := d.BookName().Edition
		for _, name := range grouping.SplitPeople(d.Sidecar.Authors) {
			n := strings.TrimSpace(name)
			// Audiobookshelf also copies a collection's folder name into
			// its authors: the collection is not a person.
			if n == "" || grouping.IsEdition(n) || filenameShaped(n) ||
				(edition != "" && strings.EqualFold(n, edition)) ||
				(d.CollectionName() != "" && grouping.SamePerson(n, d.CollectionName())) {
				continue
			}
			sidecar = append(sidecar, n)
		}
	}

	filed := d.FiledAuthor()
	if len(sidecar) == 0 {
		// Nothing stated, so the folder is the only source there is. A
		// one-segment path has no author segment and stays authorless, which
		// is why this can still return nothing.
		if filed != "" {
			return []string{filed}, nil
		}
		// Under a collection the folder names nobody, and the files' own
		// ARTIST is the author they state.
		if d.CollectionTop {
			return d.TagAuthors(), nil
		}
		return nil, nil
	}
	// A folder that is itself filename-shaped has no standing to overrule
	// anybody — "Maurice Leblanc, Alexander Teixeira de Mattos - translator" is the kind of
	// directory name a download leaves behind.
	if filed == "" || filenameShaped(filed) || grouping.NormalizePerson(filed) == "" {
		return sidecar, nil
	}
	if agreesWithFolderAuthor(filed, sidecar) {
		return sidecar, nil
	}
	return []string{filed}, sidecar
}

// filenameShaped asks whether a name is really a filename.
//
// `Mark Twain/Roughing It/metadata.json` states its author as
// "Twain, Mark - Tom Sawyer 05" — a series and a volume number
// welded to a name. His other three sidecars say "Mark Twain" cleanly.
//
// NormalizePerson cannot rescue this one, and deliberately: it declines to
// invert "Surname, Rest" when the tail contains a "-", which is what keeps
// "Maurice Leblanc, Alexander Teixeira de Mattos - translator" from becoming one person with the
// translator inside. So the string survives whole and normalises to
// `twainmarktomsawyer05` — which is the sort_name UpsertPersonByName
// MATCHES ON, so one author would become two rows, one of them sorted under a
// name that is not theirs.
//
// A digit or a " - " separator. Neither belongs in a person's name, and both
// are how a filename announces itself.
func filenameShaped(name string) bool {
	if strings.Contains(name, " - ") {
		return true
	}
	return strings.ContainsFunc(name, unicode.IsDigit)
}

// narrators is the sidecar's list, or the composer tag when it has none.
//
// TCOM is the narrator in every audiobook tagger seen in the wild — the
// scanner's own comment on Tags.Composer says so — and nothing read it. Most mp3
// directories carry one, and some of those have no narrator in their sidecar
// at all. So this fills the books that lack one; it does not rewrite the
// rest.
//
// Fill, not override, like everything else here: a stated
// narrator is a claim about the recording and the tag is a guess about the
// same thing, and where they disagree the sidecar has a provider behind it.
//
// The FIRST file only. A chapter-split rip repeats the same composer in all
// 416 of its files, so reading past the first buys nothing.
//
// Both sources go through grouping.SplitPeople: "Charles Darwin/Taylor
// Quinn/Alex Rowe" is three narrators, not one.
// LAST OF ALL, whoever the sidecar called an author and the tree overruled.
// Riley Shaw is not Arthur Conan Doyle's co-author and he is not nobody —
// he read the book. A name arriving through the `artist` tag of an audiobook
// with no narrator stated anywhere is, in practice, the narrator, and
// throwing it away to be safe would discard the one true thing the bad sidecar
// said. Behind the composer tag rather than in front of it: TCOM is a claim
// about the recording, and this is an inference about a claim about a person.
func narrators(d scanner.DirectoryScan, files []scanner.MediaFile) []string {
	if d.Sidecar != nil {
		if names := grouping.SplitPeople(d.Sidecar.Narrators); len(names) > 0 {
			return names
		}
	}
	for _, f := range files {
		if names := grouping.SplitPeople([]string{f.Tags.Composer}); len(names) > 0 {
			return names
		}
	}
	_, overruled := credits(d)
	return overruled
}

// PeopleWriter is what writing a book's people needs.
type PeopleWriter interface {
	UpsertPersonByName(context.Context, dbq.UpsertPersonByNameParams) (dbq.UpsertPersonByNameRow, error)
	AddWorkContributor(context.Context, dbq.AddWorkContributorParams) error
	AddEditionContributor(context.Context, dbq.AddEditionContributorParams) error
}

// PersonByName is the people row for a name, made if there is none.
//
// ONE WAY IN, as PlaceInSeries is for series: a scan, a typed correction and a
// provider's credit all land a name on the same row. sort_name is the
// normalised key the upsert matches on. Using the engine's normaliser rather
// than a second one here is what makes "Burroughs, Edgar Rice" and "Edgar Rice
// Burroughs" land on one row — files' own metadata uses both spellings,
// sometimes for the same person.
func PersonByName(ctx context.Context, q PeopleWriter, name string) (pgtype.UUID, error) {
	name = strings.TrimSpace(name)
	row, err := q.UpsertPersonByName(ctx, dbq.UpsertPersonByNameParams{
		Name: name, SortName: grouping.NormalizePerson(name),
	})
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("upsert person %q: %w", name, err)
	}
	return row.ID, nil
}

// AddAuthors attaches people to the work as its authors, in the order given.
// Clearing the old list first is the caller's, because the clears differ: a
// scan clears only what it derived, a correction everything.
func AddAuthors(ctx context.Context, q PeopleWriter, workID pgtype.UUID, names []string) error {
	for i, name := range names {
		p, err := PersonByName(ctx, q, name)
		if err != nil {
			return err
		}
		if err := q.AddWorkContributor(ctx, dbq.AddWorkContributorParams{
			WorkID: workID, PersonID: p, Role: "author", Ordinal: int32(i),
		}); err != nil {
			return fmt.Errorf("add author %q: %w", name, err)
		}
	}
	return nil
}

// AddNarrators attaches people to the edition as its narrators, in order:
// narration belongs to the recording, authorship to the book.
func AddNarrators(ctx context.Context, q PeopleWriter, editionID pgtype.UUID, names []string) error {
	for i, name := range names {
		p, err := PersonByName(ctx, q, name)
		if err != nil {
			return err
		}
		if err := q.AddEditionContributor(ctx, dbq.AddEditionContributorParams{
			EditionID: editionID, PersonID: p, Role: "narrator", Ordinal: int32(i),
		}); err != nil {
			return fmt.Errorf("add narrator %q: %w", name, err)
		}
	}
	return nil
}

// subjects records what the book is about, from every source that says so.
//
// Four of them, and they are not interchangeable. The sidecar's `tags` are
// Audible's own taxonomy and the cleanest thing here: "First Contact",
// "Dystopian". Its `genres` mix several vocabularies that disagree with each
// other. An EPUB's
// dc:subject and an mp3's TCON are whatever the packager typed.
//
// All of it is stored VERBATIM with its source attached, and none of it is
// mapped onto a vocabulary. Real sidecars mix Audible categories, BISAC-like
// strings, free Calibre tags and other languages, and no mapping is honest
// across them.
func (in *Ingester) subjects(ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile, workID pgtype.UUID) error {
	type labelled struct{ label, kind string }
	var want []labelled
	if d.Sidecar != nil {
		for _, g := range d.Sidecar.Genres {
			want = append(want, labelled{g, "genre"})
		}
		for _, t := range d.Sidecar.Tags {
			want = append(want, labelled{t, "tag"})
		}
	}
	for _, sub := range scanner.OPFTags(files).Subjects {
		want = append(want, labelled{sub, "genre"})
	}
	// The FIRST audio file's genre frame. A chapter-split rip repeats it across
	// all 416 files.
	for _, f := range files {
		if g := strings.TrimSpace(f.Tags.Genre); g != "" {
			want = append(want, labelled{g, "genre"})
			break
		}
	}

	// Deduplicated on the KEY, not the label, so "FICTION" arriving from a tag
	// after "Fiction" from the sidecar is one subject rather than a second
	// upsert that resolves to the same row.
	seen := map[labelled]bool{}
	for _, w := range want {
		key := grouping.NormalizeSubject(w.label)
		// A label that normalises to nothing is punctuation, not a subject.
		if key == "" || seen[labelled{key, w.kind}] {
			continue
		}
		seen[labelled{key, w.kind}] = true

		row, err := in.Q.UpsertSubject(ctx, dbq.UpsertSubjectParams{
			Label: strings.TrimSpace(w.label), SortLabel: key, Kind: w.kind,
		})
		if err != nil {
			return fmt.Errorf("upsert subject %q: %w", w.label, err)
		}
		if err := in.Q.AddWorkSubject(ctx, dbq.AddWorkSubjectParams{
			WorkID: workID, SubjectID: row.ID, SourceKind: "filetag",
		}); err != nil {
			return fmt.Errorf("attach subject %q: %w", w.label, err)
		}
	}
	return nil
}

// sidecarDate is the sidecar's stated publication year, or no date.
// orDate is orFile for a date.
func orDate(sidecar pgtype.Date, fileYear string) pgtype.Date {
	if sidecar.Valid {
		return sidecar
	}
	return publicationYear(fileYear)
}

func sidecarDate(d scanner.DirectoryScan) pgtype.Date {
	if d.Sidecar == nil {
		return pgtype.Date{}
	}
	return publicationYear(d.Sidecar.Year)
}

// series places a work in the series its directory is filed under.
//
// A WORK and not an edition, because series membership is a property of the
// book rather than of one recording of it: the audiobook and the EPUB of
// The Polish Jew are both book 7 of Romans Nationaux.
//
// Every series it is in, not just one: `Through the Looking-Glass` is book 2
// of the Alice and number 128 of the SF
// Masterworks imprint, and the sidecar states both.
//
// Silent when neither the sidecar nor the path offers one — see
// scanner.SeriesEntries.
func (in *Ingester) series(ctx context.Context, d scanner.DirectoryScan, workID pgtype.UUID) error {
	for _, e := range d.SeriesEntries() {
		if err := PlaceInSeries(ctx, in.Q, workID, e.Name, e.Position); err != nil {
			return fmt.Errorf("place %q: %w", d.Dir, err)
		}
	}
	return nil
}

// SeriesWriter is what placing a work in a series needs.
type SeriesWriter interface {
	UpsertSeriesByName(context.Context, dbq.UpsertSeriesByNameParams) (dbq.Series, error)
	AddWorkSeries(context.Context, dbq.AddWorkSeriesParams) error
}

// PlaceInSeries files a work in a series at a position.
//
// ONE WAY IN, for every source that knows a series: a scan reading the folder,
// and the provider lookup filling what the folder could not. Two copies of this
// would disagree about the series key or the sort projection, and one series
// would show twice.
func PlaceInSeries(ctx context.Context, q SeriesWriter, workID pgtype.UUID, name, position string) error {
	// sort_name is the normalised KEY, not a display string — the same
	// convention person() follows, and what the unique index is on.
	row, err := q.UpsertSeriesByName(ctx, dbq.UpsertSeriesByNameParams{
		Name: name, SortName: grouping.NormalizeTitle(name),
	})
	if err != nil {
		return fmt.Errorf("upsert series %q: %w", name, err)
	}
	arg := dbq.AddWorkSeriesParams{WorkID: workID, SeriesID: row.ID, Position: position}
	// position_sort stays NULL when the position has no numeric projection. A
	// book with no position at all, or one numbered '下', sorts after the
	// numbered ones rather than in front of book 1.
	if f, ok := grouping.PositionSort(position); ok {
		arg.PositionSort = db.Numeric(f, 3)
	}
	if err := q.AddWorkSeries(ctx, arg); err != nil {
		return fmt.Errorf("add to series %q: %w", name, err)
	}
	return nil
}

func (in *Ingester) identifiers(ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile, editionID pgtype.UUID) error {
	claimed := map[string]string{}
	if d.Sidecar != nil {
		claimed["asin"] = strings.TrimSpace(d.Sidecar.ASIN)
		claimed["isbn"] = strings.TrimSpace(d.Sidecar.ISBN)
	}
	// The ebook's own package document, where the sidecar named no ISBN. About
	// half of EPUBs carry one that really is an ISBN — the other
	// identifiers are uuids, DOIs and Calibre row ids, and scanner.asISBN has
	// already thrown those away.
	//
	// FIRST ONLY. An OPF may list several, and the later ones are routinely the
	// print edition or a series identifier rather than this file's.
	if claimed["isbn"] == "" {
		if isbns := scanner.OPFTags(files).ISBNs; len(isbns) > 0 {
			claimed["isbn"] = isbns[0]
		}
	}
	// Then every identifier whose KIND an OPF states — Goodreads, OpenLibrary,
	// Google Books, ASIN — from the package inside the EPUB, then from a
	// standalone Calibre OPF beside the book. Each fills only a scheme nothing
	// earlier claimed, in that order of trust: the file's own package travels
	// with the bytes, a standalone one describes whatever copy Calibre last
	// saw in this folder.
	//
	// ISBNs from the standalone file included, which the embedded check above
	// never reached: about a third of standalone OPFs carry an ISBN.
	sources := []scanner.Tags{scanner.OPFTags(files)}
	if pkg := d.Package(); pkg != nil {
		sources = append(sources, *pkg)
	}
	for _, src := range sources {
		for _, id := range src.Identifiers {
			field := id.Scheme
			if field == "isbn10" || field == "isbn13" {
				field = "isbn"
			}
			if claimed[field] == "" {
				claimed[field] = id.Value
			}
		}
	}

	for field, value := range claimed {
		if value == "" {
			continue
		}
		scheme := identifierScheme(field, value)
		// SETTLED ALREADY: Hardcover says this identifier is another
		// book's, or no book's in this library, or the copy of this book holding
		// it is the one that keeps it. The file still carries it, so
		// without this every scan would claim it again and raise the card the
		// settling withdrew.
		refused, err := in.Q.IdentifierRefused(ctx, dbq.IdentifierRefusedParams{
			EditionID: editionID, Scheme: scheme, Value: value,
		})
		if err != nil {
			return fmt.Errorf("read identifier verdict %s: %w", scheme, err)
		}
		if refused {
			continue
		}
		// Returns whoever owns this (scheme, value) — us, or another edition.
		// It cannot raise a unique violation any more, and that matters: the
		// previous version let the violation happen and then tried to write an
		// alert about it, on a transaction Postgres had already aborted. Every
		// such directory failed with 25P02 and reported that instead of the
		// collision it was trying to describe.
		owner, err := in.Q.AddEditionIdentifier(ctx, dbq.AddEditionIdentifierParams{
			EditionID: editionID, Scheme: scheme, Value: value,
		})
		if err != nil {
			return fmt.Errorf("add identifier %s: %w", scheme, err)
		}
		if owner != editionID {
			// ANOTHER COPY OF THIS BOOK holds it — its audiobook or ebook, or a
			// second copy the one-copy pass settles. Nothing for a person.
			shared, err := in.Q.EditionsShareWork(ctx, dbq.EditionsShareWorkParams{A: editionID, B: owner})
			if err != nil {
				return fmt.Errorf("compare identifier %s's editions: %w", scheme, err)
			}
			if shared {
				continue
			}
			// One identifier now names two editions. Loud, because real
			// libraries are full of this — and NOT an abort, because one bad
			// ASIN must not stop a library scan.
			//
			// Safe to write now: nothing failed, so the transaction is alive.
			// Per SCHEME, so a colliding ISBN and a colliding ASIN on one
			// edition are two alerts rather than one that keeps replacing
			// itself. Not per VALUE: an edition's isbn13 is one fact about it,
			// and a row per value would grow a card every time a bad sidecar
			// offered a different wrong number.
			if err := in.raiseScanAlert(ctx, editionID, fieldIdentifier+":"+scheme,
				fmt.Sprintf("identifier %s=%s already names another edition", scheme, value)); err != nil {
				return err
			}
		}
	}
	return nil
}

// contentOf decides which files are this directory's book, and what it is.
//
// The library's own format wins whenever the directory holds anything of it.
// That order matters and is not symmetric: an audiobook routinely ships with a
// bonus PDF, and a directory of 30 mp3s plus one PDF is an audiobook by any
// reading. Preferring the library keeps that ordinary case ordinary.
//
// The fallback is for the case the library's format finds NOTHING: skipping
// such a directory would leave a book the operator owns absent from the
// catalogue with nothing on screen to say so, as with mp3 files in an ebook
// library. A book in the wrong place is still a book; the filing error is
// worth an alert, not a disappearance.
func contentOf(d scanner.DirectoryScan, libraryFormat string) (files []scanner.MediaFile, format string, misfiled bool) {
	mine, theirs := d.Audio, d.Ebooks
	myFormat, theirFormat := "audiobook", "ebook"
	if libraryFormat == "ebook" {
		mine, theirs = d.Ebooks, d.Audio
		myFormat, theirFormat = "ebook", "audiobook"
	}
	if len(mine) > 0 {
		return mine, myFormat, false
	}
	if len(theirs) > 0 {
		return theirs, theirFormat, true
	}
	return nil, myFormat, false
}

// raiseMisfiledAlert says a book is catalogued but filed under the wrong root.
//
// Its own kind rather than the generic scan_warning, because this one has an
// action attached: move the directory. A reader who can only see "scan warning"
// has to open the detail to find out whether anything is expected of them.
func (in *Ingester) raiseMisfiledAlert(ctx context.Context, editionID pgtype.UUID, d scanner.DirectoryScan, format string, n int) error {
	article := "an ebook"
	if format == "audiobook" {
		article = "an audiobook"
	}
	// The FOLDER is named, and it is the whole point of the message: the fix is
	// a filing job on disk, and an operator cannot do one without being told
	// which directory. Same reason the grouping cards carry their path.
	detail, err := jsonDetail(fmt.Sprintf(
		"%q holds %d %s files but sits in a %s library. It is catalogued as %s — move the folder under %s root to file it properly.",
		d.Dir, n, format, in.Target.Format, article, article))
	if err != nil {
		return err
	}
	if _, err := in.Q.RaiseMetadataAlert(ctx, dbq.RaiseMetadataAlertParams{
		LibraryID:  in.Target.LibraryID,
		EntityKind: "edition",
		EntityID:   editionID,
		// Named, unlike scan_warning's empty field: the review queue shows the
		// field, and "format" is the thing the operator is being asked about.
		FieldName: "format",
		Kind:      "misfiled_format",
		Severity:  "warning",
		Detail:    detail,
	}); err != nil {
		return fmt.Errorf("raise misfiled alert: %w", err)
	}
	return nil
}

// raiseScanAlert files a scan-time observation against the edition.
//
// kind is deliberately a free string in the schema; 'scan_warning' is the
// generic one. Detectors that name a specific condition — such as
// author_provenance_mismatch, which fires on the rare EPUB by somebody
// else entirely — belong to the metadata subsystem and use their own
// kind.
// Which CLAIM a scan_warning is making. metadata_alerts_open_unique allows one
// unresolved alert per (entity_kind, entity_id, field_name, kind), so every
// scan_warning raised with field_name "" shared a single row per edition — and
// five unrelated claims were doing exactly that, each overwriting the last.
//
// Sharing a slot, each claim would overwrite the last, so hundreds of
// identifier collisions would show as a handful of alerts with nothing to say
// the rest were lost.
//
// A claim needs its own slot for two reasons. It has to survive beside the
// others, and it has to be WITHDRAWABLE — the engine can only take back "these
// files appeared beside an already-decided book" if that sentence has an
// address of its own.
const (
	fieldArrival = "grouping_members"
	// Files in the folder that hold no audio the app can read. Its own slot so
	// it survives beside the other claims and can be withdrawn on its own.
	fieldUnplayable = "unplayable"
	fieldScan       = "scan"
	fieldReconcile  = "reconciliation"
	fieldLanguage   = "language"
	fieldIdentifier = "identifier" // suffixed with the scheme
	// Files whose OWN metadata names a different AUTHOR than the folder they
	// sit in. SUFFIXED WITH THE FOLDER, exactly as identifier is suffixed with
	// its scheme, and for this reason:
	// content_hash is unique, so one payload reached from two folders is ONE
	// edition. An edition-scoped key would let the two folders fight over a
	// single row — `L. M. Montgomery/Anne of Avonlea` raises because the file says
	// Burroughs, `Edgar Rice Burroughs/The Monster Men` withdraws because it agrees, and
	// round again on every scan. Each folder owns its own claim.
	fieldAuthorProvenance = "author_provenance"
	kindScanWarning       = "scan_warning"
	// A kind of its own rather than another scan_warning: the card has its own
	// headline in the web client, and "this file is by a different author" is a
	// different question from "something to look at". metadata_alerts.kind is
	// deliberately unconstrained precisely so a new detector ships with
	// its kind and no migration.
	kindAuthorProvenance = "author_provenance_mismatch"
)

// authorProvenanceField keys the claim to the FOLDER that made it, so two
// folders holding one payload cannot withdraw each other's cards.
func authorProvenanceField(dir string) string {
	return fieldAuthorProvenance + ":" + dir
}

// reportUnplayable says which files in this folder hold no audio.
//
// The other half of grouping's ejection, and the reason ejecting is not the
// same as hiding: those files stay catalogued under RoleUnplayable and stay on
// the book's page, and this is where the operator hears about them — once, in a
// sentence, instead of being asked whether seventeen files are one book.
//
// ONE alert carrying every name, withdrawn when the folder no longer has any:
// a claim the engine can raise and cannot lower is a claim that accumulates.
//
// Best-effort. A book catalogued without its note is worth more than a scan
// abandoned over one.
func (in *Ingester) reportUnplayable(ctx context.Context, editionID pgtype.UUID, a grouping.Assembly) {
	broken := a.Unplayable
	if len(broken) == 0 {
		broken = a.NothingPlays
	}
	if len(broken) == 0 {
		in.withdrawScanAlert(ctx, editionID, fieldUnplayable)
		return
	}
	names := make([]string, 0, len(broken))
	for _, f := range broken {
		names = append(names, fmt.Sprintf("%q", filepath.Base(f.Path)))
	}
	// Sorted, so rescanning does not rewrite the same alert in another order.
	sort.Strings(names)

	text := fmt.Sprintf(
		"%d file(s) here hold no audio that can be read, and were left out of the book: %s. "+
			"They are still on disk and still listed on this book's page — usually a broken "+
			"download or a fragment of another edition. The rest of the book was catalogued "+
			"without them.",
		len(names), strings.Join(names, ", "))
	if len(a.Unplayable) == 0 {
		// Nothing left out, because nothing here plays.
		text = fmt.Sprintf(
			"None of this book's files holds audio that can be read: %s. "+
				"Nothing here plays — usually a download that was never fetched, which leaves "+
				"a file of zeros the size of the book. It needs downloading again.",
			strings.Join(names, ", "))
	}
	if err := in.raiseScanAlert(ctx, editionID, fieldUnplayable, text); err != nil {
		in.log().Error("ingest: could not report unplayable files",
			"edition", editionID, "files", len(names), "err", err)
	}
}

// misfiledByAuthor picks out files whose own metadata names a different author
// than the folder they sit in.
//
// THE RULE THAT REPLACED A TITLE COMPARISON. Comparing the folder's title
// against each file's title could not tell a SERIES folder from a wrong book —
// `Zenda` holding a file titled "Rupert of Hentzau" is a Zenda novel — and was wrong more
// often than right. A series folder does not change the
// author. A wrong book almost always does: `L. M. Montgomery/Anne of Avonlea`
// holds a file whose creator is "Burroughs, Edgar Rice".
//
// EVERY CREATOR, not just the first. Reading only Creators[0] accuses
// co-authored books; reading them all does not. The kind it stops accusing
// is genuinely co-authored — The
// Conscript (Erckmann and Chatrian), The Lighthouse at the End of the World (Jules and Michel Verne).
//
// CONTAINMENT, not equality, for the same reason in a different spelling: one
// creator string can carry both authors at once, as "Edgar Rice Burroughs & Agnes
// Ward" does on a co-written book. Equality alone would accuse them.
//
// THE GATE IS `Creators` BEING SET, not a file extension. Only readEPUB fills
// it, so audiobooks exclude themselves — which matters more than it looks: an
// audiobook's Artist tag is frequently the NARRATOR, and a rule reading that
// would accuse a whole library of real books.
//
// Returns the set keyed the way roleKey keys it (content hash, else the path
// as grouping sees it — RelPath, because grouping.File.Path is the relative
// one), and the files themselves for the sentence.
func misfiledByAuthor(d scanner.DirectoryScan, files []scanner.MediaFile) (map[string]bool, []scanner.MediaFile) {
	filed := d.FiledAuthor()
	if grouping.NormalizePerson(filed) == "" {
		// No author folder, so nothing to disagree with. The ebook library is
		// Author/Book, but a hand-built scan or a flat root is not.
		return nil, nil
	}
	wrong := map[string]bool{}
	var out []scanner.MediaFile
	for _, f := range files {
		if len(f.Tags.Creators) == 0 || agreesWithFolderAuthor(filed, f.Tags.Creators) {
			continue
		}
		key := f.ContentHash
		if key == "" {
			key = f.RelPath
		}
		// Two names for one payload are one media_files row; report once.
		if wrong[key] {
			continue
		}
		wrong[key] = true
		out = append(out, f)
	}
	if len(wrong) == 0 {
		return nil, nil
	}
	return wrong, out
}

// folderTitle is the book title a directory's own leaf name states.
func folderTitle(dir string) string {
	return grouping.NormalizeTitle(grouping.ParseName(filepath.Base(dir)).Title)
}

// agreesWithFolderAuthor asks whether ANY of a file's creators is the folder's.
//
// NormalizePerson folds "Burroughs, Edgar Rice" and "Edgar Rice Burroughs" onto one
// key — reused rather than reimplemented, because a second normaliser that
// drifted would accept a book at one layer and accuse it at another.
//
// THE THIRD TEST: every word of the shorter name appearing in
// the longer. Concatenated containment cannot see a middle name — "John Esten
// Cooke" does not contain "johncooke", because the "esten" is in the
// middle of it — so a folder reading `John Cooke` disagreed with its own
// books. Sidecar disagreements are often that exact shape, as is
// `Harriet Stowe` / `Harriet E. Beecher Stowe`.
//
// SUBSET, not any-word-in-common, and that distinction is the whole safety of
// it. A shared first name is not a shared person: `Edgar Rice Burroughs` against
// `Andrew Lang` has a word in common and is a genuinely misfiled book, and
// this still says so, because neither name's words are contained in the
// other's. Only a name that is the other PLUS something agrees.
//
// Purely additive to the two tests above, so it can widen agreement and never
// narrow it — which matters here, because agreement is what SUPPRESSES a
// misfiled-author claim. A new test that disagreed more would accuse
// books nobody has complained about.
//
// ACCENTS FOLDED FIRST: "José Rizal" on the metadata and a
// folder reading `Jose Rizal` were three cards, each about one person.
func agreesWithFolderAuthor(filed string, creators []string) bool {
	filed = grouping.FoldAccents(filed)
	for _, c := range creators {
		c = grouping.FoldAccents(c)
		if grouping.SamePerson(filed, c) || misspelt(filed, c) || initialled(filed, c) {
			return true
		}
	}
	return false
}

// misspelt is whether two names are one person's name with a slip of the
// keyboard in it: the same words, in order, but one, and that one a single
// letter added, dropped, changed or swapped away. "Lewis Carrell" on
// an Alice file in Lewis Carroll's folder raised "a file here is
// by a different author" — a card about a typo.
//
// HERE AND NOT IN grouping.SamePerson, which decides identity everywhere:
// this only stops a warning, and a warning's cost of being wrong is a card a
// person reads. The word that differs must be five letters or more, so a short
// name — "Mary Lamb", "Mary Lamp" — is never one edit from another person.
func misspelt(a, b string) bool {
	wa, wb := grouping.NameWords(a), grouping.NameWords(b)
	if len(wa) < 2 || len(wa) != len(wb) {
		return false
	}
	differ := -1
	for i := range wa {
		if wa[i] != wb[i] {
			if differ >= 0 {
				return false
			}
			differ = i
		}
	}
	if differ < 0 {
		return false
	}
	x, y := []rune(wa[differ]), []rune(wb[differ])
	return min(len(x), len(y)) >= 5 && oneEditApart(x, y)
}

// initialled is whether two names are one person's, with some given names
// written as their initials on one side: "H. G. Wells" on a file whose
// metadata says "Herbert George Wells", "Edward S. Ellis" against
// "Edward Sylvester Ellis", "H. Thompson Rich" against "Harold Thompson Rich".
//
// The same words in the same order, the surname written out and the same on
// both, and every other word either the same or a single letter that begins
// the other side's word. Order is what keeps it narrow: "G. H. Wells" is not
// "Herbert George Wells". Like misspelt it is here and not in
// grouping.SamePerson: it only lets a file's own name and metadata agree.
func initialled(a, b string) bool {
	wa, wb := grouping.NameWords(grouping.PersonDisplay(a)), grouping.NameWords(grouping.PersonDisplay(b))
	n := len(wa)
	if n < 2 || n != len(wb) || wa[n-1] != wb[n-1] || len([]rune(wa[n-1])) < 2 {
		return false
	}
	short := false
	for i := range n - 1 {
		x, y := []rune(wa[i]), []rune(wb[i])
		switch {
		case wa[i] == wb[i]:
		case len(x) == 1 && y[0] == x[0], len(y) == 1 && x[0] == y[0]:
			short = true
		default:
			return false
		}
	}
	return short
}

// oneEditApart is whether y is x with one letter inserted, deleted, replaced,
// or two neighbours swapped.
func oneEditApart(x, y []rune) bool {
	if len(x) > len(y) {
		x, y = y, x
	}
	switch len(y) - len(x) {
	case 0:
		var at []int
		for i := range x {
			if x[i] != y[i] {
				at = append(at, i)
			}
		}
		switch len(at) {
		case 1:
			return true
		case 2:
			i, j := at[0], at[1]
			return j == i+1 && x[i] == y[j] && x[j] == y[i]
		}
		return false
	case 1:
		i := 0
		for i < len(x) && x[i] == y[i] {
			i++
		}
		return string(x[i:]) == string(y[i+1:])
	}
	return false
}

// reportMisfiledAuthors says which files here are by somebody else.
//
// A QUESTION, NOT A CORRECTION, and the split is deliberate. grouping has
// already made the only safe change on its own — such a file can no longer be
// the copy a reader opens — but WHICH of the two is wrong is not decidable from
// metadata. The folder may be misnamed, or the file may be the wrong download.
// Only someone who opens it knows, so this states what was found and changes
// nothing else.
//
// KEYED TO THIS FOLDER. content_hash is unique, so one payload reached from two
// folders is ONE edition, and an edition-scoped claim let the two folders take
// turns raising and withdrawing it — seventeen withdrawals across four books.
// authorProvenanceField puts the folder in the key so each speaks only
// for itself.
//
// ONE alert carrying every name, withdrawn when this folder no longer has any:
// a claim the engine can raise and cannot lower is a claim that accumulates,
// and the same shape reportUnplayable uses above.
//
// Best-effort. A book catalogued without its note is worth more than a scan
// abandoned over one.
func (in *Ingester) reportMisfiledAuthors(
	ctx context.Context, editionID pgtype.UUID, dir string, misfiled []scanner.MediaFile,
) {
	field := authorProvenanceField(dir)
	if len(misfiled) == 0 {
		in.withdrawAlertOfKind(ctx, editionID, field, kindAuthorProvenance)
		return
	}
	names := make([]string, 0, len(misfiled))
	for _, f := range misfiled {
		// Both halves, because the disagreement IS the pair: the filename is
		// what the operator can find on disk, and the stated creator is what
		// makes the case. Either alone reads as an accusation with no evidence.
		names = append(names, fmt.Sprintf("%q (its own metadata says %s)",
			filepath.Base(f.Path), strings.Join(f.Tags.Creators, " and ")))
	}
	// Sorted, so rescanning does not rewrite the same alert in another order.
	sort.Strings(names)

	if err := in.raiseAlertOfKind(ctx, editionID, field, kindAuthorProvenance,
		fmt.Sprintf(
			"%d file(s) here are by a different author than %q: %s. Nothing was deleted and "+
				"nothing was moved — but a file whose own metadata names another author is no "+
				"longer offered as the copy you read. Either this folder is misnamed or that "+
				"file is the wrong download; opening it is the only way to tell.",
			len(names), grouping.FiledAuthor(dir), strings.Join(names, ", "))); err != nil {
		in.log().Error("ingest: could not report misfiled authors",
			"edition", editionID, "files", len(names), "err", err)
	}
}

func (in *Ingester) raiseScanAlert(ctx context.Context, editionID pgtype.UUID, field, msg string) error {
	return in.raiseAlertOfKind(ctx, editionID, field, kindScanWarning, msg)
}

// raiseAlertOfKind is the same write with the KIND left to the caller.
//
// Split out rather than copied because a second detector wanting its own kind
// is exactly how two raise paths come to exist and then to differ — one of them
// forgetting the library scoping, or the severity, which is CHECK-gated and has
// already cost two directories a failed ingest. Every scan-time alert in this
// file goes through here; only the kind varies.
func (in *Ingester) raiseAlertOfKind(
	ctx context.Context, editionID pgtype.UUID, field, kind, msg string,
) error {
	detail, err := jsonDetail(msg)
	if err != nil {
		return err
	}
	_, err = in.Q.RaiseMetadataAlert(ctx, dbq.RaiseMetadataAlertParams{
		LibraryID:  in.Target.LibraryID,
		EntityKind: "edition",
		EntityID:   editionID,
		FieldName:  field,
		Kind:       kind,
		Severity:   "warning",
		Detail:     detail,
	})
	if err != nil {
		return fmt.Errorf("raise %s alert: %w", kind, err)
	}
	return nil
}

// withdrawScanAlert takes back a claim this scan can see is no longer true.
//
// A scan_warning is DERIVED, so a person should never have to dismiss one that
// has stopped being the case — and dismissing it would be the wrong record
// anyway: it says somebody judged the alert unimportant, when in fact the thing
// it warned about is gone.
//
// Best-effort by design. A withdrawal that fails must not fail the scan, or the
// tidy-up becomes more dangerous than the untidiness: the alert simply stays up
// and the next scan tries again.
func (in *Ingester) withdrawScanAlert(ctx context.Context, editionID pgtype.UUID, field string) {
	in.withdrawAlertOfKind(ctx, editionID, field, kindScanWarning)
}

// withdrawAlertOfKind takes back a claim of any kind this scan can see is no
// longer true. The open-alert unique index is (entity, field, kind), so a
// withdrawal that named the wrong kind would silently leave the card standing —
// which is the accumulating-claim failure wearing a different hat.
func (in *Ingester) withdrawAlertOfKind(
	ctx context.Context, editionID pgtype.UUID, field, kind string,
) {
	if _, err := in.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
		EntityKind: "edition",
		EntityID:   editionID,
		FieldName:  field,
		Kind:       kind,
	}); err != nil {
		in.log().Error("ingest: could not withdraw an alert",
			"edition", editionID, "field", field, "kind", kind, "err", err)
	}
}

func titleFor(d scanner.DirectoryScan) (title, sortTitle string) {
	// The directory name first, the sidecar second, and that order is grounded
	// rather than arbitrary: a fair share of ebook sidecars
	// name a DIFFERENT book than their own directory — a warehouse SKU, a bare
	// ASIN, an unrelated novel. The directory is what the operator filed.
	//
	// Through BookTitle so the grouping engine reads the SAME title this does:
	// two derivations that disagree propose unrelated books as merges.
	//
	// BookTitle, not DirTitle: the folder name carries a series position and a
	// year, and putting those in the catalogue made every title read
	// "1 - The Monster Men (2012)" and sorted the whole shelf by leading digit.
	//
	// Nothing is lost by dropping them. The filed name is on every one of the
	// book's media_files as current_path, so the position and year are
	// recoverable — and the position is what work_series exists to hold
	// properly, once anything writes it.
	base := d.BookTitle()
	if base == "" {
		base = "Untitled"
	}
	return base, grouping.NormalizeTitle(base)
}

func sidecarPtr(d scanner.DirectoryScan, get func(*scanner.Sidecar) string) *string {
	if d.Sidecar == nil {
		return nil
	}
	return pointer.NonZero(strings.TrimSpace(get(d.Sidecar)))
}

// orFile fills from the file only where the sidecar said nothing.
//
// FILL, NEVER OVERRIDE, and the direction is not arbitrary: a fair share of
// ebook sidecars name a different book than their own directory. A source that is wrong that often must not gain a second way to
// win — but where it is SILENT, the publisher's own package document is better
// than nothing, and it is silent about a description on 81 of these books.
func orFile(sidecar *string, file string) *string {
	if sidecar != nil && *sidecar != "" {
		return sidecar
	}
	return pointer.NonZero(strings.TrimSpace(file))
}

// summedRuntime is the runtime the FILES report, not the one a provider claims.
//
// The distinction is the design's central rule: the file layer decides, the
// metadata layer only proposes. A sidecar can disagree by a third about a
// pair whose audio is identical bar a 128-byte trailer.
func summedRuntime(a grouping.Assembly) float64 {
	var sum float64
	for _, f := range grouping.Played(a.Ordered) {
		sum += f.DurationSeconds
	}
	return sum
}

// NoRows reports whether an error is pgx's not-found.
//
// Exported because several queries use "no row" as a SUCCESS signal rather than
// a failure — UpsertReadingPosition returns nothing when a stale offline replay
// is correctly ignored, and ResolveReconciliation returns nothing when a pair
// was already settled. Callers need one honest way to ask.
func NoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// knownGrouping is an existing decision plus which of this directory's files
// are already part of it.
type knownGrouping struct {
	BookGrouping dbq.BookGrouping
	Title        string
	members      map[string]bool
}

// countNewPayloads is how many DISTINCT payloads in a directory the grouping
// does not already hold.
//
// Keyed on content hash on both sides, because that is what a media_files row
// is. Counting filenames instead reported an arrival every time one payload was
// filed under two names — a common shape in a library filled from several
// sources.
func countNewPayloads(files []scanner.MediaFile, members map[string]bool) int {
	seen := map[string]bool{}
	for _, f := range files {
		if f.ContentHash == "" || members[f.ContentHash] || seen[f.ContentHash] {
			continue
		}
		seen[f.ContentHash] = true
	}
	return len(seen)
}

// joinOtherFormats adds to a decided ebook the files beside it that are
// another format of it.
//
// Different formats of the same book sit in one folder: a MOBI beside the
// EPUB and PDF. Without this, nothing adds it. A book a person confirmed is never
// re-derived, so the MOBI sat there as "1 file(s) appeared beside an
// already-decided book and were not added to it", a card that could never
// go away and that nobody could answer except by saying the obvious.
//
// Not a re-decision of which files are the book. Only a file in a format the
// book does not hold yet, the one file of that format here, whose own name and
// metadata agree it is this book by this author — provenBook. A second EPUB beside an EPUB is a second copy, and the
// one-copy rule's business, not this.
func (in *Ingester) joinOtherFormats(
	ctx context.Context, d scanner.DirectoryScan, format string,
	known *knownGrouping, files []scanner.MediaFile, byHash map[string]pgtype.UUID,
) error {
	if format != "ebook" {
		return nil
	}
	// The book's title as catalogued, or as its folder names it: a match
	// from the catalogue may have renamed the book since it was filed.
	folderTitle, _ := titleFor(d)
	for _, f := range otherFormatsOf([]string{known.Title, folderTitle}, firstAuthor(d), files, known.members) {
		id, ok := byHash[f.ContentHash]
		if !ok {
			continue
		}
		if err := in.Q.AddGroupingMember(ctx, dbq.AddGroupingMemberParams{
			GroupingID: known.BookGrouping.ID, MediaFileID: id,
			Ordinal: int32(len(known.members)), Role: grouping.RoleAlternateFormat,
		}); err != nil {
			return fmt.Errorf("add another format of %s: %w", d.Dir, err)
		}
		if known.members == nil {
			known.members = map[string]bool{}
		}
		known.members[f.ContentHash] = true
		in.log().Info("ingest: another format joined its book", "dir", d.Dir, "file", filepath.Base(f.Path))
	}
	return nil
}

// otherFormatsOf is the files beside a book that are another format of it:
// an extension the book holds no file in, one payload of it here, and a name
// and metadata that agree on one of the book's titles.
func otherFormatsOf(titles []string, folderAuthor string, files []scanner.MediaFile, members map[string]bool) []scanner.MediaFile {
	want := map[string]bool{}
	for _, t := range titles {
		if k := grouping.NormalizeTitle(t); k != "" {
			want[k] = true
		}
	}
	held := map[string]bool{}
	byExt := map[string]map[string]scanner.MediaFile{}
	for _, f := range files {
		if f.ContentHash == "" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.Path))
		if members[f.ContentHash] {
			held[ext] = true
			continue
		}
		if byExt[ext] == nil {
			byExt[ext] = map[string]scanner.MediaFile{}
		}
		byExt[ext][f.ContentHash] = f
	}
	var out []scanner.MediaFile
	for ext, payloads := range byExt {
		if held[ext] || len(payloads) != 1 {
			continue
		}
		for _, f := range payloads {
			if _, t, ok := provenBook(f, folderAuthor); ok && want[grouping.NormalizeTitle(t)] {
				out = append(out, f)
			}
		}
	}
	slices.SortFunc(out, func(a, b scanner.MediaFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// ErrSplitDirectory is one directory whose files already belong to two books.
//
// A distinct type rather than a formatted string, because the caller does
// something with it other than log it: this is not a fault in the scan, it is a
// fault in the LIBRARY, and it belongs in front of a person as a named question
// rather than in an error list as two UUIDs.
//
// The engine refusing here is correct and must stay that way. It cannot tell
// which book the directory is, and either answer it could invent would put
// files under a title they do not belong to.
type ErrSplitDirectory struct {
	Dir string
	// EditionID is the first book's, and it is where the alert hangs. Either
	// would do; naming both inside the message is what actually matters.
	EditionID         pgtype.UUID
	FirstID, SecondID pgtype.UUID
	First, Second     string
	// Discs says the folder is a book folded from disc folders, whose
	// discs could not be joined — and "split the folder" is then the wrong
	// thing to tell anyone.
	Discs bool
}

func (e *ErrSplitDirectory) Error() string {
	return fmt.Sprintf("files in %q already belong to two different books, %q and %q",
		e.Dir, e.name(e.First, e.FirstID), e.name(e.Second, e.SecondID))
}

// name falls back to the id when a title could not be resolved, so the message
// degrades to the ids instead of to an empty pair of quotes.
func (e *ErrSplitDirectory) name(title string, id pgtype.UUID) string {
	if title != "" {
		return title
	}
	return fmt.Sprintf("grouping %x", id.Bytes)
}

// existingGrouping asks whether any of these files already belongs to a book.
//
// Any file, not all of them: a book whose files were partly renamed still has
// one decided grouping, and finding it is the whole point.
//
// THE BOOK THAT HOLDS THEM ALL. One payload is one media_files row
// however many folders hold it, so a byte-identical copy catalogued as a book
// of its own makes a file a member of two books, and each file can name
// several. The folder's book is the one holding every file here that any book
// holds; a book holding only some of them shares bytes with this folder and
// is another folder's (placeFolder asks the same of the book chosen). When
// two books both hold them all — one book catalogued twice — the one whose
// files are filed in this folder wins, then the oldest decision.
//
// No book holding them all means the folder straddles two books: a previous
// merge or split, or two books in one folder. That is surfaced rather than
// silently resolved by picking one.
func (in *Ingester) existingGrouping(ctx context.Context, d scanner.DirectoryScan, files []scanner.MediaFile) (*knownGrouping, error) {
	var order []*knownGrouping
	byID := map[[16]byte]*knownGrouping{}
	claimed := map[string]bool{}
	for _, f := range files {
		if f.ContentHash == "" || claimed[f.ContentHash] {
			continue
		}
		rows, err := in.Q.ListGroupingsForContentHash(ctx, f.ContentHash)
		if err != nil {
			return nil, fmt.Errorf("look up grouping for %s: %w", f.RelPath, err)
		}
		for _, row := range rows {
			claimed[f.ContentHash] = true
			k := byID[row.BookGrouping.ID.Bytes]
			if k == nil {
				k = &knownGrouping{BookGrouping: row.BookGrouping, Title: row.Title, members: map[string]bool{}}
				byID[row.BookGrouping.ID.Bytes] = k
				order = append(order, k)
			}
			k.members[f.ContentHash] = true
		}
	}
	if len(order) == 0 {
		return nil, nil
	}

	var whole []*knownGrouping
	for _, k := range order {
		if len(k.members) == len(claimed) {
			whole = append(whole, k)
		}
	}
	switch len(whole) {
	case 0:
		// The two books holding the most of the folder, named for a person.
		first, second := order[0], order[1]
		for _, k := range order[1:] {
			if len(k.members) > len(first.members) {
				first, second = k, first
			} else if k != second && len(k.members) > len(second.members) {
				second = k
			}
		}
		return nil, &ErrSplitDirectory{
			Dir:       d.Dir,
			EditionID: first.BookGrouping.EditionID,
			FirstID:   first.BookGrouping.ID,
			SecondID:  second.BookGrouping.ID,
			First:     first.Title,
			Second:    second.Title,
		}
	case 1:
		return whole[0], nil
	}
	if d.AbsDir != "" {
		for _, k := range whole {
			here, err := in.filedHere(ctx, d, k)
			if err != nil {
				return nil, err
			}
			if here {
				return k, nil
			}
		}
	}
	return whole[0], nil // oldest decision: the query's order
}

// filedHere says every member of a book is filed in this folder.
func (in *Ingester) filedHere(ctx context.Context, d scanner.DirectoryScan, k *knownGrouping) (bool, error) {
	rows, err := in.Q.ListGroupingMemberPlacement(ctx, dbq.ListGroupingMemberPlacementParams{
		GroupingID: k.BookGrouping.ID, Dir: strings.TrimSuffix(d.AbsDir, "/"),
	})
	if err != nil {
		return false, fmt.Errorf("place folder %s: %w", d.Dir, err)
	}
	for _, r := range rows {
		if !r.FiledHere {
			return false, nil
		}
	}
	return len(rows) > 0, nil
}

// shareOneWork asks whether two editions already answer to the same work.
//
// A missing primary-work row is not an agreement: an edition with nothing at
// ordinal 0 is a defect, not a partner, and pg.ErrNoRows here must not read as
// "yes, same work" and silently swallow a real pair.
func (in *Ingester) shareOneWork(ctx context.Context, a, b pgtype.UUID) (bool, error) {
	if !a.Valid || !b.Valid {
		return false, nil
	}
	aw, err := in.Q.GetPrimaryWorkForEdition(ctx, a)
	if err != nil {
		if NoRows(err) {
			return false, nil
		}
		return false, fmt.Errorf("primary work: %w", err)
	}
	bw, err := in.Q.GetPrimaryWorkForEdition(ctx, b)
	if err != nil {
		if NoRows(err) {
			return false, nil
		}
		return false, fmt.Errorf("primary work: %w", err)
	}
	return aw.Valid && aw == bw, nil
}

// workFieldsFromFiles reads what a book's own files say about its WORK: the
// subtitle, the blurb, the language and the original publication date.
//
// ONE FUNCTION, TWO CALLERS: CreateWork, which writes these once at creation,
// and the refresh in the re-derive path. They were a single expression
// list inline at the create site until the refresh needed the same four, and
// duplicating them is precisely how the two paths come to disagree about what a
// folder states — a divergence that would surface as a value that appears on
// newly scanned books and never on the shelf that already exists, which is the
// hardest class of difference to notice.
func workFieldsFromFiles(d scanner.DirectoryScan, meta scanner.Tags) (subtitle, description, language *string, date pgtype.Date) {
	return sidecarPtr(d, func(s *scanner.Sidecar) string { return s.Subtitle }),
		// The blurb, on the WORK: a description is about the book, not about
		// one recording of it, so the audiobook and the EPUB share it.
		// Plain text: Audible's blurbs arrive as HTML (grouping.PlainDescription).
		orFile(
			sidecarPtr(d, func(s *scanner.Sidecar) string { return grouping.PlainDescription(s.Description) }),
			grouping.PlainDescription(meta.Description)),
		orFile(sidecarPtr(d, scanner.StatedLanguage), grouping.NormalizeLanguage(meta.Language)),
		// A year is all the sidecar ever states. The OPF often has a full date
		// — "2014-10-28" — and publicationYear takes its leading four digits,
		// so the two sources agree on shape.
		orDate(sidecarDate(d), meta.Year)
}
