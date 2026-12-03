package people

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A PEN NAME JOINED BY THE PROVIDER'S WORD, AND TAKEN APART AGAIN.
//
// The package doc says a merge cannot be decided from names, and that stays
// true: nothing here compares two names. What decides is the provider stating
// that one author writes under the other's exact name — Hardcover's record for
// Mark Twain lists "Samuel Langhorne Clemens" — which the enrichment
// run reads (enrich/pennames.go) and hands to Fold.
//
// Fold is a Merge that first writes down what it is about to move, because a
// merge deletes the row it retires and nothing left afterwards says which
// credits were whose. Unfold reads that record back onto a new row.

// FoldQuerier is what a join and its undo need beyond a merge.
type FoldQuerier interface {
	Querier
	RecordPersonFold(context.Context, dbq.RecordPersonFoldParams) (pgtype.UUID, error)
	TakePersonFold(context.Context, dbq.TakePersonFoldParams) (dbq.PersonFold, error)
	RecreateFoldedPerson(context.Context, dbq.RecreateFoldedPersonParams) (pgtype.UUID, error)
	DropFoldAlias(context.Context, dbq.DropFoldAliasParams) error
	ReturnFoldedAliases(context.Context, dbq.ReturnFoldedAliasesParams) error
	ReturnFoldedWorkCredits(context.Context, dbq.ReturnFoldedWorkCreditsParams) error
	RestoreSharedWorkCredits(context.Context, dbq.RestoreSharedWorkCreditsParams) error
	ReturnFoldedEditionCredits(context.Context, dbq.ReturnFoldedEditionCreditsParams) error
	RestoreSharedEditionCredits(context.Context, dbq.RestoreSharedEditionCreditsParams) error
	ReturnFoldedIdentifiers(context.Context, dbq.ReturnFoldedIdentifiersParams) error
	MarkPersonFoldUndone(context.Context, dbq.MarkPersonFoldUndoneParams) error
}

// Claim is the provider record that named a spelling as one of its author's.
type Claim struct {
	// By is scheme:id, "hardcover:260331".
	By string
	// Name is what that record calls the author.
	Name string
}

// ErrNoFold — the join does not exist, belongs to another author, or was
// already undone.
var ErrNoFold = errors.New("people: no such join to undo")

// Fold joins retire into keep on the strength of claim, keeping keep's name,
// and records what moved so Unfold can put it back. Inside the caller's
// transaction.
func Fold(ctx context.Context, q FoldQuerier, retire, keep pgtype.UUID, claim Claim) (pgtype.UUID, Result, error) {
	if !retire.Valid || !keep.Valid {
		return pgtype.UUID{}, Result{}, ErrNoPerson
	}
	if retire == keep {
		return pgtype.UUID{}, Result{}, ErrSamePerson
	}
	// BEFORE the merge, which is the whole point: afterwards the credits are
	// the kept author's and nothing says which were the other row's.
	fold, err := q.RecordPersonFold(ctx, dbq.RecordPersonFoldParams{
		Kept: keep, Retired: retire, ClaimedBy: claim.By, ClaimedName: claim.Name,
	})
	if err != nil {
		return pgtype.UUID{}, Result{}, fmt.Errorf("people: record what the join moves: %w", err)
	}
	res, err := Merge(ctx, q, Plan{Retire: retire, Keep: keep})
	if err != nil {
		return pgtype.UUID{}, Result{}, err
	}
	return fold, res, nil
}

// Unfold takes a join apart: the retired spelling is a person of its own
// again, with the credits, provider identifiers and aliases it brought, and
// the kept author no longer answers to it. Returns the recreated row.
//
// WHAT IS NOT PUT BACK, and why it is safe to leave: a follow, a want or a
// request the merge moved stays with the kept author (a reader who followed
// one followed both, and the next bibliography run offers the restored row's
// books on its own), and a bio or portrait the kept author absorbed stays too,
// since it was only taken where the kept author had none. A credit whose book
// has been deleted since is not recreated.
func Unfold(ctx context.Context, q FoldQuerier, keep, fold pgtype.UUID) (pgtype.UUID, error) {
	f, err := q.TakePersonFold(ctx, dbq.TakePersonFoldParams{ID: fold, Kept: keep})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, ErrNoFold
	}
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("people: read the join: %w", err)
	}
	restored, err := q.RecreateFoldedPerson(ctx, dbq.RecreateFoldedPersonParams{
		Name: f.RetiredName, SortName: f.RetiredSortName,
	})
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("people: recreate %q: %w", f.RetiredName, err)
	}
	for _, step := range []struct {
		what string
		do   func() error
	}{
		{"the spelling", func() error {
			return q.DropFoldAlias(ctx, dbq.DropFoldAliasParams{Kept: keep, SortName: f.RetiredSortName})
		}},
		{"its aliases", func() error {
			return q.ReturnFoldedAliases(ctx, dbq.ReturnFoldedAliasesParams{Restored: restored, Fold: fold})
		}},
		// Moved credits first, then the ones the merge dropped because the kept
		// author held the same credit. The order matters only for readability:
		// the two sets are disjoint by construction.
		{"its book credits", func() error {
			return q.ReturnFoldedWorkCredits(ctx, dbq.ReturnFoldedWorkCreditsParams{Restored: restored, Fold: fold})
		}},
		{"its shared book credits", func() error {
			return q.RestoreSharedWorkCredits(ctx, dbq.RestoreSharedWorkCreditsParams{Restored: restored, Fold: fold})
		}},
		{"its edition credits", func() error {
			return q.ReturnFoldedEditionCredits(ctx, dbq.ReturnFoldedEditionCreditsParams{Restored: restored, Fold: fold})
		}},
		{"its shared edition credits", func() error {
			return q.RestoreSharedEditionCredits(ctx, dbq.RestoreSharedEditionCreditsParams{Restored: restored, Fold: fold})
		}},
		{"its provider identifiers", func() error {
			return q.ReturnFoldedIdentifiers(ctx, dbq.ReturnFoldedIdentifiersParams{Restored: restored, Fold: fold})
		}},
		// Last, and it is what stops the next enrichment run joining the two
		// again (FoldWasUndone).
		{"the record", func() error {
			return q.MarkPersonFoldUndone(ctx, dbq.MarkPersonFoldUndoneParams{ID: fold, Restored: restored})
		}},
	} {
		if err := step.do(); err != nil {
			return pgtype.UUID{}, fmt.Errorf("people: give back %s: %w", step.what, err)
		}
	}
	return restored, nil
}
