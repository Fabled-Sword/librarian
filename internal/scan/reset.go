package scan

import (
	"context"
	"errors"
	"fmt"
)

// ErrCatalogueBusy refuses a reset while a scan is walking.
//
// The refusal is the point. A scan holds its own picture of what it has
// already ingested; emptying the tables underneath it would leave it writing
// books into a catalogue that no longer has the works, editions or groupings
// it decided against, and the result is worse than either the old catalogue or
// a clean one.
var ErrCatalogueBusy = errors.New("scan: a scan is running")

// ResetCounts is what the catalogue held immediately before it was emptied.
//
// Read inside the same transaction as the TRUNCATE so the numbers describe
// exactly what was removed, and reported back so the operator sees that
// something happened. "Removed 300 books" is an outcome; a 204 is a shrug.
type ResetCounts struct {
	Works      int64 `json:"works"`
	Editions   int64 `json:"editions"`
	MediaFiles int64 `json:"media_files"`
	Alerts     int64 `json:"alerts"`
}

// resetSQL empties everything the scanner DERIVES, and nothing an operator
// configured.
//
// The seven names are the roots of the derived graph; everything else that
// goes is reached by ON DELETE CASCADE from one of them — chapters,
// fingerprints, contributors, identifiers, book_groupings and their members,
// grouping_reconciliations, field provenance and candidates, and the reading
// side: positions, bookmarks, highlights, finished records.
//
// metadata_alerts and scans are listed separately because CASCADE cannot reach
// them. An alert's entity_id is deliberately not a foreign key (an alert
// outlives the row it complains about), and a scan hangs off root_folders,
// which survives.
//
// Surviving on purpose: users, sessions, invites, settings, libraries,
// root_folders, library_access, providers, field_priorities, provider_cache
// and email_deliveries. The cache stays because re-fetching what a provider
// already told us is cost with no benefit — the catalogue was wrong about
// grouping, not about what Audible said.
//
// TRUNCATE rather than DELETE: it takes one lock and reclaims the space,
// where a DELETE of a large catalogue is a long transaction that leaves the
// tables the same size. No RESTART IDENTITY — every key here is a uuid and
// there is no sequence to restart.
const resetSQL = `TRUNCATE media_files, works, editions, people, series, metadata_alerts, scans CASCADE`

// ResetCatalogue empties the derived catalogue and reports what it removed.
//
// It lives on the scan Service rather than in a maintenance package of its own
// because the guarantee it has to make is a scanning one: that no walk is in
// flight while the tables go. See ErrCatalogueBusy.
//
// Emptying `scans` also re-arms the scheduler — RootsDueForScan asks for roots
// with no succeeded scan since the cutoff, so after this every enabled library
// root is due again and will be picked up on the next tick even if the caller
// starts nothing itself.
func (s *Service) ResetCatalogue(ctx context.Context) (ResetCounts, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ResetCounts{}, err
	}
	defer tx.Rollback(ctx)

	// The check and the TRUNCATE share a transaction so a scan that starts
	// between them cannot slip through unnoticed: its INSERT blocks on the
	// ACCESS EXCLUSIVE lock this takes on `scans`, and then finds its row
	// gone. It is not a lock over the whole operation — a scan that commits
	// its claim in the instant before this transaction's snapshot is taken
	// would still be missed — but that window is microseconds wide on an
	// action a human initiates, and the alternative is serialising every scan
	// request behind a lock that exists for a button nobody presses twice.
	var running int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM scans WHERE state = 'running'`).Scan(&running); err != nil {
		return ResetCounts{}, fmt.Errorf("count running scans: %w", err)
	}
	if running > 0 {
		return ResetCounts{}, ErrCatalogueBusy
	}

	var c ResetCounts
	const counts = `SELECT
    (SELECT count(*) FROM works),
    (SELECT count(*) FROM editions),
    (SELECT count(*) FROM media_files),
    (SELECT count(*) FROM metadata_alerts)`
	if err := tx.QueryRow(ctx, counts).Scan(&c.Works, &c.Editions, &c.MediaFiles, &c.Alerts); err != nil {
		return ResetCounts{}, fmt.Errorf("count catalogue: %w", err)
	}

	if _, err := tx.Exec(ctx, resetSQL); err != nil {
		return ResetCounts{}, fmt.Errorf("truncate catalogue: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ResetCounts{}, err
	}

	s.logger.Warn("scan: catalogue reset",
		"works", c.Works, "editions", c.Editions, "files", c.MediaFiles, "alerts", c.Alerts)
	return c, nil
}
