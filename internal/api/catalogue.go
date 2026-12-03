package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// pageSize is how many books one request returns.
//
// Fixed rather than client-supplied: a limit that comes from the caller is a
// caller that can ask for the whole catalogue in one query, and this is the
// only endpoint that could be asked for thousands of rows.
const pageSize = 60

// book is an edition as the catalogue returns one.
//
// EDITIONS, not works, are what the catalogue lists: an audiobook and an EPUB
// of the same book are two editions of one work, and a reader looking for
// something to listen to wants the audiobook, not an abstraction above it.
type book struct {
	ID        string `json:"id"`
	LibraryID string `json:"library_id"`
	Title     string `json:"title"`
	// Format is "audiobook" or "ebook".
	Format string `json:"format"`
	// RuntimeSeconds is set for audiobooks, PageCount for ebooks. Both are
	// omitted when unknown, which is the ordinary state until a metadata
	// provider has been asked.
	RuntimeSeconds int32 `json:"runtime_seconds,omitempty"`
	PageCount      int32 `json:"page_count,omitempty"`
	Abridged       bool  `json:"abridged,omitempty"`
	// Authors is on every card; Narrators only on the detail read.
	//
	// A contributor query PER ROW would cost a shelf of 400 books that on every
	// scroll; fillAuthors answers the question for a whole page in one
	// statement. Narration stays on the detail read because it is not what a
	// reader scans a shelf by.
	Authors   []string `json:"authors,omitempty"`
	Narrators []string `json:"narrators,omitempty"`
	// AuthorLinks is Authors with each person's id, on the detail read only,
	// so the byline can open the author's page. Beside Authors rather
	// than replacing it: every card reads the plain names.
	AuthorLinks []personRef `json:"author_links,omitempty"`
	// NarratorLinks is Narrators with each person's id, on the detail read
	// only, so the book page links each name to that narrator's page.
	NarratorLinks []personRef `json:"narrator_links,omitempty"`
	// Status is the grouping's: confirmed | needs_review | quarantined. The
	// browse view shows it because a book the engine was unsure about should
	// not look identical to one it was certain of.
	Status     string  `json:"status,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	// Flags is what a PERSON has marked as wrong on this book — the one mark
	// that needs no correct answer to go with it. Detail read only: a shelf is
	// not the place to answer "what is wrong with this", and the queue that IS
	// lives on the review page.
	Flags []dataFlag `json:"flags,omitempty"`
	// CoverURL is absent when the book has no cover, which is how the card
	// knows to draw its placeholder rather than a broken image. A URL and not
	// an id, so no client ever builds a path — see assetURL.
	CoverURL string `json:"cover_url,omitempty"`
	// AddedAt is when the book first entered the library: what the
	// New arrivals shelf orders and dates by.
	AddedAt string `json:"added_at,omitempty"`
	// WorkID is the book this copy is of, detail read only: the release
	// search is asked by work, and the book page is where a copy on
	// the shelf is looked for again (the author page's cards open here).
	WorkID string `json:"work_id,omitempty"`
	// Hardcover is the book's Hardcover book and edition, or why there is
	// none. Detail read only.
	Hardcover *hardcoverLinkJSON `json:"hardcover,omitempty"`
	// DNF is the reader having given up on this book. Detail read
	// only.
	DNF bool `json:"did_not_finish,omitempty"`
	// HardcoverSync is this book's sending to the reader's Hardcover, when
	// they have linked one. Detail read only.
	HardcoverSync *hardcoverSyncJSON `json:"hardcover_sync,omitempty"`
	// MyRating is the reader's rating of the book. Detail read only.
	MyRating *ratingJSON `json:"my_rating,omitempty"`
	// ProgressPct is filled only on the shelves that are ABOUT progress. The
	// catalogue omits it: a books grid does not need a per-row position query,
	// and rendering "0%" on every unstarted book would be noise on the one
	// screen that is meant to read as a shelf.
	ProgressPct float64 `json:"progress_pct,omitempty"`
	// ProgressLabel is where in the book that is, in words, beside it.
	ProgressLabel string `json:"progress_label,omitempty"`
	// Finished says the reader has finished this book at least once. On every
	// card, because "which of these have I read" is the question a shelf of
	// 400 books is being asked.
	Finished bool `json:"finished,omitempty"`
	// FinishedAt and TimesFinished are the detail read's answer to a different
	// question — WHEN, and how often. finished_records is a history rather
	// than a flag, so a re-read is two rows and the page can say so.
	FinishedAt    string `json:"finished_at,omitempty"`
	TimesFinished int32  `json:"times_finished,omitempty"`
	// Everything below is the DETAIL read only, and every field was already in
	// the database before the page had anywhere to put it.
	Subtitle    string `json:"subtitle,omitempty"`
	Description string `json:"description,omitempty"`
	Publisher   string `json:"publisher,omitempty"`
	// Language as the source stated it — a BCP-47-ish tag, rendered by the
	// client, because "en" and "eng" and "en-GB" all appear here and turning
	// them into one name is a judgement the API should not make silently.
	Language string `json:"language,omitempty"`
	// PublishedYear and not a date. A year is all the sidecar ever states, so
	// the column holds January the first and this is what may honestly be
	// shown — see ingest.publicationYear.
	PublishedYear int `json:"published_year,omitempty"`
	// Identifiers keyed by scheme: isbn13, isbn10, asin. A map rather than a
	// list because a client renders them by name, and two values under one
	// scheme is not a thing this schema allows.
	Identifiers map[string]string `json:"identifiers,omitempty"`
	// Genres and Tags are what the book is ABOUT, as its sources said it and
	// unmapped, never fitted to a vocabulary. Kept apart rather than merged because
	// `tags` is Audible's own taxonomy and markedly cleaner than the genre
	// soup, and a reader can see the difference.
	Genres []string `json:"genres,omitempty"`
	Tags   []string `json:"tags,omitempty"`
	// Edition is what distinguishes one printing of a book from another —
	// "GraphicAudio", "Dramatized Adaptation". On EVERY card, not just the
	// detail read, and that is the point: three editions of The Monster Men are all
	// titled "The Monster Men", so a shelf without this shows three identical cards.
	Edition string `json:"edition,omitempty"`
	// Part is "1 of 3" — one release split across folders. Rendered rather
	// than left as two numbers, because a reader wants the sentence.
	Part string `json:"part,omitempty"`
	// Copies is the reader's OTHER copies of this book, detail read
	// only: the ebook beside the audiobook, a dramatized production beside
	// the plain recording, the collection a novella is also printed in. The
	// shelves and the search show one card per book, so this is where the
	// rest are reached. Audiobooks first, as ListWorkEditionsForUser orders.
	Copies []copyRef `json:"copies,omitempty"`
	// Series is filled on the DETAIL read only. A book can sit in more than
	// one — an omnibus is in its own series and in each of its components' —
	// so this is a list rather than a field.
	Series []seriesPlace `json:"series,omitempty"`
	// CanEdit and Sources are the detail read's, for the edit dialog: whether
	// this caller may correct the book, and where each correctable value came
	// from. See fillEditing.
	CanEdit bool                   `json:"can_edit,omitempty"`
	Sources map[string]fieldSource `json:"sources,omitempty"`
	// MatchedTo names the provider whose record this book's work is linked to,
	// empty when none — the detail read only, and the one thing that makes the
	// match takeable back. Deliberately not inferred from Sources: an
	// adoption that found every field already locked writes no stamp, and a
	// stamp a person locked outlives the detach, so the two disagree in both
	// directions. The link is one row in work_identifiers.
	MatchedTo string `json:"matched_to,omitempty"`
}

// copyRef is one other copy of a book, as the book page lists it: enough to
// tell it from its siblings and open it.
type copyRef struct {
	ID      string `json:"id"`
	Format  string `json:"format"`
	Edition string `json:"edition,omitempty"`
	Part    string `json:"part,omitempty"`
	// Collection is the omnibus's own title when this copy is a collection
	// the book is printed inside, not the book on its own.
	Collection string `json:"collection,omitempty"`
	// How one copy is told from another when both share a format:
	// "Delete this edition" lists them side by side, and the operator could
	// not tell which The Outlaw of Torn audiobook was going.
	RuntimeSeconds int32    `json:"runtime_seconds,omitempty"`
	Abridged       bool     `json:"abridged,omitempty"`
	Narrators      []string `json:"narrators,omitempty"`
}

// seriesPlace is one series a book belongs to, and where in it.
type seriesPlace struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Position is the source's own string, never a number: "1-2" and
	// "0.3; 3.4; 3.5" are real values in libraries and a reader expects to
	// see them rendered back rather than flattened.
	Position string `json:"position,omitempty"`
}

func bookFrom(e dbq.Edition, title string) book {
	b := book{
		ID:        db.UUIDString(e.ID),
		LibraryID: db.UUIDString(e.LibraryID),
		Title:     title,
		CoverURL:  assetURL(e.CoverAssetID),
		Format:    e.Format,
		Abridged:  e.Abridged,
		AddedAt:   stamp(e.CreatedAt),
	}
	if e.RuntimeSeconds != nil {
		b.RuntimeSeconds = *e.RuntimeSeconds
	}
	if e.PageCount != nil {
		b.PageCount = *e.PageCount
	}
	if e.EditionMarker != nil {
		b.Edition = *e.EditionMarker
	}
	// Both or neither — a CHECK on editions makes half a pair
	// unrepresentable, so this cannot render "1 of 0".
	if e.PartIndex != nil && e.PartCount != nil {
		b.Part = fmt.Sprintf("%d of %d", *e.PartIndex, *e.PartCount)
	}
	return b
}

// personRef names a person and says where their page is: the id is the one
// /authors/{id} opens.
type personRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// fillAuthors puts a byline on a whole page of cards in one round trip.
//
// The listing query deliberately does not join contributors — one query per
// row, paid on every scroll — and this does not undo that decision. The ids
// are already in hand by the time a page has been read, so the whole page is
// one statement.
//
// Best-effort by design. A shelf whose bylines failed to load is a worse
// shelf; a shelf that 500s because of them is no shelf. The rows themselves
// came from an ACL-scoped query, so a failure here cannot leak anything — it
// can only omit.
func (s *service) fillAuthors(ctx context.Context, userID pgtype.UUID, books []book) {
	if len(books) == 0 {
		return
	}
	ids := make([]pgtype.UUID, 0, len(books))
	for _, b := range books {
		if id, ok := db.ParseUUID(b.ID); ok {
			ids = append(ids, id)
		}
	}
	rows, err := s.q.ListAuthorsForEditions(ctx, dbq.ListAuthorsForEditionsParams{
		UserID:     userID,
		EditionIds: ids,
	})
	if err != nil {
		s.logger.Warn("api: authors for page", "books", len(books), "err", err)
		return
	}
	// The query orders by (edition, ordinal, name), so appending in row order
	// preserves the credited order — "Grahame, Trollope" and not whichever
	// name sorts first.
	by := make(map[string][]string, len(books))
	for _, row := range rows {
		k := db.UUIDString(row.EditionID)
		by[k] = append(by[k], row.Name)
	}
	for i := range books {
		books[i].Authors = by[books[i].ID]
	}
}

// fillCovers gives a book with no picture of its own the cover of another
// edition of the same book, for a whole page in one statement. An
// audiobook without art beside its ebook's jacket read as a missing book; one
// book in two formats wears one cover. The formats themselves stay apart —
// only the picture is shared.
//
// Best-effort, as fillAuthors: a failure leaves the placeholder, never a 500,
// and the query's own ACL means it cannot lend a picture from a library the
// reader cannot see.
func (s *service) fillCovers(ctx context.Context, userID pgtype.UUID, books []book) {
	ids := make([]pgtype.UUID, 0, len(books))
	for _, b := range books {
		if b.CoverURL != "" {
			continue
		}
		if id, ok := db.ParseUUID(b.ID); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := s.q.ListBorrowedCoversForEditions(ctx, dbq.ListBorrowedCoversForEditionsParams{
		UserID:     userID,
		EditionIds: ids,
	})
	if err != nil {
		s.logger.Warn("api: borrowed covers for page", "books", len(ids), "err", err)
		return
	}
	by := make(map[string]string, len(rows))
	for _, row := range rows {
		by[db.UUIDString(row.EditionID)] = assetURL(row.CoverAssetID)
	}
	for i := range books {
		if books[i].CoverURL == "" {
			books[i].CoverURL = by[books[i].ID]
		}
	}
}

// fillCards is what every page of book cards is finished with: bylines and
// covers, each one statement for the whole page.
func (s *service) fillCards(ctx context.Context, userID pgtype.UUID, books []book) {
	s.fillAuthors(ctx, userID, books)
	s.fillCovers(ctx, userID, books)
}

// readingStates are where a reader can stand with a book, as ?state= names
// them; "" is every book. edition_reading_state decides which one a copy is.
var readingStates = []string{"", "unread", "in_progress", "finished", "gave_up"}

// shelfSorts are the orders the Books tab offers, as ?sort= names them; ""
// is by title.
var shelfSorts = []string{"", "title", "author", "added", "released", "length"}

// oneOf reads a query parameter that must be one of `allowed`, answering 400
// with `refusal` when it is not. A link with a mistyped filter is told so,
// rather than shown the whole shelf as though it matched.
func oneOf(w http.ResponseWriter, r *http.Request, name string, allowed []string, refusal string) (string, bool) {
	v := r.URL.Query().Get(name)
	if !slices.Contains(allowed, v) {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, refusal)
		return "", false
	}
	return v, true
}

// handleListBooks is the shelf, one card per book in each library, for the
// Library's Books tab: ?library_id, ?state (where the reader stands with it)
// and ?sort narrow and order it.
//
// The ACL is structural rather than a check here — ListEditionsForUser JOINs
// library_access, so it cannot return a row the caller may not see. A user
// with no grants gets an empty page, never a 403, matching how
// ListVisibleLibraries already behaves.
func (s *service) handleListBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}

	// An absent library_id means every library the caller can see, which is
	// what the "all books" view wants. narg makes NULL the wildcard, so the
	// zero UUID is exactly right here rather than being a bug.
	libID, ok := libraryFilter(w, r)
	if !ok {
		return
	}

	page, ok := pageNumber(w, r)
	if !ok {
		return
	}
	state, ok := oneOf(w, r, "state", readingStates, "That is not a reading state.")
	if !ok {
		return
	}
	sort, ok := oneOf(w, r, "sort", shelfSorts, "That is not a way to sort the shelf.")
	if !ok {
		return
	}

	rows, err := s.q.ListEditionsForUser(r.Context(), dbq.ListEditionsForUserParams{
		UserID:       user.ID,
		LibraryID:    libID,
		ReadingState: state,
		Sort:         sort,
		PageOffset:   int32(page * pageSize),
		PageLimit:    pageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list books", err)
		return
	}

	out := make([]book, 0, len(rows))
	for _, row := range rows {
		b := bookFrom(row.Edition, row.DisplayTitle)
		b.Finished = row.Finished
		out = append(out, b)
	}

	s.fillCards(r.Context(), user.ID, out)

	// The next page's cursor is a page number rather than a keyset, because
	// the ORDER BY is a stable sort_title and the catalogue does not change
	// under a reader mid-scroll the way a feed would.
	next := nextPage(page, len(rows), pageSize)

	// The total LAST and best-effort, as the review queue's are: a shelf that
	// cannot count itself is still a shelf, so it answers without the number
	// rather than failing the page it already has.
	total, err := s.q.CountEditionsForUser(r.Context(), dbq.CountEditionsForUserParams{
		UserID:       user.ID,
		LibraryID:    libID,
		ReadingState: state,
	})
	if err != nil {
		s.logger.Warn("api: count books", "err", err)
		httpx.WriteNumberedPage(w, out, next)
		return
	}
	httpx.WriteNumberedPageTotal(w, out, next, total)
}

// newArrivalsLimit and newArrivalsWindow bound the New arrivals shelf.
//
// A window as well as a count, because "new" is a claim about time: without
// it a library nobody has added to in a year would still show twenty books
// under a heading calling them new. Thirty days, not a setting — a shelf is
// not a thing anyone tunes.
const (
	newArrivalsLimit  = 20
	newArrivalsWindow = 30 * 24 * time.Hour
)

// handleNewArrivals answers the books most recently added to a library,
// newest first, and only those added within the window.
//
// Its own endpoint rather than a parameter on the shelf, for the reason
// Continuing has one: a strip of twenty with a time limit is a different
// question from a paged shelf, and the ACL, language filter and ordering are
// still the shelf's own query (by_added).
func (s *service) handleNewArrivals(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	libID, ok := libraryFilter(w, r)
	if !ok {
		return
	}

	rows, err := s.q.ListEditionsForUser(r.Context(), dbq.ListEditionsForUserParams{
		UserID:    user.ID,
		LibraryID: libID,
		Sort:      "added",
		PageLimit: newArrivalsLimit,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list new arrivals", err)
		return
	}
	since := time.Now().Add(-newArrivalsWindow)
	out := make([]book, 0, len(rows))
	for _, row := range rows {
		// Newest first, so the first one past the window ends the strip.
		if !row.Edition.CreatedAt.Valid || row.Edition.CreatedAt.Time.Before(since) {
			break
		}
		b := bookFrom(row.Edition, row.DisplayTitle)
		b.Finished = row.Finished
		out = append(out, b)
	}
	s.fillCards(r.Context(), user.ID, out)
	httpx.WritePage(w, out, "")
}

// suggestionsLimit is how many books the Suggestions shelf draws per visit:
// three full rows of seven at the foot of the Library page at its widest.
// One
// draw, not a page: the draw is random, so a second page would be a second
// draw, not a continuation.
const suggestionsLimit = 21

// handleSuggestions answers a random draw of books to START:
// standalones and the first of a series, from worlds the reader has not
// begun. The rule of what counts is the query's (ListSuggestionsForUser);
// this handler only shapes the cards. A new draw on every request, so the
// shelf changes each visit.
func (s *service) handleSuggestions(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	libID, ok := libraryFilter(w, r)
	if !ok {
		return
	}

	rows, err := s.q.ListSuggestionsForUser(r.Context(), dbq.ListSuggestionsForUserParams{
		UserID:    user.ID,
		LibraryID: libID,
		PageLimit: suggestionsLimit,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list suggestions", err)
		return
	}
	out := make([]book, 0, len(rows))
	for _, row := range rows {
		out = append(out, bookFrom(row.Edition, row.DisplayTitle))
	}
	s.fillCards(r.Context(), user.ID, out)
	httpx.WritePage(w, out, "")
}

// handleGetBook is the detail read. Contributors are fetched HERE and not in
// the list, because they are a query per row and a scrolling catalogue would
// pay that on every book the reader passes.
func (s *service) handleGetBook(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}

	row, ok := s.bookFor(w, r, user.ID, id, "api: get book")
	if !ok {
		return
	}

	out := bookFrom(row.Edition, row.DisplayTitle)
	out.WorkID = db.UUIDString(row.Work.ID)
	out.TimesFinished = row.TimesFinished
	out.Finished = row.TimesFinished > 0
	out.FinishedAt = stamp(row.FinishedAt) // "" when never finished
	out.Hardcover = s.hardcoverFor(r.Context(), id)
	out.DNF, out.HardcoverSync = s.bookHardcoverSync(r.Context(), user.ID, id)
	out.MyRating = s.myRating(r.Context(), user.ID, row.Work.ID)
	if out.CoverURL == "" {
		one := []book{out}
		s.fillCovers(r.Context(), user.ID, one)
		out = one[0]
	}

	// Authorship hangs off the WORK, narration off the EDITION — two tables,
	// because a book's author is the same in every printing while its narrator
	// is a property of one recording.
	if people, err := s.q.ListWorkContributors(r.Context(), row.Work.ID); err == nil {
		for _, p := range people {
			if p.Role == "author" {
				out.Authors = append(out.Authors, p.Person.Name)
				out.AuthorLinks = append(out.AuthorLinks, personRef{ID: db.UUIDString(p.Person.ID), Name: p.Person.Name})
			}
		}
	} else {
		s.logger.Warn("api: work contributors", "edition", db.UUIDString(id), "err", err)
	}

	if people, err := s.q.ListEditionContributors(r.Context(), row.Edition.ID); err == nil {
		for _, p := range people {
			if p.Role == "narrator" {
				out.Narrators = append(out.Narrators, p.Person.Name)
				out.NarratorLinks = append(out.NarratorLinks, personRef{ID: db.UUIDString(p.Person.ID), Name: p.Person.Name})
			}
		}
	} else {
		s.logger.Warn("api: edition contributors", "edition", db.UUIDString(id), "err", err)
	}

	out.Subtitle = pointer.Val(row.Work.Subtitle)
	// Cleaned on the way out as well as on the way in: every blurb catalogued
	// before the ingest fold is still HTML in the row, and a rescan does not
	// rewrite a work's description.
	out.Description = grouping.PlainDescription(pointer.Val(row.Work.Description))
	out.Publisher = pointer.Val(row.Edition.Publisher)
	// The EDITION's language, falling back to the work's: a translation is a
	// property of the printing, but most libraries only state it once.
	out.Language = pointer.Val(row.Edition.Language)
	if out.Language == "" {
		out.Language = pointer.Val(row.Work.Language)
	}
	// The edition's release date first — for a reissue it is the more specific
	// fact — then the work's original publication.
	if row.Edition.ReleaseDate.Valid {
		out.PublishedYear = row.Edition.ReleaseDate.Time.Year()
	} else if row.Work.OriginalPublicationDate.Valid {
		out.PublishedYear = row.Work.OriginalPublicationDate.Time.Year()
	}

	// What somebody has said is wrong here. Best-effort: a book page that
	// loads without its flags is worth more than one that fails to load.
	if flags, err := s.q.DataFlagsForEntity(r.Context(), dbq.DataFlagsForEntityParams{
		EntityKind: flagEntity, EntityID: row.Edition.ID,
	}); err == nil {
		for _, f := range flags {
			out.Flags = append(out.Flags, flagFrom(f))
		}
	} else {
		s.logger.Warn("api: book flags", "edition", db.UUIDString(id), "err", err)
	}

	// Written at ingest so the grouping engine can match editions across
	// libraries, and shown here so a person can see them.
	if ids, err := s.q.ListEditionIdentifiers(r.Context(), row.Edition.ID); err == nil {
		for _, i := range ids {
			if out.Identifiers == nil {
				out.Identifiers = map[string]string{}
			}
			out.Identifiers[i.Scheme] = i.Value
		}
	} else {
		s.logger.Warn("api: edition identifiers", "edition", db.UUIDString(id), "err", err)
	}

	if subs, err := s.q.ListSubjectsForWork(r.Context(), row.Work.ID); err == nil {
		for _, sub := range subs {
			switch sub.Subject.Kind {
			case "tag":
				out.Tags = append(out.Tags, sub.Subject.Label)
			default:
				out.Genres = append(out.Genres, sub.Subject.Label)
			}
		}
	} else {
		s.logger.Warn("api: subjects for work", "edition", db.UUIDString(id), "err", err)
	}

	// The reader's other copies. Scoped by the query's library_access join, so
	// a copy in a library they cannot see is absent rather than refused.
	if eds, err := s.q.ListWorkEditionsForUser(r.Context(), dbq.ListWorkEditionsForUserParams{
		UserID: user.ID, WorkID: row.Work.ID,
	}); err == nil {
		for _, e := range eds {
			if e.Edition.ID == row.Edition.ID {
				continue
			}
			c := bookFrom(e.Edition, "")
			ref := copyRef{
				ID: c.ID, Format: c.Format, Edition: c.Edition, Part: c.Part,
				RuntimeSeconds: c.RuntimeSeconds, Abridged: c.Abridged,
			}
			// Only a collection carries a title of its own (CreateEdition).
			if e.Edition.Title != nil {
				ref.Collection = *e.Edition.Title
			}
			// One query per copy: a book has a handful, and this is the
			// detail read, not a shelf.
			if people, err := s.q.ListEditionContributors(r.Context(), e.Edition.ID); err == nil {
				for _, p := range people {
					if p.Role == "narrator" {
						ref.Narrators = append(ref.Narrators, p.Person.Name)
					}
				}
			}
			out.Copies = append(out.Copies, ref)
		}
	} else {
		s.logger.Warn("api: copies of work", "edition", db.UUIDString(id), "err", err)
	}

	// Which series this book is in. Path-derived — no sidecar in either
	// library fills its own `series` field — so it is absent for the whole
	// ebook library, which is filed Author/Book.
	if places, err := s.q.ListSeriesForWork(r.Context(), row.Work.ID); err == nil {
		for _, p := range places {
			out.Series = append(out.Series, seriesPlace{
				ID:       db.UUIDString(p.Series.ID),
				Name:     p.Series.Name,
				Position: p.Position,
			})
		}
	} else {
		s.logger.Warn("api: series for work", "edition", db.UUIDString(id), "err", err)
	}

	// The grouping decision, so the detail page can say "this is one book
	// because…" rather than presenting a guess as a fact. Absent for an
	// edition that has no grouping yet, which is not an error.
	if g, err := s.q.GetGroupingForEdition(r.Context(), row.Edition.ID); err == nil {
		out.Status = g.Status
		if g.Confidence.Valid {
			if f, err := g.Confidence.Float64Value(); err == nil {
				out.Confidence = f.Float64
			}
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		s.logger.Warn("api: grouping for edition", "edition", db.UUIDString(id), "err", err)
	}

	s.fillEditing(r.Context(), &out, row, user.ID)

	httpx.WriteJSON(w, http.StatusOK, out)
}

// bookFile is one member of a book's grouping, as the file list shows it.
// containerLabel is the extension as a person would say it: "EPUB", not ".epub".
//
// Empty for a file with no extension rather than a stray dot — an unlabelled
// download is better than one labelled "".
func containerLabel(p string) string {
	ext := strings.TrimPrefix(path.Ext(p), ".")
	if ext == "" {
		return ""
	}
	return strings.ToUpper(ext)
}

type bookFile struct {
	ID string `json:"id"`
	// Path in full, and Name is its basename. Both, because they answer
	// different halves of one question: the name identifies the file, and the
	// DIRECTORY is the evidence when what is being checked is whether these
	// files belong together at all. Computed here rather than in the client so
	// every client agrees about where a path ends.
	Path string `json:"path"`
	Name string `json:"name"`
	// Root is the library folder Path sits under, so the page can show the
	// folder relative to it. Absent when unknown.
	Root string `json:"root,omitempty"`
	// Paths is EVERY place these bytes are filed, `Path` included. Usually one
	// entry; four is a real shape, where one epub was written
	// under four different book names. The client tells that apart from a
	// wrongly-merged book, which is several FILES from several folders — a
	// different fault with a different fix.
	Paths   []string `json:"paths,omitempty"`
	Ordinal int32    `json:"ordinal"`
	// Role is what this file is TO the book — 'content', 'bonus', 'sample', or
	// 'alternate_format' for the same book in a wrapper the reader cannot open.
	Role string `json:"role"`
	// Format is the container, upper-cased and without the dot: "EPUB", "MOBI".
	// What a person calls the file, and what the download list is labelled
	// with — an extension is a detail of a filename, a format is a fact about
	// the book.
	Format string `json:"format,omitempty"`
	// Readable says the app can OPEN this one. Answered by the server because
	// it is a policy and not a property of the file: EPUB and PDF render, while
	// MOBI and AZW3 are for converting and are never rendered, and a client
	// deciding for itself would eventually offer to read a MOBI.
	//
	// A book where nothing is readable is a real state, not an error — some
	// books hold only MOBI or AZW3. The page must say so rather
	// than offer a Read button that cannot work.
	Readable        bool    `json:"readable"`
	DurationSeconds float64 `json:"duration_seconds,omitempty"`
	SizeBytes       int64   `json:"size_bytes"`
	Codec           string  `json:"codec,omitempty"`
}

// handleListFiles answers "what is actually in this book?"
//
// Deliberately not /tracks, which is the PLAYER's list and is content-only so
// that a bonus interview never lands in the middle of chapter 12. That same
// interview is precisely what someone checking a grouping needs to see, so
// this returns every member with its role rather than filtering.
//
// The page states a grouping verdict — "Needs review", a confidence — and
// until this existed there was nothing on it a person could check that verdict
// against. This is that thing.
func (s *service) handleListFiles(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}

	rows, err := s.q.ListEditionFiles(r.Context(), dbq.ListEditionFilesParams{
		UserID: user.ID, EditionID: id,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list files", err)
		return
	}

	// An EMPTY LIST, not a 404, and the difference is real: a book whose
	// grouping holds no members is a book the scanner has not reached yet, and
	// saying "no such book" about one the reader is looking at would be a lie.
	// The ACL is the query's, so a book they may not see is already absent.
	out := make([]bookFile, 0, len(rows))
	rootOf := s.rootPaths(r.Context())
	for _, row := range rows {
		f := bookFile{
			ID:        db.UUIDString(row.MediaFile.ID),
			Path:      row.MediaFile.CurrentPath,
			Name:      path.Base(row.MediaFile.CurrentPath),
			Root:      rootOf(row.MediaFile.RootFolderID),
			Paths:     row.Paths,
			Ordinal:   row.Ordinal,
			Role:      row.Role,
			Format:    containerLabel(row.MediaFile.CurrentPath),
			Readable:  grouping.Renderable(row.MediaFile.CurrentPath),
			SizeBytes: row.MediaFile.SizeBytes,
			Codec:     pointer.Val(row.MediaFile.Codec),
		}
		f.DurationSeconds = numeric(row.MediaFile.DurationSeconds)
		out = append(out, f)
	}
	httpx.WritePage(w, out, "")
}

// seriesBooks is the shelf strip: the other books of one series.
//
// Capped rather than paged. A series is a handful of books — rarely more
// than ten — and a "load more" on a strip you are reading
// sideways would be machinery for a case that does not occur. The cap is high
// enough that hitting it means something is wrong, and low enough that it
// cannot become a whole-library read.
const seriesBooksLimit = 60

// seriesSearchLimit caps the suggestions. A list longer than a handful is not
// autofill, and a query that short is better answered by typing one more
// letter.
const seriesSearchLimit = 10

// seriesMatch is one suggestion: a series the caller can see, how many of
// its books they can see so two similar names can be told apart, and its lead
// author, the one most of those books are by.
type seriesMatch struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Books int32  `json:"books"`
	// PersonID is empty for a series none of whose books credits an author.
	PersonID   string `json:"person_id,omitempty"`
	AuthorName string `json:"author_name,omitempty"`
}

// handleSearchSeries finds the shelf's series by name: GET /series?q=, for the
// edit dialog's series autofill and the navbar's search.
//
// Picking an existing series is the whole point. Free text created a second
// "At the Earth's Core" beside the "Pellucidar" already on the
// shelf the first time it was used. ACL is the query's.
func (s *service) handleSearchSeries(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	out := []seriesMatch{}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		httpx.WritePage(w, out, "")
		return
	}
	rows, err := s.q.SearchSeriesForUser(r.Context(), dbq.SearchSeriesForUserParams{
		UserID: user.ID, Query: q, PageLimit: seriesSearchLimit,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: search series", err)
		return
	}
	for _, row := range rows {
		m := seriesMatch{ID: db.UUIDString(row.ID), Name: row.Name, Books: row.Books, AuthorName: row.AuthorName}
		if row.PersonID != (pgtype.UUID{Valid: true}) {
			m.PersonID = db.UUIDString(row.PersonID)
		}
		out = append(out, m)
	}
	httpx.WritePage(w, out, "")
}

// handleListSeriesBooks answers "what else is in this series, and do I own it?"
//
// The ACL is the query's — ListEditionsInSeries JOINs library_access — so a
// series spanning two libraries shows only the half the caller can see rather
// than 404ing or leaking a title. An empty list is an ordinary answer, not an
// error: it means the series holds nothing this reader has access to.
func (s *service) handleListSeriesBooks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "seriesID", "No such series.")
	if !ok {
		return
	}

	// ?format= keeps the strip to the format of the book it sits under:
	// an ebook's page lists ebooks, and the audiobook of the same
	// title is not "more in the series".
	var format *string
	if v := r.URL.Query().Get("format"); v != "" {
		format = &v
	}
	rows, err := s.q.ListEditionsInSeries(r.Context(), dbq.ListEditionsInSeriesParams{
		UserID: user.ID, SeriesID: id, Format: format, PageLimit: seriesBooksLimit,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list series books", err)
		return
	}

	out := make([]book, 0, len(rows))
	for _, row := range rows {
		b := bookFrom(row.Edition, row.DisplayTitle)
		b.Finished = row.Finished
		// The position travels with the card so the strip can label it "7"
		// without the client re-deriving anything.
		if row.Position != "" {
			b.Series = []seriesPlace{{ID: db.UUIDString(id), Position: row.Position}}
		}
		out = append(out, b)
	}
	// The strip is the same card as the shelf. A byline that appeared on one
	// and not the other would read as missing data rather than as a column one
	// handler forgot — the lesson `finished` already taught this file.
	s.fillCards(r.Context(), user.ID, out)
	httpx.WritePage(w, out, "")
}
