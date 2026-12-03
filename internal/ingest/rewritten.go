package ingest

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// supersedeRewritten folds files that were rewritten in place back into the
// books they already belonged to, and removes the second book a rewrite made.
//
// WHY IT IS NEEDED. content_hash is a file's identity, and a retag changes it without
// touching the audio. When EVERY file of a book is retagged, no hash in its
// folder matches anything, existingGrouping reports the folder unknown, and
// Stage A founds a second book beside the first. The old rows keep their paths
// and can never be seen again: files that look vanished, all still on disk,
// and the book listed twice. A PARTIAL rewrite is not a problem —
// one surviving hash finds the book — so only a whole book retagged at once
// shows it. Tagging tools do exactly that.
//
// ONE PASS, AFTER THE WALK, for both halves. Only once every folder
// has been scanned is "not seen by this scan" true of a row, and that is the
// half of the evidence a single directory cannot supply: a byte-identical copy
// in a folder not yet reached would otherwise read as rewritten. The same pass
// therefore prevents a new duplicate (founded minutes earlier in Stage A) and
// heals one an earlier scan left behind, because on disk the two are the same
// shape. See ListRewrittenMediaFiles for why acting on it is safe.
//
// What happens, per rewritten file and then per book:
//
//  1. the new row takes the old row's place in every book, at its ordinal and
//     in its role;
//  2. the old row is deleted — a catalogue row whose bytes exist nowhere, never
//     a file;
//  3. two books now made of exactly the same files are one book recorded twice,
//     so the copy goes. Which one is a judgement about PEOPLE, not files — see
//     survivorBook. No card: nobody can give a better answer than "these are
//     the same files", and asking would be asking a person to confirm a fact.
//
// Returns the groupings removed, mapped to the one that survived, so Stage B
// re-points any pair naming them exactly as it does after an automatic merge.
func (r Runner) supersedeRewritten(ctx context.Context) (map[pgtype.UUID]pgtype.UUID, []DirectoryError) {
	absorbed := map[pgtype.UUID]pgtype.UUID{}
	if !r.SeenSince.Valid {
		// Without the scan's start there is no "unseen by this scan", and
		// guessing one from the application's clock would compare it against
		// the database's. A hand-built Runner simply does not heal.
		return absorbed, nil
	}

	var pairs []dbq.ListRewrittenMediaFilesRow
	if err := r.inTx(ctx, func(q *dbq.Queries) error {
		var err error
		pairs, err = q.ListRewrittenMediaFiles(ctx, dbq.ListRewrittenMediaFilesParams{
			RootFolderID: r.Target.RootFolderID, SeenSince: r.SeenSince,
		})
		return err
	}); err != nil {
		return absorbed, []DirectoryError{{Dir: rewrittenDir, Err: fmt.Errorf("find rewritten files: %w", err)}}
	}
	if len(pairs) == 0 {
		return absorbed, nil
	}

	var errs []DirectoryError
	// One old row can pair with more than one new row only when two folders
	// held it and both were rewritten differently. It carries into each; the
	// delete after the first is what the rest then find already done.
	byOld := map[pgtype.UUID][]pgtype.UUID{}
	var olds, news []pgtype.UUID
	for _, p := range pairs {
		if _, ok := byOld[p.OldID]; !ok {
			olds = append(olds, p.OldID)
		}
		byOld[p.OldID] = append(byOld[p.OldID], p.NewID)
		news = append(news, p.NewID)
	}
	for _, old := range olds {
		err := r.inTx(ctx, func(q *dbq.Queries) error {
			for _, n := range byOld[old] {
				if err := q.CarryGroupingMembership(ctx, dbq.CarryGroupingMembershipParams{
					OldID: old, NewID: n,
				}); err != nil {
					return fmt.Errorf("carry membership: %w", err)
				}
			}
			return q.DeleteMediaFile(ctx, old)
		})
		if err != nil {
			errs = append(errs, DirectoryError{Dir: rewrittenDir, Err: err})
		}
	}

	// Books, once every file has moved. Asked per new row because that is where
	// a duplicate shows — it belongs to both — and deduplicated by grouping so a
	// five-file book is merged once, not five times.
	merged := map[pgtype.UUID]bool{}
	for _, n := range news {
		err := r.inTx(ctx, func(q *dbq.Queries) error {
			books, err := q.ListBooksHoldingMediaFile(ctx, n)
			if err != nil {
				return fmt.Errorf("list books: %w", err)
			}
			for i := 0; i < len(books); i++ {
				for j := i + 1; j < len(books); j++ {
					a, b := books[i], books[j]
					if merged[a.GroupingID] || merged[b.GroupingID] {
						continue
					}
					same, err := q.GroupingsHoldTheSameFiles(ctx, dbq.GroupingsHoldTheSameFilesParams{
						LeftID: a.GroupingID, RightID: b.GroupingID,
					})
					if err != nil {
						return fmt.Errorf("compare books: %w", err)
					}
					if !same {
						continue
					}
					keep, drop, ok := survivorBook(a, b)
					if !ok {
						// Both carry somebody's place. Removing either loses it,
						// and moving positions between editions is not a thing a
						// scan should learn to do on its own. Left as two books and
						// logged — rare enough to name in a log line, not a card.
						r.log().Warn("ingest: a rewritten book is recorded twice and both copies are being read; left as two",
							"kept", a.EditionID, "other", b.EditionID)
						continue
					}
					removed, err := removeCopy(ctx, q, keep, drop)
					if err != nil {
						return err
					}
					if !removed {
						continue
					}
					merged[drop.GroupingID] = true
					absorbed[drop.GroupingID] = keep.GroupingID
					r.log().Info("ingest: a book rewritten in place was recorded twice; removed the copy",
						"kept", keep.EditionID, "removed", drop.EditionID)
				}
			}
			return nil
		})
		if err != nil {
			errs = append(errs, DirectoryError{Dir: rewrittenDir, Err: err})
		}
	}
	return absorbed, errs
}

// rewrittenDir names this pass in a scan's error list, where every other entry
// names a folder. The pass works across folders, so it names itself.
const rewrittenDir = "(files rewritten in place)"

// survivorBook picks which of two identical book records to keep.
//
// WHAT PEOPLE ATTACHED, THEN WHAT THEY CORRECTED, THEN WHO DECIDED, THEN AGE,
// and the order is the point:
//
//   - A reading position, bookmark, highlight or finished record lives on an
//     edition and cascades with it. The copy nobody is reading goes, whichever
//     it is. When both are being read, nothing goes (ok=false).
//   - A title, series, author or cover a person set or locked lives on that
//     record too, and no scan can re-derive it. The copy carrying the
//     correction stays. When both carry one, nothing goes: a duplicate book on
//     the shelf is visible and fixable, a correction deleted without a trace
//     is neither.
//   - A book a person decided carries their answer, and the copy a scan founded
//     carries none.
//   - Otherwise the OLDER record: it is the one field locks, chosen covers and
//     every earlier scan's decisions hang off, and the newer one is the
//     duplicate a rewrite made.
func survivorBook(a, b dbq.ListBooksHoldingMediaFileRow) (keep, drop dbq.ListBooksHoldingMediaFileRow, ok bool) {
	switch {
	case a.UserRows > 0 && b.UserRows > 0:
		return a, b, false
	case a.UserRows > 0:
		return a, b, true
	case b.UserRows > 0:
		return b, a, true
	case a.HandEdited && b.HandEdited:
		return a, b, false
	case a.HandEdited != b.HandEdited:
		if a.HandEdited {
			return a, b, true
		}
		return b, a, true
	case a.DecidedByHuman != b.DecidedByHuman:
		if a.DecidedByHuman {
			return a, b, true
		}
		return b, a, true
	case b.EditionCreatedAt.Time.Before(a.EditionCreatedAt.Time):
		return b, a, true
	default:
		return a, b, true
	}
}

// removeCopy deletes the duplicate record and the work it leaves behind.
//
// Applier.removeEdition is the one way an edition is removed, and it refuses one
// somebody is reading — a second guard behind survivorBook rather than a
// replacement for it.
func removeCopy(ctx context.Context, q *dbq.Queries, keep, drop dbq.ListBooksHoldingMediaFileRow) (bool, error) {
	work, err := q.GetPrimaryWorkForEdition(ctx, drop.EditionID)
	if err != nil && !NoRows(err) {
		return false, fmt.Errorf("load work: %w", err)
	}
	if _, err := (&Applier{Q: q}).removeEdition(ctx, keep.GroupingID, drop.GroupingID); err != nil {
		if errors.Is(err, ErrHasUserData) {
			// Somebody started reading it since survivorBook looked.
			return false, nil
		}
		return false, fmt.Errorf("remove copy: %w", err)
	}
	if work.Valid {
		if err := q.DeleteOrphanedWork(ctx, work); err != nil {
			return false, fmt.Errorf("drop orphaned work: %w", err)
		}
	}
	return true, nil
}

// inTx runs fn in one transaction, bounded by the runner's timeout.
func (r Runner) inTx(ctx context.Context, fn func(*dbq.Queries) error) error {
	ctx, cancel := context.WithTimeout(ctx, r.txTimeout())
	defer cancel()
	return db.InTx(ctx, r.Pool, fn)
}
