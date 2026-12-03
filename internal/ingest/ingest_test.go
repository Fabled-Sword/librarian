package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// fakeQ records what the ingester asked the database to do, so the tests can
// assert the SEQUENCE and CONTENT of writes without a Postgres.
//
// The migration lane already proves the SQL runs; what is unproven without this
// is whether the adapter sends the right rows, and that is a different question
// answered by a different tool.
type fakeQ struct {
	// fileCoverHashes is what ListEditionFileCoverHashes answers.
	fileCoverHashes []string
	files           []dbq.UpsertMediaFileByHashParams
	fingerprint     []dbq.UpsertFileFingerprintParams
	works           []dbq.CreateWorkParams
	editions        []dbq.CreateEditionParams
	editionWork     []dbq.AddEditionWorkParams
	groupings       []dbq.UpsertBookGroupingParams
	members         []dbq.AddGroupingMemberParams
	roleWrites      []dbq.SetGroupingMemberRoleParams
	recon           []dbq.ProposeReconciliationParams
	withdrawn       []dbq.WithdrawReconciliationParams
	// Groupings whose book carries a person's correction.
	handEdited map[pgtype.UUID]bool
	alerts     []dbq.RaiseMetadataAlertParams
	openAlerts map[string]bool
	people     []dbq.UpsertPersonByNameParams
	// Keyed on sort_name, standing in for the find-then-create statement.
	peopleBySort map[string]dbq.UpsertPersonByNameRow
	series       []dbq.UpsertSeriesByNameParams
	workSeries   []dbq.AddWorkSeriesParams
	subjects     []dbq.UpsertSubjectParams
	workSubjects []dbq.AddWorkSubjectParams
	// Keyed on kind + sort_label, standing in for the unique index.
	subjectsByKey map[string]dbq.Subject
	// Keyed on sort_name, standing in for the unique index.
	seriesBySort map[string]dbq.Series
	// placeholderLinks is how many placeholder-named series links the work
	// holds, which is what RemovePlaceholderWorkSeries reports removing.
	placeholderLinks      int64
	placeholderRemovals   []dbq.RemovePlaceholderWorkSeriesParams
	placeholderSeriesDrop [][]string
	subtitleClears        []dbq.ClearPlaceholderWorkSubtitleIfUnlockedParams
	workContrib           []dbq.AddWorkContributorParams
	edContrib             []dbq.AddEditionContributorParams
	identifiers           []dbq.AddEditionIdentifierParams
	covers                []dbq.SetEditionCoverIfUnlockedParams
	chapters              []dbq.InsertChapterParams

	// existingChapters is what CountChapters reports, so a test can stage
	// "this book already has a list" and prove nothing rewrites it.
	existingChapters int64

	// chaptersRefused makes FieldWriteAllowed say no for `chapters`, which is
	// what the real function says when a person has locked the list or a
	// better-ranked source wrote it — Audnexus outranks a file tag here.
	chaptersRefused bool

	provenance []dbq.UpsertFieldProvenanceParams

	// coverLocked makes SetEditionCoverIfUnlocked report 0 rows, which is how
	// the real statement says "a human locked this field".
	coverLocked bool
	// candidates is every alternative cover ingest OFFERED, and the assertion
	// behind the picker: a book whose art was guessed wrong is only fixable if
	// the images that were not chosen were filed too.
	candidates []dbq.UpsertFieldCandidateParams
	// existingCandidates is what ListFieldCandidates reports, so a test can
	// stage "this book has already been offered its choices" — the gate that
	// stops an incremental scan re-reading every jacket in the library.
	existingCandidates []dbq.FieldCandidate

	// owns maps "scheme=value" to the edition that already holds it, so a test
	// can stage a collision with a DIFFERENT edition.
	owns map[string]pgtype.UUID
	// refused is "scheme=value" settled as not this edition's;
	// sameBook says the owner is another copy of the book.
	refused  map[string]bool
	sameBook bool

	// existing simulates files already decided into a book, keyed on content
	// hash. Empty means a first scan.
	existing map[string]dbq.BookGrouping

	// fileIDs keys the media file id by content hash, standing in for the
	// UNIQUE constraint on media_files.content_hash.
	fileIDs map[string]pgtype.UUID
	// mediaPaths is media_file_paths: every place one file's bytes are filed.
	mediaPaths map[pgtype.UUID][]string
	// runtimeWrites is every re-measurement of an already-catalogued book.
	runtimeWrites []dbq.RefreshEditionRuntimeIfUnlockedParams
	// languageWrites is every re-statement of what a book is written in, so a
	// test can prove the correction reaches a book already in the catalogue —
	// the half that matters.
	languageWrites []dbq.RefreshEditionLanguageIfUnlockedParams
	// humanDecided is the set of editions a person has already answered for.
	humanDecided map[pgtype.UUID]bool
	// worksByEdition mirrors edition_works at ordinal 0.
	worksByEdition map[pgtype.UUID]pgtype.UUID
	rederived      []dbq.RederiveBookGroupingParams
	namingWrites   []dbq.RefreshEditionNamingIfUnlockedParams
	titleWrites    []dbq.RefreshWorkTitleIfUnlockedParams
	fieldWrites    []dbq.RefreshWorkFieldsFromFilesIfUnlockedParams
	// Locked authorship / narration, keyed on the entity a human claimed. The
	// fake MODELS the lock rather than ignoring it: a fake looser than the
	// schema certifies a bug, and the whole point of the clear statements is
	// that they must refuse.
	lockedAuthors   map[pgtype.UUID]bool
	lockedNarrators map[pgtype.UUID]bool
	// titles is the display title ListGroupingsForContentHash returns, keyed on
	// content hash. Absent means the join could not resolve one, which the
	// caller must survive.
	titles map[string]string
	// alsoHeld is the other books a file is a member of, after existing's:
	// a byte-identical copy catalogued as a book of its own.
	alsoHeld map[string][]dbq.BookGrouping

	n byte
}

// decided records files as already members of first's book, as a rescan
// finds them: the status the grouping holds and who decided it.
func (q *fakeQ) decided(files []scanner.MediaFile, first Result, status, by string) {
	q.existing = map[string]dbq.BookGrouping{}
	for _, f := range files {
		q.existing[f.ContentHash] = dbq.BookGrouping{
			ID: first.GroupingID, EditionID: first.EditionID, Status: status, DecidedBy: by,
		}
	}
}

func (f *fakeQ) id() pgtype.UUID {
	f.n++
	var b [16]byte
	b[15] = f.n
	return pgtype.UUID{Bytes: b, Valid: true}
}

// STABLE PER CONTENT HASH, mirroring the UNIQUE constraint on the real column.
// Handing out a fresh id for the same bytes would make it impossible to
// express the case that matters most here: two directories holding one file.
func (f *fakeQ) UpsertMediaFileByHash(_ context.Context, a dbq.UpsertMediaFileByHashParams) (dbq.MediaFile, error) {
	f.files = append(f.files, a)
	if f.fileIDs == nil {
		f.fileIDs = map[string]pgtype.UUID{}
	}
	id, seen := f.fileIDs[a.ContentHash]
	if !seen {
		id = f.id()
		f.fileIDs[a.ContentHash] = id
	}
	return dbq.MediaFile{ID: id, ContentHash: a.ContentHash}, nil
}

// humanDecided marks groupings a person has answered. RederiveBookGrouping
// reports 0 rows for those — its ON CONFLICT carries
// `WHERE decided_by = 'auto'` — and a fake that always said 1 would let the
// guard rot without a test noticing.
func (f *fakeQ) RederiveBookGrouping(_ context.Context, p dbq.RederiveBookGroupingParams) (int64, error) {
	f.rederived = append(f.rederived, p)
	if f.humanDecided[p.EditionID] {
		return 0, nil
	}
	return 1, nil
}

// The work an edition renders under. Keyed off the editions the fake created,
// so a rederive finds the same work the first ingest made rather than a fresh
// id that would let a title write succeed against nothing.
func (f *fakeQ) GetPrimaryWorkForEdition(_ context.Context, editionID pgtype.UUID) (pgtype.UUID, error) {
	if id, ok := f.worksByEdition[editionID]; ok {
		return id, nil
	}
	return pgtype.UUID{}, pgx.ErrNoRows
}

func (f *fakeQ) RefreshEditionNamingIfUnlocked(_ context.Context, p dbq.RefreshEditionNamingIfUnlockedParams) (int64, error) {
	f.namingWrites = append(f.namingWrites, p)
	return 1, nil
}

// The clear-then-rewrite pair, modelled with its lock and its role scope. A
// fake that emptied everything would hide a DELETE missing its `role` predicate
// — which would take a book's translators out with its authors.
func (f *fakeQ) WorkAuthorshipIsLocked(_ context.Context, id pgtype.UUID) (bool, error) {
	return f.lockedAuthors[id], nil
}

func (f *fakeQ) ClearDerivedWorkAuthorsIfUnlocked(_ context.Context, id pgtype.UUID) (int64, error) {
	if f.lockedAuthors[id] {
		return 0, nil
	}
	kept := f.workContrib[:0]
	var removed int64
	for _, c := range f.workContrib {
		if c.WorkID == id && c.Role == "author" {
			removed++
			continue
		}
		kept = append(kept, c)
	}
	f.workContrib = kept
	return removed, nil
}

func (f *fakeQ) EditionNarrationIsLocked(_ context.Context, id pgtype.UUID) (bool, error) {
	return f.lockedNarrators[id], nil
}

func (f *fakeQ) ClearDerivedEditionNarratorsIfUnlocked(_ context.Context, id pgtype.UUID) (int64, error) {
	if f.lockedNarrators[id] {
		return 0, nil
	}
	kept := f.edContrib[:0]
	var removed int64
	for _, c := range f.edContrib {
		if c.EditionID == id && c.Role == "narrator" {
			removed++
			continue
		}
		kept = append(kept, c)
	}
	f.edContrib = kept
	return removed, nil
}

func (f *fakeQ) RefreshWorkTitleIfUnlocked(_ context.Context, p dbq.RefreshWorkTitleIfUnlockedParams) (int64, error) {
	f.titleWrites = append(f.titleWrites, p)
	return 1, nil
}

// fieldWrites records what a rescan restated about the work besides its title,
// so a test can prove the re-derive path asks at all — the lock and the
// never-blank rule live in the statement and are proved against a real
// database in fields_postgres_test.go.
func (f *fakeQ) RefreshWorkFieldsFromFilesIfUnlocked(_ context.Context, p dbq.RefreshWorkFieldsFromFilesIfUnlockedParams) (int64, error) {
	f.fieldWrites = append(f.fieldWrites, p)
	return 1, nil
}

// runtimeWrites records what the rescan re-measured, so a test can prove a
// corrected probe actually reaches a book already in the catalogue.
func (f *fakeQ) RefreshEditionRuntimeIfUnlocked(_ context.Context, p dbq.RefreshEditionRuntimeIfUnlockedParams) (int64, error) {
	f.runtimeWrites = append(f.runtimeWrites, p)
	return 1, nil
}

func (f *fakeQ) RefreshEditionLanguageIfUnlocked(_ context.Context, p dbq.RefreshEditionLanguageIfUnlockedParams) (int64, error) {
	f.languageWrites = append(f.languageWrites, p)
	return 1, nil
}

// RecordMediaFilePath stands in for media_file_paths: it accumulates, and it
// answers with EVERY path known for those bytes — including the one just
// filed, which is the half the real query needs a UNION to get right.
func (f *fakeQ) RecordMediaFilePath(_ context.Context, p dbq.RecordMediaFilePathParams) ([]string, error) {
	if f.mediaPaths == nil {
		f.mediaPaths = map[pgtype.UUID][]string{}
	}
	cur := f.mediaPaths[p.MediaFileID]
	for _, e := range cur {
		if e == p.Path {
			return cur, nil
		}
	}
	cur = append(cur, p.Path)
	sort.Strings(cur)
	f.mediaPaths[p.MediaFileID] = cur
	return cur, nil
}
func (f *fakeQ) UpsertFileFingerprint(_ context.Context, a dbq.UpsertFileFingerprintParams) error {
	f.fingerprint = append(f.fingerprint, a)
	return nil
}
func (f *fakeQ) CreateWork(_ context.Context, a dbq.CreateWorkParams) (dbq.Work, error) {
	f.works = append(f.works, a)
	return dbq.Work{ID: f.id(), Title: a.Title}, nil
}
func (f *fakeQ) CreateEdition(_ context.Context, a dbq.CreateEditionParams) (dbq.Edition, error) {
	f.editions = append(f.editions, a)
	return dbq.Edition{ID: f.id()}, nil
}
func (f *fakeQ) AddEditionWork(_ context.Context, a dbq.AddEditionWorkParams) error {
	if a.Ordinal == 0 {
		if f.worksByEdition == nil {
			f.worksByEdition = map[pgtype.UUID]pgtype.UUID{}
		}
		f.worksByEdition[a.EditionID] = a.WorkID
	}
	f.editionWork = append(f.editionWork, a)
	return nil
}
func (f *fakeQ) UpsertBookGrouping(_ context.Context, a dbq.UpsertBookGroupingParams) (dbq.BookGrouping, error) {
	f.groupings = append(f.groupings, a)
	return dbq.BookGrouping{ID: f.id(), EditionID: a.EditionID, Status: a.Status}, nil
}

// The role CHECK, modelled. `grouping_members_role_check` gates this column
// and a fake looser than the schema certifies
// a bug: a mistyped role would pass every test here and abort an ingest against
// a real library, as a value outside the metadata_alerts severity CHECK
// would.
var memberRoles = map[string]bool{
	"content": true, "bonus": true, "sample": true, "companion": true,
	"duplicate": true, "alternate_format": true, "unplayable": true,
	"misfiled": true,
}

// The real statement is an UPDATE, so it reports 0 rows for a file that is not
// a member and CANNOT create one. A fake that appended a member row instead
// would hide the property refreshHeldRoles depends on.
func (f *fakeQ) SetGroupingMemberRole(_ context.Context, a dbq.SetGroupingMemberRoleParams) (int64, error) {
	f.roleWrites = append(f.roleWrites, a)
	for i := range f.members {
		if f.members[i].GroupingID == a.GroupingID && f.members[i].MediaFileID == a.MediaFileID {
			f.members[i].Role = a.Role
			return 1, nil
		}
	}
	return 0, nil
}

func (f *fakeQ) AddGroupingMember(_ context.Context, a dbq.AddGroupingMemberParams) error {
	if !memberRoles[a.Role] {
		return fmt.Errorf("grouping_members_role_check: %q is not a role", a.Role)
	}
	f.members = append(f.members, a)
	return nil
}

// Derived from what the fake actually holds — its members, their hashes and
// mediaPaths — rather than staged per test. A placement a test could stage
// directly would let the ingester pass on an answer the query never gives.
func (f *fakeQ) ListGroupingMemberPlacement(_ context.Context, p dbq.ListGroupingMemberPlacementParams) ([]dbq.ListGroupingMemberPlacementRow, error) {
	hashOf := map[pgtype.UUID]string{}
	for h, id := range f.fileIDs {
		hashOf[id] = h
	}
	prefix := p.Dir + "/"
	seen := map[pgtype.UUID]bool{}
	var out []dbq.ListGroupingMemberPlacementRow
	for _, m := range f.members {
		if m.GroupingID != p.GroupingID || seen[m.MediaFileID] {
			continue
		}
		seen[m.MediaFileID] = true
		row := dbq.ListGroupingMemberPlacementRow{MediaFileID: m.MediaFileID, ContentHash: hashOf[m.MediaFileID]}
		for _, path := range f.mediaPaths[m.MediaFileID] {
			if strings.HasPrefix(path, prefix) {
				row.FiledHere = true
			} else {
				row.FiledElsewhere = true
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// Every row for the pair, because AddGroupingMember above appends rather than
// upserting — a removal that left an earlier duplicate behind would report a
// member the real table no longer has.
func (f *fakeQ) RemoveGroupingMember(_ context.Context, p dbq.RemoveGroupingMemberParams) error {
	kept := f.members[:0]
	for _, m := range f.members {
		if m.GroupingID == p.GroupingID && m.MediaFileID == p.MediaFileID {
			continue
		}
		kept = append(kept, m)
	}
	f.members = kept
	return nil
}
func (f *fakeQ) ProposeReconciliation(_ context.Context, a dbq.ProposeReconciliationParams) (dbq.GroupingReconciliation, error) {
	f.recon = append(f.recon, a)
	// Mirror the query's own LEAST/GREATEST normalisation, so a caller reading
	// LeftID back gets what the database would actually have stored.
	lo, hi := a.GroupingA, a.GroupingB
	if bytesGreater(lo.Bytes, hi.Bytes) {
		lo, hi = hi, lo
	}
	return dbq.GroupingReconciliation{ID: f.id(), LeftID: lo, RightID: hi, Proposed: a.Proposed}, nil
}

func (f *fakeQ) WithdrawReconciliation(_ context.Context, a dbq.WithdrawReconciliationParams) (int64, error) {
	f.withdrawn = append(f.withdrawn, a)
	return 1, nil
}

func (f *fakeQ) GroupingHandEdited(_ context.Context, id pgtype.UUID) (bool, error) {
	return f.handEdited[id], nil
}

func (f *fakeQ) PersonRuledOnPair(context.Context, dbq.PersonRuledOnPairParams) (string, error) {
	return "", pgx.ErrNoRows
}

func (f *fakeQ) SettleOpenPairAsOneWork(context.Context, dbq.SettleOpenPairAsOneWorkParams) (int64, error) {
	return 0, nil
}

func bytesGreater(a, b [16]byte) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// Models the CHECK on metadata_alerts.severity, and it is here because its
// absence let a real bug ship: the duplicate-content alert — since retired to
// the maintenance report — set no severity, the zero value "" passed this fake
// happily, and every affected directory then FAILED TO INGEST in production —
// the alert error aborts the transaction, so two books vanished from a scan
// that reported success.
//
// A fake looser than the schema does not merely miss a bug; it certifies one.
func (f *fakeQ) RaiseMetadataAlert(_ context.Context, a dbq.RaiseMetadataAlertParams) (dbq.MetadataAlert, error) {
	switch a.Severity {
	case "info", "warning", "critical":
	default:
		return dbq.MetadataAlert{}, fmt.Errorf(
			"metadata_alerts_severity_check: severity %q is not info, warning or critical", a.Severity)
	}
	f.alerts = append(f.alerts, a)
	// Raise-once, update-in-place: metadata_alerts_open_unique allows ONE
	// unresolved row per (entity_kind, entity_id, field_name, kind), so a
	// second raise on the same key refreshes that row rather than adding one.
	// The fake tracks the key set because that is what a withdrawal addresses.
	f.openAlert(a.EntityKind, a.EntityID, a.FieldName, a.Kind)
	return dbq.MetadataAlert{ID: f.id()}, nil
}

func alertKey(entityKind string, entityID pgtype.UUID, field, kind string) string {
	return fmt.Sprintf("%s/%v/%s/%s", entityKind, entityID, field, kind)
}

func (f *fakeQ) openAlert(entityKind string, entityID pgtype.UUID, field, kind string) {
	if f.openAlerts == nil {
		f.openAlerts = map[string]bool{}
	}
	f.openAlerts[alertKey(entityKind, entityID, field, kind)] = true
}

func (f *fakeQ) alertIsOpen(entityID pgtype.UUID, field string) bool {
	return f.openAlerts[alertKey("edition", entityID, field, "scan_warning")]
}

// The real statement closes ONE open alert and keys it exactly as
// metadata_alerts_open_unique does. Modelling the KEY rather than counting
// calls is what lets a test catch a withdrawal aimed at the wrong claim —
// which is the failure a per-claim field_name exists to prevent.
func (f *fakeQ) WithdrawScanAlert(_ context.Context, a dbq.WithdrawScanAlertParams) (int64, error) {
	k := alertKey(a.EntityKind, a.EntityID, a.FieldName, a.Kind)
	if !f.openAlerts[k] {
		return 0, nil
	}
	delete(f.openAlerts, k)
	return 1, nil
}

// Models the FIXED statement: one row per sort_name, oldest wins. A fake that
// kept handing back a new id would let the duplication bug reappear in the
// query with every ingest test still passing.
func (f *fakeQ) UpsertPersonByName(_ context.Context, a dbq.UpsertPersonByNameParams) (dbq.UpsertPersonByNameRow, error) {
	if existing, ok := f.peopleBySort[a.SortName]; ok {
		return existing, nil
	}
	if f.peopleBySort == nil {
		f.peopleBySort = map[string]dbq.UpsertPersonByNameRow{}
	}
	row := dbq.UpsertPersonByNameRow{ID: f.id(), Name: a.Name, SortName: a.SortName}
	f.peopleBySort[a.SortName] = row
	f.people = append(f.people, a)
	return row, nil
}

// The fake honours the unique index on sort_name: one row per NORMALISED name, which is
// what makes the three Alice's spellings converge on one series here the
// way they do in Postgres.
func (f *fakeQ) UpsertSeriesByName(_ context.Context, a dbq.UpsertSeriesByNameParams) (dbq.Series, error) {
	if existing, ok := f.seriesBySort[a.SortName]; ok {
		return existing, nil
	}
	if f.seriesBySort == nil {
		f.seriesBySort = map[string]dbq.Series{}
	}
	row := dbq.Series{ID: f.id(), Name: a.Name, SortName: a.SortName}
	f.seriesBySort[a.SortName] = row
	f.series = append(f.series, a)
	return row, nil
}
func (f *fakeQ) AddWorkSeries(_ context.Context, a dbq.AddWorkSeriesParams) error {
	f.workSeries = append(f.workSeries, a)
	return nil
}

func (f *fakeQ) RemovePlaceholderWorkSeries(_ context.Context, a dbq.RemovePlaceholderWorkSeriesParams) (int64, error) {
	f.placeholderRemovals = append(f.placeholderRemovals, a)
	n := f.placeholderLinks
	f.placeholderLinks = 0
	return n, nil
}

func (f *fakeQ) DeleteUnusedPlaceholderSeries(_ context.Context, names []string) error {
	f.placeholderSeriesDrop = append(f.placeholderSeriesDrop, names)
	return nil
}

func (f *fakeQ) ClearPlaceholderWorkSubtitleIfUnlocked(_ context.Context, a dbq.ClearPlaceholderWorkSubtitleIfUnlockedParams) (int64, error) {
	f.subtitleClears = append(f.subtitleClears, a)
	return 0, nil
}

// Honours the unique index on (kind, sort_label): one row per normalised
// label per kind, with the first spelling keeping the display label.
func (f *fakeQ) UpsertSubject(_ context.Context, a dbq.UpsertSubjectParams) (dbq.Subject, error) {
	key := a.Kind + "/" + a.SortLabel
	if existing, ok := f.subjectsByKey[key]; ok {
		return existing, nil
	}
	if f.subjectsByKey == nil {
		f.subjectsByKey = map[string]dbq.Subject{}
	}
	row := dbq.Subject{ID: f.id(), Label: a.Label, SortLabel: a.SortLabel, Kind: a.Kind}
	f.subjectsByKey[key] = row
	f.subjects = append(f.subjects, a)
	return row, nil
}
func (f *fakeQ) AddWorkSubject(_ context.Context, a dbq.AddWorkSubjectParams) error {
	f.workSubjects = append(f.workSubjects, a)
	return nil
}
func (f *fakeQ) AddWorkContributor(_ context.Context, a dbq.AddWorkContributorParams) error {
	f.workContrib = append(f.workContrib, a)
	return nil
}
func (f *fakeQ) AddEditionContributor(_ context.Context, a dbq.AddEditionContributorParams) error {
	f.edContrib = append(f.edContrib, a)
	return nil
}

// Returns the edition that owns the identifier. `owns` lets a test say the
// identifier already belongs to somebody ELSE, which is the collision case —
// and the case that must not abort the transaction.
func (f *fakeQ) AddEditionIdentifier(_ context.Context, a dbq.AddEditionIdentifierParams) (pgtype.UUID, error) {
	f.identifiers = append(f.identifiers, a)
	if owner, taken := f.owns[a.Scheme+"="+a.Value]; taken {
		return owner, nil
	}
	return a.EditionID, nil
}

func (f *fakeQ) IdentifierRefused(_ context.Context, a dbq.IdentifierRefusedParams) (bool, error) {
	return f.refused[a.Scheme+"="+a.Value], nil
}

func (f *fakeQ) EditionsShareWork(context.Context, dbq.EditionsShareWorkParams) (bool, error) {
	return f.sameBook, nil
}

func (f *fakeQ) ListGroupingsForContentHash(_ context.Context, hash string) ([]dbq.ListGroupingsForContentHashRow, error) {
	var out []dbq.ListGroupingsForContentHashRow
	if g, ok := f.existing[hash]; ok {
		// The title travels with the grouping, as the real query returns it.
		out = append(out, dbq.ListGroupingsForContentHashRow{
			BookGrouping: g, Role: "content", Title: f.titles[hash],
		})
	}
	for _, g := range f.alsoHeld[hash] {
		out = append(out, dbq.ListGroupingsForContentHashRow{BookGrouping: g, Role: "content"})
	}
	return out, nil
}

func (f *fakeQ) SetEditionCoverIfUnlocked(_ context.Context, p dbq.SetEditionCoverIfUnlockedParams) (int64, error) {
	f.covers = append(f.covers, p)
	if f.coverLocked {
		return 0, nil
	}
	return 1, nil
}

func (f *fakeQ) UpsertFieldCandidate(_ context.Context, p dbq.UpsertFieldCandidateParams) (dbq.FieldCandidate, error) {
	f.candidates = append(f.candidates, p)
	return dbq.FieldCandidate{ID: f.id(), EntityID: p.EntityID, FieldName: p.FieldName, SourceRef: p.SourceRef}, nil
}

func (f *fakeQ) ListFieldCandidates(_ context.Context, _ dbq.ListFieldCandidatesParams) ([]dbq.FieldCandidate, error) {
	return f.existingCandidates, nil
}

func (f *fakeQ) ListEditionFileCoverHashes(_ context.Context, _ pgtype.UUID) ([]string, error) {
	return f.fileCoverHashes, nil
}

func (f *fakeQ) UpsertFieldProvenance(_ context.Context, p dbq.UpsertFieldProvenanceParams) (dbq.FieldProvenance, error) {
	f.provenance = append(f.provenance, p)
	return dbq.FieldProvenance{}, nil
}

func (f *fakeQ) GetEditionForGrouping(_ context.Context, id pgtype.UUID) (dbq.GetEditionForGroupingRow, error) {
	return dbq.GetEditionForGroupingRow{
		Edition:    dbq.Edition{ID: id},
		GroupingID: id,
	}, nil
}

func (f *fakeQ) CountChapters(_ context.Context, _ pgtype.UUID) (int64, error) {
	return f.existingChapters, nil
}

// Allowed unless a test says otherwise, which is what the real function says
// for a field nothing has claimed. `chaptersRefused` is the other case: a
// person's list, or Audnexus's, which a file tag does not outrank.
func (f *fakeQ) FieldWriteAllowed(_ context.Context, p dbq.FieldWriteAllowedParams) (bool, error) {
	if p.FieldName == "chapters" && f.chaptersRefused {
		return false, nil
	}
	return true, nil
}

func (f *fakeQ) InsertChapter(_ context.Context, p dbq.InsertChapterParams) (dbq.Chapter, error) {
	f.chapters = append(f.chapters, p)
	return dbq.Chapter{}, nil
}

var _ Querier = (*fakeQ)(nil)

// ---------------------------------------------------------------- fixtures

func sampleDir() scanner.DirectoryScan {
	now := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	mk := func(name, hash, stream string, track string, dur float64) scanner.MediaFile {
		return scanner.MediaFile{
			Path: "/root/" + name, RelPath: name, SizeBytes: 1000,
			ModTime: now, ContentHash: hash, StreamHash: stream,
			Tags:  scanner.Tags{Album: "Lilliput", Track: track, Source: "id3v2"},
			Probe: scanner.Probe{Codec: "mp3", DurationSeconds: dur, SampleRate: 44100, Channels: 2},
		}
	}
	return scanner.DirectoryScan{
		Dir: "Bram Stoker/Dark Tales/4 - Lilliput (2020)",
		Audio: []scanner.MediaFile{
			mk("Lilliput (1).mp3", "hash1", "stream1", "1/2", 3600),
			mk("Lilliput (2).mp3", "hash2", "stream2", "2/2", 3600),
		},
		Sidecar: &scanner.Sidecar{
			Title: "Lilliput", Authors: []string{"Bram Stoker"},
			Narrators: []string{"Sam Carter"}, ASIN: "B0FAKE0021",
			Publisher: "Audible Originals",
			Chapters:  []scanner.SidecarChapter{{Start: 0, End: 7200}},
		},
	}
}

func newIngester(q *fakeQ) *Ingester {
	return &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "audiobook",
	}}
}

// ---------------------------------------------------------------- tests

func TestIngestDirectoryWritesTheWholeBook(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	a := grouping.Assemble(d.Candidate())

	res, err := in.IngestDirectory(context.Background(), d, a)
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if res.Skipped {
		t.Fatalf("skipped: %s", res.SkipReason)
	}
	if len(q.files) != 2 {
		t.Errorf("wrote %d media files, want 2", len(q.files))
	}
	if len(q.works) != 1 || len(q.editions) != 1 || len(q.editionWork) != 1 {
		t.Errorf("works=%d editions=%d editionWork=%d", len(q.works), len(q.editions), len(q.editionWork))
	}
	if len(q.groupings) != 1 {
		t.Fatalf("wrote %d groupings, want 1", len(q.groupings))
	}
	if len(q.members) != 2 {
		t.Errorf("wrote %d grouping members, want 2", len(q.members))
	}

	// The assembly agreed on album, track and mtime, so this is a confirm.
	if q.groupings[0].Status != "confirmed" {
		t.Errorf("status = %q, want confirmed (confidence %.2f)", q.groupings[0].Status, a.Confidence)
	}

	// Members must be in PLAYBACK order with contiguous ordinals. A gap here
	// means a file was dropped between the engine and the database.
	for i, m := range q.members {
		if m.Ordinal != int32(i) {
			t.Errorf("member %d has ordinal %d", i, m.Ordinal)
		}
		if m.Role != "content" {
			t.Errorf("member %d role = %q", i, m.Role)
		}
	}
}

// TestTitleComesFromTheDirectory is grounded, not stylistic: a fair share of
// ebook sidecars name a different book than their own
// directory — a warehouse SKU, a bare ASIN, an unrelated novel.
func TestTitleComesFromTheDirectory(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.Title = "X12 Shrinkwrap Mixed Lot" // a warehouse SKU
	a := grouping.Assemble(d.Candidate())

	if _, err := in.IngestDirectory(context.Background(), d, a); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if len(q.works) != 1 {
		t.Fatalf("works = %d", len(q.works))
	}
	// The directory's own name still WINS over the lying sidecar — that is what
	// this test is about — but it arrives without the filing decoration:
	// "4 - Lilliput (2020)" is the folder, not the book.
	if got := q.works[0].Title; got != "Lilliput" {
		t.Errorf("title = %q, want the book's name from its own directory", got)
	}
}

// TestContributorsSplitByLevel: authors hang off the WORK, narrators off the
// EDITION, because they attach to different things.
func TestContributorsSplitByLevel(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	mustIngest(t, in, d)
	if len(q.workContrib) != 1 || q.workContrib[0].Role != "author" {
		t.Errorf("work contributors = %+v", q.workContrib)
	}
	if len(q.edContrib) != 1 || q.edContrib[0].Role != "narrator" {
		t.Errorf("edition contributors = %+v", q.edContrib)
	}
}

// TestAStudioIsNotAnAuthor is the GraphicAudio bug, stated as a test.
//
// `1 - The Monster Men - GraphicAudio (2007)` reached the catalogue with
// mustIngest ingests d as its own files assemble it, failing the test on an
// error.
func mustIngest(t *testing.T, in *Ingester, d scanner.DirectoryScan) Result {
	t.Helper()
	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	return res
}

// `authors: ["GraphicAudio"]` — Audiobookshelf split that folder name the same
// way we do and wrote the studio into the sidecar as a person, which would list
// GraphicAudio beside Edgar Rice Burroughs as a co-author.
func TestAStudioIsNotAnAuthor(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Edgar Rice Burroughs/The Monster Men/1 - The Monster Men - GraphicAudio (2007)"
	d.Sidecar.Authors = []string{"GraphicAudio"}

	mustIngest(t, in, d)
	got := authorNames(q)
	if len(got) != 1 || got[0] != "Edgar Rice Burroughs" {
		t.Errorf("authors = %v, want [Edgar Rice Burroughs] — the studio dropped and "+
			"the folder read instead", got)
	}
}

// TestASidecarNamingNobodyFallsBackToTheFolder covers three real books.
//
// The Call of the Wild, The Story Girl and The Blue Castle were catalogued with no author at
// all, each one filed under the person who wrote it. The folder was never read.
func TestASidecarNamingNobodyFallsBackToTheFolder(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Jack London/The Call of the Wild/1 - The Call of the Wild (2005)"
	d.Sidecar.Authors = nil

	mustIngest(t, in, d)
	if got := authorNames(q); len(got) != 1 || got[0] != "Jack London" {
		t.Errorf("authors = %v, want [Jack London]", got)
	}
}

// TestTheFolderDoesNotOverrideAStatedAuthor falsifies the two tests above.
//
// Both would also pass if `authors` ignored the sidecar entirely and always
// read the folder — and that is a DIFFERENT, worse function: the sidecar has a
// metadata provider behind it and the folder has whatever was typed. This is
// the case that tells the two apart, and it fails if the fallback ever becomes
// an override.
func TestTheFolderDoesNotOverrideAStatedAuthor(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Stoker, Bram/Dark Tales/4 - Lilliput (2020)" // the folder, inverted
	d.Sidecar.Authors = []string{"Bram Stoker"}

	mustIngest(t, in, d)
	if got := authorNames(q); len(got) != 1 || got[0] != "Bram Stoker" {
		t.Errorf("authors = %v, want [Bram Stoker] — the sidecar's spelling, "+
			"not the folder's", got)
	}
}

// TestABookLooseAtTheRootStaysAuthorless.
//
// Such a directory is rare — books sit two or three folders deep — but a
// one-segment path would otherwise credit a book to its own title, and a wrong
// author is worse than none.
func TestABookLooseAtTheRootStaysAuthorless(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Lilliput"
	d.Sidecar.Authors = nil

	mustIngest(t, in, d)
	if got := authorNames(q); len(got) != 0 {
		t.Errorf("authors = %v, want none — %q is the book, not its author", got, d.Dir)
	}
}

// authorNames is who the work ended up credited to, resolved through the person
// rows so the assertion reads names rather than ids.
func authorNames(q *fakeQ) []string {
	byID := map[pgtype.UUID]string{}
	for _, p := range q.peopleBySort {
		byID[p.ID] = p.Name
	}
	var out []string
	for _, c := range q.workContrib {
		if c.Role == "author" {
			out = append(out, byID[c.PersonID])
		}
	}
	return out
}

// TestOneAuthorAcrossManyBooks: every book by one author credits ONE person,
// whichever way round each book spells the name. "Burroughs, Edgar Rice" and
// "Edgar Rice Burroughs" are both common in real metadata, sometimes for the
// same person; NormalizePerson folds them, and the person row is found by that
// key. Without it each book makes its own person, and "everything by Edgar
// Rice Burroughs" cannot be answered.
func TestOneAuthorAcrossManyBooks(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)

	var ids []pgtype.UUID
	for i, author := range []string{"Burroughs, Edgar Rice", "Edgar Rice Burroughs", "Edgar Rice Burroughs"} {
		d := sampleDir()
		d.Dir = "Edgar Rice Burroughs/Book" + string(rune('A'+i))
		d.Sidecar.Authors = []string{author}
		d.Sidecar.Narrators = nil
		d.Sidecar.Series = nil
		d.Audio[0].ContentHash = string(rune('a' + i))
		if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
			t.Fatalf("ingest %q: %v", author, err)
		}
		ids = append(ids, q.workContrib[len(q.workContrib)-1].PersonID)
	}

	for i, id := range ids {
		if id != ids[0] {
			t.Errorf("book %d got person %v, want the same author as book 0 (%v)", i, id, ids[0])
		}
	}
	if len(q.peopleBySort) != 1 {
		t.Fatalf("distinct people = %d, want 1: %+v", len(q.peopleBySort), q.people)
	}
	// The key is what matches; the DISPLAY name is the first spelling, as written.
	if got, want := q.people[0].SortName, grouping.NormalizePerson("Edgar Rice Burroughs"); got != want {
		t.Errorf("sort_name = %q, want the normalised key %q", got, want)
	}
	if q.people[0].Name != "Burroughs, Edgar Rice" {
		t.Errorf("name = %q, want the source spelling kept for display", q.people[0].Name)
	}
}

// TestISBN10InTheASINField is the Sylvie and Bruno case: "0000000345" sits in the
// sidecar's asin field and is an ISBN-10. Filing it as an ASIN would put it in
// the wrong namespace and let it collide with a real one.
func TestISBN10InTheASINField(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.ASIN = "0000000345"
	mustIngest(t, in, d)
	if len(q.identifiers) != 1 {
		t.Fatalf("identifiers = %+v", q.identifiers)
	}
	if q.identifiers[0].Scheme != "isbn10" {
		t.Errorf("scheme = %q, want isbn10", q.identifiers[0].Scheme)
	}

	// A genuine ASIN must still be filed as one.
	q2 := &fakeQ{}
	in2 := newIngester(q2)
	d2 := sampleDir()
	if _, err := in2.IngestDirectory(context.Background(), d2, grouping.Assemble(d2.Candidate())); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if len(q2.identifiers) != 1 || q2.identifiers[0].Scheme != "asin" {
		t.Errorf("identifiers = %+v", q2.identifiers)
	}
}

// TestGhostDirectoryWritesNothing: ebook libraries hold directories with a
// sidecar and no book. Inventing an edition for one is how they
// got into Audiobookshelf's catalogue in the first place.
func TestGhostDirectoryWritesNothing(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := scanner.DirectoryScan{Dir: "Author/Ghost", Sidecar: &scanner.Sidecar{Title: "Ghost"}}

	res := mustIngest(t, in, d)
	if !res.Skipped {
		t.Fatal("a directory with no content files must be skipped")
	}
	if len(q.works)+len(q.editions)+len(q.groupings) != 0 {
		t.Errorf("wrote rows for a ghost: works=%d editions=%d groupings=%d",
			len(q.works), len(q.editions), len(q.groupings))
	}
}

// TestSignalsAreRenderable: the review queue reads book_groupings.signals, so
// every signal must arrive with its raw observation attached.
func TestSignalsAreRenderable(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	mustIngest(t, in, d)
	var payload struct {
		Confidence float64 `json:"confidence"`
		Signals    []struct {
			Name        string `json:"name"`
			Verdict     string `json:"verdict"`
			Observation string `json:"observation"`
		} `json:"signals"`
	}
	if err := json.Unmarshal(q.groupings[0].Signals, &payload); err != nil {
		t.Fatalf("signals are not valid json: %v", err)
	}
	if len(payload.Signals) == 0 {
		t.Fatal("no signals recorded")
	}
	for _, s := range payload.Signals {
		if s.Name == "" || s.Verdict == "" {
			t.Errorf("signal missing name or verdict: %+v", s)
		}
		if s.Observation == "" {
			t.Errorf("signal %q has no observation — the queue would show a verdict with no evidence", s.Name)
		}
	}
}

// TestReconcileRecordsAutoDecisionsToo. A merge the engine made without asking
// is still a decision, and a ledger that records only the hard cases cannot
// answer "why is this one book?" afterwards.
func TestReconcileRecordsAutoDecisionsToo(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	a := Result{Dir: "a", GroupingID: q.id()}
	b := Result{Dir: "b", GroupingID: q.id()}

	auto := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: true, Confidence: 1,
		Paired: []string{"shared ASIN B0FAKE0021"}, Reasons: []string{"all 2 files match"},
	}
	if _, err := in.Reconcile(context.Background(), a, b, auto); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(q.recon) != 1 {
		t.Fatalf("an automatic merge wrote %d rows, want 1", len(q.recon))
	}
	if q.recon[0].Proposed != "same" {
		t.Errorf("proposed = %q", q.recon[0].Proposed)
	}

	// A distinct verdict was never a question and must raise nothing — but it
	// must close whatever card an earlier scan left open for the pair.
	before := len(q.recon)
	none := grouping.Proposal{Relation: grouping.RelationDistinct}
	if _, err := in.Reconcile(context.Background(), a, b, none); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(q.recon) != before {
		t.Errorf("a `distinct` verdict wrote a queue row")
	}
	if len(q.withdrawn) != 1 || q.withdrawn[0].GroupingA != a.GroupingID || q.withdrawn[0].GroupingB != b.GroupingID {
		t.Errorf("a `distinct` verdict withdrew %+v, want the pair's open card", q.withdrawn)
	}

	// One grouping is not a pair, and there is nothing to withdraw about it.
	q.withdrawn = nil
	if _, err := in.Reconcile(context.Background(), a, a, none); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(q.withdrawn) != 0 {
		t.Errorf("withdrew a pair of one grouping with itself")
	}
}

func TestFormatFloat(t *testing.T) {
	cases := []struct {
		in     float64
		places int
		want   string
	}{
		{1, 4, "1.0000"},
		{0.8, 4, "0.8000"},
		{0.6666666, 4, "0.6667"},
		{3600.5, 3, "3600.500"},
		{0, 4, "0.0000"},
		{0.99999, 4, "1.0000"}, // carries into the whole part
	}
	for _, c := range cases {
		if got := formatFloat(c.in, c.places); got != c.want {
			t.Errorf("formatFloat(%v, %d) = %q, want %q", c.in, c.places, got, c.want)
		}
	}
}

func TestGroupingStatusNeverQuarantines(t *testing.T) {
	// 'quarantined' is an operator action. A rescan must not be able to invent
	// one, or a human decision becomes something the engine can assign.
	for _, d := range []grouping.Disposition{grouping.DispositionConfirm, grouping.DispositionReview} {
		if got := groupingStatus(d); got == "quarantined" {
			t.Errorf("disposition %q produced %q", d, got)
		}
	}
}

// A COLLIDING IDENTIFIER IS AN ALERT, NOT AN ERROR. edition_identifiers has a
// global unique index on (scheme, value), and a raise would abort the Postgres
// transaction, so the alert written next would fail with 25P02 and name the
// wrong error. The insert resolves on (scheme, value) and returns the OWNER,
// so the collision is detected without raising.
func TestACollidingIdentifierIsAlertedNotRaised(t *testing.T) {
	other := pgtype.UUID{Bytes: [16]byte{9, 9, 9}, Valid: true}
	q := &fakeQ{owns: map[string]pgtype.UUID{"asin=B00TEST": other}}

	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}}
	mine := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}

	err := in.identifiers(context.Background(), scanner.DirectoryScan{
		Dir:     "/library/Some Book",
		Sidecar: &scanner.Sidecar{ASIN: "B00TEST"},
	}, nil, mine)

	if err != nil {
		t.Fatalf("a collision must be reported, not returned as a failure: %v", err)
	}
	if len(q.alerts) == 0 {
		t.Error("the collision was swallowed; it has to reach a human")
	}
}

// An identifier held by another copy of the same book — the audiobook of an
// ebook — is no news, and one settled as not this edition's is not claimed
// at all.
func TestAnIdentifierOfThisBookOrSettledAgainstItRaisesNothing(t *testing.T) {
	other := pgtype.UUID{Bytes: [16]byte{9, 9, 9}, Valid: true}
	mine := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	scan := scanner.DirectoryScan{Dir: "/library/Some Book", Sidecar: &scanner.Sidecar{ASIN: "B00TEST"}}

	q := &fakeQ{owns: map[string]pgtype.UUID{"asin=B00TEST": other}, sameBook: true}
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}}
	if err := in.identifiers(context.Background(), scan, nil, mine); err != nil {
		t.Fatal(err)
	}
	if len(q.alerts) != 0 {
		t.Errorf("alerted about an identifier the book's other copy holds: %+v", q.alerts)
	}

	q = &fakeQ{owns: map[string]pgtype.UUID{"asin=B00TEST": other}, refused: map[string]bool{"asin=B00TEST": true}}
	in = &Ingester{Q: q, Target: Target{Format: "audiobook"}}
	if err := in.identifiers(context.Background(), scan, nil, mine); err != nil {
		t.Fatal(err)
	}
	if len(q.alerts) != 0 || len(q.identifiers) != 0 {
		t.Errorf("a settled identifier was claimed again: alerts %+v, claims %+v", q.alerts, q.identifiers)
	}
}

// The ordinary case: the identifier is ours, so nothing is alerted.
func TestOurOwnIdentifierRaisesNoAlert(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}}
	mine := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}

	if err := in.identifiers(context.Background(), scanner.DirectoryScan{
		Dir:     "/library/Some Book",
		Sidecar: &scanner.Sidecar{ASIN: "B00MINE"},
	}, nil, mine); err != nil {
		t.Fatal(err)
	}
	if len(q.alerts) != 0 {
		t.Errorf("alerted about an identifier that is our own: %+v", q.alerts)
	}
}

// TestAnAudiobookInTheEbookLibraryIsStillCatalogued: mp3 files under an EBOOK
// library are still a book. Picking content by the library's format alone
// would find no ebooks and skip the directory, leaving a book on the shelf
// absent from the catalogue with nothing on any screen to say why.
func TestAnAudiobookInTheEbookLibraryIsStillCatalogued(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	d := scanner.DirectoryScan{
		Dir: "E. Nesbit/Driftwood",
		Audio: []scanner.MediaFile{
			{Path: "/b/Driftwood (1).mp3", RelPath: "Driftwood (1).mp3", ContentHash: "h1", Probe: scanner.Probe{DurationSeconds: 1800}},
			{Path: "/b/Driftwood (2).mp3", RelPath: "Driftwood (2).mp3", ContentHash: "h2", Probe: scanner.Probe{DurationSeconds: 1800}},
		},
		Sidecar: &scanner.Sidecar{Title: "Driftwood", Authors: []string{"E. Nesbit"}},
	}

	res := mustIngest(t, in, d)
	if res.Skipped {
		t.Fatalf("a book in the wrong folder is still a book, got skipped: %s", res.SkipReason)
	}
	if len(q.editions) != 1 {
		t.Fatalf("editions written = %d, want 1", len(q.editions))
	}
	// The FILES decide, not the library. Catalogued as an ebook it would have
	// no runtime, no player, and a page count it does not have.
	if got := q.editions[0].Format; got != "audiobook" {
		t.Errorf("format = %q, want audiobook — the directory holds mp3 files", got)
	}
	if !res.Misfiled {
		t.Error("res.Misfiled is false; nothing would tell the operator to move it")
	}
	// Both files are the book, not just the one that matched some filter.
	if len(q.members) != 2 {
		t.Errorf("grouping members = %d, want 2", len(q.members))
	}

	// And it says so, once, with the action attached.
	var misfiled []dbq.RaiseMetadataAlertParams
	for _, a := range q.alerts {
		if a.Kind == "misfiled_format" {
			misfiled = append(misfiled, a)
		}
	}
	if len(misfiled) != 1 {
		t.Fatalf("misfiled_format alerts = %d, want exactly 1: %+v", len(misfiled), q.alerts)
	}
	if misfiled[0].FieldName != "format" {
		t.Errorf("field = %q, want format — the queue shows this to the reader", misfiled[0].FieldName)
	}
	if !strings.Contains(string(misfiled[0].Detail), "move the folder") {
		t.Errorf("alert does not say what to do: %s", misfiled[0].Detail)
	}
	// And WHICH folder. The fix is a filing job; naming the action without
	// naming the directory leaves the operator to go and find it.
	if !strings.Contains(string(misfiled[0].Detail), "E. Nesbit/Driftwood") {
		t.Errorf("alert does not say which folder to move: %s", misfiled[0].Detail)
	}
}

// TestABonusPDFDoesNotMakeAnAudiobookAnEbook is the other half of contentOf,
// and the reason the fallback is not symmetric.
//
// An audiobook routinely ships with a bonus PDF. Deciding format by "whichever
// pile is non-empty" would be ambiguous here; deciding it by "the library's
// format unless that pile is empty" is not. Nor does it raise a scan warning,
// which would be an alert about nothing.
func TestABonusPDFDoesNotMakeAnAudiobookAnEbook(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q) // audiobook library

	d := scanner.DirectoryScan{
		Dir: "Author/Book",
		Audio: []scanner.MediaFile{
			{Path: "/a/01.m4b", RelPath: "01.m4b", ContentHash: "h1", Probe: scanner.Probe{DurationSeconds: 3600}},
		},
		Ebooks: []scanner.MediaFile{
			{Path: "/a/bonus.pdf", RelPath: "bonus.pdf", ContentHash: "h2"},
		},
	}

	res := mustIngest(t, in, d)
	if res.Misfiled {
		t.Error("a bonus PDF beside an audiobook is not a filing error")
	}
	if q.editions[0].Format != "audiobook" {
		t.Errorf("format = %q, want audiobook", q.editions[0].Format)
	}
	// The PDF is not content, so it is not a member of the book's grouping.
	if len(q.members) != 1 {
		t.Errorf("grouping members = %d, want 1 — the PDF is not a chapter", len(q.members))
	}
	for _, a := range q.alerts {
		if a.Kind == "misfiled_format" {
			t.Errorf("alerted about a perfectly ordinary audiobook: %s", a.Detail)
		}
	}
}

// TestABookIsPlacedInThePathsSeries: Audiobookshelf's sidecars commonly leave
// their `series` field empty (`"series": []`), so the directory tree is often
// the only source there is.
func TestABookIsPlacedInThePathsSeries(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Erckmann-Chatrian/Romans Nationaux/7 - The Polish Jew (2017)"
	// The path is the FALLBACK. sampleDir's sidecar states no series, which is
	// the case this covers; the sidecar-led path is TestABookIsPlacedInEvery-
	// SeriesItsSidecarNames below.
	d.Sidecar.Series = nil

	mustIngest(t, in, d)
	if len(q.series) != 1 || q.series[0].Name != "Romans Nationaux" {
		t.Fatalf("series written = %+v, want one named Romans Nationaux", q.series)
	}
	// The KEY, not the display string — the same convention person() follows,
	// and what the unique index is on.
	if q.series[0].SortName != grouping.NormalizeTitle("Romans Nationaux") {
		t.Errorf("sort_name = %q, want the normalised key", q.series[0].SortName)
	}
	if len(q.workSeries) != 1 {
		t.Fatalf("work_series rows = %d, want 1", len(q.workSeries))
	}
	if q.workSeries[0].Position != "7" {
		t.Errorf("position = %q, want 7", q.workSeries[0].Position)
	}
	if !q.workSeries[0].PositionSort.Valid {
		t.Error("position_sort is NULL for a plainly numbered book; it would sort last")
	}
	// The WORK, never the edition: the audiobook and the EPUB of The Polish
	// Jew are both book 7 of Romans Nationaux.
	if q.workSeries[0].WorkID != q.workContrib[0].WorkID {
		t.Error("series was hung off something other than the work")
	}
}

// TestThreeSpellingsAreOneSeries: one series filed under folders that differ
// only by a curly apostrophe and a leading article is one series row. Which
// paths and sidecar strings name a series at all is the scanner's to say
// (TestFiledSeriesReadsThePath), and how a name folds is grouping's; this is
// the row they land on.
func TestThreeSpellingsAreOneSeries(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	for i, dir := range []string{
		"Lewis Carroll/Alice’s Adventures in Wonderland/1 - AlicesAdventures2005)",
		"Lewis Carroll/Alice's Adventures in Wonderland/2 - Through the Looking-Glass (2006)",
		"Lewis Carroll/Alice's Adventures in Wonderland/3 - The Hunting of the Snark (2007)",
	} {
		d := sampleDir()
		d.Dir = dir
		// Distinct content per book, or the second would be recognised as the
		// first and never reach the work.
		d.Audio[0].ContentHash = string(rune('a' + i))
		if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
			t.Fatalf("ingest %s: %v", dir, err)
		}
	}
	// ONE series row. The unique index on sort_name is what makes this true in
	// Postgres; the fake honours it the same way.
	if len(q.series) != 1 {
		t.Errorf("series rows = %d, want 1 — three spellings are one series: %+v",
			len(q.series), q.series)
	}
	if len(q.workSeries) != 3 {
		t.Errorf("work_series rows = %d, want 3", len(q.workSeries))
	}
	first := q.workSeries[0].SeriesID
	for _, ws := range q.workSeries {
		if ws.SeriesID != first {
			t.Error("the three books landed in different series")
		}
	}
}

// TestABookIsPlacedInEverySeriesItsSidecarNames.
//
// The sidecar is the primary source and places far more books than the path
// does — and it is the only one that can place an ebook in a library filed
// flat. It also states MEMBERSHIPS the path cannot
// express: "Through the Looking-Glass" is book 2 of the
// Alice and number 128 of the SF Masterworks imprint.
func TestABookIsPlacedInEverySeriesItsSidecarNames(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Lewis Carroll/Through the Looking-Glass"
	d.Sidecar.Series = []string{
		"Alice's Adventures in Wonderland #2",
		"SF Masterworks #128",
		// Rejected, and it must not take the other two down with it.
		"Humorous Science Fiction (Books) #3",
	}

	mustIngest(t, in, d)
	if len(q.series) != 2 {
		t.Fatalf("series rows = %d, want 2: %+v", len(q.series), q.series)
	}
	if len(q.workSeries) != 2 {
		t.Fatalf("work_series rows = %d, want 2", len(q.workSeries))
	}
	got := map[string]string{}
	for i, ws := range q.workSeries {
		got[q.series[i].Name] = ws.Position
	}
	if got["Alice's Adventures in Wonderland"] != "2" || got["SF Masterworks"] != "128" {
		t.Errorf("placements = %+v", got)
	}
}

// TestTheBlurbAndTheYearAreKept: most sidecars carry a description and a
// published year, and ingest was writing neither —
// the columns existed and nothing filled them, which is why the book page had
// a format, a runtime and nothing to read.
func TestTheBlurbAndTheYearAreKept(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.Description = "John Carter of Virginia wakes to find himself cursed."
	d.Sidecar.Year = "2005"

	mustIngest(t, in, d)
	if q.works[0].Description == nil || *q.works[0].Description != d.Sidecar.Description {
		t.Errorf("description = %v, want the blurb", q.works[0].Description)
	}
	// On the WORK, because a blurb is about the book rather than about one
	// recording of it.
	if !q.works[0].OriginalPublicationDate.Valid ||
		q.works[0].OriginalPublicationDate.Time.Year() != 2005 {
		t.Errorf("publication date = %+v, want 2005", q.works[0].OriginalPublicationDate)
	}
	if !q.editions[0].ReleaseDate.Valid || q.editions[0].ReleaseDate.Time.Year() != 2005 {
		t.Errorf("release date = %+v, want 2005", q.editions[0].ReleaseDate)
	}
}

// TestAnImplausibleYearIsNotADate. "0000" and a five-digit year are both real
// shapes in this kind of metadata, and a parse artifact must not become a fact
// the page then renders.
func TestAnImplausibleYearIsNotADate(t *testing.T) {
	for _, year := range []string{"", "0000", "20177", "abcd", "202"} {
		if got := publicationYear(year); got.Valid {
			t.Errorf("publicationYear(%q) = %+v, want no date", year, got)
		}
	}
	if got := publicationYear("2017"); !got.Valid || got.Time.Year() != 2017 {
		t.Errorf("publicationYear(2017) = %+v", got)
	}
	// January the first, and the API exposes it back as a YEAR — rendering
	// "1 January 2017" would invent a day nobody stated.
	if got := publicationYear("2017"); got.Time.Month() != time.January || got.Time.Day() != 1 {
		t.Errorf("publicationYear(2017) = %v, want the first of January", got.Time)
	}
}

// ebookDir is an ebook directory whose .epub states more than its sidecar does.
// The .azw3 beside it carries nothing, which is the real shape: only the EPUB
// has a package document.
func ebookDir(sidecar *scanner.Sidecar, opf scanner.Tags) scanner.DirectoryScan {
	opf.Source = "opf"
	return scanner.DirectoryScan{
		Dir:     "H. G. Wells/The War of the Worlds",
		Sidecar: sidecar,
		Ebooks: []scanner.MediaFile{
			{Path: "/b/The War of the Worlds.azw3", RelPath: "The War of the Worlds.azw3", ContentHash: "z1"},
			{Path: "/b/The War of the Worlds.epub", RelPath: "The War of the Worlds.epub", ContentHash: "z2", Tags: opf},
		},
	}
}

// TestTheEbookFillsWhatTheSidecarLeftBlank: most EPUBs carry a description,
// a publisher and a date — and readTags had no .epub case, so for an ebook
// library the sidecar was the only source.
func TestTheEbookFillsWhatTheSidecarLeftBlank(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	// A sidecar that names the book and nothing else, which is the ordinary
	// shape for the books this helps.
	d := ebookDir(&scanner.Sidecar{Title: "The War of the Worlds", Authors: []string{"H. G. Wells"}},
		scanner.Tags{
			Title:       "The War of the Worlds",
			Publisher:   "Crown Publishing Group",
			Language:    "en-US",
			Description: "The Time Traveller was expounding a recondite matter to us.",
			Year:        "2014",
			ISBNs:       []string{"9780000000279"},
		})

	mustIngest(t, in, d)
	if q.works[0].Description == nil || *q.works[0].Description == "" {
		t.Error("the EPUB's blurb was dropped")
	}
	if q.editions[0].Publisher == nil || *q.editions[0].Publisher != "Crown Publishing Group" {
		t.Errorf("publisher = %v", q.editions[0].Publisher)
	}
	if !q.editions[0].ReleaseDate.Valid || q.editions[0].ReleaseDate.Time.Year() != 2014 {
		t.Errorf("release date = %+v", q.editions[0].ReleaseDate)
	}
	// The ISBN reaches the identifier table, where the grouping engine can use
	// it — an audiobook and an ebook of one book rarely
	// share an identifier today.
	var isbn bool
	for _, id := range q.identifiers {
		if id.Value == "9780000000279" {
			isbn = true
		}
	}
	if !isbn {
		t.Errorf("the EPUB's ISBN never reached the catalogue: %+v", q.identifiers)
	}
}

// FILL, NEVER OVERRIDE. A fair share of ebook sidecars name a
// different book than their own directory, so a source that is wrong that often must not
// gain a second way to win — but neither may the file quietly replace a value
// the sidecar did state.
func TestTheSidecarStillWinsWhereItSpoke(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	d := ebookDir(&scanner.Sidecar{
		Title:       "The War of the Worlds",
		Authors:     []string{"H. G. Wells"},
		Publisher:   "Audible Studios",
		Description: "The sidecar's own blurb.",
		Year:        "2011",
	}, scanner.Tags{
		Publisher:   "Crown Publishing Group",
		Description: "The publisher's blurb.",
		Year:        "2014",
	})

	mustIngest(t, in, d)
	if got := *q.editions[0].Publisher; got != "Audible Studios" {
		t.Errorf("publisher = %q, want the sidecar's", got)
	}
	if got := *q.works[0].Description; got != "The sidecar's own blurb." {
		t.Errorf("description = %q, want the sidecar's", got)
	}
	if q.editions[0].ReleaseDate.Time.Year() != 2011 {
		t.Errorf("year = %d, want the sidecar's 2011", q.editions[0].ReleaseDate.Time.Year())
	}
}

// An audiobook has no package document, so every fallback must be a no-op
// rather than reaching into an .mp3's tags for a publisher.
func TestAnAudiobookIsUnaffected(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.Publisher = ""
	d.Sidecar.Description = ""

	mustIngest(t, in, d)
	if q.editions[0].Publisher != nil {
		t.Errorf("publisher = %v, want none — an mp3 states no OPF publisher", q.editions[0].Publisher)
	}
	if q.works[0].Description != nil {
		t.Errorf("description = %v, want none", q.works[0].Description)
	}
}

// The narrator comes from the sidecar, and the composer tag fills it only when
// the sidecar names nobody: every audiobook tagger in common use writes the
// narrator there. A stated narrator has a provider behind it and the tag is a
// guess about the same thing, so the tag fills and never overrides. No
// narrator anywhere is an ordinary book, as most ebooks are.
func TestTheComposerTagFillsAMissingNarrator(t *testing.T) {
	for _, c := range []struct {
		name     string
		stated   []string
		composer string
		want     []string
	}{
		{"the tag fills a missing narrator", nil, "Sam Carter", []string{"Sam Carter"}},
		{"a stated narrator beats the tag", []string{"Sam Carter"}, "Somebody Else", []string{"Sam Carter"}},
		{"nobody anywhere is nobody", nil, "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := &fakeQ{}
			in := newIngester(q)
			d := sampleDir()
			d.Sidecar.Narrators = c.stated
			d.Audio[0].Tags.Composer = c.composer

			mustIngest(t, in, d)
			if got := narratorNames(q); !reflect.DeepEqual(got, c.want) {
				t.Errorf("narrators = %q, want %q", got, c.want)
			}
		})
	}
}

// PHANTASMAGORIA's sidecar names three narrators in one string. They are
// three people with three credits, in the order stated — not one person called
// "Charles Darwin/Taylor Quinn/Alex Rowe".
func TestASlashJoinedNarratorIsThreePeople(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.Narrators = []string{"Charles Darwin/Taylor Quinn/Alex Rowe"}

	mustIngest(t, in, d)
	var got []int32
	for _, c := range q.edContrib {
		if c.Role == "narrator" {
			got = append(got, c.Ordinal)
		}
	}
	if len(got) != 3 {
		t.Fatalf("narrator credits = %v, want 3", got)
	}
	for i, ord := range got {
		if ord != int32(i) {
			t.Errorf("credit %d has ordinal %d; the stated order was lost", i, ord)
		}
	}
	for _, p := range q.people {
		if strings.Contains(p.Name, "/") {
			t.Errorf("a person was created with the separator in their name: %q", p.Name)
		}
	}
}

// TestSubjectsComeFromEverySourceThatSaysSo. Most sidecars carry a genre,
// some carry tags, many EPUBs a dc:subject, and audio files a TCON — and there was
// no table, so all of it was read past.
func TestSubjectsComeFromEverySourceThatSaysSo(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.Genres = []string{"Science Fiction & Fantasy"}
	d.Sidecar.Tags = []string{"A Voyage to Arcturus", "First Contact"}
	d.Audio[0].Tags.Genre = "Audiobook"

	mustIngest(t, in, d)
	got := map[string]string{}
	for _, sub := range q.subjects {
		got[sub.Label] = sub.Kind
	}
	// Kinds stay apart: Audible's tag taxonomy is cleaner data than the genre
	// soup and merging them into one bag would lose that.
	if got["A Voyage to Arcturus"] != "tag" || got["First Contact"] != "tag" {
		t.Errorf("tags did not keep their kind: %+v", got)
	}
	if got["Science Fiction & Fantasy"] != "genre" {
		t.Errorf("sidecar genre missing: %+v", got)
	}
	// "Audiobook" is a genre value real sidecars carry, and NormalizeTitle
	// would strip it to the empty string as an edition suffix. NormalizeSubject
	// exists so it survives.
	if got["Audiobook"] != "genre" {
		t.Errorf("the TCON genre was lost: %+v", got)
	}
	if len(q.workSubjects) != 4 {
		t.Errorf("work_subjects = %d, want 4", len(q.workSubjects))
	}
}

// One subject per normalised label, and no braver than that.
//   - Case is folded: "Fiction", "FICTION" and "fiction" are one subject, and
//     the FIRST spelling keeps the display label, so a shelf does not render
//     "FICTION" one scan and "Fiction" the next.
//   - A label that is only punctuation or space is not a subject.
//   - "Science Fiction & Fantasy" and "Science Fiction And Fantasy" stay two:
//     deciding two strings from different sources mean one thing is a
//     vocabulary judgement that belongs to a provider, not to a fold.
func TestOneSubjectPerNormalisedLabel(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Sidecar.Genres = []string{"Fiction", "FICTION", "", "   ", "—", "fiction",
		"Science Fiction & Fantasy", "Science Fiction And Fantasy"}

	mustIngest(t, in, d)
	var got []string
	for _, sub := range q.subjects {
		got = append(got, sub.Label)
	}
	want := []string{"Fiction", "Science Fiction & Fantasy", "Science Fiction And Fantasy"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("subjects = %q, want %q", got, want)
	}
}

// TestAnEbookDirectoryIsGroupedNotJustStored: ingest writes a media_files row
// for every CONTENT file, but grouping_members from the ASSEMBLY, so the
// assembly has to hold an ebook directory's ebooks too. Otherwise the directory
// gets its files, its work, its edition and its grouping decision, and NOT ONE
// MEMBER ROW.
//
// The invariant, stated once and worth more than any count: every media file
// this writes must end up joined to the book it belongs to. A file with no
// member row is a file no future scan can find its way back to.
func TestAnEbookDirectoryIsGroupedNotJustStored(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	d := scanner.DirectoryScan{
		Dir: "Edgar Rice Burroughs/The Monster Men (1 of 3) [Dramatized Adaptation]",
		Ebooks: []scanner.MediaFile{{
			Path:      "/b/The Monster Men (1 of 3) [Dramatized Adaptation] - Edgar Rice Burroughs.epub",
			RelPath:   "The Monster Men (1 of 3) [Dramatized Adaptation] - Edgar Rice Burroughs.epub",
			SizeBytes: 2 << 20, ContentHash: "epub1",
		}},
		Sidecar: &scanner.Sidecar{Title: "The Monster Men", Authors: []string{"Burroughs, Edgar Rice"}},
	}

	res := mustIngest(t, in, d)
	if res.Skipped {
		t.Fatalf("skipped: %s", res.SkipReason)
	}
	if len(q.files) != 1 {
		t.Fatalf("media files written = %d, want 1", len(q.files))
	}
	if len(q.members) != len(q.files) {
		t.Fatalf("grouping members = %d for %d media files — every file this writes "+
			"must be joined to its book, or the next scan cannot find it",
			len(q.members), len(q.files))
	}
}

// TestRescanningAnEbookDoesNotDuplicateIt is the same defect seen from the
// reader's side, which is where it actually hurts: the ebook library
// would re-catalogue itself in full on EVERY scan.
//
// Between the two ingests this seeds `existing` from the member rows the first
// one wrote — which is exactly what the database would then answer, and which
// is why the test could not pass while those rows were missing.
func TestRescanningAnEbookDoesNotDuplicateIt(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	d := scanner.DirectoryScan{
		Dir: "Edgar Rice Burroughs/The Monster Men (2 of 3) [Dramatized Adaptation]",
		Ebooks: []scanner.MediaFile{{
			Path: "/b/The Monster Men.epub", RelPath: "The Monster Men.epub",
			SizeBytes: 2 << 20, ContentHash: "epub2",
		}},
		Sidecar: &scanner.Sidecar{Title: "The Monster Men", Authors: []string{"Burroughs, Edgar Rice"}},
	}

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if len(q.editions) != 1 {
		t.Fatalf("first ingest wrote %d editions, want 1", len(q.editions))
	}

	// The seeding is GATED on the member rows actually existing, so this test
	// cannot pass by staging a lookup the first ingest never earned. Without
	// this line the fixture would answer a question the database could not.
	if len(q.members) != len(q.files) {
		t.Fatalf("first ingest stored %d files and grouped %d of them; there is "+
			"nothing for a rescan to find", len(q.files), len(q.members))
	}
	// What the database now knows: this file belongs to that book.
	q.existing = map[string]dbq.BookGrouping{
		"epub2": {ID: first.GroupingID, EditionID: first.EditionID, Status: "confirmed"},
	}

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if !res.AlreadyKnown {
		t.Error("the second scan did not recognise the book it had just catalogued")
	}
	if len(q.editions) != 1 {
		t.Errorf("editions after a rescan = %d, want 1 — every scan was making "+
			"a fresh copy of the whole ebook library", len(q.editions))
	}
	if len(q.works) != 1 {
		t.Errorf("works after a rescan = %d, want 1", len(q.works))
	}
}

// TestOneFileUnderTwoNamesIsOneBook is a common ebook-library shape: one
// content at more than one path, sometimes under names claiming DIFFERENT
// BOOKS. `Lewis Carroll/The Hunting of the Snark` and
// `Alexandre Dumas/Twenty Years After` are one file.
//
// ONE book is the right answer: there is one file, so there is one book, and
// cataloguing two would invent a book the reader does not have.
//
// WHERE IT IS SAID: not as a review card. placeFolder judges this folder to
// OWN the book, so the folder alert stays silent, and the maintenance report
// carries it as `contents_in_several_folders` (housekeeping), because "the same
// bytes are also filed elsewhere" is a fact about the disk with no answer a
// person can give.
//
// So the assertion below is that the review queue says NOTHING here. It is
// still a guard that can fail: re-adding the detector breaks it. The reporting
// itself is covered where it now lives —
// TestOnePayloadInTwoFoldersIsNamedByItsPathsPostgres.
func TestOneFileUnderTwoNamesIsOneBook(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	// The SAME content hash under two unrelated names, which is what the disk
	// actually holds.
	mk := func(dir, name string) scanner.DirectoryScan {
		return scanner.DirectoryScan{
			Dir: dir,
			Ebooks: []scanner.MediaFile{{
				Path: "/media/books/" + dir + "/" + name, RelPath: name,
				SizeBytes: 1722889, ContentHash: "identicalBytes",
			}},
			Sidecar: &scanner.Sidecar{Title: "The Monster Men", Authors: []string{"Burroughs, Edgar Rice"}},
		}
	}
	burroughs := mk("Edgar Rice Burroughs/The Monster Men (1 of 3) [Dramatized Adaptation]", "The Monster Men.epub")
	montgomery := mk("L. M. Montgomery/Anne of Avonlea", "Anne of Avonlea - L. M. Montgomery.epub")

	first, err := in.IngestDirectory(context.Background(), burroughs,
		grouping.Assemble(burroughs.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// Nothing to say yet: one file, one place. Asserted over EVERY alert rather
	// than one kind.
	if n := len(q.alerts); n != 0 {
		t.Fatalf("the first directory raised %d alert(s) with nothing yet to say about it: %+v",
			n, q.alerts)
	}

	// What the database now knows about those bytes.
	q.existing = map[string]dbq.BookGrouping{
		"identicalBytes": {ID: first.GroupingID, EditionID: first.EditionID, Status: "confirmed"},
	}

	res, err := in.IngestDirectory(context.Background(), montgomery, grouping.Assemble(montgomery.Candidate()))
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if !res.AlreadyKnown {
		t.Error("identical bytes founded a second book; content-hash identity did nothing")
	}
	if len(q.editions) != 1 {
		t.Errorf("editions = %d, want 1 — one file is one book", len(q.editions))
	}

	// AND THE REVIEW QUEUE SAYS NOTHING, which is the change this test now
	// pins. Observed rather than reasoned: placeFolder judges this folder to OWN
	// the book, so raiseFolderAlert does not apply here, and the
	// duplicate-content card was the only thing ever said about this shape.
	//
	// Asserted over EVERY alert rather than one kind, deliberately. Re-adding a
	// detector for "these bytes are also filed elsewhere" — under any name —
	// fails this test rather than quietly refilling the queue with the 31
	// unanswerable cards it took to notice the mistake.
	if len(q.alerts) != 0 {
		t.Errorf("the review queue carries %d card(s) for one file under two names: %+v. "+
			"This is a fact about the disk with no answer a person can give, so it belongs in "+
			"the maintenance report (contents_in_several_folders) and not here",
			len(q.alerts), q.alerts)
	}
}

func alertsOfKind(q *fakeQ, kind string) []dbq.RaiseMetadataAlertParams {
	var out []dbq.RaiseMetadataAlertParams
	for _, a := range q.alerts {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

func countAlerts(q *fakeQ, kind string) int { return len(alertsOfKind(q, kind)) }

// TestARescanReMeasuresAnAlreadyKnownBook is the gap that made a real fix
// unreachable.
//
// runtime_seconds was written once, by CreateEdition, and never again. So when
// probeMP3 was corrected to reject a Xing frame count the bytes could not hold,
// `The Monster Men` went on reading 54h 52m against a real 27h 34m — the branch that
// recognises an already-decided book updated covers and chapters and nothing
// else. A fix that cannot reach the rows it was written for is not a fix.
func TestARescanReMeasuresAnAlreadyKnownBook(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir() // two files, 3600s each

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if len(q.runtimeWrites) != 0 {
		t.Fatalf("a FIRST ingest re-measured %d times; CreateEdition already set it",
			len(q.runtimeWrites))
	}

	// The catalogue now knows these files.
	q.decided(d.Audio, first, "confirmed", "")

	// The same directory, rescanned — but the probe now measures HALF as much,
	// standing in for a probe that has been corrected between scans.
	for i := range d.Audio {
		d.Audio[i].Probe.DurationSeconds = 1800
	}

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if !res.AlreadyKnown {
		t.Fatal("the rescan did not recognise the book; this test is not exercising that branch")
	}
	if len(q.runtimeWrites) != 1 {
		t.Fatalf("runtime re-measurements = %d, want 1", len(q.runtimeWrites))
	}
	// The NEW measurement, not the old one. 2 x 1800 = 3600.
	got := q.runtimeWrites[0].RuntimeSeconds
	if got == nil || *got != 3600 {
		t.Errorf("re-measured runtime = %v, want 3600 — the corrected probe never reached the row", got)
	}
}

// TestASplitDirectoryIsAQuestionNotAnError covers a directory whose files
// already belong to two different books —
// `The Outlaw of Torn (1 of 3) [Dramatized Adaptation]` holds one file identical to a
// Sylvie and Bruno copy and another identical to a The Outlaw of Torn copy.
//
// Refusing is right: the engine cannot tell which book the folder is, and
// either guess would file audio under a title it does not belong to. What was
// wrong is that the refusal came out as a scan error naming two UUIDs — a fact
// about the database, useless to the person who has to fix the folder.
func TestASplitDirectoryIsAQuestionNotAnError(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	first := dbq.BookGrouping{ID: q.id(), EditionID: q.id(), Status: "confirmed"}
	second := dbq.BookGrouping{ID: q.id(), EditionID: q.id(), Status: "confirmed"}
	q.existing = map[string]dbq.BookGrouping{"h1": first, "h2": second}
	q.titles = map[string]string{"h1": "The Outlaw of Torn", "h2": "Sylvie and Bruno's Fairy Garden"}

	d := scanner.DirectoryScan{
		Dir: "Edgar Rice Burroughs/The Outlaw of Torn (1 of 3) [Dramatized Adaptation]",
		Ebooks: []scanner.MediaFile{
			{Path: "/b/one.epub", RelPath: "one.epub", SizeBytes: 100, ContentHash: "h1"},
			{Path: "/b/two.epub", RelPath: "two.epub", SizeBytes: 100, ContentHash: "h2"},
		},
	}

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	// NOT an error. A scan of hundreds of directories must not report a library problem
	// the same way it reports a broken one.
	if err != nil {
		t.Fatalf("a split directory came back as a scan error: %v", err)
	}
	if !res.Skipped {
		t.Fatal("the directory was catalogued; that means one of the two titles was chosen")
	}
	if len(q.editions) != 0 {
		t.Errorf("created %d editions for a directory it cannot identify", len(q.editions))
	}

	alerts := alertsOfKind(q, "split_directory")
	if len(alerts) != 1 {
		t.Fatalf("split_directory alerts = %d, want 1: %+v", len(alerts), q.alerts)
	}
	// THE BOOKS BY NAME. This is the whole change.
	detail := string(alerts[0].Detail)
	for _, want := range []string{"The Outlaw of Torn", "Sylvie and Bruno", "The Outlaw of Torn (1 of 3)"} {
		if !strings.Contains(detail, want) {
			t.Errorf("alert does not name %q: %s", want, detail)
		}
	}
	// And it says what to DO. A named problem with no action is still not
	// answerable.
	if !strings.Contains(detail, "Split the folder") {
		t.Errorf("alert does not say what to do: %s", detail)
	}
	// The skip reason carries the same names, so the scan record is readable
	// without opening the review queue.
	if !strings.Contains(res.SkipReason, "Sylvie and Bruno") {
		t.Errorf("skip reason does not name the second book: %s", res.SkipReason)
	}
}

// A title that cannot be resolved must degrade to the id rather than to an
// empty pair of quotes — and must NEVER cost the idempotency check its answer,
// which is what an INNER JOIN in ListGroupingsForContentHash would have done.
func TestASplitDirectoryFallsBackToIdsWhenTitlesAreMissing(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	q.existing = map[string]dbq.BookGrouping{
		"h1": {ID: q.id(), EditionID: q.id(), Status: "confirmed"},
		"h2": {ID: q.id(), EditionID: q.id(), Status: "confirmed"},
	}
	// No titles staged at all.
	d := scanner.DirectoryScan{
		Dir: "Author/Book",
		Ebooks: []scanner.MediaFile{
			{Path: "/b/one.epub", RelPath: "one.epub", SizeBytes: 100, ContentHash: "h1"},
			{Path: "/b/two.epub", RelPath: "two.epub", SizeBytes: 100, ContentHash: "h2"},
		},
	}

	res := mustIngest(t, in, d)
	if !res.Skipped {
		t.Fatal("not skipped")
	}
	if strings.Contains(res.SkipReason, `""`) {
		t.Errorf("an unresolved title rendered as empty quotes: %s", res.SkipReason)
	}
	if !strings.Contains(res.SkipReason, "grouping ") {
		t.Errorf("no id fallback in: %s", res.SkipReason)
	}
}

// A folder whose files one book holds whole is that book, though a copy of
// one file elsewhere is a book too: an azw3 and a mobi of The Mad King, whose
// lookup returned the other book for one of them and left the folder out of
// the catalogue as "two different books".
func TestAFolderIsTheBookHoldingAllItsFilesThoughACopyIsAnotherBook(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Target.Format = "ebook"

	whole := dbq.BookGrouping{ID: q.id(), EditionID: q.id(), Status: "confirmed"}
	copyElsewhere := dbq.BookGrouping{ID: q.id(), EditionID: q.id(), Status: "confirmed"}
	q.existing = map[string]dbq.BookGrouping{"h1": whole, "h2": whole}
	q.alsoHeld = map[string][]dbq.BookGrouping{"h2": {copyElsewhere}}
	d := scanner.DirectoryScan{
		Dir: "Edgar Rice Burroughs/The Mad King",
		Ebooks: []scanner.MediaFile{
			{Path: "/b/The Mad King.azw3", RelPath: "The Mad King.azw3", SizeBytes: 100, ContentHash: "h1"},
			{Path: "/b/The Mad King.mobi", RelPath: "The Mad King.mobi", SizeBytes: 100, ContentHash: "h2"},
		},
	}
	res := mustIngest(t, in, d)
	if res.Skipped || res.Split || res.GroupingID != whole.ID {
		t.Fatalf("skipped=%v split=%v grouping=%v, want the book holding both (%v)",
			res.Skipped, res.Split, res.GroupingID, whole.ID)
	}
	if n := len(alertsOfKind(q, "split_directory")); n != 0 {
		t.Errorf("split_directory alerts = %d, want 0", n)
	}

	// Falsifier: when no one book holds both, the folder still straddles two.
	q2 := &fakeQ{}
	in2 := newIngester(q2)
	in2.Target.Format = "ebook"
	a := dbq.BookGrouping{ID: q2.id(), EditionID: q2.id(), Status: "confirmed"}
	b := dbq.BookGrouping{ID: q2.id(), EditionID: q2.id(), Status: "confirmed"}
	q2.existing = map[string]dbq.BookGrouping{"h1": a, "h2": b}
	res = mustIngest(t, in2, d)
	if !res.Skipped || !res.Split {
		t.Fatalf("a folder straddling two books was catalogued: %+v", res)
	}
	alerts := alertsOfKind(q2, "split_directory")
	if len(alerts) != 1 {
		t.Fatalf("split_directory alerts = %d, want 1", len(alerts))
	}
	if !strings.Contains(string(alerts[0].Detail), `"dir":"Edgar Rice Burroughs/The Mad King"`) ||
		!strings.Contains(string(alerts[0].Detail), `"root_folder_id"`) {
		t.Errorf("the card does not name its folder and root: %s", alerts[0].Detail)
	}
}

// TestAFullScanRedecidesInPlace: a full scan re-decides a book where it stands.
// The "already decided" short-circuit is the only thing stopping CreateWork and
// CreateEdition running again, so a full scan that fell past it would build a
// second copy of the library on every run, and clearing that would lose every
// reading position.
func TestAFullScanRedecidesInPlace(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	q.decided(d.Audio, first, "confirmed", "auto")
	worksBefore, editionsBefore := len(q.works), len(q.editions)

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}

	// NOTHING NEW. This is the half that was withdrawn for, and the half that
	// must never regress.
	if len(q.works) != worksBefore || len(q.editions) != editionsBefore {
		t.Fatalf("created %d works and %d editions on a rescan; that is the "+
			"defect Rederive was withdrawn for",
			len(q.works)-worksBefore, len(q.editions)-editionsBefore)
	}
	if !res.AlreadyKnown || !res.Rederived {
		t.Errorf("AlreadyKnown=%v Rederived=%v, want both true", res.AlreadyKnown, res.Rederived)
	}
	// And the derived things were actually rewritten — otherwise "re-derive"
	// is a flag that reports success and changes nothing, which is what the
	// withdrawn one effectively became.
	if len(q.rederived) != 1 {
		t.Errorf("grouping re-decided %d times, want 1", len(q.rederived))
	}
	if len(q.namingWrites) != 1 || len(q.titleWrites) != 1 {
		t.Errorf("naming=%d title=%d, want 1 each", len(q.namingWrites), len(q.titleWrites))
	}
}

// TestARederiveTakesTheStudioBackOut is the half of the GraphicAudio fix that
// reaches an existing shelf.
//
// Filtering the studio out at ingest only ever helps a book catalogued AFTER
// the fix. GraphicAudio is already sitting in work_contributors, and
// AddWorkContributor upserts one row at a time — so without a clear, every
// rescan would leave the studio there beside the person who wrote the book and
// report success.
//
// The translator is the other half of the assertion. The DELETE is scoped to
// role = 'author', and a clear that emptied the whole relationship would take
// out contributors nothing on disk can restate.
func TestARederiveTakesTheStudioBackOut(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if len(q.workContrib) != 1 {
		t.Fatalf("work contributors after first ingest = %d, want 1", len(q.workContrib))
	}
	workID := q.workContrib[0].WorkID

	// What the previous version of this code wrote: the studio, as a person.
	// And a translator, which no folder name will ever restate.
	studio, translator := q.id(), q.id()
	q.workContrib = append(q.workContrib,
		dbq.AddWorkContributorParams{WorkID: workID, PersonID: studio, Role: "author", Ordinal: 1},
		dbq.AddWorkContributorParams{WorkID: workID, PersonID: translator, Role: "translator"},
	)

	q.decided(d.Audio, first, "confirmed", "auto")
	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("rescan: %v", err)
	}

	var sawStudio, sawTranslator bool
	authorCount := 0
	for _, c := range q.workContrib {
		switch {
		case c.PersonID == studio:
			sawStudio = true
		case c.PersonID == translator:
			sawTranslator = true
		}
		if c.Role == "author" {
			authorCount++
		}
	}
	if sawStudio {
		t.Error("the studio survived a re-derive; the fix cannot reach a book " +
			"already on the shelf")
	}
	if !sawTranslator {
		t.Error("the translator was cleared too — the DELETE is not scoped to authors")
	}
	if authorCount != 1 {
		t.Errorf("authors after re-derive = %d, want 1", authorCount)
	}
}

// TestALockedAuthorshipSurvivesARederive falsifies the lock.
//
// The test above passes just as happily if the clear ignores field_provenance
// entirely — so this is the case that tells "honours the lock" from "always
// rewrites". A rescan never overwriting a human is the project's whole answer
// to Audiobookshelf, and it has to hold for the people as well as the titles.
func TestALockedAuthorshipSurvivesARederive(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	workID := q.workContrib[0].WorkID
	// A person has claimed authorship, and named somebody the folder does not.
	chosen := q.id()
	q.workContrib = []dbq.AddWorkContributorParams{
		{WorkID: workID, PersonID: chosen, Role: "author"},
	}
	q.lockedAuthors = map[pgtype.UUID]bool{workID: true}

	q.decided(d.Audio, first, "confirmed", "auto")
	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if len(q.workContrib) != 1 || q.workContrib[0].PersonID != chosen {
		t.Errorf("locked authorship = %+v, want the one row a person chose", q.workContrib)
	}
}

// TestARederiveNeverOverridesAPerson is the safety property the whole feature
// rests on.
//
// An operator who answered "not one book", or confirmed one the engine doubted,
// has made a decision that outranks every signal. Re-deriving over it would
// hand them their own answer back on the next scan — and the queue they had
// emptied would refill itself.
func TestARederiveNeverOverridesAPerson(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// A person has since answered this one.
	q.humanDecided = map[pgtype.UUID]bool{first.EditionID: true}
	q.decided(d.Audio, first, "quarantined", "human")
	membersBefore, namingBefore := len(q.members), len(q.namingWrites)

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if res.Rederived {
		t.Error("re-decided a book a person had answered")
	}
	if !res.HeldByHuman {
		t.Error("HeldByHuman is false; the scan report cannot say why it declined")
	}
	// AND NOTHING ELSE RAN. Re-filing the members of a book somebody said was
	// NOT one book would undo the half of their answer the status does not
	// carry — the files would be joined back together underneath it.
	if len(q.members) != membersBefore {
		t.Errorf("refiled %d members under a human's decision", len(q.members)-membersBefore)
	}
	if len(q.namingWrites) != namingBefore {
		t.Errorf("rewrote naming on a book a person had answered")
	}
}

// TestAMergedGroupingIsReportedSoLaterPairsCanBeRepointed covers four real
// scan errors.
//
//	propose reconciliation: violates foreign key constraint
//	  Edgar Rice Burroughs/The Monster Men/1 - The Monster Men (2007) ~ … (2012)
//
// The Monster Men has three directories, so Stage B compares three pairs. Merging the
// second into the first REMOVES the loser's edition — book_groupings cascades
// from it and grouping_reconciliations cascades from that — while Stage B is
// still holding grouping ids captured before any of it ran. The third pair
// then names a grouping that no longer exists.
//
// Reconcile now says which id it absorbed. The runner re-points later pairs
// through it rather than skipping them, because the RELATIONSHIP survives the
// merge even though the id does not.
func TestAMergedGroupingIsReportedSoLaterPairsCanBeRepointed(t *testing.T) {
	q := &fakeQ{}
	// pairQ, the applier fake apply_test.go already uses — fakeQ does not
	// implement ApplyQuerier, and inventing a second applier fake would be two
	// stand-ins for one thing.
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: pairQ()}}

	left := Result{Dir: "1 - The Monster Men (2012)", GroupingID: uid(1), EditionID: uid(11)}
	right := Result{Dir: "1 - The Monster Men (2007)", GroupingID: uid(2), EditionID: uid(22)}
	proven := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: true, Confidence: 1,
		Paired:  []string{"identical audio"},
		Reasons: []string{"every file matched in order"},
	}

	absorbed, err := in.Reconcile(context.Background(), left, right, proven)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if !absorbed.Valid {
		t.Fatal("an automatic merge absorbed a grouping and reported nothing; " +
			"every later pair naming it will fail on a foreign key")
	}
	// The one that did NOT survive.
	if absorbed == uid(1) {
		t.Errorf("reported the surviving grouping as absorbed")
	}
}

// A proven duplicate keeps the side a person corrected. The merge deletes the
// other record, and a corrected title or series lives on it and nowhere else —
// left-by-default would have deleted it half the time.
func TestAnAutoMergeKeepsTheCorrectedSide(t *testing.T) {
	proven := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: true, Confidence: 1,
		Paired: []string{"identical audio"}, Reasons: []string{"every file matched in order"},
	}
	left := Result{Dir: "a", GroupingID: uid(1), EditionID: uid(11)}
	right := Result{Dir: "b", GroupingID: uid(2), EditionID: uid(12)}

	q := &fakeQ{handEdited: map[pgtype.UUID]bool{uid(2): true}}
	aq := pairQ()
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: aq}}
	absorbed, err := in.Reconcile(context.Background(), left, right, proven)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if absorbed != uid(1) {
		t.Errorf("absorbed %v, want the uncorrected left side", absorbed)
	}
	if len(aq.absorbed) != 1 || aq.absorbed[0].TargetID != uid(2) {
		t.Errorf("merged into %+v, want the corrected right side kept", aq.absorbed)
	}

	// Both corrected: no merge at all, and the card stays for a person.
	q = &fakeQ{handEdited: map[pgtype.UUID]bool{uid(1): true, uid(2): true}}
	aq = pairQ()
	in = &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: aq}}
	absorbed, err = in.Reconcile(context.Background(), left, right, proven)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if absorbed.Valid || len(aq.absorbed) != 0 || len(aq.deletedEd) != 0 {
		t.Errorf("merged two corrected records: absorbed %v, members %+v, deleted %+v", absorbed, aq.absorbed, aq.deletedEd)
	}
	if len(q.recon) != 1 {
		t.Error("the pair was not left in the queue")
	}
}

// A pair the engine only INFERRED is not merged, so nothing is absorbed and
// nothing needs re-pointing. Reporting an id here would send later pairs
// chasing a grouping that is still perfectly alive.
func TestAnInferredPairAbsorbsNothing(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: pairQ()}}

	inferred := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: false, Confidence: 0.6,
		Paired:  []string{"shared ASIN"},
		Reasons: []string{"paired on metadata only"},
	}
	absorbed, err := in.Reconcile(context.Background(),
		Result{Dir: "a", GroupingID: uid(1), EditionID: uid(11)},
		Result{Dir: "b", GroupingID: uid(2), EditionID: uid(22)}, inferred)
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if absorbed.Valid {
		t.Errorf("reported %v absorbed for a pair nobody merged", absorbed)
	}
}

// survivorOf follows a CHAIN. Three copies of one recording merge pairwise, so
// C absorbs into B and B into A — a pair naming C has to reach A rather than
// stopping at a B that is also gone.
func TestSurvivorOfFollowsAChainOfMerges(t *testing.T) {
	absorbed := map[pgtype.UUID]pgtype.UUID{uid(3): uid(2), uid(2): uid(1)}
	if got := survivorOf(absorbed, uid(3)); got != uid(1) {
		t.Errorf("survivorOf(C) = %v, want A — it stopped at a grouping that is also gone", got)
	}
	// An id nobody merged is its own survivor.
	if got := survivorOf(absorbed, uid(9)); got != uid(9) {
		t.Errorf("survivorOf(untouched) = %v, want itself", got)
	}
	// A cycle must terminate rather than hang a scan.
	cyclic := map[pgtype.UUID]pgtype.UUID{uid(1): uid(2), uid(2): uid(1)}
	_ = survivorOf(cyclic, uid(1))
}

// TestTheReadCopyReachesTheDatabase: the assembly's choice has to arrive as
// actual member rows, or the book's page has nothing to read it from.
func TestTheReadCopyReachesTheDatabase(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	d := ebookSiblingDir()

	mustIngest(t, in, d)
	if len(q.members) != 3 {
		t.Fatalf("wrote %d members, want 3", len(q.members))
	}
	roles := map[string]int{}
	for _, m := range q.members {
		roles[m.Role]++
	}
	if roles["content"] != 1 || roles["alternate_format"] != 2 {
		t.Errorf("roles = %v, want one content and two alternate_format", roles)
	}
}

// TestARederiveFixesTheRolesOfACataloguedBook is the half that reaches an
// existing shelf.
//
// Choosing a read copy only for newly scanned books would leave every
// multi-format book already on the shelf looking like a book in several parts,
// so a re-derive fixes the roles of a book already catalogued.
func TestARederiveFixesTheRolesOfACataloguedBook(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	in.Rederive = true
	d := ebookSiblingDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// What the previous version of this code wrote: three content files.
	for i := range q.members {
		q.members[i].Role = "content"
	}
	q.decided(d.Ebooks, first, "confirmed", "auto")
	before := len(q.members)

	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	// AddGroupingMember upserts on (grouping_id, media_file_id), so the fake
	// appending is the give-away that this test is reading the second write.
	fresh := q.members[before:]
	if len(fresh) != 3 {
		t.Fatalf("re-derive wrote %d member rows, want 3", len(fresh))
	}
	roles := map[string]int{}
	for _, m := range fresh {
		roles[m.Role]++
	}
	if roles["content"] != 1 || roles["alternate_format"] != 2 {
		t.Errorf("roles after re-derive = %v; the read copy never reached a book "+
			"already on the shelf", roles)
	}
}

// TestAHumanHeldBookStillGetsItsReadCopy.
//
// A book a person hand-confirmed must not be left showing an EPUB and a PDF
// both marked `content`: two reading copies, one of them wrong, unreachable
// without undoing their decision, if rederive returned before writeMembers when
// RederiveBookGrouping reports 0 rows.
//
// A role is not part of what they answered. They answered membership.
func TestAHumanHeldBookStillGetsItsReadCopy(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	in.Rederive = true
	d := ebookSiblingDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// A book catalogued before read copies were chosen: every member is content.
	for i := range q.members {
		q.members[i].Role = "content"
	}
	// And a person has since answered this one.
	q.humanDecided = map[pgtype.UUID]bool{first.EditionID: true}
	q.decided(d.Ebooks, first, "confirmed", "human")
	membersBefore := len(q.members)

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if res.Rederived || !res.HeldByHuman {
		t.Fatalf("Rederived=%v HeldByHuman=%v, want the decision left alone",
			res.Rederived, res.HeldByHuman)
	}
	// MEMBERSHIP UNTOUCHED. The guarantee this sits inside: no member row added,
	// removed, or re-ordinalled under a person's decision.
	if len(q.members) != membersBefore {
		t.Errorf("refiled %d members under a human's decision", len(q.members)-membersBefore)
	}
	// The roles, though, now say which copy to open.
	want := map[string]string{
		"hash.epub": grouping.RoleContent,
		"hash.mobi": grouping.RoleAlternateFormat,
		"hash.pdf":  grouping.RoleAlternateFormat,
	}
	got := map[string]string{}
	for _, w := range q.roleWrites {
		for hash, id := range q.fileIDs {
			if id == w.MediaFileID {
				got[hash] = w.Role
			}
		}
	}
	if len(got) != len(want) {
		t.Fatalf("role writes = %v, want one per container", got)
	}
	for hash, role := range want {
		if got[hash] != role {
			t.Errorf("%s got role %q, want %q", hash, got[hash], role)
		}
	}
}

// TestAHeldRefreshLeavesAnAudiobookAlone.
//
// The falsifiable half: drop the `a.Roles == nil` guard from refreshHeldRoles
// and this fails, because every part of an audiobook past the first would be
// demoted to a download — half a book hidden behind a link, on a book a person
// had already answered. a.Roles is nil for anything but format siblings, and
// this is what depends on it.
func TestAHeldRefreshLeavesAnAudiobookAlone(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	q.humanDecided = map[pgtype.UUID]bool{first.EditionID: true}
	q.decided(d.Audio, first, "confirmed", "human")

	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if len(q.roleWrites) != 0 {
		t.Errorf("rewrote %d roles on an audiobook: %+v", len(q.roleWrites), q.roleWrites)
	}
}

// TestAHeldRefreshAbandonsWhenTheReadCopyIsNotAMember.
//
// The other falsifiable half. A person can have excluded the very file the
// assembly picks to read — SetGroupingMemberRole is an UPDATE so it cannot put
// that file back, and applying the remaining roles would leave a book whose
// every member is an `alternate_format` of nothing: no readable copy, on a book
// that has one. All-or-nothing, or it is worse than not running.
func TestAHeldRefreshAbandonsWhenTheReadCopyIsNotAMember(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	in.Rederive = true
	d := ebookSiblingDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	q.humanDecided = map[pgtype.UUID]bool{first.EditionID: true}
	// The EPUB is NOT a member: this person said it does not belong to this
	// book. Everything else does.
	q.existing = map[string]dbq.BookGrouping{}
	for _, f := range d.Ebooks {
		if strings.HasSuffix(f.Path, ".epub") {
			continue
		}
		q.existing[f.ContentHash] = dbq.BookGrouping{
			ID: first.GroupingID, EditionID: first.EditionID,
			Status: "confirmed", DecidedBy: "human",
		}
	}

	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if len(q.roleWrites) != 0 {
		t.Errorf("wrote %d roles with the read copy excluded, leaving a book of "+
			"alternates: %+v", len(q.roleWrites), q.roleWrites)
	}
}

// TestAStaleArrivalAlertIsWithdrawn.
//
// The count that raised these was wrong (it compared filenames to stored rows),
// and fixing it stops NEW ones only — leaving books that already carry
// "1 file(s) appeared beside an already-decided book" about a file that has
// been catalogued all along. An alert the engine can raise and cannot
// lower is an alert that accumulates, and dismissing it by hand would record a
// person's judgement about a claim that was never true.
func TestAStaleArrivalAlertIsWithdrawn(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	d := ebookSiblingDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// Only the EPUB is a known member, so two payloads look new and the alert
	// goes up — the state such books were in.
	q.existing = map[string]dbq.BookGrouping{
		"hash.epub": {ID: first.GroupingID, EditionID: first.EditionID,
			Status: "confirmed", DecidedBy: "auto"},
	}
	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if !q.alertIsOpen(first.EditionID, fieldArrival) {
		t.Fatal("no arrival alert to withdraw; this test proves nothing")
	}
	// Now the grouping holds every payload. Nothing has appeared beside it.
	for _, f := range d.Ebooks {
		q.existing[f.ContentHash] = dbq.BookGrouping{
			ID: first.GroupingID, EditionID: first.EditionID,
			Status: "confirmed", DecidedBy: "auto",
		}
	}

	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("third ingest: %v", err)
	}
	if q.alertIsOpen(first.EditionID, fieldArrival) {
		t.Error("the arrival alert is still open with nothing new beside the book")
	}
}

// TestAWithdrawalNamesOneClaim is the falsifiable half — and the reason the
// field_name split had to come with the withdrawal rather than after it.
//
// metadata_alerts_open_unique keys on (entity_kind, entity_id, field_name,
// kind). Five different claims raised scan_warning with field_name "", so they
// shared one row per edition: hundreds of identifier collisions arrived as a
// handful of visible alerts, the rest overwritten rather than filtered. Give the claims one slot back and this test
// fails — withdrawing a file arrival closes a language mismatch that is still
// true.
func TestAWithdrawalNamesOneClaim(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	d := ebookSiblingDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// Two unrelated claims about one book, both scan_warning: a file arrival
	// and a language mismatch.
	if err := in.raiseScanAlert(context.Background(), first.EditionID, fieldArrival,
		"1 file(s) appeared beside an already-decided book and were not added to it"); err != nil {
		t.Fatalf("raise arrival: %v", err)
	}
	if err := in.raiseScanAlert(context.Background(), first.EditionID, fieldLanguage,
		`metadata says this book is in "fr", but the library holds "en"`); err != nil {
		t.Fatalf("raise language: %v", err)
	}
	if !q.alertIsOpen(first.EditionID, fieldArrival) || !q.alertIsOpen(first.EditionID, fieldLanguage) {
		t.Fatal("both claims should be open; one is overwriting the other")
	}

	in.withdrawScanAlert(context.Background(), first.EditionID, fieldArrival)

	if q.alertIsOpen(first.EditionID, fieldArrival) {
		t.Error("the withdrawn claim is still open")
	}
	if !q.alertIsOpen(first.EditionID, fieldLanguage) {
		t.Error("withdrawing the file arrival closed the language mismatch, which is still true")
	}
}

// ebookSiblingDir is one book in three containers — a common ebook shape,
// and the one most ebook review cards reduce to.
func ebookSiblingDir() scanner.DirectoryScan {
	now := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	mk := func(ext string) scanner.MediaFile {
		return scanner.MediaFile{
			Path:    "/root/L. M. Montgomery/The Blue Castle/The Blue Castle" + ext,
			RelPath: "L. M. Montgomery/The Blue Castle/The Blue Castle" + ext,
			// Two years apart on the mobi, as format siblings often are.
			SizeBytes: 1 << 20, ModTime: now, ContentHash: "hash" + ext,
			StreamHash: "stream" + ext,
		}
	}
	return scanner.DirectoryScan{
		Dir:    "L. M. Montgomery/The Blue Castle",
		Ebooks: []scanner.MediaFile{mk(".epub"), mk(".mobi"), mk(".pdf")},
	}
}

// A re-derive reports the status it just wrote, not the one it read before
// running: otherwise a full rescan that confirmed every book would report the
// cards it had just cleared as needing review.
func TestARederiveReportsTheStatusItJustWrote(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// The book is in the queue when the scan starts, and the assembly is about
	// to confirm it — exactly the 51.
	q.decided(d.Audio, first, "needs_review", "auto")

	a := grouping.Assemble(d.Candidate())
	if a.Disposition != grouping.DispositionConfirm {
		t.Fatalf("the fixture no longer confirms (%s); this test cannot show "+
			"a status changing", a.Disposition)
	}
	res, err := in.IngestDirectory(context.Background(), d, a)
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if !res.Rederived {
		t.Fatal("no re-derive happened; the test is not exercising the fix")
	}
	if res.Status != "confirmed" {
		t.Errorf("reported status = %q after re-deciding the book as confirmed; "+
			"the scan report counts this, so it would say the book still needs "+
			"review", res.Status)
	}
}

// TestAHeldBookReportsTHEPERSONSStatus falsifies the fix above.
//
// "Always report the engine's fresh opinion" would pass the test above and be a
// different bug: a book a person answered keeps THEIR status, and reporting the
// engine's verdict for it would count their decision as the engine's. That is
// the whole point of HeldByHuman, and it is why the correction is guarded on
// the re-derive having actually happened.
func TestAHeldBookReportsThePersonsStatus(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	in.Rederive = true
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	// A person set this one aside. The engine would confirm it.
	q.humanDecided = map[pgtype.UUID]bool{first.EditionID: true}
	q.decided(d.Audio, first, "quarantined", "human")

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if res.Rederived {
		t.Fatal("re-decided a book a person had answered")
	}
	if res.Status != "quarantined" {
		t.Errorf("reported status = %q for a book a person quarantined; the "+
			"scan is reporting its own opinion as their decision", res.Status)
	}
}

// A confirmed book whose files are the ones it was confirmed with keeps its
// confirmation through a re-derive that would lower it. The live case:
// filing renamed each book's reading copy to the standard, the naming signal
// read two stems in the folder as two releases, and 19 confirmed books were in
// the review queue after the next full scan with every byte where it had been.
//
// The last two cases falsify the first: a guard that kept every
// confirmation, or confirmed every book, would pass it. A file the book does
// not hold is a new question, and a book never confirmed has nothing to keep.
func TestAConfirmedBookWhoseFilesAreUnchangedStaysConfirmed(t *testing.T) {
	stored := []byte(`{"stored":true}`)
	for _, c := range []struct {
		name    string
		status  string
		newFile bool
		want    string
	}{
		{"the same files, renamed", "confirmed", false, "confirmed"},
		{"a file the book does not hold", "confirmed", true, "needs_review"},
		{"a book that was never confirmed", "needs_review", false, "needs_review"},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := &fakeQ{}
			in := newIngester(q)
			in.Rederive = true
			d := sampleDir()

			first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
			if err != nil {
				t.Fatalf("first ingest: %v", err)
			}
			q.existing = map[string]dbq.BookGrouping{}
			for i, f := range d.Audio {
				if c.newFile && i == 0 {
					continue // on disk beside the book, never a member of it
				}
				q.existing[f.ContentHash] = dbq.BookGrouping{
					ID: first.GroupingID, EditionID: first.EditionID, Status: c.status,
					Confidence: numeric(0.95, 4), Signals: stored, DecidedBy: "auto",
				}
			}
			// What the naming signal says once filing has renamed one member.
			a := grouping.Assemble(d.Candidate())
			a.Disposition, a.Confidence = grouping.DispositionReview, 0.22
			membersBefore := len(q.members)

			res, err := in.IngestDirectory(context.Background(), d, a)
			if err != nil {
				t.Fatalf("rescan: %v", err)
			}
			if !res.Rederived || len(q.rederived) != 1 {
				t.Fatalf("rederived=%v writes=%d; the test is not exercising the re-derive",
					res.Rederived, len(q.rederived))
			}
			if got := q.rederived[0].Status; got != c.want {
				t.Errorf("wrote status %q, want %q", got, c.want)
			}
			if res.Status != c.want {
				t.Errorf("reported status %q, want %q", res.Status, c.want)
			}
			if c.want == "confirmed" && string(q.rederived[0].Signals) != string(stored) {
				t.Errorf("signals = %s; the decision stood but its evidence was replaced",
					q.rederived[0].Signals)
			}
			// A decision that stands keeps its members' roles: the assembly
			// that would have lowered it is not the one to say which copy is
			// read.
			if c.want == "confirmed" && len(q.members) != membersBefore {
				t.Errorf("members rewritten %d times; a standing decision keeps its members",
					len(q.members)-membersBefore)
			}
			// The name, the title and the people are still restated: they are
			// not the question of which files are the book.
			if len(q.namingWrites) != 1 || len(q.titleWrites) != 1 {
				t.Errorf("naming=%d title=%d, want 1 each", len(q.namingWrites), len(q.titleWrites))
			}
		})
	}
}

// TestOneStoredFileGetsOneMemberRow: one file under two names is one
// member row in the database.
//
// Two names for one payload are two entries of a.Ordered sharing a hash, and
// byHash sends both at the same media_files row. AddGroupingMember upserts on
// (grouping_id, media_file_id), so the second write overwrote the first's
// ordinal and role: the real scan produced a grouping holding one file at
// ordinal 1, with no ordinal 0 in it at all.
func TestOneStoredFileGetsOneMemberRow(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{
		LibraryID: q.id(), RootFolderID: q.id(), Format: "ebook",
	}}
	d := ebookSiblingDir()
	// The same bytes under a second name, which is what the shelf holds.
	twin := d.Ebooks[0]
	twin.Path = "/root/L. M. Montgomery/The Blue Castle/L. M. Montgomery - The Blue Castle.epub"
	twin.RelPath = "L. M. Montgomery/The Blue Castle/L. M. Montgomery - The Blue Castle.epub"
	d.Ebooks = append(d.Ebooks, twin) // same ContentHash as d.Ebooks[0]

	mustIngest(t, in, d)

	seen := map[pgtype.UUID]int{}
	for _, m := range q.members {
		seen[m.MediaFileID]++
	}
	for id, n := range seen {
		if n > 1 {
			t.Errorf("media file %x got %d member rows; the last write decides "+
				"its role and ordinal", id.Bytes[:4], n)
		}
	}
	// CONTIGUOUS FROM ZERO. Skipping the duplicate must not leave the gap the
	// old code left — a grouping whose first member is at ordinal 1 has lost
	// its first file as far as anything reading in order can tell.
	ordinals := map[int32]bool{}
	for _, m := range q.members {
		ordinals[m.Ordinal] = true
	}
	for i := range len(q.members) {
		if !ordinals[int32(i)] {
			t.Errorf("no member at ordinal %d; ordinals are %v", i, ordinals)
		}
	}
	// And the surviving row is the READ COPY, not an alternate of nothing.
	roles := map[string]int{}
	for _, m := range q.members {
		roles[m.Role]++
	}
	if roles["content"] != 1 {
		t.Errorf("roles = %v, want exactly one content file", roles)
	}
}

// ---------------------------------------------------------------- narrators

// TestANarratorInTheAuthorFieldIsNotAnAuthor — The Valley of Fear.
//
// `13 - The Valley of Fear (2011)/metadata.json` states, verbatim:
//
//	"authors": ["Riley Shaw"], "narrators": []
//
// Riley Shaw read the book. Audiobookshelf mapped the MP3 `artist` tag into
// `authors`, and on an audiobook rip that tag is the narrator. He reached the
// catalogue with a card of his own and a bibliography of one Sherlock Holmes
// novel.
func TestANarratorInTheAuthorFieldIsNotAnAuthor(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Arthur Conan Doyle/Sherlock Holmes/13 - The Valley of Fear (2011)"
	d.Sidecar.Authors = []string{"Riley Shaw"}
	d.Sidecar.Narrators = nil
	d.Audio[0].Tags.Composer = ""

	mustIngest(t, in, d)
	if got := authorNames(q); len(got) != 1 || got[0] != "Arthur Conan Doyle" {
		t.Errorf("authors = %v, want [Arthur Conan Doyle] — the tree decides who", got)
	}
	// And he is not discarded: a name arriving through `artist` on a book
	// with no narrator stated anywhere is the narrator.
	if got := narratorNames(q); len(got) != 1 || got[0] != "Riley Shaw" {
		t.Errorf("narrators = %v, want [Riley Shaw] — the overruled author was "+
			"thrown away rather than read as the narrator", got)
	}
}

// TestAFilenameIsNotAnAuthor — Mark Twain.
//
// `Mark Twain/Roughing It/metadata.json` states its author as
// "Twain, Mark - Tom Sawyer 05". His other three sidecars are
// clean. This one normalised to `twainmarktomsawyer05` — the
// sort_name people are MATCHED on — so the catalogue sorted him under
// a name that is not his, and a second volume would have made
// a second Twain.
func TestAFilenameIsNotAnAuthor(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Mark Twain/Roughing It"
	d.Sidecar.Authors = []string{"Twain, Mark - Tom Sawyer 05"}

	mustIngest(t, in, d)
	if got := authorNames(q); len(got) != 1 || got[0] != "Mark Twain" {
		t.Errorf("authors = %v, want [Mark Twain]", got)
	}
	// THE IDENTITY SPLIT, which is the half that outlives the display name:
	// sort_name is the key UpsertPersonByName matches on, so a junk one makes
	// the next volume a second Twain.
	if _, ok := q.peopleBySort[grouping.NormalizePerson("Mark Twain")]; !ok {
		t.Errorf("sort_names = %v, want the clean key", sortNames(q))
	}
}

// TestAMiddleNameTheFolderDropsStillAgrees — John Esten Cooke, filed under
// "John Cooke"; Harriet E. Beecher Stowe, filed under "Harriet Stowe".
//
// Both are sidecars that disagree with the tree and are RIGHT to: they carry
// the middle name the folder dropped. Concatenated containment cannot see it
// — "johnestencooke" does not contain "johncooke" — so without word
// matching these two lose their own middle names to the folder.
//
// This is the case that falsifies the two above: a function that
// simply always preferred the folder would pass both of them and fail here.
func TestAMiddleNameTheFolderDropsStillAgrees(t *testing.T) {
	for _, tc := range []struct{ dir, stated string }{
		{"John Cooke/Surry of Eagle's-Nest", "John Esten Cooke"},
		{"Harriet Stowe/Uncle Tom's Cabin", "Harriet E. Beecher Stowe"},
	} {
		q := &fakeQ{}
		in := newIngester(q)
		d := sampleDir()
		d.Dir = tc.dir
		d.Sidecar.Authors = []string{tc.stated}

		if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
			t.Fatalf("ingest %q: %v", tc.dir, err)
		}
		if got := authorNames(q); len(got) != 1 || got[0] != tc.stated {
			t.Errorf("%s: authors = %v, want [%s] — the sidecar's fuller spelling",
				tc.dir, got, tc.stated)
		}
	}
}

// TestACoAuthorTheFolderCannotHoldSurvives. A folder names one person; a book
// has two. Agreement is ANY of the stated authors matching, so the whole list
// stands — The Rectory Umbrella is filed under Lewis Carroll and co-written with
// Henry Holiday, and both are in the measured catalogue.
func TestACoAuthorTheFolderCannotHoldSurvives(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Dir = "Lewis Carroll/The Rectory Umbrella"
	d.Sidecar.Authors = []string{"Lewis Carroll", "Henry Holiday"}

	mustIngest(t, in, d)
	got := authorNames(q)
	if len(got) != 2 {
		t.Fatalf("authors = %v, want both", got)
	}
}

// TestADifferentAuthorIsStillMisfiled falsifies the word matching itself.
//
// Subset, not any-word-in-common, is the whole safety of it: a shared first
// name is not a shared person. Andrew Lang's book under Edgar Rice Burroughs's
// folder must still be reported — if this ever passes, the widening in
// agreesWithFolderAuthor has gone too far and the misfiled queue has gone
// quiet.
func TestADifferentAuthorIsStillMisfiled(t *testing.T) {
	d := scanner.DirectoryScan{Dir: "Edgar Rice Burroughs/The Gold-Bug"}
	wrong, _ := misfiledByAuthor(d,
		[]scanner.MediaFile{byCreators("a.epub", "h1", "Edgar Allan Poe")})
	if len(wrong) != 1 {
		t.Errorf("a book by another Edgar was not reported: %v", wrong)
	}
}

// narratorNames is who the edition ended up narrated by, resolved through the
// person rows so the assertion reads names rather than ids — authorNames'
// counterpart, one table over.
func narratorNames(q *fakeQ) []string {
	byID := map[pgtype.UUID]string{}
	for _, p := range q.peopleBySort {
		byID[p.ID] = p.Name
	}
	var out []string
	for _, c := range q.edContrib {
		if c.Role == "narrator" {
			out = append(out, byID[c.PersonID])
		}
	}
	return out
}

// sortNames is every key people landed under, for a failure message that says
// what actually happened rather than only that it was wrong.
func sortNames(q *fakeQ) []string {
	var out []string
	for k := range q.peopleBySort {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// A standalone Calibre OPF beside the book adds what it states and nothing
// earlier claimed: its Goodreads id always (nothing else carries one), its
// ISBN only because the sidecar named none.
func TestAStandaloneOPFFillsIdentifiersNothingElseClaimed(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{Format: "ebook"}}
	mine := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}

	err := in.identifiers(context.Background(), scanner.DirectoryScan{
		Dir:     "/library/Edgar Rice Burroughs/Under the Moons of Mars",
		Sidecar: &scanner.Sidecar{ASIN: "B01AMINE"},
		PackageFiles: []scanner.Tags{{Identifiers: []scanner.Identifier{
			{Scheme: "goodreads", Value: "28698036"},
			{Scheme: "isbn13", Value: "9780000000309"},
			{Scheme: "asin", Value: "B0CALIBRE"},
		}}},
	}, nil, mine)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}
	for _, a := range q.identifiers {
		got[a.Scheme] = a.Value
	}
	want := map[string]string{"asin": "B01AMINE", "goodreads": "28698036", "isbn13": "9780000000309"}
	for scheme, value := range want {
		if got[scheme] != value {
			t.Errorf("%s = %q, want %q (all: %v)", scheme, got[scheme], value, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("wrote %v, want exactly %v — the OPF's ASIN must not replace the sidecar's", got, want)
	}
}

// Two OPFs in one folder describe two copies, and neither is read as this one.
func TestTwoStandaloneOPFsClaimNothing(t *testing.T) {
	q := &fakeQ{}
	in := &Ingester{Q: q, Target: Target{Format: "ebook"}}
	id := []scanner.Identifier{{Scheme: "goodreads", Value: "1"}}
	if err := in.identifiers(context.Background(), scanner.DirectoryScan{
		Dir:          "/library/Somebody/Something",
		PackageFiles: []scanner.Tags{{Identifiers: id}, {Identifiers: id}},
	}, nil, pgtype.UUID{Bytes: [16]byte{1}, Valid: true}); err != nil {
		t.Fatal(err)
	}
	if len(q.identifiers) != 0 {
		t.Errorf("wrote %+v from an ambiguous folder", q.identifiers)
	}
}

// A new book whose folder is still arriving waits for the next scan. Decided
// now, it would be one book of the tracks that had landed, and every later
// track an addition waiting on a person.
func TestANewBookStillArrivingWaitsForTheNextScan(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	d.Arriving = true

	res := mustIngest(t, in, d)
	if !res.Skipped {
		t.Error("a book still arriving was not left for the next scan")
	}
	if len(q.works) != 0 || len(q.editions) != 0 || len(q.groupings) != 0 {
		t.Errorf("works=%d editions=%d groupings=%d, want none", len(q.works), len(q.editions), len(q.groupings))
	}

	d.Arriving = false
	res = mustIngest(t, in, d)
	if res.Skipped || len(q.groupings) != 1 {
		t.Errorf("once settled: skipped=%v (%s), groupings=%d", res.Skipped, res.SkipReason, len(q.groupings))
	}
}

// A book already in the catalogue is read as usual while its folder changes:
// only a book not yet decided waits.
func TestAKnownBookIsReadWhileItsFolderIsArriving(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if len(q.members) != len(q.files) {
		t.Fatalf("first ingest grouped %d of %d files", len(q.members), len(q.files))
	}
	// What the database now knows: these files belong to that book.
	known := dbq.BookGrouping{ID: first.GroupingID, EditionID: first.EditionID, Status: "confirmed"}
	q.existing = map[string]dbq.BookGrouping{"hash1": known, "hash2": known}

	d.Arriving = true
	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if res.Skipped || !res.AlreadyKnown {
		t.Errorf("skipped=%v (%s), known=%v; want the known book read", res.Skipped, res.SkipReason, res.AlreadyKnown)
	}
}
