// Package adopt puts what a book's sidecar says back onto the record a scan
// built for the same files.
//
// THE MIGRATION CASE: fill in what the scan built. A tree moved to a new
// instance is scanned by the schedule before anyone presses anything, so its
// books are already catalogued — from their tags and folder names. What only
// the sidecar knows is lost in that: a person's corrections and locks, the
// spellings a merge joined (pen names), the Hardcover and other identifiers,
// the decision about which files are the book. This restores those, book by
// book, onto the edition holding the same files.
//
// THE HASHES ARE THE JOIN. A sidecar names its files by content hash, so a tree
// that was moved, renamed or re-filed still matches; a filename is never
// consulted.
//
// THE DATABASE WINS where it has an answer of its own. A book a person has
// already corrected here, a book the scan split or merged differently, a file
// the catalogue has not seen: each is refused with its reason and left exactly
// as it is. Only a book the engine built and nobody has touched takes the
// sidecar's word — the sidecar being FL's own statement, which outranks a tag.
//
// A DELIBERATE PRESS, never part of a scan, and it says what it would do before
// it does it: Run with apply false is the preview, and the press runs the same
// judgement and then acts on it.
package adopt

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/sidecar"
)

// Outcome is what happened, or would happen, to one book.
type Outcome string

const (
	// Adopted: the sidecar was put back onto the scan's record (or, in a
	// preview, would be).
	Adopted Outcome = "adopted"
	// Matched: the sidecar already describes the record its files are in, so
	// there is nothing to restore. Every book on an instance that wrote its own
	// sidecars reads this way, and so does every book after its adoption.
	Matched Outcome = "matched"
	// Refused: the catalogue has an answer of its own, or cannot be matched
	// with confidence. Why says which.
	Refused Outcome = "refused"
)

// Book is one sidecar's verdict.
type Book struct {
	Dir   string `json:"dir"`
	Title string `json:"title"`
	// EditionID is the catalogue's edition holding the files, when there is one.
	EditionID string  `json:"edition_id,omitempty"`
	Outcome   Outcome `json:"outcome"`
	Why       string  `json:"why,omitempty"`
	// Failed separates "the catalogue has its own answer" from "something
	// went wrong" — the second is worth a person's attention.
	Failed bool `json:"failed,omitempty"`
}

// Report is what a pass found, and in a press what it did.
type Report struct {
	// Applied is false for the preview.
	Applied bool `json:"applied"`
	// Sidecars is how many of ours were found beside catalogued files.
	Sidecars int `json:"sidecars"`
	Adopted  int `json:"adopted"`
	Matched  int `json:"matched"`
	Refused  int `json:"refused"`
	// NotOurs counts a metadata.opf some other program wrote. Only
	// Librarian's own record is restored from.
	NotOurs int `json:"not_ours"`
	// Books lists every adopted and refused book — matched ones are counted
	// only, since on a settled library they are all of them. Capped, with the
	// counts left exact.
	Books []Book `json:"books,omitempty"`
}

// maxBooks caps the named list so one library cannot return a response the
// size of its catalogue; the counts stay exact.
const maxBooks = 500

func (r *Report) note(b Book) {
	switch b.Outcome {
	case Adopted:
		r.Adopted++
	case Matched:
		r.Matched++
		return
	case Refused:
		r.Refused++
	}
	if len(r.Books) < maxBooks {
		r.Books = append(r.Books, b)
	}
}

// Run judges every sidecar beside a catalogued file and, when apply is set,
// adopts the ones it may.
//
// ONE BOOK'S TROUBLE IS NOT THE PASS'S, as with the sidecar pass that wrote
// them: each book is its own transaction and its own line in the report. Only
// failing to list the folders, or to ask which books hold a sidecar's files,
// ends the pass.
func Run(ctx context.Context, pool *pgxpool.Pool, apply bool, logger *slog.Logger) (Report, error) {
	if logger == nil {
		logger = slog.Default()
	}
	q := dbq.New(pool)
	dirs, err := q.ListAdoptionDirs(ctx)
	if err != nil {
		return Report{}, fmt.Errorf("adopt: list folders: %w", err)
	}

	rep := Report{Applied: apply}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		b, err := sidecar.Read(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case errors.Is(err, sidecar.ErrNotOurs):
			rep.NotOurs++
			continue
		case err != nil:
			rep.Sidecars++
			rep.note(Book{Dir: dir, Outcome: Refused, Failed: true, Why: "Could not read it: " + err.Error()})
			continue
		}
		rep.Sidecars++

		rows, err := q.ListAdoptionHolders(ctx, hashes(b))
		if err != nil {
			return rep, fmt.Errorf("adopt: which books hold %s: %w", dir, err)
		}
		ours, err := writtenHere(ctx, q, b.EditionID)
		if err != nil {
			return rep, fmt.Errorf("adopt: is %s this server's: %w", dir, err)
		}
		v := judge(b, rows, ours)
		out := Book{Dir: dir, Title: b.Title, Outcome: v.outcome, Why: v.why}
		if v.edition.Valid {
			out.EditionID = db.UUIDString(v.edition)
		}
		if apply && v.outcome == Adopted {
			if err := adoptOne(ctx, pool, b, v); err != nil {
				logger.Error("adopt: could not restore a book from its sidecar", "dir", dir, "err", err)
				out.Outcome, out.Failed, out.Why = Refused, true, "Could not restore it: "+err.Error()
			} else if err := (sidecar.Describer{Q: q}).Describe(ctx, v.edition); err != nil {
				// Restored, and the database is right; only the file beside the
				// book still names the old record. The next description pass
				// rewrites it, and until then a second press re-applies the same
				// values, which changes nothing.
				logger.Warn("adopt: restored a book but could not rewrite its sidecar", "dir", dir, "err", err)
			}
		}
		rep.note(out)
	}
	logger.Info("adopt: read the tree's sidecars", "applied", apply, "sidecars", rep.Sidecars,
		"adopted", rep.Adopted, "matched", rep.Matched, "refused", rep.Refused, "not_ours", rep.NotOurs)
	return rep, nil
}

// writtenHere is whether the sidecar names an edition in this database — one
// this server wrote rather than one a moved tree brought with it.
func writtenHere(ctx context.Context, q *dbq.Queries, editionID string) (bool, error) {
	var id pgtype.UUID
	if err := id.Scan(editionID); err != nil {
		return false, nil // not an id at all, so not one of ours
	}
	return q.EditionExists(ctx, id)
}

func hashes(b sidecar.Book) []string {
	out := make([]string, 0, len(b.Files))
	for _, f := range b.Files {
		out = append(out, f.ContentHash)
	}
	return out
}

// verdict is judge's answer: what to do, and what with.
type verdict struct {
	outcome  Outcome
	why      string
	grouping pgtype.UUID
	edition  pgtype.UUID
	// files maps each of the sidecar's hashes to the catalogue's file.
	files map[string]pgtype.UUID
}

func refuse(why string) verdict { return verdict{outcome: Refused, why: why} }

// holder is one book holding some of a sidecar's files.
type holder struct {
	row    dbq.ListAdoptionHoldersRow
	hashes map[string]bool
}

// judge decides one sidecar against what the catalogue holds. Pure, so every
// branch is a unit test rather than a fixture.
//
// ours says the sidecar names an edition of THIS database. A file regrouped
// into another edition after its sidecar was written leaves a sidecar naming
// the old edition, which may still exist. A server's own sidecar is never a
// migration's; when it disagrees with the catalogue it is stale, and the
// catalogue is right.
func judge(b sidecar.Book, rows []dbq.ListAdoptionHoldersRow, ours bool) verdict {
	want := map[string]bool{}
	for _, f := range b.Files {
		want[f.ContentHash] = true
	}
	if len(want) == 0 {
		return refuse("It lists no files.")
	}

	files := map[string]pgtype.UUID{}
	var holders []*holder // in the query's order, so the answer is deterministic
	byGrouping := map[[16]byte]*holder{}
	for _, r := range rows {
		files[r.ContentHash] = r.MediaFileID
		if !r.GroupingID.Valid {
			continue
		}
		h := byGrouping[r.GroupingID.Bytes]
		if h == nil {
			h = &holder{row: r, hashes: map[string]bool{}}
			byGrouping[r.GroupingID.Bytes] = h
			holders = append(holders, h)
		}
		h.hashes[r.ContentHash] = true
	}

	if missing := len(want) - len(files); missing > 0 {
		return refuse(fmt.Sprintf("%d of its %d files are not in the catalogue yet. Scan the library first.",
			missing, len(want)))
	}
	var whole *holder
	for _, h := range holders {
		if len(h.hashes) == len(want) {
			whole = h
			break
		}
	}
	switch {
	case whole == nil && len(holders) == 0:
		return refuse("The scan has not decided which book these files are yet.")
	case whole == nil:
		return refuse("The scan put these files in more than one book, so there is no one record to restore onto.")
	case int(whole.row.MemberCount) != len(want):
		return refuse("The scan's book holds other files besides these, so it is not the book this describes.")
	}

	v := verdict{grouping: whole.row.GroupingID, edition: whole.row.EditionID, files: files}
	switch {
	case db.UUIDString(whole.row.EditionID) == b.EditionID:
		v.outcome = Matched
	case ours:
		v.outcome, v.why = Refused, "This server wrote it about another of its own books, so it is out of date and the catalogue's record is kept."
	case whole.row.DecidedBy == "human" || whole.row.HandEdited:
		v.outcome, v.why = Refused, "A person has already corrected this book here, so the catalogue's record is kept."
	default:
		v.outcome = Adopted
	}
	return v
}

// adoptOne restores one sidecar onto its edition, in one transaction.
func adoptOne(ctx context.Context, pool *pgxpool.Pool, b sidecar.Book, v verdict) error {
	return db.InTx(ctx, pool, func(q *dbq.Queries) error { return restore(ctx, q, b, v) })
}

// restore writes the sidecar onto the edition v found.
//
// THE STRUCTURE IS RESTORED WHOLE: which files and in what order, every credit,
// every series, the identifiers. Those are what the sidecar exists to carry,
// and a tag-built guess has no claim beside FL's own statement.
//
// A FIELD'S VALUE ONLY WITH ITS ORIGIN. A title, a publisher, a date is written
// back when the sidecar records where it came from, and its provenance row is
// restored with it — so a person's locked correction comes back locked, and a
// provider's value comes back as the provider's, ranked as it was. A value the
// sidecar holds with no recorded origin is left as the scan read it: restoring
// it would claim knowledge the file does not have.
func restore(ctx context.Context, q *dbq.Queries, b sidecar.Book, v verdict) error {
	work, err := q.GetPrimaryWorkForEdition(ctx, v.edition)
	if err != nil {
		return fmt.Errorf("find the work: %w", err)
	}
	if err := q.AdoptGroupingDecision(ctx, v.grouping); err != nil {
		return fmt.Errorf("confirm the grouping: %w", err)
	}
	for _, f := range b.Files {
		if err := q.AddGroupingMember(ctx, dbq.AddGroupingMemberParams{
			GroupingID: v.grouping, MediaFileID: v.files[f.ContentHash],
			Ordinal: int32(f.Ordinal), Role: role(f.Role),
		}); err != nil {
			return fmt.Errorf("place %s: %w", f.Name, err)
		}
	}
	if err := restorePeople(ctx, q, b.People, work, v.edition); err != nil {
		return err
	}
	if err := q.ClearWorkSeriesAll(ctx, work); err != nil {
		return fmt.Errorf("clear series: %w", err)
	}
	for _, s := range b.Series {
		if err := ingest.PlaceInSeries(ctx, q, work, s.Name, s.Position); err != nil {
			return err
		}
	}
	for _, id := range b.Identifiers {
		if err := restoreIdentifier(ctx, q, id, work, v.edition); err != nil {
			return err
		}
	}
	for _, f := range b.Provenance {
		restored, err := restoreField(ctx, q, b, f, work, v.edition)
		if err != nil {
			return fmt.Errorf("restore %s %s: %w", f.Entity, f.Field, err)
		}
		if !restored {
			continue
		}
		entity := work
		if f.Entity == "edition" {
			entity = v.edition
		}
		if err := q.RestoreFieldProvenance(ctx, dbq.RestoreFieldProvenanceParams{
			EntityKind: f.Entity, EntityID: entity, FieldName: f.Field, SourceKind: f.Source,
			SourceRef: text(f.Ref), Locked: f.Locked, SetAt: timestamp(f.SetAt),
		}); err != nil {
			return fmt.Errorf("record where %s came from: %w", f.Field, err)
		}
	}
	return nil
}

// restorePeople replaces every credit with the sidecar's, each on the side it
// came from, and puts back the spellings a merge joined to each person.
//
// THE ALIASES GO IN AS EACH PERSON IS FOUND, not in a second pass, so a later
// sidecar naming the same author by a retired spelling finds them through the
// alias (UpsertPersonByName consults it) instead of making a second person.
//
// No people at all leaves the credits as the scan made them: a book with
// nobody credited is a sidecar that knew nothing, not a statement that nobody
// wrote it.
func restorePeople(ctx context.Context, q *dbq.Queries, people []sidecar.Person, work, edition pgtype.UUID) error {
	if len(people) == 0 {
		return nil
	}
	if err := q.ClearWorkContributorsForAdopt(ctx, work); err != nil {
		return fmt.Errorf("clear the work's credits: %w", err)
	}
	if err := q.ClearEditionContributorsForAdopt(ctx, edition); err != nil {
		return fmt.Errorf("clear the edition's credits: %w", err)
	}
	for _, p := range people {
		id, err := ingest.PersonByName(ctx, q, p.Name)
		if err != nil {
			return err
		}
		for _, aka := range p.AlsoKnownAs {
			// Zero rows means a third person already holds that spelling as an
			// alias; that is theirs to settle by merging, and the book is still
			// credited right.
			if _, err := q.AddPersonAlias(ctx, dbq.AddPersonAliasParams{
				PersonID: id, Name: aka, SortName: grouping.NormalizePerson(aka),
			}); err != nil {
				return fmt.Errorf("restore %q as %s: %w", aka, p.Name, err)
			}
		}
		if p.Scope == "edition" {
			err = q.AddEditionContributor(ctx, dbq.AddEditionContributorParams{
				EditionID: edition, PersonID: id, Role: p.Role, Ordinal: int32(p.Ordinal)})
		} else {
			err = q.AddWorkContributor(ctx, dbq.AddWorkContributorParams{
				WorkID: work, PersonID: id, Role: p.Role, Ordinal: int32(p.Ordinal)})
		}
		if err != nil {
			return fmt.Errorf("credit %s as %s: %w", p.Name, p.Role, err)
		}
	}
	return nil
}

// restoreIdentifier adds one identifier on its side. An edition identifier
// another edition already owns is left with its owner: two books claiming one
// id is a question the catalogue settles, not one a restore decides.
func restoreIdentifier(ctx context.Context, q *dbq.Queries, id sidecar.Identifier, work, edition pgtype.UUID) error {
	if id.Scope == "edition" {
		if _, err := q.AddEditionIdentifier(ctx, dbq.AddEditionIdentifierParams{
			EditionID: edition, Scheme: id.Scheme, Value: id.Value}); err != nil {
			return fmt.Errorf("identifier %s: %w", id.Scheme, err)
		}
		return nil
	}
	if err := q.AddWorkIdentifier(ctx, dbq.AddWorkIdentifierParams{
		WorkID: work, Scheme: id.Scheme, Value: id.Value}); err != nil {
		return fmt.Errorf("identifier %s: %w", id.Scheme, err)
	}
	return nil
}

// restoreField writes one field's value back, reporting whether the field is
// one the sidecar carries a value for. Authors, narrators and series are the
// credits and series restored above, so only their origin is left to record.
// A field whose value is not in the sidecar — a cover, a chapter list — is
// not restored, and neither is its origin: a "locked by a person" row over the
// scan's cover would protect the wrong picture.
func restoreField(ctx context.Context, q *dbq.Queries, b sidecar.Book, f sidecar.Field, work, edition pgtype.UUID) (bool, error) {
	switch f.Entity + "/" + f.Field {
	case "work/authors", "work/series", "edition/narrators":
		return true, nil
	case "work/title":
		if strings.TrimSpace(b.Title) == "" {
			return false, nil
		}
		return true, q.SetWorkTitle(ctx, dbq.SetWorkTitleParams{
			WorkID: work, Title: b.Title, SortTitle: grouping.NormalizeTitle(b.Title)})
	case "work/subtitle":
		return true, q.SetWorkSubtitle(ctx, dbq.SetWorkSubtitleParams{WorkID: work, Subtitle: text(b.Subtitle)})
	case "work/description":
		return true, q.SetWorkDescription(ctx, dbq.SetWorkDescriptionParams{
			WorkID: work, Description: text(b.Description)})
	case "work/original_publication_date":
		return true, q.SetWorkFirstPublishedForAdopt(ctx, dbq.SetWorkFirstPublishedForAdoptParams{
			WorkID: work, OriginalPublicationDate: date(b.FirstPublished)})
	case "work/language":
		return true, q.SetWorkLanguageForAdopt(ctx, dbq.SetWorkLanguageForAdoptParams{
			WorkID: work, Language: text(b.Language)})
	case "edition/language":
		return true, q.SetEditionLanguageForAdopt(ctx, dbq.SetEditionLanguageForAdoptParams{
			EditionID: edition, Language: text(b.Language)})
	case "edition/publisher":
		return true, q.SetEditionPublisher(ctx, dbq.SetEditionPublisherParams{
			EditionID: edition, Publisher: text(b.Publisher)})
	case "edition/release_date":
		return true, q.SetEditionReleaseDate(ctx, dbq.SetEditionReleaseDateParams{
			EditionID: edition, ReleaseDate: date(b.Released)})
	case "edition/runtime", "edition/runtime_seconds":
		var runtime *int32
		if b.RuntimeSeconds > 0 {
			r := int32(b.RuntimeSeconds)
			runtime = &r
		}
		return true, q.SetEditionRuntime(ctx, dbq.SetEditionRuntimeParams{
			EditionID: edition, RuntimeSeconds: runtime})
	}
	return false, nil
}

// role is a file's role, defaulting as the column does: an older sidecar, or
// a content file, omits it.
func role(r string) string {
	if r == "" {
		return "content"
	}
	return r
}

// text is a nullable text column's value: "" is NULL.
func text(s string) *string {
	return pointer.NonZero(strings.TrimSpace(s))
}

// date parses the sidecar's YYYY-MM-DD; anything else is no date.
func date(s string) pgtype.Date {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: t, Valid: true}
}

// timestamp parses set_at; an absent or unreadable one becomes now, in SQL.
func timestamp(s string) pgtype.Timestamptz {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t, Valid: true}
}
