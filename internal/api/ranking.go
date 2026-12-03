package api

import (
	"net/http"

	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// rankedField is one field's trust ranking as Settings shows it: the sources
// that may set it, most trusted first. Read-only for now — the ranking is
// fixed in the schema, narrowed to the sources that write each field, and is
// not yet editable.
type rankedField struct {
	Field   string         `json:"field"`
	Sources []rankedSource `json:"sources"`
}

type rankedSource struct {
	// Kind is 'provider' or 'filetag'; Code is the provider's code, empty for
	// the files.
	Kind  string `json:"kind"`
	Code  string `json:"code,omitempty"`
	Label string `json:"label"`
	// Enabled is false for a provider switched off or waiting on a key: it is
	// still in the ranking, it just gives no new answers.
	Enabled bool `json:"enabled"`
}

// rankingOrder is the order fields read in on the page: what a book is called
// and who made it before the details of any one copy. A field the table names
// that is not here still shows, after these.
var rankingOrder = []string{
	"title", "subtitle", "authors", "narrators", "series", "description",
	"original_publication_date", "cover", "language", "chapters",
}

func (s *service) handleListRanking(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListAllFieldPriorities(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list trust ranking", err)
		return
	}
	provs, err := s.q.ListProviders(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list providers for ranking", err)
		return
	}
	usable := map[string]bool{}
	for _, p := range provs {
		usable[p.Code] = p.Enabled && (!p.RequiresApiKey || p.HasApiKey)
	}

	byField := map[string]*rankedField{}
	var seen []string
	for _, row := range rows {
		f := byField[row.FieldName]
		if f == nil {
			f = &rankedField{Field: row.FieldName}
			byField[row.FieldName] = f
			seen = append(seen, row.FieldName)
		}
		src := rankedSource{Kind: row.SourceKind, Enabled: row.Enabled}
		switch {
		case row.SourceKind == "provider":
			src.Code = row.SourceRef
			src.Label = row.SourceRef
			if row.ProviderLabel != nil {
				src.Label = *row.ProviderLabel
			}
			src.Enabled = row.Enabled && usable[row.SourceRef]
		case row.SourceKind == "filetag":
			src.Label = "The files"
		default:
			src.Label = row.SourceKind
		}
		// Rows arrive ordered by rank within a field.
		f.Sources = append(f.Sources, src)
	}

	out := make([]rankedField, 0, len(byField))
	for _, name := range rankingOrder {
		if f, ok := byField[name]; ok {
			out = append(out, *f)
			delete(byField, name)
		}
	}
	for _, name := range seen {
		if f, ok := byField[name]; ok {
			out = append(out, *f)
		}
	}
	httpx.WritePage(w, out, "")
}
