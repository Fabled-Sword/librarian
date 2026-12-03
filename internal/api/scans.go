package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/scan"
)

// recentScanLimit bounds the history list. The UI shows a tail, not an archive,
// and an unbounded list grows without limit on a library that is scanned often.
const recentScanLimit = 50

// scanError is one directory that failed, as stored in the jsonb column.
type scanError struct {
	Dir   string `json:"dir"`
	Error string `json:"error"`
}

// apiScan is a scan as the API returns one.
type apiScan struct {
	ID          string `json:"id"`
	RootID      string `json:"root_folder_id"`
	LibraryID   string `json:"library_id"`
	RootPath    string `json:"root_path,omitempty"`
	LibraryName string `json:"library_name,omitempty"`
	// State is running | succeeded | failed | cancelled.
	State string `json:"state"`
	// Mode is incremental | full — what the scan was asked to do, which is why
	// one took four hours and another ten seconds.
	Mode string `json:"mode"`
	// Paths is the folders a walk of part of the root took — what an import
	// landed in. Absent for a walk of the whole root.
	Paths []string `json:"paths,omitempty"`
	// FilesSeen is the only count that moves during the walk, which is where a
	// scan spends most of its time.
	FilesSeen   int32 `json:"files_seen"`
	Directories int32 `json:"directories"`
	Confirmed   int32 `json:"confirmed"`
	NeedsReview int32 `json:"needs_review"`
	Skipped     int32 `json:"skipped"`
	Proposals   int32 `json:"proposals"`
	// What a FULL scan re-decided in place, and what it left to a person's
	// answer. Both zero on an incremental scan, which never re-derives.
	Rederived   int32 `json:"rederived"`
	HeldByHuman int32 `json:"held_by_human"`
	// Vanished is known files this scan did not find on disk. Counted, never
	// deleted — a mount that did not come back must not erase a catalogue.
	Vanished int32 `json:"vanished"`
	// Errors is per DIRECTORY: one unreadable folder does not abandon the walk,
	// and the operator has to be told which ones rather than have them
	// swallowed. Always an array, never null.
	Errors []scanError `json:"errors"`
	// Error is the whole-scan failure, empty unless state is failed.
	Error      string `json:"error,omitempty"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
}

// decodeScanErrors turns the stored jsonb back into a list.
//
// A malformed or empty column yields an empty list rather than an error: the
// scan itself is the thing being reported, and failing to render it because its
// error list would not parse loses the more important half.
func decodeScanErrors(raw []byte) []scanError {
	out := []scanError{}
	if len(raw) == 0 {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return []scanError{}
	}
	return out
}

func stamp(t pgtype.Timestamptz) string {
	if !t.Valid {
		return ""
	}
	return t.Time.Format(time.RFC3339)
}

func scanFromRow(row dbq.Scan) apiScan {
	return apiScan{
		ID:          db.UUIDString(row.ID),
		RootID:      db.UUIDString(row.RootFolderID),
		LibraryID:   db.UUIDString(row.LibraryID),
		State:       row.State,
		Mode:        row.Mode,
		Paths:       row.Paths,
		FilesSeen:   row.FilesSeen,
		Directories: row.Directories,
		Confirmed:   row.Confirmed,
		NeedsReview: row.NeedsReview,
		Skipped:     row.Skipped,
		Proposals:   row.Proposals,
		Rederived:   row.Rederived,
		HeldByHuman: row.HeldByHuman,
		Vanished:    row.Vanished,
		Errors:      decodeScanErrors(row.Errors),
		Error:       row.Error,
		StartedAt:   stamp(row.StartedAt),
		FinishedAt:  stamp(row.FinishedAt),
	}
}

// ---------- starting ----------

// scanModeFrom reads the requested mode off the query string.
//
// A query parameter rather than a body, because both start endpoints are POSTs
// with nothing else to say and a one-field body would be ceremony. Anything
// unrecognised means incremental — the cheap, safe default is what an
// unexpected value should land on.
//
// The cost of that default is real and belongs to the CLIENT to avoid: an
// incremental scan re-decides nothing, so a caller that meant `full` and typed
// it wrong gets a scan that succeeds, reports clean counts, and changes no
// existing book. See the two named buttons in Libraries.svelte.
func scanModeFrom(r *http.Request) string {
	if r.URL.Query().Get("mode") == scan.ModeFull {
		return scan.ModeFull
	}
	return scan.ModeIncremental
}

// startScan is the shared half of the two start endpoints, mapping the
// service's named failures onto status codes. Without it the "already running"
// case reads as a 500, which is exactly the answer that sends someone looking
// for a bug in the scanner.
//
// A BUSY SERVICE IS NOT A REFUSAL any more. Pressing Scan while another scan
// holds the slot queues the folder and says so, because "no scan was started"
// is an answer a person has to notice, remember and repeat. The scheduler
// drains a per-root watermark.
func (s *service) startScan(w http.ResponseWriter, r *http.Request, rootID pgtype.UUID) (apiScan, bool) {
	admin, _ := auth.UserFrom(r.Context())

	mode := scanModeFrom(r)
	row, err := s.scans.Begin(r.Context(), rootID, admin.ID, mode)
	switch {
	case errors.Is(err, scan.ErrNotScannable):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound,
			"That folder is not scanned. Only an enabled library folder is walked.")
		return apiScan{}, false
	case errors.Is(err, scan.ErrAtCapacity):
		if err := s.scans.Queue(r.Context(), rootID, mode); err != nil {
			httpx.WriteInternal(w, r, s.logger, "api: queue scan", err)
			return apiScan{}, false
		}
		httpx.WriteJSON(w, http.StatusAccepted, queuedScan{
			Queued: true, RootFolderID: db.UUIDString(rootID), Mode: mode,
		})
		return apiScan{}, false
	case errors.Is(err, scan.ErrAlreadyRunning):
		// 409, not 200-with-the-existing-scan: the caller asked to start one
		// and did not, and quietly returning the running scan would make a
		// double-click look like it worked.
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"A scan of this folder is already running.")
		return apiScan{}, false
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: start scan", err)
		return apiScan{}, false
	}
	return scanFromRow(row), true
}

// queuedScan is the answer to a start the service was too busy to honour: the
// folder is wanted, and the scheduler starts it as the slot frees. Shaped so a
// client can tell it from a started scan by one field rather than by the status
// code.
type queuedScan struct {
	Queued       bool   `json:"queued"`
	RootFolderID string `json:"root_folder_id"`
	// Mode is what will run, and it is reported because a queued full rescan
	// carries its mode rather than quietly becoming an incremental one.
	Mode string `json:"mode"`
}

func (s *service) handleScanRootFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "rootID", "No such folder.")
	if !ok {
		return
	}
	out, ok := s.startScan(w, r, id)
	if !ok {
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, out)
}

// handleScanLibrary starts one scan per scannable root in the library.
//
// Partial success is the normal outcome and is reported as such: a library with
// two folders, one already scanning, should scan the other rather than refuse
// both. So a partial start is a 200 listing what began.
//
// The one refusal is a start that achieved NOTHING because every root was
// refused — see below for why an empty list alone would not do.
func (s *service) handleScanLibrary(w http.ResponseWriter, r *http.Request) {
	libID, ok := pathUUID(w, r, "libraryID", "No such library.")
	if !ok {
		return
	}
	admin, _ := auth.UserFrom(r.Context())

	roots, err := s.q.ListScannableRoots(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list scannable roots", err)
		return
	}

	mode := scanModeFrom(r)
	started := make([]apiScan, 0, len(roots))
	queued := make([]string, 0, len(roots))
	for _, root := range roots {
		if db.UUIDString(root.LibraryID) != db.UUIDString(libID) {
			continue
		}
		row, err := s.scans.Begin(r.Context(), root.ID, admin.ID, mode)
		if err != nil {
			// BUSY IS QUEUED, for the reason startScan gives: a library whose
			// only folder is refused would otherwise report "no scan was
			// started" and leave the operator to press it again later.
			//
			// Already-running is NOT queued: that folder is being walked right
			// now, and asking for a second walk behind it is not what pressing
			// Scan meant. A folder that stopped being scannable between the
			// list and the claim is logged and skipped — one folder must not
			// stop the others, the same rule the walk follows for one bad
			// directory.
			if errors.Is(err, scan.ErrAtCapacity) {
				if qerr := s.scans.Queue(r.Context(), root.ID, mode); qerr != nil {
					s.logger.Warn("api: could not queue a root while scanning a library",
						"root", db.UUIDString(root.ID), "err", qerr)
				} else {
					queued = append(queued, db.UUIDString(root.ID))
				}
			}
			s.logger.Info("api: skipped a root while scanning a library",
				"root", db.UUIDString(root.ID), "err", err)
			continue
		}
		started = append(started, scanFromRow(row))
	}

	// Both lists travel, because "started" and "queued" are different promises:
	// an empty items list alone would not tell "this library has no scannable
	// folders" from "we are busy".
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": started, "queued": queued})
}

// ---------- watching ----------

// handleListScans returns the latest scan per folder, which is what the folder
// list renders beside each row.
func (s *service) handleListScans(w http.ResponseWriter, r *http.Request) {
	// `recent=1` switches to the history tail. One endpoint rather than two,
	// because they return the same shape and differ only in which rows.
	if r.URL.Query().Get("recent") != "" {
		rows, err := s.q.ListRecentScans(r.Context(), recentScanLimit)
		if err != nil {
			httpx.WriteInternal(w, r, s.logger, "api: list recent scans", err)
			return
		}
		out := make([]apiScan, 0, len(rows))
		for _, row := range rows {
			item := scanFromRow(row.Scan)
			item.RootPath = row.RootPath
			item.LibraryName = row.LibraryName
			out = append(out, item)
		}
		httpx.WritePage(w, out, "")
		return
	}

	rows, err := s.q.ListLatestScanPerRoot(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list scans", err)
		return
	}
	out := make([]apiScan, 0, len(rows))
	for _, row := range rows {
		out = append(out, scanFromRow(row))
	}
	httpx.WritePage(w, out, "")
}

// handleGetScan is what the UI polls while a scan runs.
func (s *service) handleGetScan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "scanID", "No such scan.")
	if !ok {
		return
	}
	row, err := s.q.GetScan(r.Context(), id)
	if s.queryFailed(w, r, err, "No such scan.", "api: get scan") {
		return
	}
	out := scanFromRow(row.Scan)
	out.RootPath = row.RootPath
	out.LibraryName = row.LibraryName
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleCancelScan stops a running scan. DELETE, because from the caller's side
// the running scan is the resource being removed — the row stays as history.
func (s *service) handleCancelScan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "scanID", "No such scan.")
	if !ok {
		return
	}
	row, err := s.scans.Cancel(r.Context(), id)
	if errors.Is(err, scan.ErrNotRunning) {
		// 409 rather than 404: the scan exists, it just is not running, and
		// telling the operator it does not exist would be a lie they would act
		// on.
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"That scan is not running any more.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: cancel scan", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, scanFromRow(row))
}
