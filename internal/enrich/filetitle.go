package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// The card a book gets when its own file names a different book than the
// record it was matched to. Its own kind, so it is counted and withdrawn apart
// from the adoption's holds.
const (
	mismatchKind  = "catalogue_mismatch"
	fieldFileBook = "catalogue_file_title"
)

// FileTitleReport is one run's check of the shelf against its files.
type FileTitleReport struct {
	Checked int `json:"checked"`
	// Raised is books whose file names another book, by the same author, than
	// their record: the card is open for each.
	Raised int `json:"raised"`
	// Unread is books whose file could not be opened or named no title or no
	// author — no witness, so nothing concluded either way.
	Unread int `json:"unread"`
	// Kept is books a person already looked at and dismissed the card on.
	Kept int `json:"kept"`
	// Reread is books whose file names another book the catalogue holds by
	// the same author: taken off the record and read again, no card.
	Reread int `json:"reread"`
	// Rematched is books whose file AND folder both name another author and
	// another book than their record: taken off it and looked up again, no card.
	Rematched int    `json:"rematched"`
	Error     string `json:"error,omitempty"`
}

// storeCode is a title that is a store's code for the book rather than its
// name — "B0FAKE0014 EBOK", an ISBN — which is what a file carries when the
// shop wrote the metadata. Quisante and South Sea Tales carry these on the
// shelf, and their records are BETTER than their files, so a code is no
// witness.
var storeCode = regexp.MustCompile(`(?i)^(B0[0-9A-Z]{8}|\d{9}[\dX]|\d{13})(\s+[A-Z]{2,5})?$`)

// CheckFileTitles raises a card on each matched book whose own content file
// names a different book than its record, by the same author.
//
// THE FUSED-RECORD DETECTOR: an EPUB whose OPF says The Oakdale Affair,
// catalogued as The Lost Princess. Both are Edgar Rice Burroughs, so no author
// comparison can see it. A record like that is fused before it arrives: a
// metadata.json carrying one book's title and ISBN with the series of the real
// book, and nothing stored ties that series to the book it came from. The file
// is the one place the right answer survives.
//
// A CARD, NOT A CORRECTION. A title comparison is unsound on its own: it cannot
// tell a series name, a subtitle or a translation from another book. A
// containment test (grouping.TitlesContradict), the same-author requirement and
// the store-code rule remove the known false readings, but the live count
// decides whether it may act — until then a person reads each card, and "Read
// it again", on the card itself, is the one press that answers it. Not "take
// back the match" and "look it up again": that lookup titles the book from its
// folder, and a folder named after the wrong record sends it straight back
// there (Beyond Thirty, Vol. 2).
//
// A DISMISSAL STICKS for as long as the file says the same thing: the card is
// raised again only if the file's title changes. A card whose book has come
// to agree — re-matched, or the file replaced — is withdrawn.
func (s *Service) CheckFileTitles(ctx context.Context) FileTitleReport {
	var rep FileTitleReport
	rows, err := s.Q.ListMatchedBooksForFileCheck(ctx, catalogueProvider)
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			rep.Error = ctx.Err().Error()
			return rep
		}
		rep.Checked++
		w, err := scanner.Embedded(r.CurrentPath)
		if err != nil || !namesTitleAndAuthor(w) {
			rep.Unread++
			// A file that opens and names no book is no witness for a card an
			// older rule raised on it — "Sherlock Holmes, Book 18". One
			// that cannot be opened says nothing either way: a share not
			// mounted is not the file changing its story.
			if err == nil {
				s.withdrawMismatch(ctx, r.EditionID)
			}
			continue
		}
		if matchedTheWrongBook(w, r.CurrentPath, r.Title, r.Authors) {
			s.withdrawMismatch(ctx, r.EditionID)
			if err := s.RematchMisidentified(ctx, r.EditionID, w.Authors); err != nil {
				s.log().Warn("enrich: could not take a wrongly matched book off its record",
					"edition", r.EditionID, "err", err)
				continue
			}
			s.log().Info("enrich: a book's own file and folder name another book — taken off its record and looked up again",
				"edition", r.EditionID, "was", r.Title, "file_says", w.Title)
			rep.Rematched++
			continue
		}
		if !namesAnotherBookBySameAuthor(w, r.Title, r.Series, r.Authors) {
			s.withdrawMismatch(ctx, r.EditionID)
			continue
		}
		if s.mismatchDismissed(ctx, r.EditionID, w.Title) {
			rep.Kept++
			continue
		}
		// A card raised again is written whole (RaiseMetadataAlert updates
		// its detail in place), so one already tried carries its mark on.
		cameBack, tried := s.readAgainTried(ctx, r, w.Title)
		if !tried && s.catalogueHoldsFileBook(ctx, r, w) {
			back, err := s.rereadUnattended(ctx, r.EditionID)
			switch {
			case err != nil && !errors.Is(err, ErrNotLookedUp):
				// The card, then: a person can press what this could not.
				s.log().Warn("enrich: could not read again a book whose file names another catalogued book",
					"edition", r.EditionID, "err", err)
			case grouping.TitlesContradict(grouping.ParseName(w.Title).Title, back.Title):
				// THE LOOKUP CAME BACK, as it can in practice:
				// The Oakdale Affair's EPUB carries The Lost Princess's ISBN, so
				// the lookup after the move matched The Lost Princess again. Read
				// again on every pass, it would churn the record for ever —
				// so the card opens, marked as tried, and this is not pressed
				// again while the file says the same thing.
				cameBack = back.Title
			default:
				rep.Reread++
				continue
			}
		}
		if err := s.raiseMismatch(ctx, r, w, cameBack); err != nil {
			s.log().Warn("enrich: could not card a book whose file names another book",
				"edition", r.EditionID, "err", err)
			continue
		}
		rep.Raised++
	}
	return rep
}

// namesTitleAndAuthor is whether a file is a witness at all. A title that is
// only a series and a place in it — The Land of Mist' file says "Sherlock Holmes,
// Book 18" — names a position, not a book, and is no witness either.
func namesTitleAndAuthor(w scanner.Witness) bool {
	t := strings.TrimSpace(w.Title)
	_, position := grouping.SeriesPosition(t)
	return t != "" && !storeCode.MatchString(t) && !position && len(w.Authors) > 0
}

// matchedTheWrongBook is when the catalogue matched another book, said by two
// witnesses that cannot both be innocent: the book's own file names a
// different author AND a different title than its record, and no folder on
// the book's path names any of the record's authors.
//
// EACH ALONE HAS AN INNOCENT READING. A different author is a pen name, or the
// narrator an audio rip calls its artist; a different title is a series name,
// a subtitle or a translation; a folder is wherever the program that filed it
// put it. A file disagreeing on both, in a folder that agrees with the file
// rather than the record, is describing another book: an EPUB of Twenty Years
// After by Alexandre Dumas, catalogued as The Hunting of the Snark, filed
// under Alexandre Dumas.
//
// Nothing is concluded from a file that names nobody or no title: silence is
// no witness.
func matchedTheWrongBook(w scanner.Witness, path, title string, authors []string) bool {
	if len(w.Authors) == 0 || strings.TrimSpace(w.Title) == "" {
		return false
	}
	if _, same := grouping.SharedPerson(w.Authors, authors); same {
		return false
	}
	if !grouping.TitlesContradict(w.Title, title) {
		return false
	}
	return !folderNamesAnAuthor(path, authors)
}

// folderNamesAnAuthor is whether any folder on a file's path is one of the
// authors — by grouping.SamePerson, so "Burroughs, Edgar Rice" and "Edgar Rice
// Burroughs" agree. Every folder rather than the one under the library root,
// because the root is not on the row and a library's own folders above the
// books are never a person's name.
func folderNamesAnAuthor(path string, authors []string) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		seg := filepath.Base(dir)
		for _, a := range authors {
			if seg != "" && grouping.SamePerson(seg, a) {
				return true
			}
		}
		if parent := filepath.Dir(dir); parent == dir {
			return false
		}
	}
}

// namesAnotherBookBySameAuthor is the finding: the file credits one of the
// record's authors, and names a book the record's title contradicts —
// grouping.TitlesContradict, not TitleAgreement, whose matcher's strictness
// cards dozens of decorated titles. A different author is
// matchedTheWrongBook's case.
//
// A FILE TITLED BY THE RECORD'S SERIES names the series, not another book:
// Kilmeny of the Orchard's and Emily Climbs' audio albums both say
// "Emily of New Moon", the series both records are in: two cards, both false.
func namesAnotherBookBySameAuthor(w scanner.Witness, title, series string, authors []string) bool {
	if _, same := grouping.SharedPerson(w.Authors, authors); !same || namesThatVolume(w.Title, title) {
		return false
	}
	if key := grouping.NormalizeTitle(series); key != "" && grouping.NormalizeTitle(w.Title) == key {
		return false
	}
	// EVERY READING of the file's title must disagree. Calibre exports state
	// "Rohmer, Sax - Fu Manchu 01 - Sunrise"; read without its author and
	// series it is "Sunrise", which is "Sun Rise" spelled shut, and reading
	// it whole would raise a card for every such file.
	for _, t := range grouping.FileTitleReadings(w.Title, w.Authors) {
		if !grouping.TitlesContradict(t, title) || grouping.NormalizeTitle(t) == grouping.NormalizeTitle(title) {
			return false
		}
	}
	return true
}

// namesThatVolume is a record titled by its place in a series and a file that
// gives the volume its own title under that series: "Tales of the
// Polar Seas, Volume 2" and "Doctor Ox and Other Stories: The Dead City & The Dark
// Earth Below" are one book, said two ways. Only the "Series: Title" form —
// "Beyond Thirty (Prose Version)" against "Beyond Thirty, Vol. 2" is the novel the
// graphic volumes were drawn from, and still a card.
func namesThatVolume(file, record string) bool {
	series, ok := grouping.SeriesPosition(record)
	if !ok {
		return false
	}
	head, _, found := strings.Cut(file, ":")
	if !found {
		head, _, found = strings.Cut(file, " - ")
	}
	return found && grouping.NormalizeTitle(head) == grouping.NormalizeTitle(series)
}

// catalogueHoldsFileBook is when the file is surely right and the card would
// only ask a person to press Read again: the file's own title, cleaned of its
// edition words as Reread cleans it, IS a book the catalogue holds by one of
// the record's authors: The Purchase of the North Pole under Ralph 124C 41+, Children of the
// Nameless under The Lost Princess, and The Woman in White under Utopia (one book,
// renamed). Not the file's series-led tail: "South Sea Tales 00 - After the
// Coup" in a one-file "South Sea Tales Extras" may be the story or the set, and
// stays a person's to say.
//
// Never over a person: not a card they dismissed (checked before this), and
// not a book whose Hardcover link they picked — that pick is their word on
// what the book is.
func (s *Service) catalogueHoldsFileBook(ctx context.Context, r dbq.ListMatchedBooksForFileCheckRow, w scanner.Witness) bool {
	title := strings.TrimSpace(grouping.ParseName(w.Title).Title)
	key := grouping.NormalizeTitle(title)
	if key == "" || key == grouping.NormalizeTitle(r.Title) {
		return false
	}
	if link, err := s.Q.GetHardcoverLink(ctx, r.EditionID); err == nil && link.ChosenBy.Valid {
		return false
	}
	books, err := s.Q.CatalogueBooksTitled(ctx, []string{key})
	if err != nil {
		return false
	}
	for _, b := range books {
		if _, ok := grouping.SharedPerson(b.Authors, r.Authors); ok {
			return true
		}
	}
	return false
}

// raiseMismatch opens the card. cameBack is the record an automatic read
// again was looked up as, when it came back to a title the file contradicts:
// the card then says so, and carries the file's title as tried.
func (s *Service) raiseMismatch(ctx context.Context, r dbq.ListMatchedBooksForFileCheckRow, w scanner.Witness, cameBack string) error {
	msg := fmt.Sprintf("This book's own file says it is %q, but it is catalogued as %q — the same author, "+
		"a different book. If the file is right, press Read it again: the copy leaves that record and is "+
		"looked up from its own files, and an ISBN tying it to the record is set aside. If the record "+
		"is right, dismiss this.",
		w.Title, r.Title)
	fields := map[string]string{"source": "catalogue", "file_title": w.Title, "record_title": r.Title}
	if cameBack != "" {
		msg = fmt.Sprintf("This book's own file says it is %q. It was read again from its own files, and the "+
			"lookup came back to %q — the file's identifiers point there. If they are one book under two "+
			"titles, dismiss this. If not, press Read it again: a person's press sets aside the identifiers "+
			"that point at %q and looks the copy up by its own title.",
			w.Title, cameBack, cameBack)
		fields["record_title"], fields["read_again"] = cameBack, w.Title
	}
	fields["message"] = msg
	detail, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	_, err = s.Q.RaiseMetadataAlert(ctx, dbq.RaiseMetadataAlertParams{
		LibraryID: r.LibraryID, EntityKind: "edition", EntityID: r.EditionID,
		FieldName: fieldFileBook, Kind: mismatchKind, Severity: "warning", Detail: detail,
	})
	return err
}

func (s *Service) withdrawMismatch(ctx context.Context, edition pgtype.UUID) {
	if _, err := s.Q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
		EntityKind: "edition", EntityID: edition, FieldName: fieldFileBook, Kind: mismatchKind,
	}); err != nil {
		s.log().Warn("enrich: could not withdraw a file-title card", "err", err)
	}
}

// readAgainTried is whether an automatic read again has already come back
// from this file's title — on any card for the book, open or closed — so it
// is not pressed again until the file says something else; and the record it
// came back to, for the card raised in its place.
func (s *Service) readAgainTried(ctx context.Context, r dbq.ListMatchedBooksForFileCheckRow, fileTitle string) (string, bool) {
	alerts, err := s.Q.ListAlertsForEntity(ctx, dbq.ListAlertsForEntityParams{EntityKind: "edition", EntityID: r.EditionID})
	if err != nil {
		return "", true // unknown: the card, not another move
	}
	for _, a := range alerts {
		if a.Kind != mismatchKind || a.FieldName != fieldFileBook {
			continue
		}
		var d struct {
			ReadAgain   string `json:"read_again"`
			RecordTitle string `json:"record_title"`
		}
		if json.Unmarshal(a.Detail, &d) == nil && d.ReadAgain == fileTitle {
			if d.RecordTitle == "" {
				d.RecordTitle = r.Title
			}
			return d.RecordTitle, true
		}
	}
	return "", false
}

// mismatchDismissed is whether a person has already dismissed this card while
// the file said what it says now.
func (s *Service) mismatchDismissed(ctx context.Context, edition pgtype.UUID, fileTitle string) bool {
	alerts, err := s.Q.ListAlertsForEntity(ctx, dbq.ListAlertsForEntityParams{EntityKind: "edition", EntityID: edition})
	if err != nil {
		return false
	}
	for _, a := range alerts {
		if a.Kind != mismatchKind || a.FieldName != fieldFileBook || a.Resolution == nil || *a.Resolution != "dismissed" {
			continue
		}
		var d struct {
			FileTitle string `json:"file_title"`
		}
		if json.Unmarshal(a.Detail, &d) == nil && d.FileTitle == fileTitle {
			return true
		}
	}
	return false
}
