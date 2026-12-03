package enrich

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The rules that decide a pen name's join, on a shelf as Hardcover describes
// it.

func uuidN(n byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{n}, Valid: true} }

var (
	twain      = uuidN(1)
	butterIII  = uuidN(2)
	butterIV   = uuidN(3)
	otherBrand = uuidN(4)
)

// Hardcover's records, as the live probe returned them.
func twainRecords() map[string]providers.AuthorNames {
	return map[string]providers.AuthorNames{
		"260331": {ID: "260331", Name: "Mark Twain", Books: 69, Alternates: []string{
			"S. L. Clemens", "Samuel L. Clemens", "Samuel Langhorne Clemens", "Mark Twain", "Eden Hughes"}},
		"424005": {ID: "424005", Name: "Samuel Langhorne Clemens", Books: 28},
		"291955": {ID: "291955", Name: "Samuel L. Clemens IV", Books: 13},
	}
}

func claimant(id pgtype.UUID, name string, hc ...string) dbq.ListPenNameClaimantsRow {
	return dbq.ListPenNameClaimantsRow{ID: id, Name: name, SortName: grouping.NormalizePerson(name), HardcoverIds: hc}
}

func named(id pgtype.UUID, name string, works int, hc ...string) dbq.ListPeopleNamedRow {
	return dbq.ListPeopleNamedRow{ID: id, Name: name, SortName: grouping.NormalizePerson(name), HardcoverIds: hc, Works: int32(works)}
}

func TestAPenNameIsClaimedByTheAuthorWhoseRecordListsIt(t *testing.T) {
	claims := claimSpellings([]dbq.ListPenNameClaimantsRow{
		claimant(twain, "Mark Twain", "260331"),
		claimant(butterIV, "Samuel L. Clemens IV", "291955"),
	}, twainRecords())

	iii := claims[grouping.NormalizePerson("Samuel Langhorne Clemens")]
	if len(iii) != 1 || iii[0].person != twain {
		t.Fatalf("Clemens III claimed by %+v, want Twain alone", iii)
	}
	if got := claims[grouping.NormalizePerson("Samuel L. Clemens IV")]; len(got) != 0 {
		t.Errorf("Clemens IV claimed by %+v: his name is on no record's list", got)
	}
	if got := claims[grouping.NormalizePerson("Mark Twain")]; len(got) != 0 {
		t.Errorf("an author's own name was claimed: %+v", got)
	}
}

func TestASpellingTwoAuthorsListIsClaimedByBoth(t *testing.T) {
	records := twainRecords()
	records["999"] = providers.AuthorNames{ID: "999", Name: "Somebody Else", Books: 400,
		Alternates: []string{"Samuel Langhorne Clemens"}}
	claims := claimSpellings([]dbq.ListPenNameClaimantsRow{
		claimant(twain, "Mark Twain", "260331"),
		claimant(otherBrand, "Somebody Else", "999"),
	}, records)
	if got := claims[grouping.NormalizePerson("Samuel Langhorne Clemens")]; len(got) != 2 {
		t.Errorf("claims = %+v, want both, which the pass reads as joining neither", got)
	}
}

// One author holding two records claims a spelling once, not twice — or a
// row that already absorbed a duplicate would refuse its own pen names.
func TestOneAuthorClaimingThroughTwoRecordsIsOneClaim(t *testing.T) {
	records := twainRecords()
	records["424005"] = providers.AuthorNames{ID: "424005", Name: "Samuel Langhorne Clemens", Books: 28,
		Alternates: []string{"S. L. Clemens"}}
	claims := claimSpellings([]dbq.ListPenNameClaimantsRow{
		claimant(twain, "Mark Twain", "260331", "424005"),
	}, records)
	got := claims[grouping.NormalizePerson("S. L. Clemens")]
	if len(got) != 1 || got[0].record.ID != "260331" {
		t.Errorf("claims = %+v, want one, through the record with more books", got)
	}
}

func TestWhenAPenNameJoinsItsAuthor(t *testing.T) {
	records := twainRecords()
	// A record of the candidate's own that outweighs the claimant.
	records["500"] = providers.AuthorNames{ID: "500", Name: "Samuel Langhorne Clemens", Books: 200}
	claim := penClaim{person: twain, record: records["260331"]}
	locked := named(butterIII, "Samuel Langhorne Clemens", 28, "424005")
	locked.NameLocked = true

	for _, c := range []struct {
		name   string
		cand   dbq.ListPeopleNamedRow
		undone bool
		joins  bool
	}{
		{"Clemens III, a thinner record of the same man, joins", named(butterIII, "Samuel Langhorne Clemens", 28, "424005"), false, true},
		{"a row with no record of its own joins", named(butterIII, "Samuel L. Clemens", 6), false, true},
		{"a name a person fixed stays apart", locked, false, false},
		{"a join a person took apart is not made again", named(butterIII, "Samuel Langhorne Clemens", 28, "424005"), true, false},
		{"a record with more books than the claimant is not absorbed", named(butterIII, "Samuel Langhorne Clemens", 2, "500"), false, false},
		{"a shelf with more books than the claimant is not absorbed", named(butterIII, "Samuel Langhorne Clemens", 70), false, false},
		{"the claimant itself", named(twain, "Mark Twain", 60, "260331"), false, false},
	} {
		why := refusal(claim, c.cand, records, c.undone)
		if (why == "") != c.joins {
			t.Errorf("%s: refusal = %q, joins = %v", c.name, why, why == "")
		}
	}
}
