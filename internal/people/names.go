package people

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// A PERSON'S NAME AND THE KEY THEY ARE FOUND BY.
//
// sort_name is derived from name, and every lookup that decides whether a
// credit is somebody already on the shelf goes through it. When the two drift,
// the person becomes unfindable: nothing else is ever filed against them, and
// the next import under their own name founds a second row. A shelf can
// hold exactly that — `Mark Twain` under the key
// `twainmarktomsawyer05`, a series and a volume welded on by a bad
// sidecar, with dozens of books, beside a second `Mark Twain` under `marktwain`
// holding none.

// ErrNameTaken is a rename onto a name another author already answers to. Two
// rows with one key are one person by the rule every lookup uses, so that is a
// merge, and a merge asks which name survives.
var ErrNameTaken = errors.New("people: another author already has that name")

// RepairSortKey rebuilds one person's key from their name, and folds in any
// row already holding that key.
//
// AUTOMATIC, where Merge is not, and the difference is what is being decided.
// Merge joins two names a person says are one human; no rule can find those.
// Here the two rows carry the SAME name, and one key is the identity every
// lookup already applies — UpsertPersonByName would have handed the second
// import the first row had the key been right. Nothing is left for a person to
// judge, so asking would be a card about a fact.
//
// The row being repaired survives, since it is the one the shelf's credits
// were filed against. Reports whether anything changed.
func RepairSortKey(ctx context.Context, q Querier, id pgtype.UUID) (bool, error) {
	p, err := q.GetPerson(ctx, id)
	if err != nil {
		return false, fmt.Errorf("people: read the person to repair: %w", err)
	}
	key := grouping.NormalizePerson(p.Name)
	if key == "" || key == p.SortName {
		return false, nil
	}
	others, err := q.FindPeopleBySortName(ctx, key)
	if err != nil {
		return false, fmt.Errorf("people: find who else is %q: %w", key, err)
	}
	for _, o := range others {
		if o.ID == id {
			continue
		}
		// Merge writes the name and the rebuilt key onto the survivor itself.
		if _, err := Merge(ctx, q, Plan{Retire: o.ID, Keep: id, Name: p.Name}); err != nil {
			return false, fmt.Errorf("people: fold in the other %q: %w", p.Name, err)
		}
	}
	if err := q.SetPersonName(ctx, dbq.SetPersonNameParams{ID: id, Name: p.Name, SortName: key}); err != nil {
		return false, fmt.Errorf("people: repair the key: %w", err)
	}
	return true, nil
}

// Rename is a person correcting how an author's name is written — "Aaron De
// Orive" to "Guy de Maupassant" — and it holds.
//
// THE NAME IS LOCKED, as a hand-edited title is: a provider's spelling
// (RenamePersonIfAllowed) never writes over it again. Without the lock the
// correction lasts until the next bibliography pass.
//
// A spelling that changes the KEY keeps the old one as an alias, so a file or
// a provider still using it finds this author rather than founding a new one —
// the same reason a merge records one. A key another author already holds is
// refused: that is two rows for one name, which Merge decides.
func Rename(ctx context.Context, q Querier, id pgtype.UUID, name string, by pgtype.UUID) (Result, error) {
	name = strings.Join(strings.Fields(name), " ")
	key := grouping.NormalizePerson(name)
	if key == "" {
		return Result{}, ErrUnnameable
	}
	p, err := q.GetPerson(ctx, id)
	if err != nil {
		return Result{}, err
	}
	out := Result{Name: name}
	if key != p.SortName {
		others, err := q.FindPeopleBySortName(ctx, key)
		if err != nil {
			return Result{}, fmt.Errorf("people: find who else is %q: %w", key, err)
		}
		for _, o := range others {
			if o.ID != id {
				return Result{}, ErrNameTaken
			}
		}
		wrote, err := q.AddPersonAlias(ctx, dbq.AddPersonAliasParams{
			PersonID: id, Name: p.Name, SortName: p.SortName})
		if err != nil {
			return Result{}, fmt.Errorf("people: keep the old spelling %q: %w", p.Name, err)
		}
		if wrote == 0 {
			out.Unrecorded = append(out.Unrecorded, p.Name)
		}
	}
	if err := q.SetPersonName(ctx, dbq.SetPersonNameParams{ID: id, Name: name, SortName: key}); err != nil {
		return Result{}, fmt.Errorf("people: rename: %w", err)
	}
	if _, err := q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
		EntityKind: "person", EntityID: id, FieldName: "name",
		SourceKind: "human", Locked: true, SetByUserID: by,
	}); err != nil {
		return Result{}, fmt.Errorf("people: lock the name: %w", err)
	}
	return out, nil
}
