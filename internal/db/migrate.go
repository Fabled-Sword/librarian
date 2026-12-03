package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratepg "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver

	"github.com/Fabled-Sword/librarian/internal/db/migrations"
	"github.com/Fabled-Sword/librarian/internal/sched"
)

// Migrate brings the schema up to date, and is called on every start.
//
// On start rather than as a separate job, deliberately: a binary that boots
// against a schema it does not understand is worse than one that refuses to
// boot. Every query in dbq is generated against these files, so a mismatch is
// not a degraded mode — it is a process that will fail on its first real
// request, at whatever hour that happens.
//
// Concurrency is safe without any coordination here: golang-migrate takes a
// Postgres ADVISORY LOCK for the duration, so a second instance starting at the
// same moment waits and then finds nothing to do. That is what makes a rolling
// restart survivable. (The stack template still pins replicas to 1, for a
// different reason — the background loops, not this.)
func Migrate(ctx context.Context, dsn string) error {
	// A dedicated connection rather than the application pool. Migrations hold
	// a lock and can run long; borrowing from the pool the server is about to
	// use couples the two lifecycles for no benefit, and this one is closed the
	// moment it is finished with.
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open migration connection: %w", err)
	}
	defer func() { _ = sqlDB.Close() }()

	if err := waitForDatabase(ctx, sqlDB); err != nil {
		return err
	}

	src, err := iofs.New(migrations.Files, ".")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}

	drv, err := migratepg.WithInstance(sqlDB, &migratepg.Config{})
	if err != nil {
		return fmt.Errorf("migration driver: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", src, "postgres", drv)
	if err != nil {
		return fmt.Errorf("migrator: %w", err)
	}

	// ErrNoChange is the ordinary case on every start after the first. It is an
	// error value rather than a nil return, and treating it as a failure would
	// mean the service only ever boots once.
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// How long to keep trying to reach Postgres before giving up.
//
// The service and its database start together, and the database is slower —
// `initdb` on a first boot takes tens of seconds on a slow disk. Compose can
// express that with depends_on/service_healthy; a Swarm stack cannot, so
// without a wait here the app's only recovery is the restart policy, which
// gives up after a handful of attempts and leaves the stack down for a reason
// that has already resolved itself.
//
// Two minutes is chosen against `initdb`, not against an outage: a database
// that is genuinely misconfigured should fail the deploy, not be waited on. It
// costs nothing in the wrong-DSN case either, because every failed attempt is
// logged — the reason is on screen within seconds, not at the deadline.
const (
	connectDeadline = 2 * time.Minute
	connectInterval = 2 * time.Second
	// Per attempt, so one hung dial cannot consume the whole budget.
	pingTimeout = 5 * time.Second
)

// waitForDatabase blocks until Postgres answers, ctx is cancelled, or
// connectDeadline passes.
//
// PingContext rather than a bare Open: database/sql connects lazily, so Open
// succeeds against a database that does not exist and the failure surfaces
// later wearing the name of whatever ran first.
func waitForDatabase(ctx context.Context, sqlDB *sql.DB) error {
	deadline := time.Now().Add(connectDeadline)

	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
		err := sqlDB.PingContext(pingCtx)
		cancel()

		if err == nil {
			if attempt > 1 {
				slog.Info("database reachable", "attempts", attempt)
			}
			return nil
		}
		// Cancellation is a shutdown, not a database problem, and reporting it
		// as one sends whoever reads the log looking at Postgres.
		if ctx.Err() != nil {
			return fmt.Errorf("waiting for the database: %w", ctx.Err())
		}
		// Give up when the NEXT attempt would land past the deadline, rather
		// than sleeping first and finding out afterwards.
		if !time.Now().Add(connectInterval).Before(deadline) {
			return fmt.Errorf("database unreachable after %s and %d attempts: %w", connectDeadline, attempt, err)
		}

		slog.Warn("database not reachable yet — retrying",
			"err", err,
			"attempt", attempt,
			"giving_up_in", time.Until(deadline).Round(time.Second))

		if err := sched.Sleep(ctx, connectInterval); err != nil {
			return fmt.Errorf("waiting for the database: %w", err)
		}
	}
}
