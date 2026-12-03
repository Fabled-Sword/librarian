package pathx

import "testing"

// A folder contains what is below it by whole segments: `/media/books` does
// not contain `/media/books2`, however much the first sixteen characters
// suggest it does; a folder whose name starts with `..` is inside; and a
// trailing slash or a library at `/` changes nothing.
func TestUnderComparesWholeSegments(t *testing.T) {
	for _, tc := range []struct {
		path, dir     string
		under, within bool
	}{
		{"/media/books/Author/Book", "/media/books", true, true},
		{"/media/books/Author/Book", "/media/books/", true, true},
		{"/media/books2/Author/Book", "/media/books", false, false},
		{"/media/books", "/media/books", false, true},
		{"/media/books/", "/media/books", false, true},
		{"/media", "/media/books", false, false},
		{"/media/books/../other", "/media/books", false, false},
		{"/media/books/..Extras/Book", "/media/books", true, true}, // a name, not a step up
		{"/books/Author", "/", true, true},
		{"/media/books/x", "", false, false},
	} {
		if got := Under(tc.path, tc.dir); got != tc.under {
			t.Errorf("Under(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.under)
		}
		if got := Within(tc.path, tc.dir); got != tc.within {
			t.Errorf("Within(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.within)
		}
	}
}
