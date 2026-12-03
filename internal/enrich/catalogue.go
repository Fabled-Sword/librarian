package enrich

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The bibliography pass: the books each author on the shelf wrote, stored
// locally, so the shelf's books can be matched to their Hardcover records.

// CatalogueSource is what the bibliography pass asks. *providers.Client
// satisfies it; a test substitutes a table of authors and books.
type CatalogueSource interface {
	FindAuthor(context.Context, providers.AuthorQuery) (providers.Author, bool, error)
	AuthorBooks(context.Context, providers.Author) ([]providers.CatalogueBook, error)
	// AuthorPortrait is the author's picture as bytes, or nil when they have
	// none — which is not a failure. The PROVIDER fetches it, because the
	// provider owns the deadline, the pacing and the key.
	AuthorPortrait(context.Context, providers.Author) ([]byte, error)
}

// Portraits stores an author's picture. *assets.Store satisfies it.
//
// An interface, and nil is a supported value: an instance whose data directory
// is unwritable should still build its catalogue, so a missing store skips
// portraits in silence rather than failing a run. The same posture assets
// already has in internal/api.
type Portraits interface {
	Put(ctx context.Context, data []byte) (dbq.Asset, error)
}

// catalogueProvider is the bibliography source.
const catalogueProvider = providers.CatalogueProvider

// CatalogueReport is what one bibliography run did.
type CatalogueReport struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	// Authors were due when the run began: credited on a book on the shelf,
	// and not settled within the provider's cache lifetime.
	Authors int `json:"authors"`
	// Matched authors had their bibliography stored.
	Matched int `json:"matched"`
	// Unmatched have no provider record we could confirm is them: a narrator
	// filed as an author, or a name the provider does not know.
	Unmatched int `json:"unmatched"`
	// Books is how many of the authors' books were stored or refreshed, as
	// records to match against; Linked were books on the shelf, now tied to
	// their provider record.
	Books  int `json:"books"`
	Linked int `json:"linked"`
	// Portraits is how many author pictures were stored this run.
	Portraits int `json:"portraits"`
	// Detached is how many owned books had a match TAKEN BACK because the
	// record it pointed at would be refused by today's rules.
	//
	// Counted and surfaced because this is the one thing the pass does that
	// removes something a person may have seen: a book's title and series
	// change under them, and "why did that happen?" needs an answer that is
	// not archaeology. A run that detaches nothing reports zero, which is the
	// ordinary case once a shelf has settled.
	Detached int `json:"detached"`
	// Strays are records in an author's bibliography that copy one of their
	// real books and carry nothing else: read as that book, not as a book of
	// their own. Empty are records that carry nothing at all and copy nothing,
	// left out until they have something to say.
	Strays int `json:"strays"`
	// Aliased are records the shelf moved off for a better-read record of
	// the same book, read as Hardcover's own duplicates are.
	Aliased int `json:"aliased"`
	Empty   int `json:"empty"`
	// Joined is shelf books matched to a record the provider marks a
	// duplicate, moved onto the real book: onto the shelf book holding it, or
	// onto its record when nothing on the shelf does. Kept is how many were
	// left where they are, because a person corrected the book, it sits inside
	// a collection, or the duplicate is only this app's inference.
	Joined int `json:"joined"`
	Kept   int `json:"kept"`
	Reach
}

// chunk is how many books one transaction writes. An author's whole
// bibliography in one would hold its locks for as long as Burroughs takes.
const chunk = 100

// FillCatalogue stores every due author's bibliography.
//
// Network first, then short transactions: an author's books are all fetched
// before anything is written, so no transaction is ever open across a provider
// call. A named result for the deferred Finished stamp, as FillSeries.
func (s *Service) FillCatalogue(ctx context.Context) (rep CatalogueReport) {
	rep.Started = time.Now()
	defer func() { rep.Finished = time.Now() }()

	authors, err := s.Q.ListAuthorsDue(ctx, catalogueProvider)
	if err != nil {
		rep.Error = fmt.Sprintf("list authors: %v", err)
		return rep
	}
	rep.Authors = len(authors)

	for _, a := range authors {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}

		// PORTRAIT ONLY. An author is due for a missing picture as well as a
		// stale bibliography, so most of the authors arriving here
		// after the first full pass want nothing but a JPEG. Re-reading
		// Burroughs's 1,108 books to collect one is not a trade worth
		// making, so this takes the short path and stops.
		//
		// GATED ON AN ALREADY-LINKED AUTHOR, which is the safety of it. The
		// name-match confirmation below needs a book overlap to prove that a
		// name found by search is THIS person — the shelf files narrators as
		// authors — and there is no overlap to check without the bibliography.
		// So an unlinked author gets no portrait here; they get one the next
		// time their bibliography is genuinely due, where the proof is
		// available. A wrong face on an author is worse than none.
		if !a.BibliographyDue {
			if a.NeedsPortrait && a.ProviderID != "" {
				if s.storePortrait(ctx, a.PersonID, a.Name,
					providers.Author{Provider: catalogueProvider, ID: a.ProviderID, Name: a.Name, ByIdentifier: true}) {
					rep.Portraits++
				}
			}
			continue
		}

		owned, err := s.Q.ListOwnedWorksByAuthor(ctx, dbq.ListOwnedWorksByAuthorParams{
			PersonID: a.PersonID, ProviderCode: catalogueProvider,
		})
		if err != nil {
			rep.Error = fmt.Sprintf("list owned works: %v", err)
			return rep
		}

		// An author linked on an earlier run is known; only a new one is looked
		// for, and needs confirming if it was found by name.
		author := providers.Author{Provider: catalogueProvider, ID: a.ProviderID, Name: a.Name, ByIdentifier: a.ProviderID != ""}
		if a.ProviderID == "" {
			query := providers.AuthorQuery{Name: a.Name}
			for _, w := range owned {
				query.Identifiers = append(query.Identifiers, w.Identifiers...)
			}
			found, ok, err := s.Catalogue.FindAuthor(ctx, query)
			if err != nil {
				if rep.failed(err) {
					return rep
				}
				continue
			}
			if !ok {
				rep.Unmatched++
				s.settle(ctx, a.PersonID)
				continue
			}
			author = found
		}

		books, err := s.Catalogue.AuthorBooks(ctx, author)
		if err != nil {
			if rep.failed(err) {
				return rep
			}
			continue
		}
		rep.answered()

		// Stray copies become duplicates of the book they copy, and records
		// with nothing in them are set aside, before anything below can match
		// or store either as a book.
		rep.Strays += providers.FoldStrays(books)
		// And records the shelf has moved off for a better-read one of the
		// same book, which Hardcover does not mark.
		aliased, err := aliasDuplicates(ctx, s.Q, books)
		if err != nil {
			rep.Error = err.Error()
			return rep
		}
		rep.Aliased += aliased
		books, empty := setAsideEmpty(books)
		rep.Empty += len(empty)

		// A MATCH IS RE-CHECKED, not assumed to still be right.
		//
		// planOwned skips any work that already carries a provider id, so
		// without this a rule added to the matcher could never reach a book
		// matched before it: an audiobook matched to a translation would keep
		// the translation's title through every later rescan and lookup.
		//
		// Before the plan rather than after it, so a work this releases is
		// free to be matched again in the SAME pass — and for a book whose own
		// title the wrong match never took, that is the whole repair: the link
		// is dropped, the English record is no longer held by anything, and
		// planOwned takes it below.
		//
		// IT IS NOT ALWAYS ONE PASS. planOwned pairs on the TITLE, and a work that wears the
		// title its wrong match wrote has nothing for the right record to pair
		// with. What the detach buys there is the next step: with no provider
		// stamp outranking `filetag`, the next scan writes the folder's name
		// back, and the lookup after that matches. Detach → scan → lookup,
		// all three on a schedule.
		//
		// Also note this only reaches an author whose bibliography is DUE —
		// the gate above. A wrong match is re-checked when its author next
		// comes round, not on the next lookup of any kind.
		s.reverify(ctx, owned, books, &rep)

		plan := planOwned(books, owned)
		// CONFIRMATION. A name is not a person: the shelf files narrators as
		// authors (Morgan Blake on The Sea-Wolf), and a search for that name finds
		// somebody with a bibliography. It is only this person if a book we
		// hold under their name is in it.
		if !author.ByIdentifier && len(owned) > 0 && len(plan) == 0 {
			rep.Unmatched++
			s.settle(ctx, a.PersonID)
			continue
		}

		if err := s.storeBibliography(ctx, a.PersonID, author, books, plan, &rep); err != nil {
			s.log().Warn("enrich: could not store a bibliography", "author", a.Name, "err", err)
			continue
		}
		rep.Matched++

		// The portrait comes LAST and cannot fail the author. A picture is
		// decoration on a bibliography that is already stored, so anything
		// that goes wrong here is logged and walked past — including the
		// provider not having the field we asked for, which is exactly why
		// AuthorPortrait is its own query.
		if a.NeedsPortrait {
			if s.storePortrait(ctx, a.PersonID, a.Name, author) {
				rep.Portraits++
			}
		}
	}
	return rep
}

// storePortrait fetches an author's picture and points them at it, reporting
// whether one landed.
//
// FETCHED AND STORED, never hotlinked: no third party draws a pixel, and that reaches a portrait
// even though it is content rather than chrome: an <img> pointing at Hardcover
// would hand them every viewer's IP and this instance's hostname on every page
// load, and would break silently the day they move the file. Cover art already
// takes this path.
func (s *Service) storePortrait(ctx context.Context, personID pgtype.UUID, name string, author providers.Author) bool {
	if s.Portraits == nil {
		return false
	}
	// WE ASKED, recorded before the answer and regardless of it.
	// image_asset_id cannot carry this: an author the provider has no picture
	// of leaves it NULL forever, so a pass that only read that column would
	// re-ask about every one of them on every run, for good.
	defer func() {
		if err := s.Q.MarkPortraitChecked(ctx, personID); err != nil {
			s.log().Warn("enrich: could not mark a portrait checked", "author", name, "err", err)
		}
	}()
	data, err := s.Catalogue.AuthorPortrait(ctx, author)
	if err != nil {
		s.log().Warn("enrich: could not fetch an author portrait", "author", name, "err", err)
		return false
	}
	if len(data) == 0 {
		return false // no picture, which is common and fine
	}
	asset, err := s.Portraits.Put(ctx, data)
	if err != nil {
		// Put refuses what is not an image, or is absurdly large. That is a
		// judgment about the bytes, not a fault of ours, so it reads as a
		// warning and the author keeps their bibliography.
		s.log().Warn("enrich: could not store an author portrait", "author", name, "err", err)
		return false
	}
	n, err := s.Q.SetPersonImage(ctx, dbq.SetPersonImageParams{PersonID: personID, AssetID: asset.ID})
	if err != nil {
		s.log().Warn("enrich: could not point an author at their portrait", "author", name, "err", err)
		return false
	}
	// Zero rows means somebody else got there first, or a person set one by
	// hand. The bytes are stored either way and cost nothing.
	return n == 1
}

// positive is a count the provider gave, or NULL for none. Zero from a
// provider means "did not say" rather than "is empty", so it travels as
// unknown — a book with a runtime of nought is not a fact worth storing.
func positive(n int) *int32 {
	if n <= 0 {
		return nil
	}
	v := int32(min(n, 1<<31-1))
	return &v
}

// rating is the provider's score as a numeric, or NULL when it has none. Zero
// is "unrated" rather than "rated zero", which is why it is not stored.
func rating(r float64) pgtype.Numeric {
	if r <= 0 {
		return pgtype.Numeric{}
	}
	var n pgtype.Numeric
	// A rating is one or two decimals; scanning the text form keeps the
	// conversion in one place rather than hand-rolling coefficient and expo.
	if err := n.Scan(strconv.FormatFloat(r, 'f', 2, 64)); err != nil {
		return pgtype.Numeric{}
	}
	return n
}

// settle marks an author done until their cache lifetime passes. A failure
// costs one repeat question next run, so it is logged and not fatal.
func (s *Service) settle(ctx context.Context, personID pgtype.UUID) {
	if err := s.Q.MarkBibliographyChecked(ctx, personID); err != nil {
		s.log().Warn("enrich: could not mark an author checked", "err", err)
	}
}

// planOwned decides which of an author's books on the shelf each provider book
// is, before anything is written: provider book id -> our work.
//
// A PURE FUNCTION, so the one decision that can merge two different books is
// tested without a database.
//
//  1. By identifier. An ISBN or ASIN on our edition that the provider lists
//     for the book, or for a duplicate record of it, is the same book.
//  2. By title, for what is left: matchCatalogue's ranking over the canonical
//     books not yet planned, in the catalogue's language. The author already
//     agrees — it is their bibliography. A tie matches nothing; a book left
//     unmatched is a catalogue entry, which adoption can still take, while a
//     wrong match would put the wrong book's files under this title.
//
// Each book takes at most one work and each work one book. A work already
// linked to a provider record is not planned: it is found by its id.
func planOwned(books []providers.CatalogueBook, owned []dbq.ListOwnedWorksByAuthorRow) map[string]pgtype.UUID {
	canonical := map[string]providers.CatalogueBook{}
	for _, b := range books {
		if b.CanonicalID == "" {
			canonical[b.ID] = b
		}
	}
	// Every identifier the provider lists, attributed to its canonical book.
	byIdentifier := map[string]string{}
	for _, b := range books {
		target := b.ID
		if b.CanonicalID != "" {
			target = b.CanonicalID
		}
		if _, ok := canonical[target]; !ok {
			continue
		}
		for _, id := range b.Identifiers {
			if _, taken := byIdentifier[id.Value]; !taken {
				byIdentifier[id.Value] = target
			}
		}
	}

	plan := map[string]pgtype.UUID{}
	usedWork := map[pgtype.UUID]bool{}
	var open []dbq.ListOwnedWorksByAuthorRow
	for _, w := range owned {
		if w.ProviderID != "" {
			continue
		}
		matched := ""
		for _, v := range w.Identifiers {
			if target, ok := byIdentifier[v]; ok {
				if _, taken := plan[target]; !taken {
					matched = target
					break
				}
			}
		}
		if matched == "" {
			open = append(open, w)
			continue
		}
		plan[matched] = w.WorkID
		usedWork[w.WorkID] = true
	}

	for _, w := range open {
		var candidates []matchCandidate
		for _, b := range canonical {
			if _, taken := plan[b.ID]; taken {
				continue
			}
			// NEVER A TRANSLATION, BY TITLE. An audiobook whose English record
			// is already taken by the EPUB (a separate work) would otherwise
			// take the Japanese volume's title and series, because that volume
			// is the only title-alike left.
			//
			// REFUSING IS THE BETTER ANSWER: an unmatched work keeps the title
			// its own files gave it and gains no series, which is right; a
			// wrong match renames the book on the shelf.
			//
			// TITLE ONLY. An identifier match above is untouched: a shared
			// ISBN or ASIN is hard evidence about a specific edition, and a
			// language guess must not overrule it.
			if !b.InLanguage(providers.CatalogueLanguage) {
				continue
			}
			candidates = append(candidates, matchCandidate{Record: b.ID, Title: b.Title, Readers: b.Readers})
		}
		// The same title ranking a shelf book is matched by on its own.
		if record, ok := matchCatalogue(w.Title, nil, candidates); ok && !usedWork[w.WorkID] {
			plan[record] = w.WorkID
			usedWork[w.WorkID] = true
		}
	}
	return plan
}

// storeBibliography writes one author's books, chunk by chunk: each canonical
// book as a record the shelf is matched against, and the shelf's own books
// linked to theirs. Nothing here makes a book: a book is on the shelf because
// its files are.
func (s *Service) storeBibliography(ctx context.Context, personID pgtype.UUID, author providers.Author,
	books []providers.CatalogueBook, plan map[string]pgtype.UUID, rep *CatalogueReport) error {
	// Canonical books first, so each duplicate's canonical book is settled by
	// the time the duplicate is read.
	sorted := append([]providers.CatalogueBook(nil), books...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].CanonicalID == "" && sorted[j].CanonicalID != ""
	})
	// A canonical book is found by its duplicates' ISBNs and ASINs as well as
	// its own: a shelf copy carries whichever edition it was.
	identifiers := map[string][]providers.Identifier{}
	canonical := map[string]providers.CatalogueBook{}
	for _, b := range sorted {
		target := b.ID
		if b.CanonicalID != "" {
			target = b.CanonicalID
		} else {
			canonical[b.ID] = b
		}
		identifiers[target] = append(identifiers[target], b.Identifiers...)
	}
	// The shelf book holding each canonical book, where one does.
	held := map[string]pgtype.UUID{}

	for start := 0; start == 0 || start < len(sorted); start += chunk {
		end := min(start+chunk, len(sorted))
		last := end == len(sorted)
		err := s.inTx(ctx, func(q *dbq.Queries) error {
			if start == 0 {
				if err := s.storeAuthor(ctx, q, personID, author); err != nil {
					return err
				}
				if err := q.ClearBibliography(ctx, dbq.ClearBibliographyParams{
					PersonID: personID, ProviderCode: author.Provider,
				}); err != nil {
					return fmt.Errorf("clear bibliography: %w", err)
				}
			}
			for _, b := range sorted[start:end] {
				if b.CanonicalID != "" {
					into, ok := canonical[b.CanonicalID]
					if !ok {
						continue
					}
					w, err := joinDuplicate(ctx, q, b, into, held[b.CanonicalID], rep)
					if err != nil {
						return err
					}
					if w.Valid {
						held[b.CanonicalID] = w
						if err := claimIdentifiers(ctx, q, w, b.Identifiers); err != nil {
							return err
						}
					}
					continue
				}
				w, err := storeBook(ctx, q, personID, b, identifiers[b.ID], plan, rep)
				if err != nil {
					return fmt.Errorf("book %s %q: %w", b.ID, b.Title, err)
				}
				held[b.ID] = w
			}
			if last {
				return q.MarkBibliographyChecked(ctx, personID)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// setAsideEmpty splits off the records that carry nothing at all — no
// readers, no ratings, no date, no series, no ISBN or ASIN — and copy no
// book of the author's (FoldStrays has already made every copy a duplicate).
//
// Across a real catalogue a few percent of books were these, nearly all
// held by nobody, and they read as what
// they are — "The Monster Men, Part", "Chat.on.MSNetwork", "part 1". NOT
// STORED rather than judged: a real book that looks like this today is back
// on the next pass the moment it has a reader, a date, an ISBN or a series,
// so leaving one out loses nothing for good.
func setAsideEmpty(books []providers.CatalogueBook) (kept, empty []providers.CatalogueBook) {
	for _, b := range books {
		if b.Hollow() {
			empty = append(empty, b)
			continue
		}
		kept = append(kept, b)
	}
	return kept, empty
}

// joinDuplicate repairs a shelf book matched to a record now known to be a
// duplicate of `real`: a stray copy recognised by FoldStrays, or a duplicate
// Hardcover marked after the match was made. It returns the shelf book that
// holds the real book afterwards, if any.
//
// Hardcover marks "The Gods of Mars: Book Two of Barsoom" (one reader) a
// duplicate of "The Gods of Mars" (7,188). A shelf copy matched to the
// duplicate by title would otherwise stand apart from the real book's other
// copies, and take the thin record's details.
//
//   - Another shelf book holds the real book: this copy's editions join it, as
//     adoption joins a second copy.
//   - Nothing does: this copy takes the real book's record in place of the
//     duplicate's, and its facts are marked for adoption to write.
//
// KEPT, as it is, when the duplicate is only this app's inference — a copy
// matched to a stray is a question about those files — and, for a join, when a
// person has corrected the book or it sits inside a collection, since the join
// removes the work holding either.
func joinDuplicate(ctx context.Context, q *dbq.Queries, dup, real providers.CatalogueBook,
	into pgtype.UUID, rep *CatalogueReport) (pgtype.UUID, error) {
	old, err := q.GetWorkByProviderID(ctx, dbq.GetWorkByProviderIDParams{Scheme: dup.Provider, Value: dup.ID})
	if ingest.NoRows(err) {
		return into, nil
	}
	if err != nil {
		return into, fmt.Errorf("find duplicate %s's book: %w", dup.ID, err)
	}
	if !old.Owned || old.WorkID == into {
		return into, nil
	}
	state, err := q.GetAdoptionState(ctx, dbq.GetAdoptionStateParams{WorkID: old.WorkID, ProviderCode: dup.Provider})
	if err != nil {
		return into, fmt.Errorf("read duplicate %s's book: %w", dup.ID, err)
	}
	if dup.Stray {
		rep.Kept++
		return into, nil
	}
	if into.Valid {
		if state.Locked || state.Secondary {
			rep.Kept++
			return into, nil
		}
		if err := joinWork(ctx, q, old.WorkID, into); err != nil {
			return into, fmt.Errorf("join duplicate %s's shelf book: %w", dup.ID, err)
		}
		rep.Joined++
		return into, nil
	}
	n, err := q.ClaimWorkIdentifier(ctx, dbq.ClaimWorkIdentifierParams{
		WorkID: old.WorkID, Scheme: real.Provider, Value: real.ID,
	})
	if err != nil {
		return into, fmt.Errorf("move duplicate %s's book onto %s: %w", dup.ID, real.ID, err)
	}
	if n == 0 {
		// Something took the real book's record in the meantime; this copy
		// keeps the duplicate rather than being left holding nothing.
		rep.Kept++
		return into, nil
	}
	if _, err := q.DropOtherWorkIdentifiers(ctx, dbq.DropOtherWorkIdentifiersParams{
		WorkID: old.WorkID, Scheme: real.Provider, Kept: real.ID,
	}); err != nil {
		return into, fmt.Errorf("drop duplicate %s from its book: %w", dup.ID, err)
	}
	if err := q.UpsertCatalogueFacts(ctx, catalogueFacts(old.WorkID, real, true)); err != nil {
		return into, fmt.Errorf("store %s's facts: %w", real.ID, err)
	}
	rep.Joined++
	return old.WorkID, nil
}

func (s *Service) inTx(ctx context.Context, fn func(*dbq.Queries) error) error {
	return db.InTx(ctx, s.Pool, fn)
}

// storeAuthor ties the person to their provider record and takes its name for
// display where nobody has set one.
func (s *Service) storeAuthor(ctx context.Context, q *dbq.Queries, personID pgtype.UUID, author providers.Author) error {
	// Zero rows is another people row holding this id: two spellings of one
	// author the shelf never merged. Both still get the books; the first keeps
	// the identity.
	if _, err := q.ClaimPersonIdentifier(ctx, dbq.ClaimPersonIdentifierParams{
		PersonID: personID, Scheme: author.Provider, Value: author.ID,
	}); err != nil {
		return fmt.Errorf("link author: %w", err)
	}
	if len(author.Record) > 0 {
		if _, err := q.UpsertProviderRecord(ctx, dbq.UpsertProviderRecordParams{
			ProviderCode: author.Provider, Kind: "author", ExternalID: author.ID, Payload: author.Record,
		}); err != nil {
			return fmt.Errorf("store author record: %w", err)
		}
	}
	if author.Name == "" {
		return nil
	}
	renamed, err := q.RenamePersonIfAllowed(ctx, dbq.RenamePersonIfAllowedParams{
		PersonID: personID, Name: author.Name, ProviderCode: author.Provider,
	})
	if err != nil {
		return fmt.Errorf("rename author: %w", err)
	}
	if renamed > 0 {
		return provenance(ctx, q, "person", personID, "name", author.Provider)
	}
	return nil
}

// storeBook stores one canonical book as a record of the author's
// bibliography, and returns the shelf book holding it, if any: one linked on
// an earlier pass, or one the plan pairs it with now.
//
// A book on the shelf is only LINKED here, and its record is marked stale for
// the adoption step to write (adopt.go), which is the one place a record
// reaches a book on the shelf.
func storeBook(ctx context.Context, q *dbq.Queries, personID pgtype.UUID, b providers.CatalogueBook,
	identifiers []providers.Identifier, plan map[string]pgtype.UUID, rep *CatalogueReport) (pgtype.UUID, error) {
	changed, err := q.UpsertProviderRecord(ctx, dbq.UpsertProviderRecordParams{
		ProviderCode: b.Provider, Kind: "book", ExternalID: b.ID, Payload: b.Record,
	})
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("store record: %w", err)
	}
	values := make([]string, 0, len(identifiers))
	for _, id := range identifiers {
		if !slices.Contains(values, id.Value) {
			values = append(values, id.Value)
		}
	}
	if err := q.StoreBibliographyBook(ctx, dbq.StoreBibliographyBookParams{
		ProviderCode: b.Provider, ExternalID: b.ID, PersonID: personID, Title: b.Title,
		Readers: int32(min(b.Readers, 1<<31-1)), Identifiers: values,
	}); err != nil {
		return pgtype.UUID{}, fmt.Errorf("store bibliography book: %w", err)
	}
	rep.Books++

	var workID pgtype.UUID
	existing, err := q.GetWorkByProviderID(ctx, dbq.GetWorkByProviderIDParams{Scheme: b.Provider, Value: b.ID})
	switch {
	case err == nil && existing.Owned:
		workID = existing.WorkID
	case err != nil && !ingest.NoRows(err):
		return pgtype.UUID{}, fmt.Errorf("find work: %w", err)
	default:
		w, ok := plan[b.ID]
		if !ok {
			return pgtype.UUID{}, nil
		}
		n, err := q.ClaimWorkIdentifier(ctx, dbq.ClaimWorkIdentifierParams{WorkID: w, Scheme: b.Provider, Value: b.ID})
		if err != nil {
			return pgtype.UUID{}, fmt.Errorf("link owned work: %w", err)
		}
		if n == 0 {
			return pgtype.UUID{}, nil
		}
		workID, changed = w, true
		rep.Linked++
	}
	if err := claimIdentifiers(ctx, q, workID, identifiers); err != nil {
		return pgtype.UUID{}, err
	}
	if err := q.UpsertCatalogueFacts(ctx, catalogueFacts(workID, b, changed)); err != nil {
		return pgtype.UUID{}, fmt.Errorf("store facts: %w", err)
	}
	return workID, nil
}

// catalogueFacts is what a shelf book's record says beyond its details, for
// one work. stale says the record changed since it was last written onto the
// work, so the adoption step writes it again.
func catalogueFacts(workID pgtype.UUID, b providers.CatalogueBook, stale bool) dbq.UpsertCatalogueFactsParams {
	return dbq.UpsertCatalogueFactsParams{
		WorkID: workID, ProviderCode: b.Provider, Readers: int32(min(b.Readers, 1<<31-1)),
		Compilation: b.Compilation, AuthorCredit: b.AuthorCredit, Split: b.Split,
		Languages: nonNil(b.Languages),
		// The cover's URL, and not its bytes: the bytes are fetched once the
		// book's cover is asked for.
		CoverUrl: b.CoverURL,
		// Which formats the provider LISTS. False means "not listed", never
		// "does not exist", so nothing downstream may treat a false as a
		// refusal.
		HasAudio: b.HasAudio, HasEbook: b.HasEbook, HasPhysical: b.HasPhysical,
		// NULL rather than zero for unknown: zero would claim a book with no
		// runtime and no pages, which is a different statement.
		AudioSeconds: positive(b.AudioSeconds), Pages: positive(b.Pages),
		// The provider's own statement, beside our regex's Split above.
		Partial: b.Partial,
		Rating:  rating(b.Rating), RatingsCount: int32(min(b.RatingsCount, 1<<31-1)),
		Stale: stale,
	}
}

// applyBook writes the provider's details onto a work, field by field, each
// only where the ranking lets the provider write it: every hand edit on the
// shelf is locked.
//
// A FIELD THE RECORD LEAVES EMPTY IS NOT WRITTEN. Hardcover has no blurb for
// plenty of books and no series for more; "the provider has no value" is not an
// answer, and taking it as one would clear the Audible blurb and series off a
// book on the shelf and then stamp the gap as Hardcover's.
func applyBook(ctx context.Context, q *dbq.Queries, workID pgtype.UUID, b providers.CatalogueBook) error {
	write := func(field string, has bool, set func() error) error {
		if !has {
			return nil
		}
		ok, err := q.FieldWriteAllowed(ctx, dbq.FieldWriteAllowedParams{
			EntityKind: "work", EntityID: workID, FieldName: field, SourceKind: "provider", SourceRef: b.Provider,
		})
		if err != nil || !ok {
			return err
		}
		if err := set(); err != nil {
			return fmt.Errorf("set %s: %w", field, err)
		}
		return provenance(ctx, q, "work", workID, field, b.Provider)
	}

	if err := write("title", b.Title != "", func() error {
		return q.SetWorkTitle(ctx, dbq.SetWorkTitleParams{WorkID: workID, Title: b.Title, SortTitle: grouping.NormalizeTitle(b.Title)})
	}); err != nil {
		return err
	}
	if err := write("subtitle", b.Subtitle != "", func() error {
		return q.SetWorkSubtitle(ctx, dbq.SetWorkSubtitleParams{WorkID: workID, Subtitle: orNil(b.Subtitle)})
	}); err != nil {
		return err
	}
	description := grouping.PlainDescription(b.Description)
	if err := write("description", description != "", func() error {
		return q.SetWorkDescription(ctx, dbq.SetWorkDescriptionParams{
			WorkID: workID, Description: &description,
		})
	}); err != nil {
		return err
	}
	// Stamped under the column's own name, which is the one the scan's refresh
	// and a merge of two works ask about.
	if err := write("original_publication_date", !b.Released.IsZero(), func() error {
		return q.SetWorkReleaseDate(ctx, dbq.SetWorkReleaseDateParams{
			WorkID: workID, ReleaseDate: pgtype.Date{Time: b.Released, Valid: true},
		})
	}); err != nil {
		return err
	}
	if err := write("authors", len(b.Authors) > 0, func() error {
		if err := q.ClearWorkAuthors(ctx, workID); err != nil {
			return err
		}
		for i, credit := range b.Authors {
			pid, err := creditedPerson(ctx, q, b.Provider, credit)
			if err != nil {
				return err
			}
			if err := q.AddWorkContributor(ctx, dbq.AddWorkContributorParams{
				WorkID: workID, PersonID: pid, Role: "author", Ordinal: int32(i),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return write("series", len(b.Series) > 0, func() error {
		if err := q.ClearWorkSeriesAll(ctx, workID); err != nil {
			return err
		}
		for _, sr := range b.Series {
			if err := ingest.PlaceInSeries(ctx, q, workID, sr.Name, sr.Position); err != nil {
				return err
			}
		}
		return nil
	})
}

// creditedPerson is the people row for a book's credit: the person already
// holding the provider id, or a person found or created by name — who is then
// given the id, so a co-author credited on many books resolves to one row.
func creditedPerson(ctx context.Context, q *dbq.Queries, provider string, credit providers.Credit) (pgtype.UUID, error) {
	pid, err := q.GetPersonByProviderID(ctx, dbq.GetPersonByProviderIDParams{Scheme: provider, Value: credit.ID})
	if err == nil {
		return pid, nil
	}
	if !ingest.NoRows(err) {
		return pgtype.UUID{}, err
	}
	row, err := q.UpsertPersonByName(ctx, dbq.UpsertPersonByNameParams{
		Name: credit.Name, SortName: grouping.NormalizePerson(credit.Name),
	})
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("upsert co-author %q: %w", credit.Name, err)
	}
	if _, err := q.ClaimPersonIdentifier(ctx, dbq.ClaimPersonIdentifierParams{
		PersonID: row.ID, Scheme: provider, Value: credit.ID,
	}); err != nil {
		return pgtype.UUID{}, err
	}
	return row.ID, nil
}

func claimIdentifiers(ctx context.Context, q *dbq.Queries, workID pgtype.UUID, ids []providers.Identifier) error {
	for _, id := range ids {
		if _, err := q.ClaimWorkIdentifier(ctx, dbq.ClaimWorkIdentifierParams{
			WorkID: workID, Scheme: id.Scheme, Value: id.Value,
		}); err != nil {
			return fmt.Errorf("identifier %s %s: %w", id.Scheme, id.Value, err)
		}
	}
	return nil
}

func provenance(ctx context.Context, q *dbq.Queries, kind string, id pgtype.UUID, field, provider string) error {
	ref := provider
	if _, err := q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
		EntityKind: kind, EntityID: id, FieldName: field, SourceKind: "provider", SourceRef: &ref,
	}); err != nil {
		return fmt.Errorf("record provenance of %s: %w", field, err)
	}
	return nil
}

func orNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// reverify takes back a match the rules would no longer make.
//
// The gap it closes: planOwned skips a work that already carries a
// provider id, so every rule added to the matcher would otherwise apply only to
// books matched after it. Without this an adoption would be the only decision
// here with no reverse.
//
// ONE RULE FOR BOTH DIRECTIONS. It asks exactly what planOwned asks of a new
// candidate, by calling the same method. Two spellings of "is this record
// acceptable" is how a matcher comes to hold a link it would refuse to make,
// which is this bug wearing a different hat.
//
// ABSENCE IS NOT EVIDENCE, and it decides most of the behaviour here:
//   - a record missing from the bibliography is unverifiable, not wrong. It may
//     be a record the provider retired, or one belonging to another author. The
//     match stays.
//   - a record stating no language is not out-of-language. InLanguage returns
//     true for an empty list, so the overwhelming majority of Hardcover records
//     — which say nothing — are never touched.
//
// It mutates `owned` in place, clearing the provider id of anything it
// releases, so the planOwned below sees the work as free. Detaching and then
// leaving the row saying it is still linked would make the pass do the work and
// discard the result.
func (s *Service) reverify(ctx context.Context, owned []dbq.ListOwnedWorksByAuthorRow,
	books []providers.CatalogueBook, rep *CatalogueReport) {
	if len(owned) == 0 || len(books) == 0 {
		return
	}
	byID := make(map[string]*providers.CatalogueBook, len(books))
	for i := range books {
		byID[books[i].ID] = &books[i]
	}
	for i := range owned {
		w := &owned[i]
		if w.ProviderID == "" {
			continue
		}
		rec, ok := byID[w.ProviderID]
		if !ok || rec.InLanguage(providers.CatalogueLanguage) {
			continue
		}
		if err := s.detach(ctx, w.WorkID); err != nil {
			// Logged and walked past, never fatal. A book left wrongly matched
			// is exactly where it was a minute ago; abandoning the run would
			// also abandon the bibliography this author came here for.
			s.log().Warn("enrich: could not take back a match",
				"work", db.UUIDString(w.WorkID), "record", w.ProviderID, "err", err)
			continue
		}
		s.log().Info("enrich: match taken back — the record is not in the reader's language",
			"work", db.UUIDString(w.WorkID), "record", w.ProviderID,
			"title", rec.Title, "languages", rec.Languages)
		w.ProviderID = ""
		rep.Detached++
	}
}

// detach un-matches one work, in its own transaction.
//
// Both statements or neither: a link dropped without its field stamps leaves a
// provider's title on a book nothing claims, which is worse than the wrong
// match — the next scan could not correct it either, because the stamp is what
// blocks a folder name from overwriting a provider's.
func (s *Service) detach(ctx context.Context, work pgtype.UUID) error {
	return s.inTx(ctx, func(q *dbq.Queries) error {
		if _, err := q.DetachWorkFromProvider(ctx, dbq.DetachWorkFromProviderParams{
			WorkID: work, ProviderCode: catalogueProvider,
		}); err != nil {
			return fmt.Errorf("unlink: %w", err)
		}
		if _, err := q.DropProviderProvenanceOfWork(ctx, dbq.DropProviderProvenanceOfWorkParams{
			WorkID: work, ProviderCode: catalogueProvider,
		}); err != nil {
			return fmt.Errorf("drop provenance: %w", err)
		}
		return nil
	})
}
