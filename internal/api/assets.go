package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// assetURL is the one place a cover's address is built.
//
// The payloads send a URL rather than a bare id so no client ever assembles a
// path. The day these gain a size suffix or move behind a different prefix,
// this function changes and nothing else does.
// Empty for an asset that is not set, so `omitempty` leaves the field out and
// a client distinguishes "no cover" from "a cover at this address" by presence
// rather than by comparing against a sentinel string.
func assetURL(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return "/api/assets/" + db.UUIDString(id)
}

// handleGetAsset serves the bytes of one image.
//
// The authorisation is the query's, not this handler's: GetAssetForUser
// returns no row unless the caller can see something that points at the asset.
// A miss and a refusal are answered identically, so a bare uuid cannot be used
// to learn which covers exist.
func (s *service) handleGetAsset(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "assetID", "No such image.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())

	asset, err := s.q.GetAssetForUser(r.Context(), dbq.GetAssetForUserParams{
		AssetID: id, UserID: user.ID,
	})
	if s.queryFailed(w, r, err, "No such image.", "api: get asset") {
		return
	}
	if s.assets == nil {
		httpx.WriteInternal(w, r, s.logger, "api: asset store not configured",
			errors.New("no asset store"))
		return
	}

	f, err := s.assets.Open(asset)
	if err != nil {
		// The row exists and the file does not. Recoverable — a rescan will
		// re-store it — so this is a 404 to the caller and a loud line in the
		// log for whoever has to notice that DataDir lost something.
		s.logger.Error("api: asset row has no file on disk",
			"asset", db.UUIDString(asset.ID), "hash", asset.ContentHash, "err", err)
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "That image is missing.")
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", asset.MediaType)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.ByteSize, 10))
	// The URL contains the content hash's row id and the bytes under it can
	// never change — a different image is a different asset. So `immutable` is
	// a statement of fact here rather than the optimistic guess it usually is,
	// and a shelf of 400 covers is fetched once per browser rather than
	// revalidated on every visit.
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.Header().Set("ETag", `"`+asset.ContentHash+`"`)

	// ServeContent rather than io.Copy: it answers conditional requests and
	// range requests, and an *os.File lets it do that by seeking rather than
	// by reading the whole image.
	//
	// A ZERO modtime on purpose, so no Last-Modified is sent. The ETag above is
	// the content hash, which is a strictly better validator, and a
	// Last-Modified taken from the file's mtime would be a different value on
	// every machine that re-stored the same bytes.
	http.ServeContent(w, r, "", time.Time{}, f)
}

// coverOption is one image the scan found beside a book.
type coverOption struct {
	URL string `json:"url"`
	// ID travels alongside the URL because this is the one payload a client
	// has to send something BACK from: choosing a cover names the asset, and
	// making the browser scrape the id back out of the URL would be exactly
	// the coupling assetURL exists to prevent.
	ID string `json:"id"`
	// Source is the filename it came from — "cover.jpg", "back.jpg",
	// "embedded:01 - Chapter One.mp3". Shown, not decoded: it is how the
	// operator tells two similar jackets apart.
	Source  string `json:"source"`
	Current bool   `json:"current"`
	Width   int32  `json:"width,omitempty"`
	Height  int32  `json:"height,omitempty"`
}

// handleListCovers offers every picture that could be this book's cover.
//
// Returns an empty list rather than a 404 for a book with nothing on file:
// "we looked and found one image" and "this book predates the scan that
// collects them" are both ordinary, and neither is an error the reader can do
// anything about. The UI renders nothing when there is nothing to choose.
func (s *service) handleListCovers(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}

	rows, err := s.q.ListCoverCandidates(r.Context(), dbq.ListCoverCandidatesParams{
		UserID: user.ID, EditionID: id,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list cover candidates", err)
		return
	}

	out := make([]coverOption, 0, len(rows))
	for _, row := range rows {
		opt := coverOption{
			URL:     assetURL(row.Asset.ID),
			ID:      db.UUIDString(row.Asset.ID),
			Source:  row.SourceRef,
			Current: row.IsCurrent,
		}
		if row.Asset.Width != nil {
			opt.Width = *row.Asset.Width
		}
		if row.Asset.Height != nil {
			opt.Height = *row.Asset.Height
		}
		out = append(out, opt)
	}
	if opt, ok := s.catalogueCoverOption(r.Context(), user.ID, id, out); ok {
		out = append(out, opt)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": out})
}

// catalogueCoverSource is how the catalogue's cover is filed among a book's
// candidates, and what the picker says under it — the one name the enrich pass
// that puts it on matched ebooks files it under too.
const catalogueCoverSource = enrich.CatalogueCoverSource

// catalogueCoverOption is the catalogue's cover for the book, offered beside
// the pictures found with its files. Without it a book whose only picture is a
// foreign jacket has no picker at all, because one picture is not a choice —
// and no way to put it right.
// The catalogue's cover is the obvious second choice, and the one most often
// right.
//
// Filed as a candidate the first time it is offered, so choosing it is the
// same guarded write as choosing a file's picture (SetEditionCover only takes
// an asset filed for this book). A scan never picks a candidate by itself —
// it chooses among the files it reads — so filing this changes nothing until
// someone presses it.
func (s *service) catalogueCoverOption(ctx context.Context, userID, editionID pgtype.UUID, have []coverOption) (coverOption, bool) {
	book, err := s.q.GetEditionCoverForUser(ctx, dbq.GetEditionCoverForUserParams{
		UserID: userID, EditionID: editionID,
	})
	if err != nil || !book.WorkID.Valid {
		return coverOption{}, false
	}
	asset, ok := s.catalogueCoverAsset(ctx, book.WorkID)
	if !ok {
		return coverOption{}, false
	}
	id := db.UUIDString(asset)
	for _, o := range have {
		if o.ID == id {
			// Already here: one of the files is the catalogue's picture, or it
			// was filed on an earlier visit.
			return coverOption{}, false
		}
	}
	if _, err := s.q.UpsertFieldCandidate(ctx, dbq.UpsertFieldCandidateParams{
		EntityKind: "edition",
		EntityID:   editionID,
		FieldName:  "cover",
		SourceKind: "provider",
		SourceRef:  catalogueCoverSource,
		Value:      &id,
	}); err != nil {
		s.logger.Warn("api: could not offer the catalogue's cover",
			"edition", db.UUIDString(editionID), "err", err)
		return coverOption{}, false
	}
	return coverOption{
		URL:     assetURL(asset),
		ID:      id,
		Source:  catalogueCoverSource,
		Current: asset == book.CoverAssetID,
	}, true
}

// handleSetCover is the operator choosing one of them.
//
// PUT and not POST: naming which of the offered images is the cover is
// idempotent, and pressing the same thumbnail twice must not mean anything
// different from pressing it once.
func (s *service) handleSetCover(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var body struct {
		AssetID string `json:"asset_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	assetID, ok := db.ParseUUID(body.AssetID)
	if !ok {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"That is not one of this book's covers.")
		return
	}

	rows, err := s.q.SetEditionCover(r.Context(), dbq.SetEditionCoverParams{
		EditionID: editionID, AssetID: assetID, UserID: user.ID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: set cover", err)
		return
	}
	if rows == 0 {
		// Three refusals wear one answer, deliberately: no such book, not
		// yours to manage, and not an image offered for this book. Telling
		// them apart would let a caller map the library and the asset store by
		// reading the error messages.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound,
			"That is not one of this book's covers.")
		return
	}

	// LOCKED, and that is the whole point of the button. A cover the operator
	// chose must survive the next scan — which will otherwise re-derive the
	// same wrong answer from the same filename it derived it from the first
	// time.
	//
	// There is no separate unlock, and none is needed: the scan's own pick is
	// still in the list, so choosing it back IS the unlock. A control that
	// existed only to restore a value already on screen would be a third
	// thing to explain.
	if _, err := s.q.UpsertFieldProvenance(r.Context(), dbq.UpsertFieldProvenanceParams{
		EntityKind:  "edition",
		EntityID:    editionID,
		FieldName:   "cover",
		SourceKind:  "human",
		SourceRef:   nil,
		Locked:      true,
		SetByUserID: user.ID,
	}); err != nil {
		// The cover IS changed — the statement above committed. Reporting a
		// failure now would have the operator press it again to no effect, so
		// this is logged and the write is reported as what it was.
		s.logger.Error("api: cover set but not locked",
			"edition", db.UUIDString(editionID), "err", err)
	}

	w.WriteHeader(http.StatusNoContent)
}
