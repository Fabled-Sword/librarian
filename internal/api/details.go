package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// fieldSource is where one of a book's correctable values came from, so the
// edit dialog can say "from the files", "Hardcover" or "set by you", and show
// which ones no scan will touch.
type fieldSource struct {
	// Source is human | filetag | provider | derived. "derived" also stands for
	// a field nothing ever recorded: the engine's own reading.
	Source    string `json:"source"`
	SourceRef string `json:"source_ref,omitempty"`
	Locked    bool   `json:"locked"`
}

// correctableFields are the fields the edit dialog offers, and where each one's
// provenance lives. The same names ingest.Correct writes and the scan's lock
// checks read.
var correctableFields = []struct{ name, kind string }{
	{"title", "work"}, {"subtitle", "work"}, {"authors", "work"}, {"series", "work"},
	{"narrators", "edition"}, {"naming", "edition"},
}

// fillEditing adds what the edit dialog needs to a book's detail read: whether
// this caller may correct it, and where each correctable value came from.
//
// Best-effort, like the rest of the detail read's extras: a failure leaves the
// dialog unavailable and the book still readable.
func (s *service) fillEditing(ctx context.Context, out *book, row dbq.GetEditionForUserRow, userID pgtype.UUID) {
	can, err := s.q.UserCanManageLibrary(ctx, dbq.UserCanManageLibraryParams{
		UserID: userID, LibraryID: row.Edition.LibraryID,
	})
	if err != nil {
		s.logger.Warn("api: can edit book", "edition", db.UUIDString(row.Edition.ID), "err", err)
		return
	}
	out.CanEdit = can

	ids := map[string]pgtype.UUID{"work": row.Work.ID, "edition": row.Edition.ID}
	recorded := map[string]dbq.FieldProvenance{} // "kind/field"
	for kind, id := range ids {
		rows, err := s.q.ListEntityProvenance(ctx, dbq.ListEntityProvenanceParams{EntityKind: kind, EntityID: id})
		if err != nil {
			s.logger.Warn("api: book provenance", "edition", db.UUIDString(row.Edition.ID), "err", err)
			return
		}
		for _, p := range rows {
			recorded[kind+"/"+p.FieldName] = p
		}
	}

	out.Sources = map[string]fieldSource{}
	for _, f := range correctableFields {
		src := fieldSource{Source: "derived"}
		if p, ok := recorded[f.kind+"/"+f.name]; ok {
			src = fieldSource{Source: p.SourceKind, Locked: p.Locked}
			if p.SourceRef != nil {
				src.SourceRef = *p.SourceRef
			}
		}
		out.Sources[f.name] = src
	}

	// Read after CanEdit rather than beside it, because a reader who cannot
	// manage the library is still told the book is matched — they just get no
	// button. Hiding the fact would make a wrong title look like nobody's
	// doing.
	match, err := s.q.GetEditionsProviderMatch(ctx, dbq.GetEditionsProviderMatchParams{
		EditionID: row.Edition.ID, ProviderCode: providers.CatalogueProvider,
	})
	if err != nil {
		s.logger.Warn("api: book provider match", "edition", db.UUIDString(row.Edition.ID), "err", err)
		return
	}
	if match != "" {
		out.MatchedTo = providers.CatalogueProvider
	}
}

// correctionBody is a person's correction as the dialog sends it. Absent fields
// are not being changed.
type correctionBody struct {
	Title     *string   `json:"title"`
	Subtitle  *string   `json:"subtitle"`
	Authors   *[]string `json:"authors"`
	Narrators *[]string `json:"narrators"`
	Series    *[]struct {
		Name     string `json:"name"`
		Position string `json:"position"`
	} `json:"series"`
	// Part is which part of a book sold in parts this copy is; both 0 is a
	// whole book.
	Part *struct {
		Index int `json:"index"`
		Count int `json:"count"`
	} `json:"part"`
	Confirm []string `json:"confirm"`
	Unlock  []string `json:"unlock"`
}

// handleCorrectBook saves a person's correction to a book.
//
// Every field it sets is locked, so the next scan or provider lookup leaves it
// alone; that is the whole point of correcting it. One transaction, so a
// value and the record saying a person set it commit together or not at all.
func (s *service) handleCorrectBook(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var body correctionBody
	if !decode(w, r, &body) {
		return
	}
	ctx := r.Context()

	// Seeing the book is not enough to change it. Both refusals wear one 404,
	// as every other book mutation does: telling them apart would tell a reader
	// which books exist in libraries they cannot manage.
	row, ok := s.bookForManager(w, r, user.ID, editionID, "api: correct book: load")
	if !ok {
		return
	}

	c := ingest.Correction{
		Title: body.Title, Subtitle: body.Subtitle, Authors: body.Authors, Narrators: body.Narrators,
		Confirm: body.Confirm, Unlock: body.Unlock,
	}
	if body.Series != nil {
		places := make([]ingest.SeriesPlacement, 0, len(*body.Series))
		for _, sp := range *body.Series {
			places = append(places, ingest.SeriesPlacement{Name: sp.Name, Position: sp.Position})
		}
		c.Series = &places
	}
	if body.Part != nil {
		c.Part = &ingest.PartPlacement{Index: body.Part.Index, Count: body.Part.Count}
	}

	if err := db.InTx(ctx, s.pool, func(q *dbq.Queries) error {
		if err := ingest.Correct(ctx, q, row.Work.ID, row.Edition.ID, user.ID, c); err != nil {
			return err
		}
		if c.Part == nil {
			return nil
		}
		// Saying which part a copy is, or that it is the whole book, answers
		// the card asking whether a short copy is one part, wherever it is said.
		_, err := q.SettleAlertByEdit(ctx, dbq.SettleAlertByEditParams{
			ResolvedByUserID: user.ID, EntityKind: "edition", EntityID: row.Edition.ID,
			FieldName: enrich.ShortCopyField, Kind: enrich.ShortCopyKind,
		})
		return err
	}); err != nil {
		if errors.Is(err, ingest.ErrBadCorrection) {
			httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeValidation,
				strings.TrimPrefix(err.Error(), ingest.ErrBadCorrection.Error()+": "))
			return
		}
		httpx.WriteInternal(w, r, s.logger, "api: correct book", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
