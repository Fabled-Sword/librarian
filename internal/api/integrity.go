package api

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/editions"
	"github.com/Fabled-Sword/librarian/internal/forget"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// integrityNamedLimit is how many findings one check names. The count is
// always the whole number; this bounds only the list.
//
// Fifty because the list is for clicking into, not for reading end to end: the
// first few examples are what show a defect's shape, and a check that has found
// four thousand books wants the erase below it rather than a longer page.
const integrityNamedLimit = 50

type integrityBook struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Library string `json:"library"`
	// False when the book has no work. GetEditionForUser needs one to open a
	// book, so a link would lead to "No such book".
	HasPage bool `json:"has_page"`
}

// integrityFinding is one thing a check found: a book, or for a review pair
// the two books the pair names.
type integrityFinding struct {
	Books []integrityBook `json:"books"`
	// Paths is for a finding whose subject is the DISK rather than a book —
	// one payload written under several names. The paths are the actionable
	// half there: "two of your folders hold the same bytes" is answered by
	// going and looking at those folders, and a book title cannot say which
	// ones. Absent on every check whose findings are books.
	Paths []string `json:"paths,omitempty"`
	// Note says what the server found out about a path finding that the path
	// alone cannot — whether the file is still on disk, and whether any book
	// holds it. Absent where a finding needs no qualifying.
	Note string `json:"note,omitempty"`
}

type integrityCheck struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Means string `json:"means"`
	// Housekeeping marks a check that reports a FACT about the disk rather
	// than a defect the scanner left behind.
	//
	// The distinction is load-bearing in the UI, not decorative. The card used
	// to promise that every number should be zero, which is true of a defect
	// and false of housekeeping: a library's contents genuinely live
	// under more than one folder name, so a housekeeping check counted as a
	// defect would sit permanently non-zero and "Nothing wrong found" could
	// never be shown again. A number that can never reach zero is the kind of
	// false alarm that teaches an operator to stop reading the page.
	Housekeeping bool `json:"housekeeping"`
	// Every finding, named or not.
	Count    int                `json:"count"`
	Findings []integrityFinding `json:"findings"`
	// Findings entirely in libraries the caller cannot see. Counted rather
	// than named: the check is a question about the engine, but the titles
	// belong to the library, and library_access decides who reads those.
	Hidden int `json:"hidden"`
	// Action is the one thing that can be done about what a check found, when
	// there is one. Server-named like the rest of the check, so the client
	// keeps no list of which checks have a button.
	Action *integrityAction `json:"action,omitempty"`
}

// integrityAction is a press offered beside a check's findings.
type integrityAction struct {
	Label string `json:"label"`
	// Confirm is the sentence shown before the press takes effect.
	Confirm  string `json:"confirm"`
	Endpoint string `json:"endpoint"`
}

type integrityReport struct {
	Checks []integrityCheck `json:"checks"`
}

// rawFinding is what a check returns before any of it is named.
//
// EITHER editions OR paths, and one type carrying both rather than a second
// finder function on the def: the runner resolves editions to titles through
// library_access and passes paths through, so a second mechanism would mean two
// places deciding what a finding is and two places to keep the ACL correct.
type rawFinding struct {
	editions []pgtype.UUID
	paths    []string
	note     string
}

type integrityDef struct {
	key, name, means string
	housekeeping     bool
	action           *integrityAction
	find             func(context.Context, *dbq.Queries) ([]rawFinding, error)
}

// forgetGoneAction is the press offered beside both checks it clears: the files
// the last scan did not find, and the books with no files.
var forgetGoneAction = &integrityAction{
	Label: "Forget copies and files that are gone",
	Confirm: "Every file of each copy is checked on disk first. A copy goes only when all of its files are gone; " +
		"one that is still there, or cannot be checked, stays, and nothing goes while a library folder looks unmounted. " +
		"A copy that holds no file at all goes too. A reader's place is kept for when a copy " +
		"comes back. A file that is part of no book goes when it is gone. Nothing on disk is touched. " +
		"Every scan that finishes does this on its own; this is for not waiting for the next one.",
	Endpoint: forgetGoneEndpoint,
}

// The checks, in the order the tab shows them.
//
// ONE list, and the wording lives in it. The client renders whatever checks
// arrive and keeps no keys of its own — the same lesson as the dismiss route,
// where a second copy of the vocabulary in the client drifted and 400'd — so
// adding a check here is the whole change.
var integrityChecks = []integrityDef{
	{
		key:   "books_in_two_libraries",
		name:  "Books filed in two libraries",
		means: "A book whose files sit under another library's folder. It shows in one library while its files are read from the other.",
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			ids, err := q.FindGroupingsSpanningLibraries(ctx)
			return eachAlone(ids), err
		},
	},
	{
		key:   "books_without_a_work",
		name:  "Books with no work",
		means: "A book the scanner started creating and never finished. Without a work it has no title or authors to show, and no page to open.",
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			rows, err := q.ListEditionsWithoutPrimaryWork(ctx)
			ids := make([]pgtype.UUID, len(rows))
			for i, row := range rows {
				ids[i] = row.Edition.ID
			}
			return eachAlone(ids), err
		},
	},
	{
		key:  "one_grouping_claimed_across_two_libraries",
		name: "One file grouping claimed across two libraries",
		means: "Two books in different libraries have been called the same files, or one part of the other. " +
			"An ebook and an audiobook of one book are one work with two editions, which is normal and is not " +
			"this — this is a claim that the two are one set of FILES, and confirming it would absorb one " +
			"book's files into the other and remove it. Pairs merely proposed as variants of each other are " +
			"the engine working and are not counted.",
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			rows, err := q.ListReconciliationsSpanningLibraries(ctx)
			pairs := make([]rawFinding, len(rows))
			for i, row := range rows {
				// TWO SENTENCES, because the rows are two different things: one
				// is damage already done, the other a question that would do it
				// if somebody says yes. Reporting both in one voice would hide
				// which of them needs undoing rather than answering.
				note := "Still unanswered — answering yes would absorb one book's files into the other and remove it."
				if row.Settled {
					note = "Already answered yes. One of these two books has had its files taken into the other."
				}
				pairs[i] = rawFinding{
					editions: []pgtype.UUID{row.LeftEditionID, row.RightEditionID},
					note:     note,
				}
			}
			return pairs, err
		},
	},
	{
		key:  "contents_in_several_folders",
		name: "One file under several folder names",
		means: "The same bytes are filed in more than one folder. content_hash is unique, so they are ONE book with one file — " +
			"which means the other folder names promise books that are not on disk. Usually the program that filed them " +
			"wrote the same file twice; nothing here is broken, and nothing is removed for you. Removing a copy in the " +
			"program that filed it clears it from this list at the next scan.",
		// HOUSEKEEPING, and this is the whole reason the flag exists. It was a
		// `duplicate_content` card in the review queue and it should never have
		// been: a review card asks a question a person answers, and there is no
		// answer to give here — only a download to go and look at. Contents
		// spanning different folders are common, so these were unanswerable
		// cards.
		housekeeping: true,
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			rows, err := q.ListContentsFiledInSeveralFolders(ctx)
			out := make([]rawFinding, len(rows))
			for i, row := range rows {
				out[i] = rawFinding{paths: row.Paths}
			}
			return out, err
		},
	},
	{
		key:  "books_held_twice",
		name: "Books held twice",
		means: "One book held twice in one format: two editions the duplicate rule judges the same book, or one audiobook " +
			"holding a whole second copy of its own recording in another folder. The second plays only once — the copy " +
			"catalogued first is the one that plays — and both stay on disk. Remove the copy you do not want in the program " +
			"that filed it; a pair marked unsure may be two real editions.",
		// HOUSEKEEPING: a fact about what is on disk, which only its owner can
		// change. The right count is whatever the owner chooses to keep.
		housekeeping: true,
		find:         findHeldTwice,
	},
	{
		key:  "files_no_book_holds",
		name: "Files no book holds",
		means: "Files the scan found that are part of no book: usually a second copy of a book in a format it already has, " +
			"which the scan keeps out of the book so it shows once. They stay on disk. Remove one in the program that filed " +
			"it, or leave it; nothing here changes the shelf.",
		housekeeping: true,
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			rows, err := q.ListFilesNoBookHolds(ctx)
			out := make([]rawFinding, len(rows))
			for i, row := range rows {
				out[i] = rawFinding{paths: []string{row.CurrentPath}}
			}
			return out, err
		},
	},
	{
		key:  "files_the_last_scan_did_not_find",
		name: "Files the last scan did not find",
		means: "Files the catalogue knows about that the most recent completed scan of their folder did not come across. " +
			"Each says whether it is still on disk: gone means it was moved or removed outside the app; still there " +
			"means the scan passed over it without marking it seen. Nothing is removed from the catalogue for you.",
		// HOUSEKEEPING: a fact about the disk. A scan reports these as a bare
		// `vanished` count, and an audiobook library could carry several of
		// them after a full rescan with no way to learn which files were meant —
		// while every book file was on disk. A number nobody can
		// look into is not a report.
		housekeeping: true,
		// The report said which files were gone and nothing could act on it,
		// so a book whose folder was deleted stayed on the shelf, and a
		// file of no book stayed listed for ever.
		action: forgetGoneAction,
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			rows, err := q.ListFilesMissedByLatestScan(ctx)
			out := make([]rawFinding, len(rows))
			for i, row := range rows {
				out[i] = rawFinding{
					paths: []string{row.CurrentPath},
					note:  missedFileNote(onDisk(row.CurrentPath), row.InABook),
				}
			}
			return out, err
		},
	},
	{
		key:  "books_with_no_files",
		name: "Books with no files",
		means: "Books on the shelf that hold no file at all, so there is nothing to open. A scan leaves one behind when it " +
			"moves a book's last file to the book it belongs to. The book still shows, and can be offered as \"another " +
			"edition?\" of the book that took its file. Nothing on disk is involved.",
		// Not housekeeping: the engine left these behind, and the right count is zero.
		action: forgetGoneAction,
		find: func(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
			rows, err := q.ListBooksWithNoFiles(ctx)
			ids := make([]pgtype.UUID, len(rows))
			for i, row := range rows {
				ids[i] = row.EditionID
			}
			return eachAlone(ids), err
		},
	},
}

// The disk check is internal/forget's, so the report and the step that acts on
// it cannot disagree about what "gone" means.
type diskState = forget.DiskState

const (
	diskPresent = forget.Present
	diskGone    = forget.Gone
)

var onDisk = forget.OnDisk

// missedFileNote is the sentence beside a file the last scan did not find.
//
// Both halves decide what the operator does next, so both are said. A file
// still on disk is not missing at all — the scan passed over it — while a file
// that is gone was moved or deleted outside the app. And a file no book holds
// cannot be reached from any book page, which is why it would otherwise go
// unseen.
func missedFileNote(state diskState, inABook bool) string {
	book := "not part of any book"
	if inABook {
		book = "part of a book"
	}
	switch state {
	case diskPresent:
		return "Still on disk (" + book + ") — the scan passed over it without marking it seen."
	case diskGone:
		return "No longer on disk (" + book + ")."
	default:
		return "Could not be checked on disk (" + book + ")."
	}
}

// eachAlone makes every edition its own finding.
func eachAlone(ids []pgtype.UUID) []rawFinding {
	out := make([]rawFinding, len(ids))
	for i, id := range ids {
		out[i] = rawFinding{editions: []pgtype.UUID{id}}
	}
	return out
}

// findingKey is what a finding sorts by.
//
// Not `Books[0].Title` directly: a path finding has no books at all, and
// indexing it panicked the whole report. A check whose subject is the disk
// sorts by its first path, which is the only name it has.
func findingKey(f integrityFinding) string {
	if len(f.Books) > 0 {
		return strings.ToLower(f.Books[0].Title)
	}
	if len(f.Paths) > 0 {
		return strings.ToLower(f.Paths[0])
	}
	return ""
}

// handleIntegrityReport runs the catalogue checks and names what they find.
//
// On demand rather than on a schedule: these are whole-catalogue joins that
// should find nothing, and the one moment anyone wants the answer is while
// looking at the tab.
func (s *service) handleIntegrityReport(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}

	found := make([][]rawFinding, len(integrityChecks))
	var every []pgtype.UUID
	for i, def := range integrityChecks {
		groups, err := def.find(r.Context(), s.q)
		if err != nil {
			httpx.WriteInternal(w, r, s.logger, "api: catalogue check "+def.key, err)
			return
		}
		found[i] = groups
		for _, g := range groups {
			every = append(every, g.editions...)
		}
	}

	// One lookup for every check's books, rather than one per check: the
	// usual answer is three empty lists, and the query is the same either way.
	visible := map[string]integrityBook{}
	if len(every) > 0 {
		rows, err := s.q.ListEditionSummariesForUser(r.Context(), dbq.ListEditionSummariesForUserParams{
			UserID:     user.ID,
			EditionIds: every,
		})
		if err != nil {
			httpx.WriteInternal(w, r, s.logger, "api: name catalogue check findings", err)
			return
		}
		for _, row := range rows {
			visible[db.UUIDString(row.ID)] = integrityBook{
				ID:      db.UUIDString(row.ID),
				Title:   row.DisplayTitle,
				Library: row.LibraryName,
				HasPage: row.HasPage,
			}
		}
	}

	report := integrityReport{Checks: make([]integrityCheck, 0, len(integrityChecks))}
	for i, def := range integrityChecks {
		check := integrityCheck{
			Key:          def.key,
			Name:         def.name,
			Means:        def.means,
			Housekeeping: def.housekeeping,
			Count:        len(found[i]),
			Findings:     []integrityFinding{},
		}
		if len(found[i]) > 0 {
			check.Action = def.action
		}
		for _, group := range found[i] {
			// PATHS ARE NOT SCOPED, and that is a decision rather than an
			// oversight. This whole /maintenance route is behind RequireAdmin,
			// and the button beside this one erases the entire catalogue — so a
			// caller who can read this page can already do far more than learn
			// where files sit. A path also carries no library to scope BY:
			// content_hash is unique, so one payload filed under two libraries'
			// folders is one row belonging to both.
			if len(group.paths) > 0 {
				check.Findings = append(check.Findings, integrityFinding{
					Books: []integrityBook{},
					Paths: group.paths,
					Note:  group.note,
				})
				continue
			}
			// A pair with one side in a library the caller cannot see is
			// still named by the side they can: that half is theirs to know
			// about, and the other half stays unnamed.
			// NOTE CARRIED HERE TOO, as on the paths branch above. Without it a
			// note written by one of these finders is silently dropped, which
			// two tests catch by asserting on a sentence that would never
			// arrived.
			finding := integrityFinding{Books: []integrityBook{}, Note: group.note}
			for _, id := range group.editions {
				if b, ok := visible[db.UUIDString(id)]; ok {
					finding.Books = append(finding.Books, b)
				}
			}
			if len(finding.Books) == 0 {
				check.Hidden++
				continue
			}
			check.Findings = append(check.Findings, finding)
		}
		// By title, so the fifty named are the same fifty on every visit.
		// None of the queries orders its rows, and a list that reshuffles on
		// "Check again" reads as a list that changed.
		sort.SliceStable(check.Findings, func(a, b int) bool {
			return findingKey(check.Findings[a]) < findingKey(check.Findings[b])
		})
		if len(check.Findings) > integrityNamedLimit {
			check.Findings = check.Findings[:integrityNamedLimit]
		}
		report.Checks = append(report.Checks, check)
	}

	httpx.WriteJSON(w, http.StatusOK, report)
}

// findHeldTwice is every book held twice in every library: pairs of editions
// first, earlier copy first, then books holding their own recording twice.
// It reads the catalogue and changes nothing.
func findHeldTwice(ctx context.Context, q *dbq.Queries) ([]rawFinding, error) {
	roots, err := q.ListAllRootFolders(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[[16]byte]bool{}
	var out []rawFinding
	for _, r := range roots {
		if seen[r.LibraryID.Bytes] {
			continue
		}
		seen[r.LibraryID.Bytes] = true
		pairs, err := editions.HeldTwice(ctx, q, r.LibraryID)
		if err != nil {
			return out, err
		}
		for _, p := range pairs {
			note := "The first is the copy usually kept, because " + p.Why + "."
			if p.Unsure {
				note = "Unsure: " + p.Why
			}
			out = append(out, rawFinding{editions: []pgtype.UUID{p.Keep, p.Other}, note: note})
		}
		within, err := editions.CopiesWithin(ctx, q, r.LibraryID)
		if err != nil {
			return out, err
		}
		for _, w := range within {
			note := "Holds its recording twice; it plays the copy in " + w.Keep + "."
			if w.Why != "" {
				note = "Holds two copies in one book: " + w.Why
			}
			out = append(out, rawFinding{editions: []pgtype.UUID{w.Edition}, note: note})
		}
	}
	return out, nil
}
