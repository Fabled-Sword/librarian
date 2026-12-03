package adopt

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/sidecar"
)

func id(b byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{b}, Valid: true} }

// twoFiles is a sidecar from another instance: its edition id names nothing here.
func twoFiles() sidecar.Book {
	return sidecar.Book{
		Writer: sidecar.Writer, Schema: sidecar.Schema, EditionID: "elsewhere", Title: "Roughing It",
		Files: []sidecar.File{{Ordinal: 0, Name: "a.m4b", ContentHash: "h1"}, {Ordinal: 1, Name: "b.m4b", ContentHash: "h2"}},
	}
}

// held is the scan's book holding a file.
func held(hash string, grouping, edition byte, members int32) dbq.ListAdoptionHoldersRow {
	return dbq.ListAdoptionHoldersRow{
		ContentHash: hash, MediaFileID: id(hash[1]), GroupingID: id(grouping), EditionID: id(edition),
		DecidedBy: "auto", MemberCount: members,
	}
}

func TestABookTheScanBuiltAndNobodyTouchedIsAdopted(t *testing.T) {
	v := judge(twoFiles(), []dbq.ListAdoptionHoldersRow{held("h1", 9, 7, 2), held("h2", 9, 7, 2)}, false)
	if v.outcome != Adopted {
		t.Fatalf("outcome = %s (%s), want adopted", v.outcome, v.why)
	}
	if v.edition != id(7) || v.grouping != id(9) || len(v.files) != 2 {
		t.Errorf("verdict = %+v, want edition 7, grouping 9 and both files", v)
	}
}

// Every book on an instance that wrote its own sidecars, and every book after
// its adoption: a second press must change nothing.
func TestASidecarNamingTheBookItsFilesAreInIsMatched(t *testing.T) {
	b := twoFiles()
	b.EditionID = db.UUIDString(id(7))
	if v := judge(b, []dbq.ListAdoptionHoldersRow{held("h1", 9, 7, 2), held("h2", 9, 7, 2)}, true); v.outcome != Matched {
		t.Fatalf("outcome = %s (%s), want matched", v.outcome, v.why)
	}
}

// A SERVER'S OWN SIDECAR IS NEVER A MIGRATION'S. Found on a running instance's
// first preview: Middlemarch' .mobi had moved to another edition since its
// sidecar was written, and the sidecar — naming an edition that still exists
// here — would have been written over the book the file belongs to now.
func TestAStaleSidecarThisServerWroteIsNotAdopted(t *testing.T) {
	v := judge(twoFiles(), []dbq.ListAdoptionHoldersRow{held("h1", 9, 7, 2), held("h2", 9, 7, 2)}, true)
	if v.outcome != Refused || !strings.Contains(v.why, "out of date") {
		t.Errorf("own stale sidecar: %s (%q), want refused as out of date", v.outcome, v.why)
	}
}

// THE DATABASE WINS. A person's correction here is newer than anything the
// file beside the book can say.
func TestABookAPersonCorrectedIsLeftAlone(t *testing.T) {
	hand := held("h1", 9, 7, 2)
	hand.HandEdited = true
	both := held("h2", 9, 7, 2)
	both.HandEdited = true
	if v := judge(twoFiles(), []dbq.ListAdoptionHoldersRow{hand, both}, false); v.outcome != Refused ||
		!strings.Contains(v.why, "person") {
		t.Errorf("hand-edited: %s (%s), want refused naming the person", v.outcome, v.why)
	}

	decided := held("h1", 9, 7, 2)
	decided.DecidedBy = "human"
	other := held("h2", 9, 7, 2)
	other.DecidedBy = "human"
	if v := judge(twoFiles(), []dbq.ListAdoptionHoldersRow{decided, other}, false); v.outcome != Refused {
		t.Errorf("grouping decided by a person: %s, want refused", v.outcome)
	}
}

func TestABookTheCatalogueCannotMatchWithConfidenceIsRefused(t *testing.T) {
	cases := map[string]struct {
		rows []dbq.ListAdoptionHoldersRow
		want string
	}{
		"a file never scanned": {
			[]dbq.ListAdoptionHoldersRow{held("h1", 9, 7, 1)}, "not in the catalogue",
		},
		"files in no book yet": {
			[]dbq.ListAdoptionHoldersRow{
				{ContentHash: "h1", MediaFileID: id('1')}, {ContentHash: "h2", MediaFileID: id('2')},
			}, "not decided",
		},
		"split across two books": {
			[]dbq.ListAdoptionHoldersRow{held("h1", 9, 7, 1), held("h2", 8, 6, 1)}, "more than one book",
		},
		"a book holding more besides": {
			[]dbq.ListAdoptionHoldersRow{held("h1", 9, 7, 3), held("h2", 9, 7, 3)}, "other files",
		},
	}
	for name, c := range cases {
		v := judge(twoFiles(), c.rows, false)
		if v.outcome != Refused || !strings.Contains(v.why, c.want) {
			t.Errorf("%s: %s (%q), want refused saying %q", name, v.outcome, v.why, c.want)
		}
	}
	if v := judge(sidecar.Book{EditionID: "x"}, nil, false); v.outcome != Refused {
		t.Errorf("no files: %s, want refused", v.outcome)
	}
}

// A byte-identical copy filed elsewhere makes one file a member of two books;
// the one holding ALL of the sidecar's files is the book it describes.
func TestTheBookHoldingEveryFileIsTheOneDescribed(t *testing.T) {
	copyElsewhere := held("h1", 5, 4, 1)
	v := judge(twoFiles(), []dbq.ListAdoptionHoldersRow{copyElsewhere, held("h1", 9, 7, 2), held("h2", 9, 7, 2)}, false)
	if v.outcome != Adopted || v.edition != id(7) {
		t.Errorf("verdict = %s on %v, want adopted onto edition 7", v.outcome, v.edition)
	}
}

func TestValuesReadBackFromTheFile(t *testing.T) {
	if d := date("2011-01-04"); !d.Valid || d.Time.Year() != 2011 {
		t.Errorf("date = %+v", d)
	}
	if d := date(""); d.Valid {
		t.Errorf("an absent date is no date, got %+v", d)
	}
	if ts := timestamp("2026-09-24T11:40:26Z"); !ts.Valid {
		t.Errorf("set_at did not parse")
	}
	if text("  ") != nil {
		t.Errorf("blank text should be NULL")
	}
	if role("") != "content" || role("bonus") != "bonus" {
		t.Errorf("role defaults wrong")
	}
}
