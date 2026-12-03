package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The Settings view of the trust ranking reads the SHIPPED ranking, so a reseed
// that put the files above Hardcover, dropped a field, or ranked a source on a
// field it never writes fails here as well as in the enrich tests that
// exercise it.
func TestTheRankingNamesEachFieldsWritersInOrderPostgres(t *testing.T) {
	h := newHarness(t)
	_, token := h.admin(t)

	rec := h.send(t, http.MethodGet, "/providers/ranking", token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items []rankedField `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	fields := map[string][]rankedSource{}
	var order []string
	for _, f := range page.Items {
		fields[f.Field] = f.Sources
		order = append(order, f.Field)
	}
	if len(order) == 0 || order[0] != "title" {
		t.Fatalf("fields read in the order %v, want title first", order)
	}
	// Each field lists exactly the sources that write it, in order. A
	// source ranked on a field it never writes is a claim Settings makes to
	// the operator that nothing honours.
	want := map[string][]string{
		"title":                     {"hardcover", "files"},
		"subtitle":                  {"hardcover", "files"},
		"authors":                   {"hardcover", "files"},
		"narrators":                 {"audnexus", "files"},
		"series":                    {"hardcover", "openlibrary", "files"},
		"description":               {"hardcover", "files"},
		"original_publication_date": {"hardcover", "files"},
		// Hardcover writes the cover of a matched ebook.
		"cover":    {"hardcover", "files"},
		"language": {"files"},
		"chapters": {"audnexus", "files"},
	}
	if len(fields) != len(want) {
		t.Errorf("fields %v, want exactly %d", order, len(want))
	}
	for name, sources := range want {
		var got []string
		for _, src := range fields[name] {
			if src.Kind == "filetag" {
				got = append(got, "files")
			} else {
				got = append(got, src.Code)
			}
		}
		if strings.Join(got, " > ") != strings.Join(sources, " > ") {
			t.Errorf("%s ranks %v, want %v", name, got, sources)
		}
	}
}

// Only an administrator sees provider configuration, the ranking included.
func TestTheRankingIsForAdministratorsPostgres(t *testing.T) {
	h := newHarness(t)
	_, token := h.user(t, "reader", "full")
	if rec := h.send(t, http.MethodGet, "/providers/ranking", token, nil); rec.Code != http.StatusForbidden {
		t.Errorf("a reader reading the ranking: %d, want 403", rec.Code)
	}
}
