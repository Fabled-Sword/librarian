package editions

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// FollowIntoTheirLibrary moves to another library, in the catalogue, each book
// whose files have all moved under that library's folders, when it is a
// library of the book's own format. The program that files books may move a
// book between libraries; this is how the book then shows in the library its
// files are in, to the people who can see that library. Nothing on disk
// changes.
//
// A misfiled card the book carried is withdrawn with it: it said the book was
// in the wrong library, and it no longer is. Returns how many books moved.
func FollowIntoTheirLibrary(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) (int, error) {
	moved := 0
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		q := dbq.New(tx)
		ids, err := q.FollowBooksIntoTheirLibrary(ctx)
		if err != nil {
			return fmt.Errorf("editions: follow books into their library: %w", err)
		}
		for _, id := range ids {
			if _, err := q.WithdrawScanAlert(ctx, dbq.WithdrawScanAlertParams{
				EntityKind: "edition", EntityID: id, FieldName: "format", Kind: "misfiled_format",
			}); err != nil {
				return fmt.Errorf("editions: withdraw the misfiled card on %s: %w", db.UUIDString(id), err)
			}
			logger.Info("editions: a book followed its files into another library", "edition", db.UUIDString(id))
		}
		moved = len(ids)
		return nil
	})
	return moved, err
}
