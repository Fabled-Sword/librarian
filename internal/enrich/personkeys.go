package enrich

import (
	"context"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/people"
)

// repairPersonKeys puts every author back under the key their name gives,
// first in a run, because the bibliography pass and adoption both find
// people by that key.
//
// One transaction per person: a repair that folds in a duplicate is a merge,
// and a merge half-done leaves credits pointing at a row that no longer
// exists. A person whose repair fails is logged and left; the rest go on.
func (s *Service) repairPersonKeys(ctx context.Context) {
	if s.Pool == nil {
		return
	}
	rows, err := s.Q.ListPeopleSortKeys(ctx)
	if err != nil {
		s.log().Warn("enrich: could not list authors to check their keys", "err", err)
		return
	}
	for _, r := range rows {
		if key := grouping.NormalizePerson(r.Name); key == "" || key == r.SortName {
			continue
		}
		tx, err := s.Pool.Begin(ctx)
		if err != nil {
			s.log().Warn("enrich: could not repair an author's key", "person", r.Name, "err", err)
			return
		}
		changed, err := people.RepairSortKey(ctx, dbq.New(tx), r.ID)
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			s.log().Warn("enrich: could not repair an author's key", "person", r.Name, "err", err)
			continue
		}
		if changed {
			s.log().Info("enrich: an author's key was repaired from their name",
				"person", r.Name, "was", r.SortName)
		}
	}
}
