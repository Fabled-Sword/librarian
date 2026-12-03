package editions

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A BOOK HELD TWICE INSIDE ONE EDITION.
//
// The pair rule above compares editions, so it never sees two copies of one
// recording that share a single edition: `The Moon Maid/3 - … (2016)`
// and `…/10 - … (2016)`, 38 tracks each, the same audio under different tags,
// every position in the book taken twice, so the reader would play each
// track twice.
//
// The catalogue answers it without touching the disk: the earlier copy is the
// book's content and the later copy stays in the book as 'duplicate', which
// playback skips, so the book plays once. Only on evidence a person would
// accept: each folder holds a whole copy, positions for positions, and every
// position's copies are ONE RECORDING by the fingerprint of their audio with
// the tags left out. Anything less and both stay as they are. Either way the
// book is listed in Settings → Maintenance, because the second copy on disk
// is the owner's to remove in the program that filed it.

// A COPY THE MERGE MARKED 'duplicate' IS THE SAME SHAPE. A `same`
// reconciliation appends the second copy's files as 'duplicate', numbered after
// the book's own, so no position is taken twice and the pass would never see
// it, leaving the book "spread across more than one folder". Positions are
// therefore
// compared by their order within each folder, not by the number the merge
// gave them; the fingerprint of every position still has to match.

// Member is one content file of a book that takes a position twice, or a
// file the book holds as a duplicate of itself.
type Member struct {
	ID            pgtype.UUID
	Ordinal       int32
	Role          string
	Dir           string
	FirstSeen     time.Time
	AudioStream   string
	Paths         []string
	HeldElsewhere bool
}

// JudgeHeldTwice decides which folder's copy stays and which go, or why both
// must stay. why is "" exactly when keep and drop are the answer.
func JudgeHeldTwice(members []Member) (keep string, drop []string, why string) {
	byDir := map[string]map[int32]Member{}
	firstSeen := map[string]time.Time{}
	for _, m := range members {
		copyOf := byDir[m.Dir]
		if copyOf == nil {
			copyOf = map[int32]Member{}
			byDir[m.Dir] = copyOf
		}
		if _, twice := copyOf[m.Ordinal]; twice {
			return "", nil, fmt.Sprintf(
				"%q holds position %d twice, so it is not one whole copy", m.Dir, m.Ordinal)
		}
		copyOf[m.Ordinal] = m
		if t, ok := firstSeen[m.Dir]; !ok || m.FirstSeen.Before(t) {
			firstSeen[m.Dir] = m.FirstSeen
		}
	}
	if len(byDir) < 2 {
		return "", nil, "the repeated positions are all in one folder"
	}

	dirs := make([]string, 0, len(byDir))
	for d := range byDir {
		dirs = append(dirs, d)
	}
	// THE FIRST KEPT WINS: the folder first seen, and on a tie the name, so the
	// answer is the same on every pass.
	slices.SortFunc(dirs, func(a, b string) int {
		if c := firstSeen[a].Compare(firstSeen[b]); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})

	kept := inOrder(byDir[dirs[0]])
	for _, d := range dirs[1:] {
		other := inOrder(byDir[d])
		if len(other) != len(kept) {
			return "", nil, fmt.Sprintf("%q holds %d positions and %q holds %d, so they are not two whole copies",
				dirs[0], len(kept), d, len(other))
		}
		for pos, k := range kept {
			o := other[pos]
			if k.AudioStream == "" || o.AudioStream == "" {
				return "", nil, fmt.Sprintf("position %d has no audio fingerprint to compare", pos)
			}
			if k.AudioStream != o.AudioStream {
				return "", nil, fmt.Sprintf("position %d is a different recording in %q and %q", pos, dirs[0], d)
			}
		}
	}
	return dirs[0], dirs[1:], ""
}

// inOrder is one folder's copy, position by position: its files by the
// ordinal the book gives them, which a merge offsets but never reorders.
func inOrder(copyOf map[int32]Member) []Member {
	out := make([]Member, 0, len(copyOf))
	for _, m := range copyOf {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b Member) int { return cmp.Compare(a.Ordinal, b.Ordinal) })
	return out
}

// HeldWithin is one book that holds its own recording twice, and how the rule
// judged it.
type HeldWithin struct {
	Edition pgtype.UUID
	Title   string
	// Keep is the folder whose copy is the book; Later the folders whose
	// copies are not. Both empty when Why says the copies cannot be told apart.
	Keep  string
	Later []string
	// Why is "" when Keep and Later are the answer, and otherwise says why
	// both copies stand.
	Why      string
	grouping pgtype.UUID
	members  []Member
}

// CopiesWithin is every audiobook of one library that takes a position twice,
// judged. It reads the catalogue and changes nothing.
func CopiesWithin(ctx context.Context, q *dbq.Queries, libraryID pgtype.UUID) ([]HeldWithin, error) {
	books, err := q.ListEditionsHeldTwice(ctx, libraryID)
	if err != nil {
		return nil, fmt.Errorf("list books held twice: %w", err)
	}
	out := make([]HeldWithin, 0, len(books))
	for _, b := range books {
		rows, err := q.ListHeldTwiceMembers(ctx, b.GroupingID)
		if err != nil {
			return out, fmt.Errorf("read %s: %w", b.Title, err)
		}
		members := make([]Member, len(rows))
		for i, r := range rows {
			members[i] = Member{
				ID: r.MediaFileID, Ordinal: r.Ordinal, Role: r.Role, Dir: filepath.Dir(r.CurrentPath),
				FirstSeen: r.FirstSeen.Time, AudioStream: r.AudioStream,
				Paths: r.Paths, HeldElsewhere: r.HeldElsewhere,
			}
		}
		keep, later, why := JudgeHeldTwice(members)
		out = append(out, HeldWithin{Edition: b.EditionID, Title: b.Title, Keep: keep, Later: later, Why: why,
			grouping: b.GroupingID, members: members})
	}
	return out, nil
}

// SettleCopiesWithin makes every book of one library that holds its own
// recording twice play once: the later copy is marked 'duplicate', the copy
// that stays is the content. Catalogue rows only; no file is touched. A book
// whose copy that would stay is not on disk is left as it is, so the book is
// never pointed at files that cannot be played.
func SettleCopiesWithin(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, libraryID pgtype.UUID) (Pass, error) {
	var out Pass
	books, err := CopiesWithin(ctx, dbq.New(pool), libraryID)
	if err != nil {
		return out, err
	}
	for _, b := range books {
		edition := db.UUIDString(b.Edition)
		if b.Why != "" {
			out.Left++
			continue
		}
		var keepPaths [][]string
		var later, promote []pgtype.UUID
		for _, m := range b.members {
			switch {
			case m.Dir == b.Keep:
				keepPaths = append(keepPaths, m.Paths)
				if m.Role != "content" {
					promote = append(promote, m.ID)
				}
			case slices.Contains(b.Later, m.Dir) && m.Role != "duplicate":
				later = append(later, m.ID)
			}
		}
		if len(later) == 0 && len(promote) == 0 {
			continue
		}
		if missing := missingPath(keepPaths); missing != "" {
			out.Left++
			logger.Warn("scan: left a book holding its recording twice as it is, because the copy that would play is not on disk",
				"title", b.Title, "edition", edition, "keep", b.Keep, "missing", missing)
			continue
		}
		if err := db.InTx(ctx, pool, func(tq *dbq.Queries) error {
			return playOnce(ctx, tq, b.grouping, later, promote)
		}); err != nil {
			logger.Error("scan: could not settle a book holding its recording twice",
				"title", b.Title, "edition", edition, "err", err)
			continue
		}
		out.Settled++
		logger.Info("scan: a book holding its recording twice now plays one copy; both stay on disk",
			"title", b.Title, "edition", edition, "plays", b.Keep, "duplicate", b.Later)
	}
	return out, nil
}

// playOnce marks the later copy 'duplicate' and the copy that stays 'content'.
func playOnce(ctx context.Context, tq *dbq.Queries, grouping pgtype.UUID, later, promote []pgtype.UUID) error {
	if len(later) > 0 {
		if _, err := tq.MarkGroupingMembersDuplicate(ctx, dbq.MarkGroupingMembersDuplicateParams{
			GroupingID: grouping, MediaFileIds: later,
		}); err != nil {
			return fmt.Errorf("mark the later copy: %w", err)
		}
	}
	if len(promote) > 0 {
		if _, err := tq.MakeGroupingMembersContent(ctx, dbq.MakeGroupingMembersContentParams{
			GroupingID: grouping, MediaFileIds: promote,
		}); err != nil {
			return fmt.Errorf("make the copy that stays the book: %w", err)
		}
	}
	return nil
}
