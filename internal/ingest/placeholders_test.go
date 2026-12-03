package ingest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// salmon is a real book as its folder and its (already cleaned) sidecar
// present it: filed as Sylvie and Bruno book 3, with a sidecar that no longer offers
// a series once the placeholder is rejected.
func salmon() scanner.DirectoryScan {
	return scanner.DirectoryScan{
		Dir:     "Lewis Carroll/Sylvie and Bruno/3 - Phantasmagoria (2024)",
		Sidecar: &scanner.Sidecar{Title: "Phantasmagoria", Series: []string{"ERIES #A"}},
	}
}

func placeholderIngester(links int64) (*Ingester, *fakeQ, pgtype.UUID) {
	q := &fakeQ{placeholderLinks: links, worksByEdition: map[pgtype.UUID]pgtype.UUID{uid(7): uid(8)}}
	return &Ingester{Q: q, Target: Target{Format: "audiobook"}}, q, uid(7)
}

// A book already filed under ERIES comes out of it and goes into the series its
// folder names — the repair a new scan could never make, because series are
// placed only when a book is created.
func TestAPlaceholderSeriesIsReplacedByTheFoldersSeries(t *testing.T) {
	in, q, ed := placeholderIngester(1)
	in.dropPlaceholders(context.Background(), salmon(), ed)

	if len(q.placeholderRemovals) != 1 || q.placeholderRemovals[0].WorkID != uid(8) {
		t.Fatalf("placeholder removals = %+v, want one against the book's work", q.placeholderRemovals)
	}
	if len(q.workSeries) != 1 {
		t.Fatalf("series placements = %+v, want exactly one", q.workSeries)
	}
	if got := q.series[0].Name; got != "Sylvie and Bruno" || q.workSeries[0].Position != "3" {
		t.Errorf("placed in %q #%s, want Sylvie and Bruno #3", got, q.workSeries[0].Position)
	}
	if len(q.placeholderSeriesDrop) != 1 {
		t.Error("the empty ERIES series row was not dropped")
	}
	if len(q.subtitleClears) != 1 || q.subtitleClears[0].WorkID != uid(8) {
		t.Errorf("subtitle clears = %+v, want one against the book's work", q.subtitleClears)
	}
}

// FALSIFIES THE ABOVE. "Place every known book in its series on
// every scan" satisfies it too, and would put back every series a person has
// taken a book out of. Nothing removed means nothing re-placed.
func TestNothingRemovedMeansNothingReplaced(t *testing.T) {
	in, q, ed := placeholderIngester(0)
	in.dropPlaceholders(context.Background(), salmon(), ed)

	if len(q.workSeries) != 0 {
		t.Errorf("a book with no placeholder series was re-placed: %+v", q.workSeries)
	}
	if len(q.placeholderSeriesDrop) != 0 {
		t.Error("dropped placeholder series without having removed a link")
	}
}
