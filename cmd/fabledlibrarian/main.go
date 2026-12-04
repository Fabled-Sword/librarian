// Command fabledlibrarian is the whole product: the library scan, metadata,
// the API and the web UI, in one process.
//
// There are no subcommands and there will not be any. Every control lives
// inside the running service, so this file's entire job is: read
// enough config to reach Postgres, bring the schema up to date, open the pool,
// serve, and stop cleanly when asked.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/api"
	"github.com/Fabled-Sword/librarian/internal/assets"
	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/config"
	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/email"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/hcsync"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/scan"
	"github.com/Fabled-Sword/librarian/internal/secret"
	"github.com/Fabled-Sword/librarian/internal/server"
	"github.com/Fabled-Sword/librarian/internal/settings"
	"github.com/Fabled-Sword/librarian/internal/tidy"
	"github.com/Fabled-Sword/librarian/web"
)

// version is stamped at build time with -ldflags "-X main.version=…".
var version = "dev"

// shutdownGrace bounds the drain on SIGTERM.
//
// An unbounded Shutdown is a
// container that never exits, which the orchestrator resolves with SIGKILL —
// mid-write, mid-transaction, mid-scan. A bounded drain that gives up is
// strictly better than one that is killed.
const shutdownGrace = 20 * time.Second

func main() {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// run exists so every path returns an error instead of calling os.Exit, which
// would skip the defers above it — including the pool close and the drain.
func run() error {
	cfgPath := flag.String("config", "", "path to a YAML config file (optional; the environment alone is enough)")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}

	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)
	logger.Info("starting", "version", version, "listen", cfg.Listen)

	// The shutdown context comes FIRST — before the migrations, not just before
	// the goroutines. db.Migrate waits for Postgres to answer, and a container
	// stuck in that wait has to be stoppable with the signal the orchestrator
	// actually sends rather than by SIGKILL after the grace period.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// BEFORE the pool, deliberately. The application must never see a schema it
	// was not generated against; dbq's queries are compiled from these exact
	// migrations, so a mismatch is not a degraded mode, it is a process that
	// fails on its first real request at whatever hour that happens.
	//
	// Safe under a rolling restart: golang-migrate takes a Postgres advisory
	// lock, so a second instance waits and then finds nothing to do.
	logger.Info("applying migrations")
	if err := db.Migrate(ctx, cfg.DatabaseURL); err != nil {
		return err
	}

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	// The credentials Librarian holds for other services are stored sealed,
	// under a key kept in the data directory rather than in the database. A
	// key that cannot be read or made is said loudly and the server still
	// starts: the library is served, and only those credentials stop working
	// until it is fixed.
	master, err := secret.LoadKey(cfg.DataDir)
	if err != nil {
		logger.Error("no secret key: Hardcover sign-ins, provider API keys and the mail password cannot be used",
			"dir", cfg.DataDir, "error", err)
	}
	keys, err := secret.NewKeys(master)
	if err != nil {
		return err
	}
	if master != nil {
		// Before anything reads them: values saved before sealing existed.
		n, err := secret.SealStored(ctx, dbq.New(pool), keys, settings.SecretKeys())
		if err != nil {
			return err
		}
		if n > 0 {
			logger.Info("sealed stored credentials", "count", n)
		}
	}

	settingsStore := settings.New(dbq.New(pool), logger).SealSecrets(keys.Settings)

	// Email is optional everywhere. The outbox exists whether or not SMTP is
	// configured; with no host set it simply never sends, and invites work
	// exactly as they did before.
	mailer := email.NewOutbox(pool, email.New(settingsStore, logger), logger)
	// A delivery in flight when the process last stopped cannot be resumed —
	// the invite token lived only in that goroutine's memory. Mark those failed
	// so nobody waits for a message that will never arrive.
	mailer.FailStalePending(ctx)

	authSvc := auth.New(pool, settingsStore, mailer, logger)
	// Announces the setup window, sweeps expired sessions and invites, and ages
	// out rate-limit windows. Returns immediately; everything it starts stops
	// with ctx.
	authSvc.StartBackground(ctx)

	// Scans run for hours, so the service holds ctx rather than taking a
	// request's, and StartBackground also marks any scan a previous process
	// died in the middle of as failed — a row left running blocks its folder
	// forever through the one-running-per-root index.
	// One store, two consumers: scans put covers in it and the API serves them
	// out of it. Constructed here rather than inside either, because where the
	// bytes live is a deployment fact and neither a scan nor a request should
	// be the thing that decides it.
	coverStore := assets.New(cfg.DataDir, dbq.New(pool), logger)

	scanSvc := scan.New(pool, settingsStore, coverStore, logger)

	// What the files could not say, asked of providers outside the library.
	// On its own hourly schedule, AND kicked by every scan that succeeds — the
	// ticker so the catalogue improves without anybody asking it to, the kick so
	// a book catalogued a moment ago does not wait out the interval. Never
	// waited on either way, so an instance with no network scans exactly as it
	// did.
	// One client for both passes, so they share its pacing: Hardcover's rate
	// limit is per provider, not per pass.
	//
	// lanes is every remote host's turn and rest: ONE for the
	// process, because a host carries the load whichever part of this server
	// sent it.
	lanes := &courtesy.Lanes{Log: logger}
	providerClient := &providers.Client{Q: dbq.New(pool), Lanes: lanes, APIKeys: keys.Providers}
	enrichSvc := &enrich.Service{
		Pool:      pool,
		Q:         dbq.New(pool),
		Source:    providerClient,
		Catalogue: providerClient,
		// The same client again, for the recordings. Audnexus needs no
		// key and is enabled by default, so this is live on every instance
		// with a network — and skipped in silence on one without.
		Audio: providerClient,
		// And for each edition's Hardcover book and edition.
		Hardcover: providerClient,
		// The SAME store the covers use. One content-addressed pile:
		// an author portrait and a jacket are both pictures, and a second
		// store would mean a second place for a file to go missing from.
		Portraits: coverStore,
		// And the catalogue's covers, fetched through the same client's pacing
		// and kept in the same store.
		Images: providerClient,
		Logger: logger,
	}
	enrichSvc.StartBackground(ctx)

	// Each reader's status to their own Hardcover: drains the outbox
	// the reading handlers write, as that reader, with their token.
	// Readers' access tokens, renewed before they run out: one for the
	// process, so a refresh token is never spent twice.
	hardcoverTokens := &hcsync.Tokens{
		Q: dbq.New(pool), HC: providerClient, Keys: keys, Logger: logger,
		ClientID: func(ctx context.Context) string {
			id, _ := settingsStore.Get(ctx, settings.KeyHardcoverClientID)
			return id
		},
	}
	hardcoverSync := &hcsync.Service{Q: dbq.New(pool), HC: providerClient, Tokens: hardcoverTokens, Logger: logger}
	hardcoverSync.StartBackground(ctx)
	scanSvc.OnSucceeded(enrichSvc.Kick)
	scanSvc.StartBackground(ctx)

	// The daily tidy: history trimmed to the retention in Settings.
	tidier := &tidy.Poller{Q: dbq.New(pool), Settings: settingsStore, Pictures: coverStore, Logger: logger}
	tidier.StartBackground(ctx)

	handler := server.New(server.Deps{
		Pool:    pool,
		Logger:  logger,
		Version: version,
		SPA:     web.Handler(),
		API: api.New(api.Deps{
			Pool: pool,
			// So the pages that list a service can say it is resting.
			Lanes:    lanes,
			Auth:     authSvc,
			Settings: settingsStore,
			Mailer:   mailer,
			Scans:    scanSvc,
			Assets:   coverStore,
			Lookups:  enrichSvc,
			// The book-first search's provider half, and a book added from it:
			// the enrich service, so a hand-added book is stored by
			// the bibliography pass's own code.
			Finder: enrichSvc,
			// Woken when a reader's status is queued, so it goes at once.
			HardcoverSync: hardcoverSync,
			// Readers' own Hardcover: `me`, and signing in with a code.
			Hardcover:       providerClient,
			HardcoverTokens: hardcoverTokens,
			Tidy:            tidier,
			// So the Android app can keep the reader's own files and read
			// offline.
			Web:    web.Files(),
			Keys:   keys,
			Logger: logger,
		}),
	})

	srv := &http.Server{
		Addr:    cfg.Listen,
		Handler: handler,
		// Slowloris protection: a client that opens a connection and dribbles
		// headers forever holds a goroutine until this fires.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// WriteTimeout is deliberately UNSET. This server will stream
		// audiobooks and ebooks, and a write deadline tuned for a JSON response
		// would truncate a chapter mid-download — silently, and only for the
		// slowest connections. Per-request bounds live in the router's timeout
		// middleware, which the streaming routes will opt out of when they
		// arrive.
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Listen)
		// ErrServerClosed is what a clean Shutdown returns; it is the success
		// path, not a failure.
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		// The listener died on its own — a bound port, usually.
		return err
	case <-ctx.Done():
		logger.Info("shutting down", "grace", shutdownGrace)
	}

	// A FRESH context, not the cancelled one. Passing ctx here would make
	// Shutdown return instantly, dropping every in-flight request — the exact
	// opposite of a graceful stop, and an easy mistake because it compiles.
	shutCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		logger.Warn("drain did not finish", "err", err)
	}

	// A running scan was cancelled by the same signal and is now writing how it
	// ended. Wait for that BEFORE returning, because the deferred pool.Close
	// above would otherwise pull the connection out from under it and leave the
	// row claiming to be running — which blocks that folder until the next
	// start sweeps it. Shares the drain's deadline, so a scan that will not let
	// go cannot stop the process exiting.
	scanSvc.Wait(shutCtx)

	logger.Info("stopped")
	return nil
}

// newLogger builds the structured logger. JSON, because these logs are read by
// a log aggregator far more often than by a person at a terminal.
func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lv = slog.LevelDebug
	case "warn", "warning":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv}))
}
