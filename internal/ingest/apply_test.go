package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// fakeApplyQ records what applying a resolution asked the database to do.
type fakeApplyQ struct {
	rec       dbq.GroupingReconciliation
	editions  map[[16]byte]pgtype.UUID // grouping id -> edition id
	works     map[[16]byte]pgtype.UUID // edition id -> work id
	userRows  int64
	maxOrd    int32
	absorbed  []dbq.AbsorbGroupingMembersParams
	deletedEd []pgtype.UUID
	repointed []dbq.RepointEditionWorkParams
	// carried records the field and stamp moves, in order, so a test can
	// assert they happen BEFORE the orphan is dropped — afterwards
	// there is nothing left to take them from.
	carried   []string
	dropped   []pgtype.UUID
	resolved  []dbq.ResolveReconciliationParams
	resolveNo bool // simulate a race: the row closed between read and write
}

func (f *fakeApplyQ) GetReconciliation(context.Context, pgtype.UUID) (dbq.GroupingReconciliation, error) {
	return f.rec, nil
}
func (f *fakeApplyQ) GetEditionForGrouping(_ context.Context, g pgtype.UUID) (dbq.GetEditionForGroupingRow, error) {
	ed, ok := f.editions[g.Bytes]
	if !ok {
		return dbq.GetEditionForGroupingRow{}, pgx.ErrNoRows
	}
	return dbq.GetEditionForGroupingRow{Edition: dbq.Edition{ID: ed}, GroupingID: g}, nil
}
func (f *fakeApplyQ) GetPrimaryWorkForEdition(_ context.Context, e pgtype.UUID) (pgtype.UUID, error) {
	return f.works[e.Bytes], nil
}
func (f *fakeApplyQ) MaxGroupingOrdinal(context.Context, pgtype.UUID) (int32, error) {
	return f.maxOrd, nil
}
func (f *fakeApplyQ) AbsorbGroupingMembers(_ context.Context, a dbq.AbsorbGroupingMembersParams) error {
	f.absorbed = append(f.absorbed, a)
	return nil
}
func (f *fakeApplyQ) CountUserDataForEdition(context.Context, pgtype.UUID) (int64, error) {
	return f.userRows, nil
}
func (f *fakeApplyQ) CarryOpenFlagsToEdition(context.Context, dbq.CarryOpenFlagsToEditionParams) error {
	return nil
}
func (f *fakeApplyQ) DeleteEdition(_ context.Context, e pgtype.UUID) error {
	f.deletedEd = append(f.deletedEd, e)
	return nil
}
func (f *fakeApplyQ) RepointEditionWork(_ context.Context, a dbq.RepointEditionWorkParams) error {
	f.repointed = append(f.repointed, a)
	return nil
}
func (f *fakeApplyQ) CarryWorkFieldsToSurvivor(_ context.Context, a dbq.CarryWorkFieldsToSurvivorParams) (int64, error) {
	f.carried = append(f.carried, "fields "+db.UUIDString(a.FromWork)+"->"+db.UUIDString(a.KeepWork))
	return 1, nil
}
func (f *fakeApplyQ) CarryWorkProvenanceToSurvivor(_ context.Context, a dbq.CarryWorkProvenanceToSurvivorParams) error {
	f.carried = append(f.carried, "stamps "+db.UUIDString(a.FromWork)+"->"+db.UUIDString(a.KeepWork))
	return nil
}
func (f *fakeApplyQ) DeleteOrphanedWork(_ context.Context, w pgtype.UUID) error {
	// Recorded in the same list, so the ORDER is assertable: a carry after
	// this point would read from a row that is gone.
	f.carried = append(f.carried, "dropped "+db.UUIDString(w))
	f.dropped = append(f.dropped, w)
	return nil
}
func (f *fakeApplyQ) ResolveReconciliation(_ context.Context, a dbq.ResolveReconciliationParams) (dbq.GroupingReconciliation, error) {
	if f.resolveNo {
		return dbq.GroupingReconciliation{}, pgx.ErrNoRows
	}
	f.resolved = append(f.resolved, a)
	return dbq.GroupingReconciliation{ID: a.ID}, nil
}

var _ ApplyQuerier = (*fakeApplyQ)(nil)

func uid(n byte) pgtype.UUID {
	var b [16]byte
	b[15] = n
	return pgtype.UUID{Bytes: b, Valid: true}
}

func pairQ() *fakeApplyQ {
	left, right := uid(1), uid(2)
	edL, edR := uid(11), uid(12)
	return &fakeApplyQ{
		rec:      dbq.GroupingReconciliation{ID: uid(99), LeftID: left, RightID: right},
		editions: map[[16]byte]pgtype.UUID{left.Bytes: edL, right.Bytes: edR},
		works:    map[[16]byte]pgtype.UUID{edL.Bytes: uid(21), edR.Bytes: uid(22)},
		maxOrd:   37,
	}
}

// TestApplySameAbsorbsAsDuplicate: the loser's files join the survivor marked
// spare, and its edition goes. The FILES are untouched on disk — nothing in
// this package deletes audio.
func TestApplySameAbsorbsAsDuplicate(t *testing.T) {
	q := pairQ()
	a := &Applier{Q: q}

	got, err := a.Apply(context.Background(), uid(99), grouping.RelationSame, uid(1), "auto", pgtype.UUID{})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(q.absorbed) != 1 {
		t.Fatalf("absorbed %d times, want 1", len(q.absorbed))
	}
	ab := q.absorbed[0]
	if deref(ab.Role) != "duplicate" {
		t.Errorf("role = %q, want duplicate — the spare copy must not be playable content", deref(ab.Role))
	}
	if ab.TargetID != uid(1) || ab.SourceID != uid(2) {
		t.Errorf("absorbed %x <- %x, want %x <- %x", ab.TargetID.Bytes, ab.SourceID.Bytes, uid(1).Bytes, uid(2).Bytes)
	}
	// Appended after the survivor's last ordinal, never overlapping it.
	if ab.OrdinalOffset != 38 {
		t.Errorf("ordinal offset = %d, want 38 (max 37 + 1)", ab.OrdinalOffset)
	}
	if len(q.deletedEd) != 1 || q.deletedEd[0] != uid(12) {
		t.Errorf("deleted editions = %v, want just the loser's", q.deletedEd)
	}
	if got.RemovedEdition != uid(12) {
		t.Errorf("RemovedEdition = %x", got.RemovedEdition.Bytes)
	}
	if len(q.resolved) != 1 || deref(q.resolved[0].ResolvedAs) != "same" || deref(q.resolved[0].ResolvedBy) != "auto" {
		t.Errorf("resolution row = %+v", q.resolved)
	}
}

// TestApplyPartOfKeepsEachMembersOwnRole is the case where getting it wrong
// loses half a book: both sides are real content and must both remain playable,
// in order.
//
// Roles are kept, not forced to 'content': an ebook's MOBI is filed
// 'alternate_format', and promoting it would give the merged book several files
// each claiming to be the copy you read. Parts of an audiobook are already
// 'content' in their own grouping, so keeping roles gives the audio case the
// right answer too.
func TestApplyPartOfKeepsEachMembersOwnRole(t *testing.T) {
	q := pairQ()
	a := &Applier{Q: q}

	if _, err := a.Apply(context.Background(), uid(99), grouping.RelationPartOf, uid(1), "human", uid(5)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(q.absorbed) != 1 {
		t.Fatalf("absorbed %d times, want 1", len(q.absorbed))
	}
	// NIL is the instruction: AbsorbGroupingMembers COALESCEs it to src.role.
	// A non-nil value here would overwrite every member of the losing
	// grouping — which is exactly what `same` wants and `part_of` must not do.
	if q.absorbed[0].Role != nil {
		t.Fatalf("role = %q forced on a part_of merge; each member keeps what it "+
			"already was", deref(q.absorbed[0].Role))
	}
	if q.absorbed[0].OrdinalOffset != 38 {
		t.Errorf("offset = %d, want the parts appended in order after 37", q.absorbed[0].OrdinalOffset)
	}
	if len(q.resolved) != 1 || deref(q.resolved[0].ResolvedBy) != "human" {
		t.Errorf("resolution = %+v", q.resolved)
	}
	if !q.resolved[0].ResolvedByUserID.Valid {
		t.Error("a human resolution must record who made it")
	}
}

// TestApplyVariantKeepsBothEditions: two recordings of one book stop being two
// books, and neither is removed.
func TestApplyVariantKeepsBothEditions(t *testing.T) {
	q := pairQ()
	a := &Applier{Q: q}

	if _, err := a.Apply(context.Background(), uid(99), grouping.RelationVariant, uid(1), "human", uid(5)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(q.deletedEd) != 0 {
		t.Errorf("a variant deleted an edition: %v", q.deletedEd)
	}
	if len(q.absorbed) != 0 {
		t.Errorf("a variant absorbed members: %v", q.absorbed)
	}
	if len(q.repointed) != 1 {
		t.Fatalf("repointed %d editions, want 1", len(q.repointed))
	}
	if q.repointed[0].EditionID != uid(12) || q.repointed[0].WorkID != uid(21) {
		t.Errorf("repointed %+v, want the loser's edition onto the survivor's work", q.repointed[0])
	}
	if len(q.dropped) != 1 || q.dropped[0] != uid(22) {
		t.Errorf("orphaned works dropped = %v, want the variant's old work", q.dropped)
	}
	// AND THE ORDER. What the losing work knows moves across BEFORE
	// the orphan is dropped, because a moment later there is nothing to take it
	// from. A carry that ran afterwards would read an absent row, report zero
	// rows changed, and look exactly like a book that had nothing to give.
	want := []string{
		"fields " + db.UUIDString(uid(22)) + "->" + db.UUIDString(uid(21)),
		"stamps " + db.UUIDString(uid(22)) + "->" + db.UUIDString(uid(21)),
		"dropped " + db.UUIDString(uid(22)),
	}
	if len(q.carried) != len(want) {
		t.Fatalf("carry order = %v, want %v", q.carried, want)
	}
	for i := range want {
		if q.carried[i] != want[i] {
			t.Errorf("step %d = %q, want %q", i, q.carried[i], want[i])
		}
	}
}

// TestApplyRefusesWhenSomebodyIsReading is the safety property. A merge is a
// cataloguing decision; four tables cascade off editions and would take a
// person's place in a book with them.
func TestApplyRefusesWhenSomebodyIsReading(t *testing.T) {
	q := pairQ()
	q.userRows = 1
	a := &Applier{Q: q}

	_, err := a.Apply(context.Background(), uid(99), grouping.RelationSame, uid(1), "auto", pgtype.UUID{})
	if !errors.Is(err, ErrHasUserData) {
		t.Fatalf("err = %v, want ErrHasUserData", err)
	}
	if len(q.deletedEd) != 0 {
		t.Error("an edition was deleted despite carrying user data")
	}
	if len(q.resolved) != 0 {
		t.Error("the pair was marked resolved despite the merge failing — it must stay in the queue")
	}
}

// TestApplyDistinctOnlyRecords: saying two books are unrelated changes nothing
// but the record that somebody said so.
func TestApplyDistinctOnlyRecords(t *testing.T) {
	q := pairQ()
	a := &Applier{Q: q}

	if _, err := a.Apply(context.Background(), uid(99), grouping.RelationDistinct, uid(1), "human", uid(5)); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(q.absorbed)+len(q.deletedEd)+len(q.repointed)+len(q.dropped) != 0 {
		t.Error("a `distinct` resolution changed catalogue data")
	}
	if len(q.resolved) != 1 {
		t.Errorf("resolutions = %d, want 1", len(q.resolved))
	}
}

// TestApplyIsIdempotent: two operators can reach the same row, and the second
// must not undo or duplicate the first's decision.
func TestApplyIsIdempotent(t *testing.T) {
	q := pairQ()
	q.rec.ResolvedAt = pgtype.Timestamptz{Valid: true}
	a := &Applier{Q: q}

	got, err := a.Apply(context.Background(), uid(99), grouping.RelationSame, uid(1), "human", uid(5))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !got.AlreadySettled {
		t.Error("an already-resolved pair was not reported as settled")
	}
	if len(q.absorbed)+len(q.deletedEd)+len(q.resolved) != 0 {
		t.Error("an already-resolved pair was acted on a second time")
	}
}

// TestApplyLosesRaceGracefully: somebody resolved it between our read and our
// write. Their decision stands.
func TestApplyLosesRaceGracefully(t *testing.T) {
	q := pairQ()
	q.resolveNo = true
	a := &Applier{Q: q}

	got, err := a.Apply(context.Background(), uid(99), grouping.RelationDistinct, uid(1), "human", uid(5))
	if err != nil {
		t.Fatalf("a lost race must not be an error: %v", err)
	}
	if !got.AlreadySettled {
		t.Error("the lost race was not reported as already settled")
	}
}

// TestApplyRejectsAGroupingOutsideThePair guards against resolving one pair
// while naming a survivor from another.
func TestApplyRejectsAGroupingOutsideThePair(t *testing.T) {
	q := pairQ()
	a := &Applier{Q: q}

	_, err := a.Apply(context.Background(), uid(99), grouping.RelationSame, uid(77), "human", uid(5))
	if err == nil {
		t.Fatal("expected an error for a survivor that is not part of the pair")
	}
	if len(q.deletedEd) != 0 {
		t.Error("an edition was deleted for a pair the survivor does not belong to")
	}
}

// ---------------------------------------------------------------- rescan

// TestRescanDoesNotDuplicateTheLibrary is the defect this work uncovered.
//
// IngestDirectory called CreateWork and CreateEdition unconditionally, so a
// second scan produced a second copy of every book — and would have undone any
// merge an operator applied, by re-creating what the merge had joined.
func TestRescanDoesNotDuplicateTheLibrary(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q)
	d := sampleDir()
	a := grouping.Assemble(d.Candidate())

	first, err := in.IngestDirectory(context.Background(), d, a)
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	if first.AlreadyKnown {
		t.Fatal("the first scan reported the book as already known")
	}
	worksAfterFirst, editionsAfterFirst := len(q.works), len(q.editions)

	// Second scan: the files now belong to a grouping.
	q.existing = map[string]dbq.BookGrouping{}
	for _, f := range d.Audio {
		q.existing[f.ContentHash] = dbq.BookGrouping{
			ID: uid(200), EditionID: first.EditionID, Status: "confirmed",
		}
	}
	second, err := in.IngestDirectory(context.Background(), d, a)
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if !second.AlreadyKnown {
		t.Fatal("the rescan did not recognise an already-decided book")
	}
	if len(q.works) != worksAfterFirst {
		t.Errorf("rescan created %d extra works", len(q.works)-worksAfterFirst)
	}
	if len(q.editions) != editionsAfterFirst {
		t.Errorf("rescan created %d extra editions", len(q.editions)-editionsAfterFirst)
	}
	if second.GroupingID != uid(200) {
		t.Errorf("rescan returned grouping %x, want the existing one", second.GroupingID.Bytes)
	}
}

// TestRescanStillRefreshesFileRows: a rescan must not create books, but it must
// still record that the files were seen and where they now live — that is what
// makes a rename survive.
func TestRescanStillRefreshesFileRows(t *testing.T) {
	q := &fakeQ{existing: map[string]dbq.BookGrouping{
		"hash1": {ID: uid(200), EditionID: uid(201), Status: "confirmed"},
		"hash2": {ID: uid(200), EditionID: uid(201), Status: "confirmed"},
	}}
	in := newIngester(q)
	d := sampleDir()

	if _, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate())); err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if len(q.files) != 2 {
		t.Errorf("rescan upserted %d files, want 2 — paths must still be refreshed", len(q.files))
	}
	if len(q.works) != 0 {
		t.Errorf("rescan created %d works", len(q.works))
	}
}

// TestDirectoryStraddlingTwoBooksIsReported: files in one directory belonging
// to two different groupings means an earlier merge or split left things in a
// state the scanner must not silently pick a winner for.
//
// That intent is unchanged. What changed is WHERE the report goes: this used
// to assert a returned error, and an error is how a scan says IT broke. A
// directory straddling two books is a fault in the library, and reporting the
// two the same way put a question only a person can answer into a list nobody
// can act on — see TestASplitDirectoryIsAQuestionNotAnError for the naming.
//
// So the assertions here are the ones this test was always really about: no
// winner was picked, and it did not pass in silence.
func TestDirectoryStraddlingTwoBooksIsReported(t *testing.T) {
	q := &fakeQ{existing: map[string]dbq.BookGrouping{
		"hash1": {ID: uid(200), EditionID: uid(201)},
		"hash2": {ID: uid(210), EditionID: uid(211)},
	}}
	in := newIngester(q)
	d := sampleDir()

	res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("a fault in the library came back as a scan failure: %v", err)
	}

	// NO WINNER. This is the half that must never regress: cataloguing the
	// directory at all would mean filing it under one of two titles.
	if len(q.works) != 0 || len(q.editions) != 0 {
		t.Errorf("picked a winner: %d works, %d editions", len(q.works), len(q.editions))
	}
	if !res.Skipped {
		t.Error("not skipped, so the directory was catalogued as something")
	}

	// AND NOT SILENTLY. Reported in the queue, and in the scan record.
	if n := countAlerts(q, "split_directory"); n != 1 {
		t.Errorf("split_directory alerts = %d, want 1", n)
	}
	if !strings.Contains(res.SkipReason, "two different books") {
		t.Errorf("skip reason %q does not name the condition", res.SkipReason)
	}
}

// ---------------------------------------------------------------- auto path

// TestProvenPairIsResolvedNotQueued is item (2): a pair the engine PROVED is
// not a question, and leaving it open asks an operator to confirm something
// already established. It is the commonest shape of a collision group.
func TestProvenPairIsResolvedNotQueued(t *testing.T) {
	q := &fakeQ{}
	aq := pairQ()
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: aq}}

	left, right := Result{Dir: "a", GroupingID: uid(1)}, Result{Dir: "b", GroupingID: uid(2)}
	proven := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: true, Confidence: 1,
		Paired:  []string{"shared ASIN B0FAKE0021"},
		Reasons: []string{"all 38 files share an audio fingerprint, in order"},
	}
	if _, err := in.Reconcile(context.Background(), left, right, proven); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(q.recon) != 1 {
		t.Fatalf("wrote %d queue rows, want 1 — the ledger records auto decisions too", len(q.recon))
	}
	if len(aq.resolved) != 1 {
		t.Fatalf("resolved %d pairs, want 1 — a proven pair must not sit in the queue", len(aq.resolved))
	}
	if deref(aq.resolved[0].ResolvedBy) != "auto" {
		t.Errorf("resolved_by = %q, want auto", deref(aq.resolved[0].ResolvedBy))
	}
	if len(aq.absorbed) != 1 || deref(aq.absorbed[0].Role) != "duplicate" {
		t.Errorf("the merge was not applied as a duplicate: %+v", aq.absorbed)
	}
}

// TestUnprovenPairStaysInTheQueue: an INFERRED `same` is still a question, and
// only proof may act without asking.
func TestUnprovenPairStaysInTheQueue(t *testing.T) {
	q := &fakeQ{}
	aq := pairQ()
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: aq}}

	inferred := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: false, Confidence: 0.4,
		Paired: []string{"shared ASIN"}, Reasons: []string{"paired on metadata only"},
	}
	if _, err := in.Reconcile(context.Background(),
		Result{Dir: "a", GroupingID: uid(1)}, Result{Dir: "b", GroupingID: uid(2)}, inferred); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if len(q.recon) != 1 {
		t.Fatalf("queue rows = %d, want 1", len(q.recon))
	}
	if len(aq.resolved) != 0 {
		t.Error("an inferred pair was resolved without asking")
	}
	if len(aq.absorbed) != 0 {
		t.Error("an inferred pair was merged without asking")
	}
}

// TestBlockedAutoMergeFallsBackToTheQueue: when a proven merge cannot be
// applied — somebody is reading the losing edition — the pair stays open for a
// human instead of failing the scan.
func TestBlockedAutoMergeFallsBackToTheQueue(t *testing.T) {
	q := &fakeQ{}
	aq := pairQ()
	aq.userRows = 3
	in := &Ingester{Q: q, Target: Target{Format: "audiobook"}, Applier: &Applier{Q: aq}}

	proven := grouping.Proposal{
		Relation: grouping.RelationSame, Auto: true, Confidence: 1,
		Paired: []string{"shared ASIN"}, Reasons: []string{"all files match"},
	}
	_, err := in.Reconcile(context.Background(),
		Result{Dir: "a", GroupingID: uid(1), EditionID: uid(11)},
		Result{Dir: "b", GroupingID: uid(2)}, proven)
	if err != nil {
		t.Fatalf("a blocked merge must not fail the scan: %v", err)
	}
	if len(aq.resolved) != 0 {
		t.Error("the pair was resolved despite the merge being blocked")
	}
	if len(q.alerts) != 1 {
		t.Fatalf("raised %d alerts, want 1 telling the operator why", len(q.alerts))
	}
}

// deref reads a nullable text column for comparison, rendering NULL as "" so a
// missing value fails a test loudly rather than panicking in it.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
