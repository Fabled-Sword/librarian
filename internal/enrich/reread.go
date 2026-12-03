package enrich

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// ErrNothingToReadFrom refuses a book whose own files name no author: a work
// with no author is one nothing can match, so taking the copy off its record
// would leave it nowhere.
var ErrNothingToReadFrom = errors.New("the book's own files do not name its author")

// ErrNotLookedUp is a copy taken off its record that the lookup after could
// not place: off the wrong record, which was the harm, and left for the next
// automatic pass to look up.
var ErrNotLookedUp = errors.New("read again, but looking it up failed")

// Reread takes a copy off the record it is catalogued as and reads it again
// from its own files: rather than fixing a wrong record by hand, let the system
// make it the right way (two The Outlaw of Torn audiobooks catalogued as L. M. Montgomery's
// Rilla of Ingleside, say).
//
// NOT A DELETE, though that is what it looks like from outside. The edition
// stays — its files, its grouping, and every reader's place, bookmarks and
// highlights, which all hang off the edition — and only what it was TOLD it is
// goes: it moves onto a new work titled from its own folder and credited to
// the authors its own files name (RematchMisidentified's move), and is
// then looked up as the scheduled pass would.
//
// And what would pull it back: its Hardcover link, which named the record's
// book and would go on sending the reader's progress there as that book.
//
// The record it leaves STAYS while another copy holds it, and goes when it was
// nothing but this copy's mistake.
//
// The caller has checked the person may manage the book's library; userID is
// asked again by the Hardcover clear, which carries its own ACL.
func (s *Service) Reread(ctx context.Context, editionID, userID pgtype.UUID) (Rematch, error) {
	return s.reread(ctx, editionID, userID, func(q *dbq.Queries) error {
		_, err := q.ClearHardcoverLink(ctx, dbq.ClearHardcoverLinkParams{EditionID: editionID, UserID: userID})
		return err
	})
}

// rereadUnattended is Reread pressed by the file-title check itself,
// when the file names another book the catalogue holds by the same author.
// No person, so no ACL: the link goes as ForgetHardcoverLinks forgets one —
// and the check never comes here for a book whose link a person picked.
//
// It keeps the copy's identifiers and refuses no record: a file's title
// against its own ISBN is a disagreement the engine does not settle alone
// (The Oakdale Affair carries The Lost Princess's ISBN). The card it opens says
// so, and a person's press settles it.
func (s *Service) rereadUnattended(ctx context.Context, editionID pgtype.UUID) (Rematch, error) {
	return s.reread(ctx, editionID, pgtype.UUID{}, func(q *dbq.Queries) error {
		return q.ForgetHardcoverLinks(ctx, []pgtype.UUID{editionID})
	})
}

// by is the person who pressed it; zero when the file-title check did.
func (s *Service) reread(ctx context.Context, editionID, by pgtype.UUID, forgetLink func(*dbq.Queries) error) (Rematch, error) {
	files, err := bookFiles(ctx, s.Q, editionID)
	if err != nil {
		return Rematch{}, fmt.Errorf("read the book: %w", err)
	}
	fileTitle, names := ownWitness(files)
	if len(names) == 0 {
		return Rematch{}, ErrNothingToReadFrom
	}
	// THE FILE'S TITLE when it names another book than the folder does.
	// The live case: `L. M. Montgomery/Rilla of Ingleside/Rilla of Ingleside.mobi`
	// is The Outlaw of Torn by Edgar Rice Burroughs inside — the folder is the mislabel,
	// and a title taken from it made "Rilla of Ingleside by Edgar Rice Burroughs",
	// which is neither book and which nothing can ever match. Otherwise the
	// folder's, which is the cleaner of two names for one book: an audiobook's
	// album reads "The Outlaw of Torn: Tenth Anniversary Edition (1 of 2)".
	//
	// AND THE FILE'S when a person pressed it and the folder only repeats the
	// record they refused: a folder named after the record a book is matched
	// to, as some programs name them, so "Beyond Thirty, Vol. 2/" says nothing
	// about the prose novel inside but what the wrong match said.
	title, ok := s.filedTitle(ctx, editionID)
	fromFile := fileTitle != "" && (!ok || grouping.TitlesContradict(fileTitle, title) ||
		by.Valid && s.folderRepeatsRecord(ctx, editionID, title))
	if fromFile {
		title = fileTitle
	} else if !ok {
		return Rematch{}, fmt.Errorf("the book's folder does not give it a title")
	}

	var setAside []string
	if err := s.inTx(ctx, func(q *dbq.Queries) error {
		old, err := ownWork(ctx, q, editionID, title, names)
		if err != nil {
			return err
		}
		// A PERSON HAS SAID "NOT THAT BOOK", and two things would
		// otherwise undo it: an identifier the record shares, which the lookup
		// pairs on first, and the record's title, which a folder named after
		// it still wears. The first is set aside; the second is
		// answered by remembering the record itself as refused for this copy.
		if by.Valid {
			if err := q.RefuseRecord(ctx, dbq.RefuseRecordParams{
				EditionID: editionID, RefusedBy: by, WorkID: old, ProviderCode: catalogueProvider,
			}); err != nil {
				return fmt.Errorf("remember the record as refused: %w", err)
			}
			if setAside, err = setAsideIdentifiers(ctx, q, editionID, old); err != nil {
				return err
			}
		}
		if fromFile {
			// Stamped as the file's, so it reads as the file's word and not
			// the folder's to anything that asks where the title came from.
			work, err := q.GetPrimaryWorkForEdition(ctx, editionID)
			if err != nil {
				return fmt.Errorf("find the new work: %w", err)
			}
			ref := "content-file"
			if _, err := q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
				EntityKind: "work", EntityID: work, FieldName: "title",
				SourceKind: "filetag", SourceRef: &ref,
			}); err != nil {
				return fmt.Errorf("record where the title came from: %w", err)
			}
		}
		if err := forgetLink(q); err != nil {
			return fmt.Errorf("forget the Hardcover link: %w", err)
		}
		// Guarded in SQL: a work another edition holds stays.
		if err := q.DeleteBareDiscWork(ctx, old); err != nil {
			return fmt.Errorf("drop the record this copy made: %w", err)
		}
		if err := q.DropProvenanceOfRemovedWork(ctx, old); err != nil {
			return fmt.Errorf("drop that record's provenance: %w", err)
		}
		return nil
	}); err != nil {
		return Rematch{}, err
	}
	// The card that asked this question is answered: the copy is off
	// the record its file contradicted. Withdrawn here rather than left for the
	// next file-title check, so the press empties the card at once.
	s.withdrawMismatch(ctx, editionID)

	// Without restating the folder's title, which would undo the file's.
	r, err := s.rematchBook(ctx, editionID, false)
	if err != nil {
		// Off the wrong record, which was the harm; the lookup is what the
		// next automatic pass does anyway. Reported, not undone.
		return Rematch{Title: title, SetAside: setAside}, fmt.Errorf("%w: %w", ErrNotLookedUp, err)
	}
	r.SetAside = setAside
	s.log().Info("enrich: a book was read again from its own files",
		"edition", editionID, "title", r.Title, "outcome", r.Outcome, "authors_due", r.AuthorsDue,
		"identifiers_set_aside", setAside)
	return r, nil
}

// folderRepeatsRecord is whether a folder's title is the record's own: no
// contradiction between them, so the folder is the match's word, not the
// files'.
func (s *Service) folderRepeatsRecord(ctx context.Context, editionID pgtype.UUID, folder string) bool {
	work, err := s.Q.GetPrimaryWorkForEdition(ctx, editionID)
	if err != nil {
		return false
	}
	row, err := s.Q.GetWorkAwaitingCatalogue(ctx, dbq.GetWorkAwaitingCatalogueParams{
		WorkID: work, ProviderCode: catalogueProvider,
	})
	if err != nil || !row.Matched {
		return false
	}
	return !grouping.TitlesContradict(folder, row.Title)
}

// setAsideIdentifiers takes from the copy every ISBN and ASIN that ties it to
// the record it is leaving, and records each as another book's.
//
// The lookup after pairs on identifiers before titles, so one left in place
// sends the copy straight back. Beyond Thirty (Prose Version) held Beyond Thirty,
// Vol. 2's ISBN — from a metadata.json another tool wrote beside it, not the
// EPUB — and a person's "Read it again" put it back on Vol. 2. Children of the
// Nameless's own EPUB carries The Lost Princess's ISBN: a file can be wrong about its
// identifier as well as a sidecar, so where it came from does not matter. A
// person has said this copy is not that book, and an identifier saying it is
// has been answered.
//
// The verdict is what keeps it gone: the next scan reads the same sidecar or
// file, and IdentifierRefused is what tells it not to claim the value again.
func setAsideIdentifiers(ctx context.Context, q *dbq.Queries, editionID, record pgtype.UUID) ([]string, error) {
	ids, err := q.EditionIdentifiersNamingWork(ctx, dbq.EditionIdentifiersNamingWorkParams{
		EditionID: editionID, WorkID: record,
	})
	if err != nil {
		return nil, fmt.Errorf("read the identifiers naming the record: %w", err)
	}
	var out []string
	for _, id := range ids {
		var book *int32
		if id.HardcoverBook != 0 {
			book = &id.HardcoverBook
		}
		if err := q.RecordIdentifierVerdict(ctx, dbq.RecordIdentifierVerdictParams{
			EditionID: editionID, Scheme: id.Scheme, Value: id.Value,
			Verdict: "another_book", HardcoverBook: book,
		}); err != nil {
			return nil, fmt.Errorf("record %s %s as the record's: %w", id.Scheme, id.Value, err)
		}
		if err := q.DropEditionIdentifier(ctx, dbq.DropEditionIdentifierParams{
			EditionID: editionID, Scheme: id.Scheme, Value: id.Value,
		}); err != nil {
			return nil, fmt.Errorf("set aside %s %s: %w", id.Scheme, id.Value, err)
		}
		out = append(out, id.Value)
	}
	return out, nil
}

// ownWitness is what a book's own files say it is: the first content file's
// title, cleaned of part and edition decoration, and who wrote it — its tags,
// and failing those the folder's metadata.json. An audiobook's tags often name
// nobody — a GraphicAudio MP3 carries the book in its album and nothing in its
// artist — and the sidecar beside it does. The title is never the sidecar's:
// it describes the folder, which is the thing in question.
func ownWitness(files []bookFile) (string, []string) {
	first := -1
	for i, f := range files {
		if f.Role == "content" && (first < 0 || f.Ordinal < files[first].Ordinal) {
			first = i
		}
	}
	if first < 0 {
		return "", nil
	}
	path := files[first].CurrentPath
	var raw []string
	title := ""
	if w, err := scanner.Embedded(path); err == nil {
		raw = w.Authors
		title = strings.TrimSpace(grouping.ParseName(w.Title).Title)
	}
	if len(raw) == 0 {
		if sc, err := scanner.ReadSidecar(filepath.Join(filepath.Dir(path), "metadata.json")); err == nil && sc != nil {
			raw = sc.Authors
		}
	}
	var names []string
	for _, a := range raw {
		if a = strings.TrimSpace(a); a != "" {
			names = append(names, a)
		}
	}
	return title, names
}

// bookFile is one member of a book's grouping, as ownWitness reads it.
type bookFile struct {
	CurrentPath string
	Role        string
	Ordinal     int32
}

// bookFiles is every member file of an edition's grouping. A book with no
// grouping has no files to read, which ownWitness reports as no witness.
func bookFiles(ctx context.Context, q *dbq.Queries, editionID pgtype.UUID) ([]bookFile, error) {
	g, err := q.GetGroupingForEdition(ctx, editionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	members, err := q.ListGroupingMembers(ctx, g.ID)
	if err != nil {
		return nil, err
	}
	out := make([]bookFile, 0, len(members))
	for _, m := range members {
		out = append(out, bookFile{CurrentPath: m.MediaFile.CurrentPath, Role: m.Role, Ordinal: m.Ordinal})
	}
	return out, nil
}
