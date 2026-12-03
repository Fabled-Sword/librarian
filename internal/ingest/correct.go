package ingest

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// Correction is a person's answer about one book, field by field. A nil field
// is not being changed; an empty list is an answer ("in no series").
type Correction struct {
	Title     *string
	Subtitle  *string
	Authors   *[]string
	Narrators *[]string
	Series    *[]SeriesPlacement
	// Part is which part of a book sold in parts this copy is. Index and
	// Count both 0 say it is a whole book.
	Part *PartPlacement
	// Confirm locks fields as they stand, keeping their origin. Unlock hands
	// fields back to the engine.
	Confirm []string
	Unlock  []string
}

// SeriesPlacement is one series and the book's position in it.
type SeriesPlacement struct {
	Name     string
	Position string
}

// PartPlacement is part Index of Count.
type PartPlacement struct {
	Index, Count int
}

// maxParts bounds a part count to what a book is ever sold in, so a typed
// number cannot overflow the column.
const maxParts = 999

// ErrBadCorrection is a correction that cannot be saved as given. Its message
// is written for the person who sent it.
var ErrBadCorrection = errors.New("correction refused")

// correctable names each field a person may correct, and which record it lives
// on: authorship, title and series belong to the WORK, narration to one
// recording. The same names the scan's lock checks read.
//
// "naming" is the copy's part pair. A scan reads that pair from the folder
// name together with the edition marker, and the lock covers both
// (RefreshEditionNamingIfUnlocked).
var correctable = map[string]string{
	"title":     "work",
	"subtitle":  "work",
	"authors":   "work",
	"series":    "work",
	"narrators": "edition",
	"naming":    "edition",
}

// Correct applies a person's correction inside the caller's transaction.
//
// Each field it SETS is written and marked human and locked in the same
// statement group, so no scan or provider lookup overwrites it, and the
// suggestions offered for it are spent. Nothing here asks whether a field is
// locked: a lock stops the engine, never the person.
func Correct(ctx context.Context, q *dbq.Queries, workID, editionID, userID pgtype.UUID, c Correction) error {
	entity := func(field string) pgtype.UUID {
		if correctable[field] == "edition" {
			return editionID
		}
		return workID
	}
	set := func(field string) error {
		if _, err := q.UpsertFieldProvenance(ctx, dbq.UpsertFieldProvenanceParams{
			EntityKind: correctable[field], EntityID: entity(field), FieldName: field,
			SourceKind: "human", Locked: true, SetByUserID: userID,
		}); err != nil {
			return fmt.Errorf("record %s: %w", field, err)
		}
		return q.ResolveFieldCandidates(ctx, dbq.ResolveFieldCandidatesParams{
			EntityKind: correctable[field], EntityID: entity(field), FieldName: field,
		})
	}

	if c.Title != nil {
		title := strings.TrimSpace(*c.Title)
		if title == "" {
			return fmt.Errorf("%w: a book needs a title", ErrBadCorrection)
		}
		if err := q.SetWorkTitle(ctx, dbq.SetWorkTitleParams{
			WorkID: workID, Title: title, SortTitle: grouping.NormalizeTitle(title),
		}); err != nil {
			return fmt.Errorf("set title: %w", err)
		}
		if err := set("title"); err != nil {
			return err
		}
	}

	if c.Subtitle != nil {
		var sub *string
		if s := strings.TrimSpace(*c.Subtitle); s != "" {
			sub = &s
		}
		if err := q.SetWorkSubtitle(ctx, dbq.SetWorkSubtitleParams{WorkID: workID, Subtitle: sub}); err != nil {
			return fmt.Errorf("set subtitle: %w", err)
		}
		if err := set("subtitle"); err != nil {
			return err
		}
	}

	// People go through the scan's own splitter and PersonByName, so a name a
	// person types lands on the same people row the scan would have found.
	if c.Authors != nil {
		names := grouping.SplitPeople(*c.Authors)
		if len(names) == 0 {
			return fmt.Errorf("%w: a book needs an author", ErrBadCorrection)
		}
		if err := q.ClearWorkAuthors(ctx, workID); err != nil {
			return fmt.Errorf("clear authors: %w", err)
		}
		if err := AddAuthors(ctx, q, workID, names); err != nil {
			return err
		}
		if err := set("authors"); err != nil {
			return err
		}
	}

	if c.Narrators != nil {
		if err := q.ClearEditionNarrators(ctx, editionID); err != nil {
			return fmt.Errorf("clear narrators: %w", err)
		}
		if err := AddNarrators(ctx, q, editionID, grouping.SplitPeople(*c.Narrators)); err != nil {
			return err
		}
		if err := set("narrators"); err != nil {
			return err
		}
	}

	if c.Series != nil {
		if err := q.ClearWorkSeriesAll(ctx, workID); err != nil {
			return fmt.Errorf("clear series: %w", err)
		}
		for _, sp := range *c.Series {
			name := strings.TrimSpace(sp.Name)
			if name == "" {
				continue
			}
			if err := PlaceInSeries(ctx, q, workID, name, strings.TrimSpace(sp.Position)); err != nil {
				return err
			}
		}
		if err := set("series"); err != nil {
			return err
		}
	}

	// A part is what keeps a third of a book from passing for the whole of
	// it, and what lets its parts be joined once they are all here
	// (enrich/parts.go).
	if c.Part != nil {
		var index, count *int32
		switch p := *c.Part; {
		case p.Index == 0 && p.Count == 0:
			// A whole book: no pair.
		case p.Count >= 2 && p.Count <= maxParts && p.Index >= 1 && p.Index <= p.Count:
			i, n := int32(p.Index), int32(p.Count)
			index, count = &i, &n
		default:
			return fmt.Errorf("%w: a part is a number from 1 to the number of parts, and a book in parts has at least two",
				ErrBadCorrection)
		}
		if err := q.SetEditionPart(ctx, dbq.SetEditionPartParams{
			EditionID: editionID, PartIndex: index, PartCount: count,
		}); err != nil {
			return fmt.Errorf("set part: %w", err)
		}
		if err := set("naming"); err != nil {
			return err
		}
	}

	for _, field := range c.Confirm {
		if _, ok := correctable[field]; !ok {
			return fmt.Errorf("%w: %q is not a field that can be confirmed", ErrBadCorrection, field)
		}
		if err := q.ConfirmField(ctx, dbq.ConfirmFieldParams{
			EntityKind: correctable[field], EntityID: entity(field), FieldName: field, SetByUserID: userID,
		}); err != nil {
			return fmt.Errorf("confirm %s: %w", field, err)
		}
	}
	for _, field := range c.Unlock {
		if _, ok := correctable[field]; !ok {
			return fmt.Errorf("%w: %q is not a field that can be unlocked", ErrBadCorrection, field)
		}
		if _, err := q.SetFieldLock(ctx, dbq.SetFieldLockParams{
			EntityKind: correctable[field], EntityID: entity(field), FieldName: field,
			Locked: false, SetByUserID: userID,
		}); err != nil && !NoRows(err) {
			// No row means nothing was ever locked, which is already unlocked.
			return fmt.Errorf("unlock %s: %w", field, err)
		}
	}
	return nil
}
