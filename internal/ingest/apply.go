package ingest

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// ErrHasUserData is returned when a merge would remove an edition somebody is
// reading.
//
// A merge is a CATALOGUING decision. It must never take a person's place in a
// book with it, and four tables cascade off editions that would do exactly
// that. The caller decides what to do — migrate the position, or leave the
// pair unresolved — because neither answer belongs to a scanner.
var ErrHasUserData = errors.New("edition carries reading positions, bookmarks, highlights or finished history")

// Applier acts on a settled reconciliation.
//
// Separate from Ingester because the two do opposite things: the ingester adds
// what it found, the applier removes and joins what a decision settled. Keeping
// them apart means a scan can never accidentally invoke a merge.
type Applier struct {
	Q ApplyQuerier
}

// ApplyQuerier is the slice of dbq applying a resolution needs.
type ApplyQuerier interface {
	GetReconciliation(context.Context, pgtype.UUID) (dbq.GroupingReconciliation, error)
	GetEditionForGrouping(context.Context, pgtype.UUID) (dbq.GetEditionForGroupingRow, error)
	GetPrimaryWorkForEdition(context.Context, pgtype.UUID) (pgtype.UUID, error)
	MaxGroupingOrdinal(context.Context, pgtype.UUID) (int32, error)
	AbsorbGroupingMembers(context.Context, dbq.AbsorbGroupingMembersParams) error
	CountUserDataForEdition(context.Context, pgtype.UUID) (int64, error)
	CarryOpenFlagsToEdition(context.Context, dbq.CarryOpenFlagsToEditionParams) error
	DeleteEdition(context.Context, pgtype.UUID) error
	RepointEditionWork(context.Context, dbq.RepointEditionWorkParams) error
	// The losing work's values and their stamps, moved onto the survivor
	// before the orphan is dropped.
	CarryWorkFieldsToSurvivor(context.Context, dbq.CarryWorkFieldsToSurvivorParams) (int64, error)
	CarryWorkProvenanceToSurvivor(context.Context, dbq.CarryWorkProvenanceToSurvivorParams) error
	// The losing work, once it holds no edition.
	DeleteOrphanedWork(context.Context, pgtype.UUID) error
	ResolveReconciliation(context.Context, dbq.ResolveReconciliationParams) (dbq.GroupingReconciliation, error)
}

// Applied describes what a resolution did.
type Applied struct {
	ReconciliationID pgtype.UUID
	Resolution       grouping.Relation
	KeptGrouping     pgtype.UUID
	RemovedEdition   pgtype.UUID
	MembersAbsorbed  bool
	AlreadySettled   bool
}

// Apply settles a reconciliation and carries out what it means.
//
//	same     the loser's files join the survivor as role 'duplicate' and its
//	         edition is removed. The FILES stay on disk and stay recorded —
//	         nothing here deletes audio, ever.
//	part_of  the loser's files join the survivor as 'content', appended after
//	         its last ordinal, and its edition is removed. This is a JOIN, not
//	         a deduplication: dropping one side would discard half a book.
//	variant  both editions stay. The loser's edition is repointed at the
//	         survivor's work, so two recordings of one book stop being two
//	         books.
//	distinct nothing but the record that somebody said so.
//
// `keep` names the surviving grouping and must be one side of the pair. The
// caller chooses because for `part_of` the order is meaning — part 1 before
// part 2 — and no rule the scanner has access to can infer intent.
func (a *Applier) Apply(ctx context.Context, recID pgtype.UUID, resolution grouping.Relation, keep pgtype.UUID, by string, byUser pgtype.UUID) (Applied, error) {
	out := Applied{ReconciliationID: recID, Resolution: resolution, KeptGrouping: keep}

	rec, err := a.Q.GetReconciliation(ctx, recID)
	if err != nil {
		return out, fmt.Errorf("load reconciliation: %w", err)
	}
	if rec.ResolvedAt.Valid {
		// Already settled. Not an error — two operators can reach the same row,
		// and the second must not undo or duplicate the first's decision.
		out.AlreadySettled = true
		return out, nil
	}

	var drop pgtype.UUID
	switch {
	case keep == rec.LeftID:
		drop = rec.RightID
	case keep == rec.RightID:
		drop = rec.LeftID
	default:
		return out, fmt.Errorf("grouping %x is not part of this pair", keep.Bytes)
	}

	switch resolution {
	case grouping.RelationSame:
		// FORCED, and correctly: every file of the losing grouping is a second
		// copy of something the survivor already holds, whatever role it
		// carried before.
		if err := a.absorb(ctx, keep, drop, pointer.NonZero("duplicate")); err != nil {
			return out, err
		}
		out.MembersAbsorbed = true
		removed, err := a.removeEdition(ctx, keep, drop)
		if err != nil {
			return out, err
		}
		out.RemovedEdition = removed

	case grouping.RelationPartOf:
		// NO ROLE FORCED — the source's own roles carry over. Forcing 'content'
		// here promoted an ebook's 'alternate_format' members to content, so a
		// merged book ended up with several files each claiming to be the copy
		// you read. Parts of an audiobook are already 'content' in their own
		// grouping, so nothing about the audio case needed the override.
		if err := a.absorb(ctx, keep, drop, nil); err != nil {
			return out, err
		}
		out.MembersAbsorbed = true
		removed, err := a.removeEdition(ctx, keep, drop)
		if err != nil {
			return out, err
		}
		out.RemovedEdition = removed

	case grouping.RelationVariant:
		if err := a.linkAsVariant(ctx, keep, drop); err != nil {
			return out, err
		}

	case grouping.RelationDistinct:
		// Nothing to do beyond recording the judgement.

	default:
		return out, fmt.Errorf("unknown resolution %q", resolution)
	}

	// resolved_as and resolved_by are nullable in the schema — the three
	// resolution columns are NULL together while a pair is open — so they cross
	// this boundary as pointers, not strings.
	if _, err := a.Q.ResolveReconciliation(ctx, dbq.ResolveReconciliationParams{
		ID: recID, ResolvedAs: pointer.NonZero(string(resolution)), ResolvedBy: pointer.NonZero(by),
		ResolvedByUserID: nullableUUID(byUser),
	}); err != nil {
		if NoRows(err) {
			// Somebody resolved it between our read and our write. Their
			// decision stands; ours was a no-op on an already-closed row.
			out.AlreadySettled = true
			return out, nil
		}
		return out, fmt.Errorf("resolve: %w", err)
	}
	return out, nil
}

// absorb moves every member of `from` onto `to`, appended after its last
// ordinal so nothing collides and playback order is preserved.
// absorb moves one grouping's members onto another.
//
// A nil role PRESERVES what each member already was; a non-nil one overrides
// every member. See the two call sites above and AbsorbGroupingMembers for why
// the distinction is not stylistic.
func (a *Applier) absorb(ctx context.Context, to, from pgtype.UUID, role *string) error {
	max, err := a.Q.MaxGroupingOrdinal(ctx, to)
	if err != nil {
		return fmt.Errorf("read target ordinals: %w", err)
	}
	err = a.Q.AbsorbGroupingMembers(ctx, dbq.AbsorbGroupingMembersParams{
		TargetID: to, SourceID: from, OrdinalOffset: max + 1, Role: role,
	})
	if err != nil {
		return fmt.Errorf("absorb members: %w", err)
	}
	return nil
}

// removeEdition drops the losing grouping's edition, refusing if anyone is
// reading it. The flags raised on it move to the kept grouping's edition first:
// they were about the book that remains.
func (a *Applier) removeEdition(ctx context.Context, keepGrouping, groupingID pgtype.UUID) (pgtype.UUID, error) {
	row, err := a.Q.GetEditionForGrouping(ctx, groupingID)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("load edition: %w", err)
	}
	n, err := a.Q.CountUserDataForEdition(ctx, row.Edition.ID)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("count user data: %w", err)
	}
	if n > 0 {
		return pgtype.UUID{}, fmt.Errorf("%w: %d rows", ErrHasUserData, n)
	}
	kept, err := a.Q.GetEditionForGrouping(ctx, keepGrouping)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("load kept edition: %w", err)
	}
	if err := a.Q.CarryOpenFlagsToEdition(ctx, dbq.CarryOpenFlagsToEditionParams{
		ToEdition: kept.Edition.ID, FromEdition: row.Edition.ID,
	}); err != nil {
		return pgtype.UUID{}, fmt.Errorf("carry flags: %w", err)
	}
	if err := a.Q.DeleteEdition(ctx, row.Edition.ID); err != nil {
		return pgtype.UUID{}, fmt.Errorf("delete edition: %w", err)
	}
	return row.Edition.ID, nil
}

// linkAsVariant repoints the second edition at the first's work, then removes
// the work it left behind.
func (a *Applier) linkAsVariant(ctx context.Context, keep, other pgtype.UUID) error {
	keepEd, err := a.Q.GetEditionForGrouping(ctx, keep)
	if err != nil {
		return fmt.Errorf("load surviving edition: %w", err)
	}
	otherEd, err := a.Q.GetEditionForGrouping(ctx, other)
	if err != nil {
		return fmt.Errorf("load variant edition: %w", err)
	}
	keepWork, err := a.Q.GetPrimaryWorkForEdition(ctx, keepEd.Edition.ID)
	if err != nil {
		return fmt.Errorf("load surviving work: %w", err)
	}
	otherWork, err := a.Q.GetPrimaryWorkForEdition(ctx, otherEd.Edition.ID)
	if err != nil {
		return fmt.Errorf("load variant work: %w", err)
	}
	if keepWork == otherWork {
		return nil // already one work
	}
	// WHAT THE LOSING WORK KNOWS COMES ACROSS FIRST, because a moment
	// later there is nothing to take it from.
	//
	// Which side survives is effectively random — keepForAutoMerge answers
	// LeftID, and left_id is LEAST() over two UUIDs — so without this the
	// subtitle, blurb, language and publication date the catalogue shows are
	// decided by a coin flip. The title is the exception and needs nothing: the
	// pair paired because the titles normalise the same. Carrying the rest
	// makes the coin flip stop mattering rather than weighting it, which is why
	// this is here and not in keepForAutoMerge.
	//
	// Values first, then their stamps: the statements are ordered so that a
	// field the survivor already owned keeps its own provenance, and the
	// ON CONFLICT DO NOTHING in the second is what leaves it alone.
	if _, err := a.Q.CarryWorkFieldsToSurvivor(ctx, dbq.CarryWorkFieldsToSurvivorParams{
		KeepWork: keepWork, FromWork: otherWork,
	}); err != nil {
		return fmt.Errorf("carry fields to surviving work: %w", err)
	}
	if err := a.Q.CarryWorkProvenanceToSurvivor(ctx, dbq.CarryWorkProvenanceToSurvivorParams{
		KeepWork: keepWork, FromWork: otherWork,
	}); err != nil {
		return fmt.Errorf("carry provenance to surviving work: %w", err)
	}
	if err := a.Q.RepointEditionWork(ctx, dbq.RepointEditionWorkParams{
		EditionID: otherEd.Edition.ID, WorkID: keepWork,
	}); err != nil {
		return fmt.Errorf("repoint edition: %w", err)
	}
	// Guarded by NOT EXISTS inside the query, so a work that picked up another
	// edition meanwhile survives.
	if err := a.Q.DeleteOrphanedWork(ctx, otherWork); err != nil {
		return fmt.Errorf("drop orphaned work: %w", err)
	}
	return nil
}

func nullableUUID(u pgtype.UUID) pgtype.UUID {
	if !u.Valid {
		return pgtype.UUID{}
	}
	return u
}
