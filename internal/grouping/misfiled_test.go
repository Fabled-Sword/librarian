package grouping

import "testing"

const nesbitDir = "E. Nesbit/Five Children and It"

// WHO is misfiled is decided by the caller: deciding it here from the titles
// cannot tell a series folder from a wrong book. These tests pin that, given a
// set, the ROLES come out right.
//
// The set is keyed on roleKey, which is the content hash where there is one and
// the path otherwise.

// THE SAFETY HALF, pinned in its DANGEROUS ordering: two .epub files, one
// release stem, equal rank, so containerRoles falls through to position and
// hands `content` to the first, which holds the NEXT book in the series.
func TestTheWrongNovelCannotBeTheReadCopy(t *testing.T) {
	a := Assembly{Ordered: []File{
		{ID: "wrong", Path: nesbitDir + "/Five Children and It.epub", ContentHash: "phoenix"},
		{ID: "right", Path: nesbitDir + "/E. Nesbit - Five Children and It.epub",
			ContentHash: "natural"},
	}}
	a.Roles = containerRoles(a.Ordered)
	if a.Roles[0] != RoleContent {
		t.Fatalf("precondition changed: roles = %v — position no longer picks the first file", a.Roles)
	}

	named := DemoteMisfiled(&a, map[string]bool{"phoenix": true})
	if len(named) != 1 || named[0].ID != "wrong" {
		t.Fatalf("named = %+v, want exactly the file the caller flagged", named)
	}
	if a.Roles[0] != RoleMisfiled {
		t.Errorf("roles = %v; a file holding another novel must not be this book's read copy", a.Roles)
	}
	if a.Roles[1] != RoleContent {
		t.Errorf("roles = %v; the surviving file has to become the read copy, or the fix "+
			"trades a wrong answer for no answer", a.Roles)
	}
}

// Falsifies the test above. An empty set must change nothing — "demote
// everything" or "never pick a read copy" would satisfy it and destroy the feature.
func TestAnEmptySetLeavesEveryRoleAlone(t *testing.T) {
	dir := "L. M. Montgomery/The Blue Castle"
	a := Assembly{Ordered: []File{
		{ID: "a", Path: dir + "/The Blue Castle.epub", ContentHash: "h1"},
		{ID: "b", Path: dir + "/The Blue Castle.mobi", ContentHash: "h2"},
	}}
	a.Roles = containerRoles(a.Ordered)

	if named := DemoteMisfiled(&a, nil); named != nil {
		t.Fatalf("named = %+v from an empty set", named)
	}
	if a.Roles[0] != RoleContent || a.Roles[1] != RoleAlternateFormat {
		t.Errorf("roles = %v, want [content alternate_format] untouched", a.Roles)
	}
}

// A folder whose ONLY file is flagged is RETURNED and not demoted. Filing it as
// misfiled would leave a book with nothing to open, which is worse than the
// warning — so the claim is made and the role is left alone.
func TestALoneMisfiledFileIsReportedButNotDemoted(t *testing.T) {
	a := Assembly{Ordered: []File{
		{ID: "only", Path: nesbitDir + "/Five Children and It.epub", ContentHash: "phoenix"},
	}}

	named := DemoteMisfiled(&a, map[string]bool{"phoenix": true})
	if len(named) != 1 {
		t.Fatalf("named = %+v, want the one flagged file returned", named)
	}
	if a.Roles != nil {
		t.Errorf("roles = %v, want nil — demoting the only file leaves nothing to read", a.Roles)
	}
}

// Two names for one payload are ONE media_files row, so the flag is reported
// once and both names are filed the same way. Reporting twice would put two
// cards on one file; filing twice would tell one row two things.
func TestTwoNamesForOneMisfiledPayloadReportOnce(t *testing.T) {
	a := Assembly{Ordered: []File{
		{ID: "a", Path: nesbitDir + "/Phoenix.epub", ContentHash: "same"},
		{ID: "b", Path: nesbitDir + "/E. Nesbit - Phoenix.epub", ContentHash: "same"},
		{ID: "c", Path: nesbitDir + "/Five Children and It.epub", ContentHash: "natural"},
	}}
	a.Roles = containerRoles(a.Ordered)

	named := DemoteMisfiled(&a, map[string]bool{"same": true})
	if len(named) != 1 {
		t.Fatalf("named = %+v, want one entry for one payload", named)
	}
	if a.Roles[0] != RoleMisfiled || a.Roles[1] != RoleMisfiled {
		t.Errorf("roles = %v; both names of one payload must agree", a.Roles)
	}
	if a.Roles[2] != RoleContent {
		t.Errorf("roles = %v, want the book's own file as the read copy", a.Roles)
	}
}

// A file the caller never flagged is untouched even when others are, and a set
// naming something absent from the assembly changes nothing — the caller works
// from the same scan, but this must not depend on that.
func TestAFlagForAFileThatIsNotHereDoesNothing(t *testing.T) {
	dir := "Jack London/The Call of the Wild"
	a := Assembly{Ordered: []File{
		{ID: "a", Path: dir + "/The Call of the Wild.epub", ContentHash: "h1"},
		{ID: "b", Path: dir + "/The Call of the Wild.mobi", ContentHash: "h2"},
	}}
	a.Roles = containerRoles(a.Ordered)
	before := append([]string(nil), a.Roles...)

	if named := DemoteMisfiled(&a, map[string]bool{"not-in-this-book": true}); named != nil {
		t.Fatalf("named = %+v for a hash this assembly does not hold", named)
	}
	for i := range before {
		if a.Roles[i] != before[i] {
			t.Fatalf("roles = %v, want %v unchanged", a.Roles, before)
		}
	}
}

// An unhashed file stands under its own path, so a caller can flag it by path
// rather than by hash — which is what roleKey falls back to.
func TestAnUnhashedFileIsFlaggedByPath(t *testing.T) {
	dir := "L. M. Montgomery/The Blue Castle"
	a := Assembly{Ordered: []File{
		{ID: "a", Path: dir + "/The Blue Castle.epub"},
		{ID: "b", Path: dir + "/The Blue Castle.mobi"},
	}}
	a.Roles = containerRoles(a.Ordered)

	named := DemoteMisfiled(&a, map[string]bool{dir + "/The Blue Castle.epub": true})
	if len(named) != 1 || named[0].ID != "a" {
		t.Fatalf("named = %+v, want the file flagged by its path", named)
	}
}
