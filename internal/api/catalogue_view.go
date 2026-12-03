package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Authors as the shelf knows them: the people credited on a book this reader
// can open, and their books on the shelf; and the covers a card about a book
// draws.

// authorPageSize is how many authors one request returns. Fixed rather than
// client-supplied, so a caller cannot ask for every author in one query.
const authorPageSize = 40

// shelfAuthor is one card of the Authors grid.
type shelfAuthor struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SortName string `json:"sort_name"`
	// Portrait is the path to serve the author's picture from, or "" when
	// there is none and the page should draw initials. A ready-made path, so
	// no client has to know how assets are addressed; served from this
	// instance, never hotlinked from the provider.
	Portrait string `json:"portrait,omitempty"`
}

// personCard is one person as a list or a page head shows them.
func personCard(id pgtype.UUID, name, sortName string, image pgtype.UUID) shelfAuthor {
	return shelfAuthor{ID: db.UUIDString(id), Name: name, SortName: sortName, Portrait: assetURL(image)}
}

// shelfAuthorDetail is one author for the head of their page.
type shelfAuthorDetail struct {
	shelfAuthor
	// Books is how many of their books this reader can open.
	Books int `json:"books"`
	// Aliases are the spellings this person has been merged out of: other
	// names a search still finds them by. Shown on the page, because a merge
	// that silently absorbed a name reads as an author gone missing.
	Aliases []string `json:"aliases,omitempty"`
	// Joined are the aliases the enrichment run joined by itself, because the
	// author's Hardcover record lists that exact name. Each can be taken
	// apart again, which a merge a person made is not offered.
	Joined []joinedName `json:"joined,omitempty"`
}

// joinedName is one pen name the enrichment run joined to this author.
type joinedName struct {
	ID string `json:"id"`
	// Name is the spelling that was its own author until the join.
	Name string `json:"name"`
	// ClaimedBy is what the provider record that listed it calls the author.
	ClaimedBy string    `json:"claimed_by"`
	At        time.Time `json:"at"`
}

// authorBook is one of an author's books on this reader's shelf.
type authorBook struct {
	// The WORK id: a book held as an audiobook and an ebook is one book here,
	// and EditionID is the copy its card opens.
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Released string `json:"released,omitempty"`
	Series   string `json:"series,omitempty"`
	// The position EXACTLY as the source gave it ('1', '1-2', '下'), because
	// the display is not forced through a number.
	SeriesPosition string `json:"series_position,omitempty"`
	SeriesID       string `json:"series_id,omitempty"`
	// State is "have" for every book listed here. It is the word the shared
	// book card reads, which also draws a series' next book that is not on
	// the shelf.
	State string `json:"state"`
	// The formats this reader can open. Never null.
	Formats []string `json:"formats"`
	// EditionID is the copy on the shelf the card opens: the first this
	// reader can see, the audiobook first.
	EditionID string `json:"edition_id"`
	HasAudio  bool   `json:"has_audio"`
	HasEbook  bool   `json:"has_ebook"`
	// Whether a cover can be drawn. The card asks this instance for the
	// picture by the work's id, so all it needs is whether there is one.
	HasCover bool `json:"has_cover"`
}

// dateOnly is a date as the page prints it, "" when unknown.
func dateOnly(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format(time.DateOnly)
}

// handleShelfAuthors lists the authors of the books this reader can open,
// alphabetically. `q` narrows by name, aliases included.
func (s *service) handleShelfAuthors(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	// Trimmed, because a stray space is a filter matching nothing and reads
	// as an empty shelf.
	nameQuery := strings.TrimSpace(r.URL.Query().Get("q"))
	page := pageParam(r, "page")

	rows, err := s.q.ListShelfAuthors(r.Context(), dbq.ListShelfAuthorsParams{
		UserID:     user.ID,
		NameQuery:  nameQuery,
		PageOffset: int32(page * authorPageSize),
		PageLimit:  authorPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list authors", err)
		return
	}
	out := make([]shelfAuthor, 0, len(rows))
	for _, row := range rows {
		out = append(out, personCard(row.PersonID, row.Name, row.SortName, row.ImageAssetID))
	}
	writeRowCountedPage(w, out, page, authorPageSize, func() int64 { return rows[0].Total })
}

// handleShelfAuthor is one author, with how many of their books this reader
// can open.
func (s *service) handleShelfAuthor(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	personID, ok := pathUUID(w, r, "personID", "No such author.")
	if !ok {
		return
	}
	row, err := s.q.GetShelfAuthor(r.Context(), dbq.GetShelfAuthorParams{UserID: user.ID, PersonID: personID})
	if s.queryFailed(w, r, err, "No such author.", "api: author") {
		return
	}
	// Best effort: a page that has the author and their books is worth
	// drawing without the list of retired spellings.
	var aliases []string
	if known, err := s.q.ListPersonAliases(r.Context(), personID); err != nil {
		s.logger.Warn("api: list person aliases", "err", err)
	} else {
		for _, a := range known {
			aliases = append(aliases, a.Name)
		}
	}
	var joined []joinedName
	if folds, err := s.q.ListPersonFolds(r.Context(), personID); err != nil {
		s.logger.Warn("api: list joined pen names", "err", err)
	} else {
		for _, f := range folds {
			joined = append(joined, joinedName{
				ID: db.UUIDString(f.ID), Name: f.RetiredName, ClaimedBy: f.ClaimedName, At: f.FoldedAt.Time,
			})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, shelfAuthorDetail{
		shelfAuthor: personCard(row.PersonID, row.Name, row.SortName, row.ImageAssetID),
		Books:       int(row.Books),
		Aliases:     aliases,
		Joined:      joined,
	})
}

// handleShelfAuthorBooks is one author's books on this reader's shelf, in
// series then release order. One page: bounded by one author's books.
func (s *service) handleShelfAuthorBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	personID, ok := pathUUID(w, r, "personID", "No such author.")
	if !ok {
		return
	}
	// An author with no books here and an id that is not a person both list
	// nothing, and they are different answers: the first is an empty list,
	// the second a 404. Asked first, so a page cannot read "no books" for an
	// id that does not exist.
	_, err := s.q.GetShelfAuthor(r.Context(), dbq.GetShelfAuthorParams{UserID: user.ID, PersonID: personID})
	if s.queryFailed(w, r, err, "No such author.", "api: author") {
		return
	}
	rows, err := s.q.ListShelfBooksByAuthor(r.Context(), dbq.ListShelfBooksByAuthorParams{
		UserID: user.ID, PersonID: personID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: author books", err)
		return
	}
	out := authorBooks(rows)
	httpx.WritePage(w, out, "")
}

// authorBooks is a list of a person's books as their page's cards draw them:
// an author's, or a narrator's (whose rows are the same shape).
func authorBooks(rows []dbq.ListShelfBooksByAuthorRow) []authorBook {
	out := make([]authorBook, 0, len(rows))
	for _, row := range rows {
		formats := row.Formats
		if formats == nil {
			formats = []string{}
		}
		out = append(out, authorBook{
			ID:             db.UUIDString(row.WorkID),
			Title:          row.Title,
			Subtitle:       pointer.Val(row.Subtitle),
			Released:       dateOnly(row.OriginalPublicationDate),
			Series:         row.SeriesName,
			SeriesPosition: row.SeriesPosition,
			SeriesID:       db.UUIDString(row.SeriesID),
			State:          "have",
			Formats:        formats,
			EditionID:      db.UUIDString(row.EditionID),
			HasAudio:       slices.Contains(formats, "audiobook"),
			HasEbook:       slices.Contains(formats, "ebook"),
			HasCover:       row.HasCover,
		})
	}
	return out
}

// ---------------------------------------------------------------- covers

// handleWorkCover serves a book's cover by its work, fetching the one its
// Hardcover record names the first time anybody asks.
//
// THE LAZY HALF of the cover work, and the reason the bibliography pass stores
// a url rather than bytes. An author's bibliography is hundreds of books and a
// reader opens a handful; downloading every cover during the pass would be
// tens of thousands of images for pages nobody has looked at. So the pass
// records where the picture is, and the first request for it pays.
//
// IT REDIRECTS rather than streaming. Once the bytes are in the asset store
// they are already served correctly by /api/assets/{id} — content type
// sniffed, ETag, range requests, the lot — and a second copy of that code
// would be a second place for it to be wrong. So the only thing this endpoint
// does is make sure the asset exists, then point at it.
//
// NEVER A URL FROM THE REQUEST. The url is read out of catalogue_facts, which
// is only ever written from a provider record. A handler that fetched whatever
// url it was handed would be an open proxy sitting inside the operator's
// network.
func (s *service) handleWorkCover(w http.ResponseWriter, r *http.Request) {
	workID, ok := pathUUID(w, r, "workID", "No such book.")
	if !ok {
		return
	}
	// THE SHELF'S OWN COVER FIRST: a picture from the
	// files actually owned, in a library this reader can see, beats the
	// provider's and needs no fetch. ?medium= prefers the matching edition —
	// an audiobook shows the square art when there is one.
	var user pgtype.UUID
	if u, ok := auth.UserFrom(r.Context()); ok {
		user = u.ID
	}
	s.serveWorkCover(w, r, user, workID, r.URL.Query().Get("medium"))
}

// serveWorkCover is a book's cover, for a card about the work: the picture from
// a copy of just this book, else its provider's, else the one from a collection
// holding it. A collection's jacket is no one novel's, so two novels held
// only in one omnibus each show their own cover when the catalogue has one,
// and the omnibus's only when nothing else is known. A zero user is a reader
// with no shelf to look at.
func (s *service) serveWorkCover(w http.ResponseWriter, r *http.Request, user, workID pgtype.UUID, medium string) {
	var collection pgtype.UUID
	if user.Valid {
		row, err := s.q.GetShelfCoverForWork(r.Context(), dbq.GetShelfCoverForWorkParams{
			UserID: user, WorkID: workID, Medium: medium,
		})
		if err == nil && row.CoverAssetID.Valid {
			if row.Alone != nil && *row.Alone {
				s.redirectToAsset(w, r, row.CoverAssetID)
				return
			}
			collection = row.CoverAssetID
		}
	}
	if asset, ok := s.catalogueCoverAsset(r.Context(), workID); ok {
		s.redirectToAsset(w, r, asset)
		return
	}
	if collection.Valid {
		s.redirectToAsset(w, r, collection)
		return
	}
	http.NotFound(w, r)
}

// handleBookCover is one shelf book's cover, for cards that are about an
// edition rather than a work — the review queue's. Its own picture if it has
// one, else its work's (a copy's, then the provider's), else 404 and the
// card draws its placeholder. 404 too for a book the reader cannot see.
func (s *service) handleBookCover(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFrom(r.Context())
	if !ok {
		http.NotFound(w, r)
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	row, err := s.q.GetEditionCoverForUser(r.Context(), dbq.GetEditionCoverForUserParams{
		UserID: user.ID, EditionID: editionID,
	})
	switch {
	case err != nil:
		http.NotFound(w, r)
	case row.CoverAssetID.Valid:
		s.redirectToAsset(w, r, row.CoverAssetID)
	case row.WorkID.Valid:
		s.serveWorkCover(w, r, user.ID, row.WorkID, "")
	default:
		http.NotFound(w, r)
	}
}

// catalogueCoverAsset is a book's provider cover, as a stored
// asset: the one already fetched, else fetched now and kept. False when there
// is none to be had — no url known, no fetcher, or a recent attempt failed.
// Served to cards by serveWorkCover, and offered on a shelf book's
// cover picker (handleListCovers).
func (s *service) catalogueCoverAsset(ctx context.Context, workID pgtype.UUID) (pgtype.UUID, bool) {
	row, err := s.q.GetCatalogueCover(ctx, workID)
	if err != nil || row.CoverUrl == "" {
		// No facts, or facts written with no cover url — and those are only
		// re-read through a followed author's bibliography, so most such
		// books stayed blank. Hardcover is asked by the book's id.
		return s.workHardcoverCoverAsset(ctx, workID)
	}
	if row.CoverAssetID.Valid {
		return row.CoverAssetID, true
	}
	if s.lookups == nil {
		return pgtype.UUID{}, false
	}
	// A recent failed attempt is not retried. Without this a dead url is
	// re-fetched on every page view of that author, as portraits would be
	// without theirs, and that is rude to somebody else's host.
	if row.CoverCheckedAt.Valid && time.Since(row.CoverCheckedAt.Time) < coverRetryAfter {
		return pgtype.UUID{}, false
	}

	asset, err := s.lookups.FetchCatalogueCover(ctx, workID, row.CoverUrl)
	if errors.Is(err, providers.ErrUnreachable) {
		// Remembered as a miss here, where the pass leaves it to its own
		// patience: a page view has none, and without this every reload of an
		// author's page asks a host that is down again.
		s.markCoverChecked(ctx, workID)
	}
	return asset, asset.Valid
}

// workHardcoverCoverAsset is a book's cover by its Hardcover id,
// when its facts name none.
func (s *service) workHardcoverCoverAsset(ctx context.Context, workID pgtype.UUID) (pgtype.UUID, bool) {
	raw, err := s.q.GetWorkHardcoverID(ctx, workID)
	id, convErr := strconv.Atoi(raw)
	if err != nil || convErr != nil || id <= 0 {
		return pgtype.UUID{}, false
	}
	return s.hardcoverCoverAsset(ctx, id)
}

// hardcoverCoverAsset is a Hardcover book's cover from the asset store,
// asking Hardcover for its url and fetching the bytes on the first request,
// as catalogueCoverAsset does for a url the catalogue already holds.
func (s *service) hardcoverCoverAsset(ctx context.Context, id int) (pgtype.UUID, bool) {
	key := strconv.Itoa(id)
	row, err := s.q.GetProviderCover(ctx, dbq.GetProviderCoverParams{ProviderCode: "hardcover", ExternalID: key})
	switch {
	case err == nil && row.AssetID.Valid:
		return row.AssetID, true
	case err == nil && time.Since(row.CheckedAt.Time) < coverRetryAfter:
		return pgtype.UUID{}, false
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		s.logger.Warn("api: read a provider cover", "book", key, "err", err)
		return pgtype.UUID{}, false
	}
	if s.lookups == nil {
		return pgtype.UUID{}, false
	}
	asset, err := s.lookups.FetchHardcoverCover(ctx, key)
	if errors.Is(err, providers.ErrUnreachable) {
		// A miss, for the reason catalogueCoverAsset gives.
		if err := s.q.RecordProviderCover(ctx, dbq.RecordProviderCoverParams{
			ProviderCode: "hardcover", ExternalID: key,
		}); err != nil {
			s.logger.Warn("api: record a provider cover", "book", key, "err", err)
		}
	}
	return asset, asset.Valid
}

// coverRetryAfter is how long a failed cover fetch is left alone. Long enough
// that a page of forty missing covers is not forty requests every reload;
// short enough that a provider outage does not cost a day of blank tiles.
const coverRetryAfter = time.Hour

// redirectToAsset points the browser at the one endpoint that serves bytes.
//
// 302 rather than 301: this url is STABLE and the asset behind it is not — a
// provider replacing the art gives the same work a different asset id, and a
// permanent redirect cached in every reader's browser would pin the old one
// forever.
func (s *service) redirectToAsset(w http.ResponseWriter, r *http.Request, id pgtype.UUID) {
	http.Redirect(w, r, assetURL(id), http.StatusFound)
}

func (s *service) markCoverChecked(ctx context.Context, workID pgtype.UUID) {
	if err := s.q.MarkCatalogueCoverChecked(ctx, workID); err != nil {
		s.logger.Warn("api: could not mark a cover attempt", "err", err)
	}
}

// handleDetachBook takes back the provider match on one book.
//
// WHY THIS EXISTS AS A CONTROL, when the bibliography pass now re-checks its
// own matches automatically: the automatic check can only apply rules it knows.
// It catches a translation, because that rule is written down. It cannot catch
// "this is the wrong book" — a reader looking at their shelf can, and without
// this their only recourse is to retype the title by hand, which leaves the wrong
// provider id underneath still feeding the series and the identifiers.
//
// It is also what makes the automatic pass safe to have: a pass that rewrites
// the shelf on its own needs a visible, reversible answer beside it, or nobody
// can tell a repair from a regression.
//
// NOT A DELETE on the book, and the distinction is worth the reader's
// confidence: nothing about the files, the grouping or the reading position is
// touched. The book keeps its title until something better arrives — the next
// lookup, which may now match it afresh, or the next scan, which may now write
// the folder's name over it.
func (s *service) handleDetachBook(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	editionID, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}

	rows, err := s.q.DetachEditionsWorkFromProvider(r.Context(), dbq.DetachEditionsWorkFromProviderParams{
		EditionID: editionID, ProviderCode: providers.CatalogueProvider, UserID: user.ID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: detach book", err)
		return
	}
	if rows == 0 {
		// Three refusals wear one answer, as the cover write does: no such
		// book, not yours to manage, and not matched to anything in the first
		// place. Telling them apart would let a caller map the library by
		// reading the error messages.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound,
			"No provider match to take back on that book.")
		return
	}
	// The stamps go with the link. Attempted only after the delete reported a
	// row, so the ACL above has already spoken — and if this half fails the
	// book is left with a provider's title that nothing claims, which is why
	// it is reported rather than swallowed.
	if err := s.q.DropProviderProvenanceOfEditionsWork(r.Context(), dbq.DropProviderProvenanceOfEditionsWorkParams{
		EditionID: editionID, ProviderCode: providers.CatalogueProvider,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: detach book provenance", err)
		return
	}
	// AND THIS BOOK'S AUTHORS BECOME DUE. Without it the automatic
	// re-match waits for the author's turn in ListAuthorsDue, which on a shelf
	// this size is days — so a person who took a wrong match back saw nothing
	// happen for long enough to conclude the button had not worked.
	//
	// Best-effort and after the decision: the detach is done either way, and a
	// failure here only means the automatic pass reaches this author on its own
	// schedule rather than sooner.
	if workID, err := s.q.GetPrimaryWorkForEdition(r.Context(), editionID); err == nil {
		if _, err := s.q.MarkAuthorsOfWorkBibliographyDue(r.Context(), workID); err != nil {
			s.logger.Warn("api: could not make a detached book's authors due",
				"edition", db.UUIDString(editionID), "err", err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRematchBook asks for this book to be looked up again.
//
// The other half of the detach. Detaching alone reverses a wrong match and
// leaves the person watching an unchanged screen: the automatic repair is detach → scan →
// lookup, each on its own schedule, and none of it visible from the book they
// were looking at. The honest answer to "what did my button do?" was "something,
// in a while".
//
// WHAT IT DOES: restates the title from the folder the files are actually in,
// then runs the same match and adoption the scheduled pass runs, for this one
// book. No provider call — every record the provider had is already stored — so
// it is synchronous, it cannot be rate-limited, and it works with the network
// down. See enrich.RematchBook.
//
// Gated on can_manage, like the detach and for the same reason: the title and
// series it writes are shared rows every reader of the library then sees.
func (s *service) handleRematchBook(w http.ResponseWriter, r *http.Request) {
	// The ACL is read here rather than folded into a statement, because the
	// work below is several statements and a transaction — there is no one row
	// whose WHERE clause could carry it. Both refusals wear one answer, as the
	// detach's three do: a caller must not be able to map the library by
	// reading which error comes back.
	_, editionID, ok := s.managedBookFromPath(w, r, "api: rematch book read")
	if !ok {
		return
	}

	// AFTER the ACL, deliberately. A caller with no rights on this book gets
	// the same answer whether or not the lookup is configured on this server,
	// so the error cannot be used to read the instance's configuration.
	if s.lookups == nil {
		lookupNotRunning(w, r)
		return
	}

	out, err := s.lookups.RematchBook(r.Context(), editionID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: rematch book", err)
		return
	}
	// 200 with the outcome, never an error for "nothing matched": a book no
	// provider record knows is a fact about the library, not a failed request,
	// and the dialog needs to be able to say which of the five things happened.
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleRereadBook takes a copy off the record it is catalogued as and reads
// it again from its own files: two The Outlaw of Torn audiobooks catalogued
// as L. M. Montgomery's Rilla of Ingleside, and the books the file-title check
// cards as filed under another book. Nothing on disk changes, and every
// reader's place stays, because the edition does. See enrich.Reread.
//
// The ACL and its single answer are the rematch's, for the rematch's reasons.
func (s *service) handleRereadBook(w http.ResponseWriter, r *http.Request) {
	user, editionID, ok := s.managedBookFromPath(w, r, "api: reread book read")
	if !ok {
		return
	}
	if s.lookups == nil {
		lookupNotRunning(w, r)
		return
	}

	out, err := s.lookups.Reread(r.Context(), editionID, user.ID)
	if errors.Is(err, enrich.ErrNothingToReadFrom) {
		// Nothing was changed: the book stays on its record, and the sentence
		// says what would let it be read — a named author in its files.
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"This book's own files don't say who wrote it, so there is nothing to read it again from. Nothing was changed.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: reread book", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
