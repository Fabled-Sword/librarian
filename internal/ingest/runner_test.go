package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// ---------------------------------------------------------------- fake tx

// fakeTx satisfies pgx.Tx by forwarding the three methods dbq.DBTX uses and
// recording commit/rollback. Everything else panics rather than returning a
// zero value: a silent no-op for Prepare or CopyFrom would let a future caller
// think it worked.
type fakeTx struct {
	committed  bool
	rolledBack bool
	failCommit bool
}

// fakeRow satisfies pgx.Row by scanning nothing and succeeding. The generated
// queries all end in a Scan into a struct, so this leaves zero values behind —
// enough to exercise the transaction lifecycle, which is what these tests are
// about. Row CONTENT is asserted in ingest_test.go against the fake Querier,
// where the params are visible.
type fakeRow struct{}

func (fakeRow) Scan(dest ...any) error { return nil }

// fakeRows satisfies pgx.Rows by yielding NOTHING.
//
// An empty result is the honest stand-in: these tests are about the
// transaction lifecycle, and row CONTENT is asserted in ingest_test.go against
// the fake Querier, where the params are visible.
type fakeRows struct{}

func (fakeRows) Close()                                       {}
func (fakeRows) Err() error                                   { return nil }
func (fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (fakeRows) Next() bool                                   { return false }
func (fakeRows) Scan(dest ...any) error                       { return nil }
func (fakeRows) Values() ([]any, error)                       { return nil, nil }
func (fakeRows) RawValues() [][]byte                          { return nil }
func (fakeRows) Conn() *pgx.Conn                              { return nil }

func (t *fakeTx) Exec(ctx context.Context, s string, args ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (t *fakeTx) Query(ctx context.Context, s string, args ...any) (pgx.Rows, error) {
	return fakeRows{}, nil
}
func (t *fakeTx) QueryRow(ctx context.Context, s string, args ...any) pgx.Row {
	return fakeRow{}
}
func (t *fakeTx) Commit(ctx context.Context) error {
	if t.failCommit {
		return errors.New("commit refused")
	}
	t.committed = true
	return nil
}
func (t *fakeTx) Rollback(ctx context.Context) error {
	if t.committed {
		return pgx.ErrTxClosed
	}
	t.rolledBack = true
	return nil
}
func (t *fakeTx) Begin(context.Context) (pgx.Tx, error) { panic("nested tx unused") }
func (t *fakeTx) Conn() *pgx.Conn                       { return nil }
func (t *fakeTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	panic("CopyFrom unused")
}
func (t *fakeTx) LargeObjects() pgx.LargeObjects { panic("LargeObjects unused") }
func (t *fakeTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	panic("Prepare unused")
}
func (t *fakeTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults {
	panic("SendBatch unused")
}

type fakePool struct {
	txs      []*fakeTx
	failNext bool
}

func (p *fakePool) Begin(ctx context.Context) (pgx.Tx, error) {
	if p.failNext {
		p.failNext = false
		return nil, errors.New("pool exhausted")
	}
	tx := &fakeTx{}
	p.txs = append(p.txs, tx)
	return tx, nil
}

// ---------------------------------------------------------------- pairing

func subj(id, asin, isbn, title string, runtime float64, hash string) grouping.Subject {
	s := grouping.Subject{
		ID: id, Dir: id,
		Identity:             grouping.Identity{ASIN: asin, ISBN: isbn, Title: title},
		StatedRuntimeSeconds: runtime,
		FilesComplete:        true,
	}
	if hash != "" {
		s.Files = []grouping.File{{Path: "a (1).mp3", StreamHash: hash}}
	}
	return s
}

// TestCandidatePairsAgreesWithReconcile is the property that keeps the index
// honest.
//
// CandidatePairs exists to avoid comparing everything against everything, and
// the danger of any such index is that it silently stops proposing a pair the
// engine would have paired. So: run the quadratic, run the index, and require
// that the index misses nothing.
//
// It is allowed to return EXTRA pairs — a false candidate costs one Reconcile
// call that returns `distinct`. A missed pair costs a duplicate book nobody is
// ever asked about, which is the failure this whole subsystem exists to
// prevent.
func TestCandidatePairsAgreesWithReconcile(t *testing.T) {
	subjects := []grouping.Subject{
		subj("lilliput-a", "B0FAKE0021", "", "Lilliput", 40860, "h1"),
		subj("lilliput-b", "B0FAKE0021", "", "Lilliput", 40896, "h1"),
		subj("the beasts of tarzan-a", "B0FAKE0016", "", "The Beasts of Tarzan", 50040, "h2"),
		subj("the beasts of tarzan-b", "B0FAKE0016", "", "The Beasts of Tarzan", 69372, "h2"),
		subj("princess-of-mars-2", "B0FAKE0006", "9780000000316", "A Princess of Mars", 25488, "h3"),
		subj("princess-of-mars-3", "B0FAKE0006", "9780000000316", "A Princess of Mars", 45648, "h4"),
		// Unrelated, but within 2% of lilliput-a on runtime — a coincidence
		// real libraries hold plenty of.
		subj("coincidence", "B0FAKE0002", "", "Some Other Book", 40870, "h5"),
		// Wholly unrelated on every key.
		subj("lonely", "B0FAKE0003", "", "Nothing In Common", 1234, "h6"),
	}

	// The quadratic ground truth.
	want := map[[2]int]bool{}
	for i := range subjects {
		for j := i + 1; j < len(subjects); j++ {
			if len(grouping.Reconcile(subjects[i], subjects[j]).Paired) > 0 {
				want[[2]int{i, j}] = true
			}
		}
	}

	got := map[[2]int]bool{}
	for _, p := range CandidatePairs(subjects) {
		got[p] = true
	}

	for pair := range want {
		if !got[pair] {
			t.Errorf("index MISSED a pair the engine would pair: %s ~ %s",
				subjects[pair[0]].ID, subjects[pair[1]].ID)
		}
	}
	t.Logf("engine pairs %d, index proposes %d of %d possible",
		len(want), len(got), len(subjects)*(len(subjects)-1)/2)

	// And it must still be doing its job: proposing strictly fewer than
	// everything, or it is a quadratic with extra steps.
	if len(got) >= len(subjects)*(len(subjects)-1)/2 {
		t.Errorf("index proposed every pair — the bucketing is not narrowing anything")
	}
	if !got[[2]int{0, 1}] {
		t.Error("the two Lilliput copies were not paired")
	}
	if got[[2]int{6, 7}] {
		t.Error("two wholly unrelated books were paired")
	}
}

func TestCandidatePairsEmptyAndSingleton(t *testing.T) {
	if p := CandidatePairs(nil); len(p) != 0 {
		t.Errorf("nil subjects produced %d pairs", len(p))
	}
	one := []grouping.Subject{subj("a", "X", "", "T", 100, "h")}
	if p := CandidatePairs(one); len(p) != 0 {
		t.Errorf("one subject produced %d pairs", len(p))
	}
}

// TestCandidatePairsIgnoresBlankKeys guards the failure that would make every
// untagged book a candidate for every other: empty identifiers and empty
// hashes must not bucket together.
func TestCandidatePairsIgnoresBlankKeys(t *testing.T) {
	subjects := []grouping.Subject{
		subj("a", "", "", "", 0, ""),
		subj("b", "", "", "", 0, ""),
		subj("c", "", "", "", 0, ""),
	}
	if p := CandidatePairs(subjects); len(p) != 0 {
		t.Errorf("subjects with no keys at all produced %d pairs: %v", len(p), p)
	}
}

// ---------------------------------------------------------------- tx

// TestIngestOneCommits: the happy path ends in exactly one commit.
func TestIngestOneCommits(t *testing.T) {
	pool := &fakePool{}
	r := Runner{Pool: pool, Target: Target{Format: "audiobook"}}
	d := sampleDir()

	_, err := r.ingestOne(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("ingestOne: %v", err)
	}
	if len(pool.txs) != 1 {
		t.Fatalf("opened %d transactions, want 1", len(pool.txs))
	}
	if !pool.txs[0].committed {
		t.Error("transaction was not committed")
	}
}

// TestIngestOneRollsBackOnFailure is the property that stops a half-written
// book: files present, grouping absent, and the next scan finding those files
// already committed and changing nothing.
func TestIngestOneRollsBackOnFailure(t *testing.T) {
	tx := &fakeTx{failCommit: true}
	r := Runner{Pool: &fixedPool{tx: tx}, Target: Target{Format: "audiobook"}}
	d := sampleDir()

	_, err := r.ingestOne(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err == nil {
		t.Fatal("expected the commit failure to surface")
	}
	if tx.committed {
		t.Error("transaction reported committed despite a commit error")
	}
	if !tx.rolledBack {
		t.Error("transaction was not rolled back after the commit failed")
	}
}

type fixedPool struct{ tx *fakeTx }

func (p *fixedPool) Begin(context.Context) (pgx.Tx, error) { return p.tx, nil }

// TestBeginFailureIsReported: a pool that cannot hand out a transaction must
// produce an error naming that, not a silent skip.
func TestBeginFailureIsReported(t *testing.T) {
	pool := &fakePool{failNext: true}
	r := Runner{Pool: pool, Target: Target{Format: "audiobook"}}
	d := sampleDir()

	_, err := r.ingestOne(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err == nil {
		t.Fatal("expected an error when Begin fails")
	}
	if !strings.Contains(err.Error(), "begin") {
		t.Errorf("error %q does not say the transaction could not be opened", err)
	}
}

// TestScanHonoursCancellation: an operator who stops a scan expects it to stop,
// and what has already committed stays committed.
func TestScanHonoursCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	r := Runner{Pool: &fakePool{}, Target: Target{Format: "audiobook"}}
	_, err := r.Scan(ctx, t.TempDir())
	if err == nil {
		t.Fatal("a cancelled scan returned no error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

// The report a scan returns says when it finished, so its duration is real:
// a stamp deferred onto an unnamed result was lost, and every scan logged
// "took -2562047h47m16.854775808s".
func TestAScanReportSaysWhenItFinished(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	r := Runner{Pool: &fakePool{}, Target: Target{Format: "audiobook"}}
	rep, _ := r.Scan(ctx, t.TempDir())
	if rep.Finished.IsZero() || rep.Duration() < 0 {
		t.Errorf("finished %v, took %v: the report lost its finish", rep.Finished, rep.Duration())
	}
}

func TestTxTimeoutDefault(t *testing.T) {
	if got := (Runner{}).txTimeout(); got <= 0 {
		t.Errorf("zero TxTimeout produced %v — a transaction with no deadline holds locks forever", got)
	}
}

// A pair is one pair whichever way round a stage holds it. The sweep's whole
// job is to tell "asked" from "not asked", and a key that depended on argument
// order would report a pair Stage B asked as (b, a) as never asked — and close
// the card for a question the engine had just re-raised.
func TestAPairIsOnePairEitherWayRound(t *testing.T) {
	a := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	b := pgtype.UUID{Bytes: [16]byte{2}, Valid: true}
	s := pairSet{}
	s.add(b, a)
	if !s.has(a, b) || !s.has(b, a) {
		t.Fatal("a pair added one way round is not found the other way")
	}
	if len(s) != 1 {
		t.Errorf("one pair made %d entries", len(s))
	}
	// An invalid id is not a grouping, and must not become half of a pair that
	// would then match every other invalid id.
	s.add(pgtype.UUID{}, a)
	if len(s) != 1 {
		t.Error("a pair with an invalid side was recorded")
	}
}
