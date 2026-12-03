package ingest

import (
	"context"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// AN OPEN QUESTION IS ASKED AGAIN ON EVERY SCAN, or "is this one book?" cards
// sit on signals read before the reader learned a new shape ("01 of 44", a
// book's parts) until somebody asks for a full scan.
func TestAnIncrementalScanRedecidesTheEnginesOpenQuestion(t *testing.T) {
	q := &fakeQ{}
	in := newIngester(q) // incremental: Rederive is false
	d := sampleDir()

	first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	q.decided(d.Audio, first, "needs_review", "auto")

	a := grouping.Assemble(d.Candidate())
	if a.Disposition != grouping.DispositionConfirm {
		t.Fatalf("the fixture no longer confirms (%s); this test cannot show a question answered", a.Disposition)
	}
	res, err := in.IngestDirectory(context.Background(), d, a)
	if err != nil {
		t.Fatalf("rescan: %v", err)
	}
	if !res.Rederived || res.Status != "confirmed" || len(q.rederived) != 1 {
		t.Errorf("rederived=%v status=%q writes=%d: the engine's own question was not asked again",
			res.Rederived, res.Status, len(q.rederived))
	}
}

// The falsifiers: a book the engine settled, and a question a person
// answered, are each left as they stand by an incremental scan.
func TestAnIncrementalScanLeavesSettledBooksAlone(t *testing.T) {
	for _, tc := range []struct{ status, by string }{
		{"confirmed", "auto"},
		{"needs_review", "human"},
	} {
		q := &fakeQ{}
		in := newIngester(q)
		d := sampleDir()
		first, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
		if err != nil {
			t.Fatalf("first ingest: %v", err)
		}
		q.decided(d.Audio, first, tc.status, tc.by)

		res, err := in.IngestDirectory(context.Background(), d, grouping.Assemble(d.Candidate()))
		if err != nil {
			t.Fatalf("rescan: %v", err)
		}
		if res.Rederived || len(q.rederived) != 0 {
			t.Errorf("%s by %s: re-decided on an incremental scan", tc.status, tc.by)
		}
	}
}
