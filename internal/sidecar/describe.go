package sidecar

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// Querier is the slice of the store Describe reads. READS ONLY — projecting the
// record writes nothing, which is what lets the whole library be described
// without a transaction and without the pass being able to damage anything it
// misunderstands.
type Querier interface {
	GetEditionForSidecar(context.Context, pgtype.UUID) (dbq.GetEditionForSidecarRow, error)
	ListSidecarPeople(context.Context, dbq.ListSidecarPeopleParams) ([]dbq.ListSidecarPeopleRow, error)
	ListSidecarSeries(context.Context, pgtype.UUID) ([]dbq.ListSidecarSeriesRow, error)
	ListSidecarIdentifiers(context.Context, dbq.ListSidecarIdentifiersParams) ([]dbq.ListSidecarIdentifiersRow, error)
	ListSidecarProvenance(context.Context, dbq.ListSidecarProvenanceParams) ([]dbq.ListSidecarProvenanceRow, error)
	ListGroupingMembers(context.Context, pgtype.UUID) ([]dbq.ListGroupingMembersRow, error)
	CountOtherBooksInFolder(context.Context, dbq.CountOtherBooksInFolderParams) (int32, error)
}

// ErrNoBook — the id names no edition.
var ErrNoBook = errors.New("sidecar: no such book")

// ErrNothingDecided — the edition has no confirmed grouping, so there is no set
// of files to state.
//
// A REFUSAL, not an empty sidecar. The file's central claim is "these files are
// this book", and an edition nothing has decided cannot make that claim. Writing
// one anyway would put a guess into the one format meant to be trustworthy —
// and a migration reading it would have no way to know.
var ErrNothingDecided = errors.New("sidecar: nothing has decided which files are this book")

// ErrSharedFolder — another book holds files in this book's folder, so one
// metadata.opf there would describe two books.
var ErrSharedFolder = errors.New("sidecar: another book shares this book's folder")

// Described is one book's sidecar and where it belongs.
type Described struct {
	Book Book
	// Dir is the folder holding the book's files, which is where the sidecar
	// goes. Derived from the files rather than from the standard path: the point
	// is to sit beside the bytes, wherever they actually are.
	Dir string
}

// Describe projects one edition into a sidecar.
//
// Six reads rather than one wide join, and deliberately: people, series,
// identifiers, provenance and files are all one-to-many off the same two rows,
// and a single query returning their cross product would multiply a book with
// four authors, two series and thirty files into a few hundred rows to be
// de-duplicated in Go. The pass is over a few hundred books, not a hot path.
func Describe(ctx context.Context, q Querier, editionID pgtype.UUID) (Described, error) {
	row, err := q.GetEditionForSidecar(ctx, editionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Described{}, fmt.Errorf("%w %s", ErrNoBook, db.UUIDString(editionID))
	}
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: read book: %w", err)
	}
	if row.GroupingStatus != "confirmed" {
		return Described{}, ErrNothingDecided
	}

	b := Book{
		Writer:         Writer,
		Schema:         Schema,
		EditionID:      db.UUIDString(row.EditionID),
		WorkID:         db.UUIDString(row.WorkID),
		Format:         row.Format,
		Title:          row.Title,
		Subtitle:       row.Subtitle,
		EditionMarker:  row.EditionMarker,
		Language:       row.Language,
		Abridged:       row.Abridged,
		Publisher:      row.Publisher,
		Released:       date(row.ReleaseDate),
		FirstPublished: date(row.OriginalPublicationDate),
		RuntimeSeconds: int(row.RuntimeSeconds),
		PageCount:      int(row.PageCount),
		Description:    row.Description,
	}

	people, err := q.ListSidecarPeople(ctx, dbq.ListSidecarPeopleParams{
		WorkID: row.WorkID, EditionID: row.EditionID})
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: list credits: %w", err)
	}
	for _, p := range people {
		b.People = append(b.People, Person{
			Scope:    p.Scope,
			Role:     p.Role,
			Ordinal:  int(p.Ordinal),
			Name:     p.Name,
			SortName: p.SortName,
			// Nil rather than an empty slice, so omitempty keeps the common case
			// out of the file entirely — most people have no retired spelling.
			AlsoKnownAs: nonEmpty(p.AlsoKnownAs),
		})
	}

	inSeries, err := q.ListSidecarSeries(ctx, row.WorkID)
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: list series: %w", err)
	}
	for _, s := range inSeries {
		b.Series = append(b.Series, Series{
			Name:         s.Name,
			Position:     s.Position,
			PositionSort: number(s.PositionSort),
		})
	}

	ids, err := q.ListSidecarIdentifiers(ctx, dbq.ListSidecarIdentifiersParams{
		WorkID: row.WorkID, EditionID: row.EditionID})
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: list identifiers: %w", err)
	}
	for _, i := range ids {
		b.Identifiers = append(b.Identifiers, Identifier{
			Scope: i.Scope, Scheme: i.Scheme, Value: i.Value})
	}

	members, err := q.ListGroupingMembers(ctx, row.GroupingID)
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: list files: %w", err)
	}
	if len(members) == 0 {
		return Described{}, ErrNothingDecided
	}
	dirs := map[string]bool{}
	for _, m := range members {
		b.Files = append(b.Files, File{
			Ordinal:         int(m.Ordinal),
			Role:            m.Role,
			Name:            filepath.Base(m.MediaFile.CurrentPath),
			ContentHash:     m.MediaFile.ContentHash,
			SizeBytes:       m.MediaFile.SizeBytes,
			DurationSeconds: number(m.MediaFile.DurationSeconds),
		})
		dirs[filepath.Dir(m.MediaFile.CurrentPath)] = true
	}

	prov, err := q.ListSidecarProvenance(ctx, dbq.ListSidecarProvenanceParams{
		WorkID: row.WorkID, EditionID: row.EditionID})
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: list provenance: %w", err)
	}
	for _, p := range prov {
		f := Field{
			Entity: p.EntityKind,
			Field:  p.FieldName,
			Source: p.SourceKind,
			Locked: p.Locked,
		}
		if p.SourceRef != nil {
			f.Ref = *p.SourceRef
		}
		if p.SetAt.Valid {
			// WHEN a value was set is part of telling corrections apart, unlike
			// when the sidecar was written — which is why this timestamp is here
			// and there is none at the top of the file. It changes only when the
			// record does, so it does not defeat the idempotent write.
			f.SetAt = p.SetAt.Time.UTC().Format("2006-01-02T15:04:05Z")
		}
		b.Provenance = append(b.Provenance, f)
	}

	// ONE FOLDER OR NONE. A book whose files are spread across two directories
	// has no single place for a sidecar, and picking one would describe files
	// that are not there, so it is refused rather than papered over.
	if len(dirs) != 1 {
		return Described{}, fmt.Errorf(
			"sidecar: %s has files in %d folders, so there is nowhere to describe it",
			db.UUIDString(editionID), len(dirs))
	}
	out := Described{Book: b}
	for d := range dirs {
		out.Dir = d
	}
	others, err := q.CountOtherBooksInFolder(ctx, dbq.CountOtherBooksInFolderParams{Dir: out.Dir, EditionID: editionID})
	if err != nil {
		return Described{}, fmt.Errorf("sidecar: look for other books in %s: %w", out.Dir, err)
	}
	if others > 0 {
		return Described{}, fmt.Errorf("%w (%s)", ErrSharedFolder, out.Dir)
	}
	return out, nil
}

// date renders a date column as YYYY-MM-DD, or "" when it is null.
func date(d pgtype.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format("2006-01-02")
}

// number renders a numeric column as the exact decimal text Postgres holds.
//
// TEXT RATHER THAN A FLOAT, and that is what keeps the write idempotent: a
// float64 round-trip can render 4399.140875 with a different tail on a different
// platform, and the pass compares rendered bytes — so the file would be rewritten
// forever. MarshalJSON on pgtype.Numeric gives the stored value exactly.
func number(n pgtype.Numeric) string {
	if !n.Valid || n.NaN {
		return ""
	}
	raw, err := n.MarshalJSON()
	if err != nil {
		return ""
	}
	return strings.Trim(string(raw), `"`)
}

func nonEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

// Describer writes one book's sidecar, for a caller that describes books one
// at a time as it settles them (adopting a tree's sidecars back).
type Describer struct{ Q Querier }

// Describe projects one edition and places the file beside its content.
//
// ErrNothingDecided is returned as it is rather than swallowed. The caller
// decides what an undescribable book means: the pass counts it, because a
// library mid-catalogue has plenty of them.
func (d Describer) Describe(ctx context.Context, editionID pgtype.UUID) error {
	got, err := Describe(ctx, d.Q, editionID)
	if err != nil {
		return err
	}
	if _, err := Write(got.Dir, got.Book); err != nil {
		return err
	}
	return nil
}
