package enrich

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// restoreSetAsideReading puts a reader's place in a forgotten book back on the
// book, once it is catalogued again.
//
// Forgetting a book keeps what each reader had in it — position, bookmarks,
// highlights, finished dates, did-not-finish — in reading_set_aside. This finds
// the edition each belongs on now and moves it there: the same format, a
// library the reader may open, and the same book by the work, an identifier, or
// title and first author (FindEditionForSetAside).
//
// IN THE RUN, AFTER THE HARDCOVER LINKS, because that is when a book just
// scanned in has the identifiers that find it. A book that matches nothing
// stays set aside and is asked about again next run; nothing expires.
//
// One transaction per reader and book: the rows go on and the set-aside row is
// deleted together, so a failure part-way leaves it to be tried whole again
// rather than restoring a bookmark twice.
func (s *Service) restoreSetAsideReading(ctx context.Context) {
	if s.Pool == nil {
		return
	}
	rows, err := s.Q.ListReadingSetAside(ctx)
	if err != nil {
		s.log().Warn("enrich: could not list reading set aside from forgotten books", "err", err)
		return
	}
	restored := 0
	for _, r := range rows {
		edition, err := s.Q.FindEditionForSetAside(ctx, dbq.FindEditionForSetAsideParams{
			UserID: r.UserID, Format: r.Format, WorkID: r.WorkID,
			Identifiers: r.Identifiers, AuthorSort: r.AuthorSort, SortTitle: r.SortTitle,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			s.log().Warn("enrich: could not look for a forgotten book's new copy", "title", r.Title, "err", err)
			continue
		}
		if err := s.restoreOne(ctx, r.ID, edition); err != nil {
			s.log().Warn("enrich: could not put a reader's place back on a book", "title", r.Title,
				"edition", db.UUIDString(edition), "err", err)
			continue
		}
		restored++
		s.log().Info("enrich: a reader's place in a forgotten book is back on it",
			"title", r.Title, "edition", db.UUIDString(edition))
	}
	if restored > 0 {
		s.log().Info("enrich: reading set aside from forgotten books restored", "books", restored)
	}
}

func (s *Service) restoreOne(ctx context.Context, id, edition pgtype.UUID) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := dbq.New(tx)
	if err := q.RestoreSetAsidePosition(ctx, dbq.RestoreSetAsidePositionParams{ID: id, EditionID: edition}); err != nil {
		return err
	}
	if err := q.RestoreSetAsideBookmarks(ctx, dbq.RestoreSetAsideBookmarksParams{ID: id, EditionID: edition}); err != nil {
		return err
	}
	if err := q.RestoreSetAsideHighlights(ctx, dbq.RestoreSetAsideHighlightsParams{ID: id, EditionID: edition}); err != nil {
		return err
	}
	if err := q.RestoreSetAsideFinished(ctx, dbq.RestoreSetAsideFinishedParams{ID: id, EditionID: edition}); err != nil {
		return err
	}
	if err := q.RestoreSetAsideDNF(ctx, dbq.RestoreSetAsideDNFParams{ID: id, EditionID: edition}); err != nil {
		return err
	}
	if err := q.DeleteReadingSetAside(ctx, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
