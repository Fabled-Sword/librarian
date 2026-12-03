package providers

import (
	"context"
	"reflect"
	"strconv"
	"testing"
)

// An author's names, read by id, in the shape Hardcover answers.
func TestAuthorNamesAreReadByID(t *testing.T) {
	var sent any
	c, calls := hardcoverServer(t, func(r gqlRequest) string {
		sent = r.Variables["ids"]
		return jsonOf(map[string]any{"data": map[string]any{"authors": []any{
			map[string]any{"id": 260331, "name": "Mark Twain", "books_count": 69,
				"alternate_names": []string{"Samuel Langhorne Clemens", "Eden Hughes"}},
			map[string]any{"id": 424005, "name": "Samuel Langhorne Clemens", "books_count": 28,
				"alternate_names": []string{}},
		}}})
	})

	got, err := c.AuthorNames(context.Background(), []string{"424005", "260331", "260331", "not-a-number"})
	if err != nil {
		t.Fatalf("AuthorNames: %v", err)
	}
	if *calls != 1 {
		t.Errorf("%d requests, want one for two authors", *calls)
	}
	// Integers, sorted and without the repeat or the junk, so one set of
	// authors is one cache entry.
	if !reflect.DeepEqual(sent, []any{float64(260331), float64(424005)}) {
		t.Errorf("ids sent = %#v", sent)
	}
	want := []AuthorNames{
		{ID: "260331", Name: "Mark Twain", Books: 69, Alternates: []string{"Samuel Langhorne Clemens", "Eden Hughes"}},
		{ID: "424005", Name: "Samuel Langhorne Clemens", Books: 28, Alternates: []string{}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("names = %+v", got)
	}
}

// ONE NEW AUTHOR COSTS ONE AUTHOR. Cached by batch, a run after one
// more author was matched re-asked every batch the newcomer shifted, and a
// day of catalogue growth spent Hardcover's daily quota. Cached by author,
// the next run asks about the newcomer alone, and an author Hardcover did not
// answer for is remembered as a miss rather than asked every run.
func TestAuthorNamesAsksOnlyAboutAuthorsItHasNotAsked(t *testing.T) {
	var sent [][]any
	c, calls := hardcoverServer(t, func(r gqlRequest) string {
		ids, _ := r.Variables["ids"].([]any)
		sent = append(sent, ids)
		var authors []any
		for _, id := range ids {
			if n := int(id.(float64)); n != 999 { // 999: Hardcover has no such author
				authors = append(authors, map[string]any{"id": n, "name": "Author " + strconv.Itoa(n), "books_count": 1})
			}
		}
		return jsonOf(map[string]any{"data": map[string]any{"authors": authors}})
	})
	var first []string
	for n := 1000; n < 1250; n++ {
		first = append(first, strconv.Itoa(n))
	}
	first = append(first, "999")
	got, err := c.AuthorNames(context.Background(), first)
	if err != nil || len(got) != 250 || *calls != 3 {
		t.Fatalf("first run: %d names, %d calls, err %v; want 250 names in 3 calls", len(got), *calls, err)
	}

	// One author more, sorting before every other: every batch would shift.
	second := append([]string{"5"}, first...)
	*calls, sent = 0, nil
	got, err = c.AuthorNames(context.Background(), second)
	if err != nil {
		t.Fatal(err)
	}
	if *calls != 1 || !reflect.DeepEqual(sent, [][]any{{float64(5)}}) {
		t.Errorf("second run asked %v in %d calls; want only the new author", sent, *calls)
	}
	if len(got) != 251 {
		t.Errorf("second run read %d names, want 251 from the cache and the one answer", len(got))
	}
}
