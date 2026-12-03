package ingest

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// survivorBook's order, one rung at a time. The Postgres tests cover the rung
// that matters most — somebody's place — against real rows; these pin that each
// lower rung only decides when every rung above it is silent.
func TestSurvivorBookOrder(t *testing.T) {
	older := pgtype.Timestamptz{Time: time.Now().Add(-30 * 24 * time.Hour), Valid: true}
	newer := pgtype.Timestamptz{Time: time.Now().Add(-3 * 24 * time.Hour), Valid: true}
	row := func(id byte, created pgtype.Timestamptz, human bool, users int64) dbq.ListBooksHoldingMediaFileRow {
		return dbq.ListBooksHoldingMediaFileRow{GroupingID: uid(id), EditionCreatedAt: created,
			DecidedByHuman: human, UserRows: users}
	}
	edited := func(r dbq.ListBooksHoldingMediaFileRow) dbq.ListBooksHoldingMediaFileRow {
		r.HandEdited = true
		return r
	}

	for _, tc := range []struct {
		name   string
		a, b   dbq.ListBooksHoldingMediaFileRow
		keep   byte
		wantOK bool
	}{
		{"the older record wins when nothing else differs", row(1, newer, false, 0), row(2, older, false, 0), 2, true},
		{"either argument order", row(2, older, false, 0), row(1, newer, false, 0), 2, true},
		{"a person's decision outranks age", row(1, newer, true, 0), row(2, older, false, 0), 1, true},
		{"somebody's place outranks a person's decision", row(1, newer, false, 1), row(2, older, true, 0), 1, true},
		{"somebody's place outranks age", row(1, older, false, 0), row(2, newer, false, 3), 2, true},
		{"both being read keeps both", row(1, older, false, 1), row(2, newer, false, 1), 0, false},
		{"a hand correction outranks a person's decision and age", edited(row(1, newer, false, 0)), row(2, older, true, 0), 1, true},
		{"either argument order, for a correction", row(2, older, true, 0), edited(row(1, newer, false, 0)), 1, true},
		{"somebody's place outranks a correction", row(1, newer, false, 1), edited(row(2, older, false, 0)), 1, true},
		{"both corrected keeps both", edited(row(1, older, false, 0)), edited(row(2, newer, false, 0)), 0, false},
	} {
		keep, drop, ok := survivorBook(tc.a, tc.b)
		if ok != tc.wantOK {
			t.Errorf("%s: ok = %v, want %v", tc.name, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if keep.GroupingID != uid(tc.keep) {
			t.Errorf("%s: kept %v, want %v", tc.name, keep.GroupingID, uid(tc.keep))
		}
		if drop.GroupingID == keep.GroupingID {
			t.Errorf("%s: kept and dropped the same book", tc.name)
		}
	}
}
