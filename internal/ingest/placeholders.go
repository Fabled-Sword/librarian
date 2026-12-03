package ingest

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// dropPlaceholders takes back what a tag writer's placeholder echo put on a
// book already in the catalogue.
//
// The scanner stops reading these now (grouping.PlaceholderSpellings), which
// fixes every book catalogued from here on and none of the ones already on the
// shelf: series are placed only when a book is created and never removed, and a
// subtitle is written once by CreateWork. `Phantasmagoria` would have stayed
// in a series called ERIES for ever.
//
// NARROW BY CONSTRUCTION. It matches the placeholder names and nothing else, so
// a series or subtitle a person set is out of reach, and a locked subtitle is
// refused by the query. The book's real series is placed again only when a
// placeholder link was actually removed: re-placing on every scan would put
// back any series a person had taken a book out of.
//
// Best-effort and logged, like the other re-statements in the already-known
// branch: a stale series is not worth abandoning a library over.
func (in *Ingester) dropPlaceholders(ctx context.Context, d scanner.DirectoryScan, editionID pgtype.UUID) {
	work, err := in.Q.GetPrimaryWorkForEdition(ctx, editionID)
	if err != nil {
		if !NoRows(err) {
			in.log().Warn("ingest: could not load the work to check for placeholders", "dir", d.Dir, "err", err)
		}
		return
	}

	subtitles := grouping.PlaceholderSpellings("subtitle")
	if _, err := in.Q.ClearPlaceholderWorkSubtitleIfUnlocked(ctx, dbq.ClearPlaceholderWorkSubtitleIfUnlockedParams{
		WorkID: work, Placeholders: subtitles,
	}); err != nil {
		in.log().Warn("ingest: could not clear a placeholder subtitle", "dir", d.Dir, "err", err)
	}

	series := grouping.PlaceholderSpellings("series")
	removed, err := in.Q.RemovePlaceholderWorkSeries(ctx, dbq.RemovePlaceholderWorkSeriesParams{
		WorkID: work, Placeholders: series,
	})
	if err != nil {
		in.log().Warn("ingest: could not remove a placeholder series", "dir", d.Dir, "err", err)
		return
	}
	if removed == 0 {
		return
	}
	// The series the book is really in, from the same sources a new book reads —
	// which, with the placeholder rejected, now reach past the sidecar.
	if err := in.series(ctx, d, work); err != nil {
		in.log().Warn("ingest: could not place a book in its series", "dir", d.Dir, "err", err)
	}
	if err := in.Q.DeleteUnusedPlaceholderSeries(ctx, series); err != nil {
		in.log().Warn("ingest: could not drop an empty placeholder series", "dir", d.Dir, "err", err)
	}
}
