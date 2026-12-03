package enrich

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The books of a series the shelf does not hold, kept as slots
// (series_slots) for the series page to draw as gaps.
//
// FROM THE RECORDS ALREADY STORED. The bibliography pass keeps every book each
// shelf author wrote as Hardcover lists it, series and position included, so
// a series' other books are read out of its authors' records and nothing new
// is asked of Hardcover except the covers.

// SlotReport is what one slots pass did.
type SlotReport struct {
	// Series is how many series on the shelf were looked at, and Slots how
	// many places not on the shelf they came to.
	Series int `json:"series"`
	Slots  int `json:"slots"`
	// Covered is how many slot covers this pass fetched; Unfetched how many
	// it could not.
	Covered   int    `json:"covered"`
	Unfetched int    `json:"unfetched"`
	Stopped   bool   `json:"stopped,omitempty"`
	Error     string `json:"error,omitempty"`
}

// slot is one place in a series, from one record.
type slot struct {
	position string
	sort     float64
	id       string
	title    string
	cover    string
	readers  int
}

// FillSeriesSlots writes every series' slots again from the stored records,
// then fetches the covers of the ones that have none yet.
func (s *Service) FillSeriesSlots(ctx context.Context) (rep SlotReport) {
	places, err := s.seriesSlots(ctx)
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	rep.Series = len(places)
	err = s.inTx(ctx, func(q *dbq.Queries) error {
		if err := q.ClearSeriesSlots(ctx); err != nil {
			return fmt.Errorf("clear slots: %w", err)
		}
		for series, at := range places {
			for _, sl := range at {
				if err := q.AddSeriesSlot(ctx, dbq.AddSeriesSlotParams{
					SeriesID: series, Position: sl.position, PositionSort: sl.sort,
					ExternalID: sl.id, Title: sl.title, CoverUrl: sl.cover,
				}); err != nil {
					return fmt.Errorf("add slot: %w", err)
				}
				rep.Slots++
			}
		}
		return nil
	})
	if err != nil {
		rep.Error, rep.Slots = err.Error(), 0
		return rep
	}
	s.slotCovers(ctx, &rep)
	return rep
}

// seriesSlots reads each shelf series' places out of its authors' stored
// records: one slot per position, the record the most readers have.
func (s *Service) seriesSlots(ctx context.Context) (map[pgtype.UUID]map[float64]slot, error) {
	rows, err := s.Q.ListShelfSeriesAuthors(ctx)
	if err != nil {
		return nil, fmt.Errorf("list series: %w", err)
	}
	// Each author's series by the name a record would give them, so one
	// author's records are read once however many series they wrote.
	byAuthor := map[pgtype.UUID]map[string][]pgtype.UUID{}
	places := map[pgtype.UUID]map[float64]slot{}
	for _, r := range rows {
		if byAuthor[r.PersonID] == nil {
			byAuthor[r.PersonID] = map[string][]pgtype.UUID{}
		}
		byAuthor[r.PersonID][r.SortName] = append(byAuthor[r.PersonID][r.SortName], r.SeriesID)
		if places[r.SeriesID] == nil {
			places[r.SeriesID] = map[float64]slot{}
		}
	}
	for person, series := range byAuthor {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		records, err := s.Q.ListAuthorBookRecords(ctx, person)
		if err != nil {
			return nil, fmt.Errorf("list records: %w", err)
		}
		for _, rec := range records {
			b, err := providers.CatalogueBookFromRecord("hardcover", rec.Payload)
			if err != nil || !slotWorthy(b) {
				continue
			}
			for _, in := range b.Series {
				pos, err := strconv.ParseFloat(in.Position, 64)
				if err != nil {
					continue
				}
				for _, id := range series[grouping.NormalizeTitle(in.Name)] {
					sl := slot{position: in.Position, sort: pos, id: b.ID, title: b.Title, cover: b.CoverURL, readers: b.Readers}
					if have, ok := places[id][pos]; !ok || sl.readers > have.readers ||
						(sl.readers == have.readers && sl.id < have.id) {
						places[id][pos] = sl
					}
				}
			}
		}
	}
	return places, nil
}

// slotWorthy is a record that may stand at a place in a series: the real book
// rather than one of its duplicates, a whole book rather than a split part or
// a collection of several, and one somebody reads. About half of Hardcover's
// records are duplicates of another, and a record no reader has is most often
// junk; either would draw a gap for a book that is not one.
func slotWorthy(b providers.CatalogueBook) bool {
	return b.CanonicalID == "" && !b.Split && !b.Partial && !b.Compilation && b.Readers > 0 && b.Title != ""
}

// slotCovers fetches the covers of slots that have none, a bounded number per
// pass, stopping after a few hosts in a row cannot be reached.
func (s *Service) slotCovers(ctx context.Context, rep *SlotReport) {
	if s.Images == nil || s.Portraits == nil {
		return
	}
	due, err := s.Q.ListSlotCoversDue(ctx, coversPerPass)
	if err != nil {
		rep.Error = fmt.Sprintf("list slot covers: %v", err)
		return
	}
	unreachableInARow := 0
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		asset, err := s.storeHardcoverCover(ctx, d.ExternalID, d.CoverUrl)
		if errors.Is(err, providers.ErrUnreachable) {
			rep.Unfetched++
			if unreachableInARow++; unreachableInARow >= giveUpAfter {
				rep.Stopped, rep.Error = true, err.Error()
				return
			}
			continue
		}
		unreachableInARow = 0
		if asset.Valid {
			rep.Covered++
		} else {
			rep.Unfetched++
		}
	}
}
