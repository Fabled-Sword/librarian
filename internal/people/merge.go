// Package people collapses two catalogue rows that turn out to be one human.
//
// WHY THIS CANNOT BE AUTOMATIC. `people` has no unique constraint on a name and
// should not have one — two different people share a name often enough that the
// constraint would make them unrepresentable, which UpsertPersonByName's comment
// argues at length. The consequence is that one human can become two rows, and
// nothing in a name can reliably say when that has happened: `Mark Twain` and
// `Samuel L. Clemens` are one man, and they
// share not a single word. Every pair of rows that DOES share a word there —
// Edgar Wallace and Talbot Mundy, Bram Stoker and Edward Bellamy — is two different
// people. A name-shaped rule would be all false positives and would still miss
// the real one, and grouping.SamePerson already refuses to widen this far.
//
// So a merge is something a PERSON decides and this package performs. The one
// signal that could propose a merge soundly is a provider identifier claimed by
// two rows, which ClaimPersonIdentifier already computes and discards.
//
// ONE EXCEPTION, and it is not a name comparison either: the provider stating
// it. Hardcover lists an author's pen names, and a row whose own name is
// exactly one of them is joined by the enrichment run through Fold (fold.go),
// which records what it moved so the join can be taken apart.
//
// THE ALIAS IS THE POINT, not the bookkeeping around it. UpsertPersonByName
// finds by sort_name; without a record of the spelling this merge retired, the
// next provider record using it misses the find, takes the create branch, and
// rebuilds the duplicate. A merge that leaves no alias undoes itself.
package people

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// Querier is the slice of the store this package uses. A transaction is passed
// in rather than opened here: a merge that half-applied would leave credits
// pointing at a row that no longer exists.
type Querier interface {
	GetPerson(context.Context, pgtype.UUID) (dbq.Person, error)

	DropCollidingWorkContributors(context.Context, dbq.DropCollidingWorkContributorsParams) error
	RepointWorkContributors(context.Context, dbq.RepointWorkContributorsParams) error
	DropCollidingEditionContributors(context.Context, dbq.DropCollidingEditionContributorsParams) error
	RepointEditionContributors(context.Context, dbq.RepointEditionContributorsParams) error
	RepointPersonIdentifiers(context.Context, dbq.RepointPersonIdentifiersParams) error

	AbsorbPersonDetails(context.Context, dbq.AbsorbPersonDetailsParams) error
	MovePersonAliases(context.Context, dbq.MovePersonAliasesParams) error
	AddPersonAlias(context.Context, dbq.AddPersonAliasParams) (int64, error)
	SetPersonName(context.Context, dbq.SetPersonNameParams) error
	DeletePerson(context.Context, pgtype.UUID) error

	// For RepairSortKey and Rename.
	FindPeopleBySortName(context.Context, string) ([]dbq.Person, error)
	UpsertFieldProvenance(context.Context, dbq.UpsertFieldProvenanceParams) (dbq.FieldProvenance, error)
}

// Plan is one merge: which row goes, which stays, and what the survivor is
// called afterwards.
type Plan struct {
	// Retire disappears. Its credits, identifiers, wants and requests move.
	Retire pgtype.UUID
	// Keep survives and receives them.
	Keep pgtype.UUID
	// Name is what the survivor is called once the merge is done.
	//
	// ASKED FOR RATHER THAN DERIVED. Before a merge, "the name the editions are
	// credited under" picks between two rows; afterwards there is only one row,
	// so the rule has nothing left to choose and the answer has to come from
	// the person doing the merge. Usually the pen name wins — Mark Twain,
	// not Samuel L. Clemens — because that is what the spine says and how
	// anyone looks for the book.
	//
	// Empty means keep the survivor's current name.
	Name string
}

// Result is what the merge did, for a caller that has to report it.
type Result struct {
	// Name the one remaining row now carries.
	Name string
	// Unrecorded names the retired spellings that could NOT become aliases,
	// because a THIRD person already claims that spelling — person_aliases is
	// unique on sort_name across everyone, deliberately, so that a lookup by an
	// alias is never ambiguous.
	//
	// REPORTED RATHER THAN RAISED, and neither choice is free. Raising would roll
	// back a merge a person asked for, over a row they cannot see from the
	// page they are on. Staying silent is worse: the alias is the half that stops
	// the next provider import rebuilding the duplicate, so a merge that lost it
	// looks exactly like one that worked and comes apart weeks later. So the
	// merge lands and says what it could not do — and what it could not do is
	// itself a hint that the third row is the same person as well.
	Unrecorded []string
}

var (
	// ErrSamePerson — a row cannot be merged into itself.
	ErrSamePerson = errors.New("people: a person cannot be merged into themselves")
	// ErrNoPerson — one of the two ids is not set.
	ErrNoPerson = errors.New("people: both a person to retire and one to keep are required")
	// ErrUnnameable — the chosen name normalises to nothing, so the survivor
	// would be findable by no lookup at all.
	ErrUnnameable = errors.New("people: that name has nothing to sort by")
)

// Merge performs p inside the caller's transaction.
//
// THE ORDER IS THE SAFETY PROPERTY. Every relationship is moved before the
// retired row is deleted, so the ON DELETE CASCADE at the end removes only what
// has already been copied. Reversing any of it silently discards credits.
func Merge(ctx context.Context, q Querier, p Plan) (Result, error) {
	if !p.Retire.Valid || !p.Keep.Valid {
		return Result{}, ErrNoPerson
	}
	if p.Retire == p.Keep {
		return Result{}, ErrSamePerson
	}

	retired, err := q.GetPerson(ctx, p.Retire)
	if err != nil {
		return Result{}, fmt.Errorf("people: read the person to retire: %w", err)
	}
	survivor, err := q.GetPerson(ctx, p.Keep)
	if err != nil {
		return Result{}, fmt.Errorf("people: read the person to keep: %w", err)
	}

	name := p.Name
	if name == "" {
		name = survivor.Name
	}
	sortName := grouping.NormalizePerson(name)
	if sortName == "" {
		return Result{}, ErrUnnameable
	}

	for _, step := range []struct {
		what string
		do   func() error
	}{
		// Credits first, and each in two halves: drop what would collide with a
		// row the survivor already has, then move the rest. A plain repoint
		// would raise on a work crediting both rows in the same role.
		{"work credits", func() error {
			if err := q.DropCollidingWorkContributors(ctx, dbq.DropCollidingWorkContributorsParams{
				FromPerson: p.Retire, IntoPerson: p.Keep}); err != nil {
				return err
			}
			return q.RepointWorkContributors(ctx, dbq.RepointWorkContributorsParams{
				FromPerson: p.Retire, IntoPerson: p.Keep})
		}},
		{"edition credits", func() error {
			if err := q.DropCollidingEditionContributors(ctx, dbq.DropCollidingEditionContributorsParams{
				FromPerson: p.Retire, IntoPerson: p.Keep}); err != nil {
				return err
			}
			return q.RepointEditionContributors(ctx, dbq.RepointEditionContributorsParams{
				FromPerson: p.Retire, IntoPerson: p.Keep})
		}},
		// No drop half: (scheme, value) is unique across all people, so the two
		// rows cannot already share an id, and the survivor ends up holding both
		// — which is how the next import finds them without reading a name.
		{"provider identifiers", func() error {
			return q.RepointPersonIdentifiers(ctx, dbq.RepointPersonIdentifiersParams{
				FromPerson: p.Retire, IntoPerson: p.Keep})
		}},
		{"bio and portrait", func() error {
			return q.AbsorbPersonDetails(ctx, dbq.AbsorbPersonDetailsParams{
				FromPerson: p.Retire, IntoPerson: p.Keep})
		}},
		// Aliases the retired row had collected from an EARLIER merge. Without
		// this a second merge quietly drops the first one's alias and lets that
		// duplicate come back.
		{"aliases already held", func() error {
			return q.MovePersonAliases(ctx, dbq.MovePersonAliasesParams{
				FromPerson: p.Retire, IntoPerson: p.Keep})
		}},
	} {
		if err := step.do(); err != nil {
			return Result{}, fmt.Errorf("people: move %s: %w", step.what, err)
		}
	}

	// BOTH retired spellings become aliases: the row that is going, and the
	// survivor's own name if the merge renames it. The second is easy to miss
	// and is the same failure as forgetting the first — a provider record using
	// the survivor's old name would find nothing and create a third row.
	out := Result{Name: name}
	for _, alias := range []string{retired.Name, survivor.Name} {
		sort := grouping.NormalizePerson(alias)
		if sort == "" || sort == sortName {
			continue
		}
		wrote, err := q.AddPersonAlias(ctx, dbq.AddPersonAliasParams{
			PersonID: p.Keep, Name: alias, SortName: sort})
		if err != nil {
			return Result{}, fmt.Errorf("people: record the retired spelling %q: %w", alias, err)
		}
		if wrote == 0 {
			out.Unrecorded = append(out.Unrecorded, alias)
		}
	}

	// Name and sort_name written together, which also repairs a survivor whose
	// sort_name was derived from a bad one, such as `twainmarktomsawyer05`
	// from a sidecar that stated a series and a volume number as the author's
	// name.
	if err := q.SetPersonName(ctx, dbq.SetPersonNameParams{
		ID: p.Keep, Name: name, SortName: sortName}); err != nil {
		return Result{}, fmt.Errorf("people: name the survivor: %w", err)
	}

	// Last. Everything worth keeping has been copied, so the cascade removes
	// only what is now duplicated.
	if err := q.DeletePerson(ctx, p.Retire); err != nil {
		return Result{}, fmt.Errorf("people: remove the retired row: %w", err)
	}
	return out, nil
}
