// Package dbtest is the integration lane's database, for the tests that need
// a real Postgres (DRY 9b). Eleven packages each wrote this setup out,
// and about twenty tests their own one/exec/count fixture helpers; they differ
// only in what a test resets, which is the one argument Pool takes.
//
// It imports testing and is imported only by _test.go files, so nothing here
// reaches the binary.
package dbtest

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// Once per test binary, as each package's own sync.Once was: a binary is one
// package, and the lane runs them one at a time (-p 1).
var (
	migrateOnce sync.Once
	migrateErr  error
)

// Pool is a pool on FL_TEST_DATABASE_URL, migrated, with reset run first
// (a TRUNCATE … CASCADE, or "" to keep what is there — quality's seeded
// profiles are what its tests are about).
//
// Outside the lane it skips. With FL_TEST_DATABASE_REQUIRED set and no URL it
// FAILS, because the obvious failure of an env-gated test is that it stops
// running and nobody notices.
func Pool(t testing.TB, reset string) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("FL_TEST_DATABASE_URL"))
	if dsn == "" {
		if os.Getenv("FL_TEST_DATABASE_REQUIRED") != "" {
			t.Fatal("FL_TEST_DATABASE_REQUIRED is set but FL_TEST_DATABASE_URL is empty: " +
				"the integration lane is not reaching a database, so these tests are not running")
		}
		t.Skip("FL_TEST_DATABASE_URL is unset; run this in the integration lane")
	}
	migrateOnce.Do(func() { migrateErr = db.Migrate(context.Background(), dsn) })
	if migrateErr != nil {
		t.Fatalf("migrate test database: %v", migrateErr)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	if reset != "" {
		if _, err := pool.Exec(context.Background(), reset); err != nil {
			t.Fatalf("reset (%s): %v", reset, err)
		}
	}
	return pool
}

// DB is what the fixture helpers write through: a pool, or a transaction.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Fixtures writes a test's rows by hand, failing the test on any error. A
// test takes the methods it uses as values (one := fx.One), and a fixture
// type embeds it.
type Fixtures struct {
	t    testing.TB
	conn DB
}

// On binds the fixture helpers to one test and one database.
func On(t testing.TB, conn DB) Fixtures {
	return Fixtures{t: t, conn: conn}
}

// One runs an INSERT … RETURNING id (or any query of one uuid) and returns it.
func (f Fixtures) One(sql string, args ...any) pgtype.UUID {
	f.t.Helper()
	var id pgtype.UUID
	if err := f.conn.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return id
}

// Exec runs a statement whose result nobody reads.
func (f Fixtures) Exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.conn.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

// Count runs a query of one integer, a count(*) as a rule.
func (f Fixtures) Count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.conn.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}
