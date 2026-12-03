package db

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// Beginner opens a transaction: a *pgxpool.Pool, or a test's stand-in.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// InTx runs fn against one transaction: committed when fn returns nil, rolled
// back when it returns an error or panics. The error is fn's, or the begin's
// or the commit's when fn succeeded.
func InTx(ctx context.Context, pool Beginner, fn func(*dbq.Queries) error) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(dbq.New(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
