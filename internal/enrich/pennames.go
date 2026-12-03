package enrich

import (
	"context"
	"sort"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/people"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A PEN NAME JOINS ITS AUTHOR BY ITSELF.
//
//
// Hardcover states an author's other names, and keeps separate records for
// some of them, which the shelf imported faithfully as separate people:
// Mark Twain (260331) lists "Samuel Langhorne Clemens", and 424005 is a
// record of that name with 28 books. So after the bibliography pass, every
// author matched to Hardcover has their records' alternate names read, and a
// row whose OWN name is exactly one of them joins that author (people.Fold).
// Samuel L. Clemens IV, the son, is not in the list and stays apart: the
// data does the separating, not a comparison of names.
//
// THE GUARDS, each a way the provider's list could be right and the join still
// wrong:
//   - exact spelling only, by grouping.NormalizePerson; nothing fuzzy;
//   - a spelling two different authors claim joins neither;
//   - a row whose name a person fixed is theirs, and is left alone;
//   - the claiming record must have more books than the row it would absorb,
//     so a thin record listing a prolific author's name cannot swallow them;
//   - a join a person took apart is never made again.
//
// WHAT IS NOT DONE: the list is not stored as aliases ahead of time. An alias
// is found by every import (UpsertPersonByName), and pen names are ordinary
// words — "Eden Hughes", "Alex Baldwin" — that would capture an unrelated
// author's books. A new book credited under a pen name arrives as its own row
// and is joined on the next run, by the same rules.

// penNameSource reads what the provider calls each author. The providers
// client satisfies it; a catalogue source that does not is simply not asked.
type penNameSource interface {
	AuthorNames(ctx context.Context, ids []string) ([]providers.AuthorNames, error)
}

// PenNameReport is what one pass over the matched authors did.
type PenNameReport struct {
	Authors int `json:"authors"`
	Joined  int `json:"joined"`
	// Refused counts candidates a guard kept apart; the log line says which.
	Refused     int    `json:"refused"`
	Unreachable bool   `json:"unreachable"`
	Error       string `json:"error,omitempty"`
}

// penClaim is one author's claim on a spelling, through one provider record.
type penClaim struct {
	person pgtype.UUID
	record providers.AuthorNames
}

// claimSpellings reads, for every spelling some matched author's record lists,
// which author claims it. A spelling two authors claim maps to nil claims and
// is joined to nobody. An author's own name is not a claim on anyone.
func claimSpellings(claimants []dbq.ListPenNameClaimantsRow, records map[string]providers.AuthorNames) map[string][]penClaim {
	claims := map[string][]penClaim{}
	for _, c := range claimants {
		for _, id := range c.HardcoverIds {
			rec, ok := records[id]
			if !ok {
				continue
			}
			for _, alt := range rec.Alternates {
				key := grouping.NormalizePerson(alt)
				if key == "" || key == c.SortName {
					continue
				}
				have := claims[key]
				// One author claiming a spelling through two records keeps the
				// stronger record: it is still one claimant.
				if i := claimedBy(have, c.ID); i >= 0 {
					if rec.Books > have[i].record.Books {
						have[i].record = rec
					}
					continue
				}
				claims[key] = append(have, penClaim{person: c.ID, record: rec})
			}
		}
	}
	return claims
}

func claimedBy(claims []penClaim, person pgtype.UUID) int {
	for i, c := range claims {
		if c.person == person {
			return i
		}
	}
	return -1
}

// refusal says why a row stays apart from the author claiming its spelling,
// or "" when it may join.
func refusal(claim penClaim, candidate dbq.ListPeopleNamedRow, records map[string]providers.AuthorNames, undone bool) string {
	switch {
	case candidate.ID == claim.person:
		return "the same author"
	case candidate.NameLocked:
		return "a person fixed this author's name"
	case undone:
		return "a person took this join apart"
	}
	// The candidate's own weight: its Hardcover records' book counts where it
	// has any, else the books it is credited with on the shelf.
	own := int(candidate.Works)
	for _, id := range candidate.HardcoverIds {
		if rec, ok := records[id]; ok && rec.Books > own {
			own = rec.Books
		}
	}
	if claim.record.Books <= own {
		return "the claiming record lists no more books than this author has"
	}
	return ""
}

// joinPenNames is the pass. Provider call first, outside any transaction;
// each join in a short transaction of its own.
func (s *Service) joinPenNames(ctx context.Context) (rep PenNameReport) {
	src, ok := s.Catalogue.(penNameSource)
	if !ok || s.Pool == nil {
		return rep
	}
	claimants, err := s.Q.ListPenNameClaimants(ctx)
	if err != nil {
		rep.Error = err.Error()
		s.log().Warn("enrich: could not list matched authors for their pen names", "err", err)
		return rep
	}
	rep.Authors = len(claimants)
	var ids []string
	for _, c := range claimants {
		ids = append(ids, c.HardcoverIds...)
	}
	if len(ids) == 0 {
		return rep
	}
	names, err := src.AuthorNames(ctx, ids)
	if err != nil {
		rep.Unreachable = true
		rep.Error = err.Error()
		s.log().Warn("enrich: could not read authors' pen names", "err", err)
		// A partial answer still decides for the authors it covers.
	}
	records := make(map[string]providers.AuthorNames, len(names))
	for _, n := range names {
		records[n.ID] = n
	}

	claims := claimSpellings(claimants, records)
	keys := make([]string, 0, len(claims))
	for k := range claims {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	gone := map[pgtype.UUID]bool{}
	for _, key := range keys {
		if ctx.Err() != nil {
			return rep
		}
		candidates, err := s.Q.ListPeopleNamed(ctx, key)
		if err != nil {
			s.log().Warn("enrich: could not look up a pen name", "name", key, "err", err)
			continue
		}
		if len(candidates) == 0 {
			continue
		}
		if len(claims[key]) > 1 {
			rep.Refused += len(candidates)
			s.log().Info("enrich: a pen name two authors claim joins neither", "name", candidates[0].Name)
			continue
		}
		claim := claims[key][0]
		if gone[claim.person] {
			continue
		}
		by := "hardcover:" + claim.record.ID
		for _, cand := range candidates {
			if gone[cand.ID] {
				continue
			}
			undone, err := s.Q.FoldWasUndone(ctx, dbq.FoldWasUndoneParams{ClaimedBy: by, SortName: key})
			if err != nil {
				s.log().Warn("enrich: could not read whether a join was undone", "name", cand.Name, "err", err)
				continue
			}
			if why := refusal(claim, cand, records, undone); why != "" {
				if cand.ID != claim.person {
					rep.Refused++
					s.log().Info("enrich: a pen name stays apart from the author who lists it",
						"name", cand.Name, "claimed_by", claim.record.Name, "because", why)
				}
				continue
			}
			if err := s.joinOne(ctx, cand.ID, claim.person, people.Claim{By: by, Name: claim.record.Name}); err != nil {
				s.log().Warn("enrich: could not join a pen name to its author",
					"name", cand.Name, "author", claim.record.Name, "err", err)
				continue
			}
			gone[cand.ID] = true
			rep.Joined++
			s.log().Info("enrich: joined a pen name to its author",
				"name", cand.Name, "person", db.UUIDString(cand.ID),
				"author", claim.record.Name, "claimed_by", by)
		}
	}
	return rep
}

func (s *Service) joinOne(ctx context.Context, retire, keep pgtype.UUID, claim people.Claim) error {
	return s.inTx(ctx, func(q *dbq.Queries) error {
		_, _, err := people.Fold(ctx, q, retire, keep, claim)
		return err
	})
}
