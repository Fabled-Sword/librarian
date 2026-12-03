package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/scan"
	"github.com/Fabled-Sword/librarian/internal/tidy"
)

// resetConfirmWord is what the operator has to type to mean it.
//
// A typed word rather than a second "are you sure" dialog: a confirmation you
// dismiss with the same click that opened it is not a confirmation. Compared
// case-insensitively and trimmed — the guard is against an accidental click,
// not against sloppy typing.
const resetConfirmWord = "erase"

type resetCatalogueRequest struct {
	Confirm string `json:"confirm"`
}

type resetCatalogueResponse struct {
	Removed scan.ResetCounts `json:"removed"`
	// Started names the scans that began right after the wipe. Possibly fewer
	// than there are folders: the concurrency cap refuses the rest, and the
	// scheduler picks those up within the minute.
	Started []apiScan `json:"started"`
}

// handleResetCatalogue empties the derived catalogue and starts scanning again.
//
// One endpoint rather than two, because "wipe" alone is not a state anyone
// wants to be in — an empty catalogue with the folders still configured is a
// half-finished action, and the scheduler would restart the scans a minute
// later regardless. Doing it here means the operator sees it happen.
func (s *service) handleResetCatalogue(w http.ResponseWriter, r *http.Request) {
	var req resetCatalogueRequest
	if !decode(w, r, &req) {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(req.Confirm), resetConfirmWord) {
		httpx.WriteFieldErrors(w, r, map[string]string{
			"confirm": "Type " + resetConfirmWord + " to confirm.",
		})
		return
	}

	removed, err := s.scans.ResetCatalogue(r.Context())
	switch {
	case errors.Is(err, scan.ErrCatalogueBusy):
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"A scan is running. Stop it on the Libraries tab, then erase the catalogue.")
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: reset catalogue", err)
		return
	}

	admin, _ := auth.UserFrom(r.Context())
	roots, err := s.q.ListScannableRoots(r.Context())
	if err != nil {
		// The catalogue IS gone — reporting a 500 here would say the opposite.
		// Answer with the wipe and no scans; the scheduler starts them.
		s.logger.Error("api: could not list roots after a reset", "err", err)
		httpx.WriteJSON(w, http.StatusOK, resetCatalogueResponse{Removed: removed, Started: []apiScan{}})
		return
	}

	started := make([]apiScan, 0, len(roots))
	for _, root := range roots {
		// Incremental, not full. With every hash and every grouping decision
		// gone there is nothing for an incremental scan to skip, so the two
		// modes do identical work here and the cheap default is the honest
		// name for it.
		row, err := s.scans.Begin(r.Context(), root.ID, admin.ID, scan.ModeIncremental)
		if err != nil {
			// At capacity, or a folder that stopped being scannable between
			// the list and the claim. Skipped rather than fatal: one folder
			// must not hold up the others, and the scheduler retries.
			s.logger.Info("api: did not start a scan after the reset",
				"root", db.UUIDString(root.ID), "err", err)
			continue
		}
		started = append(started, scanFromRow(row))
	}

	httpx.WriteJSON(w, http.StatusOK, resetCatalogueResponse{Removed: removed, Started: started})
}

// tidyStatus is the daily tidy's last pass. At is null before the
// first, so the page can say "not yet" rather than show the year 1.
type tidyStatus struct {
	At    *time.Time   `json:"at"`
	Swept []tidy.Swept `json:"swept"`
	Error string       `json:"error,omitempty"`
}

func (s *service) handleTidyStatus(w http.ResponseWriter, _ *http.Request) {
	st := s.tidy.Status()
	out := tidyStatus{Swept: st.Swept, Error: st.Error}
	if !st.At.IsZero() {
		out.At = &st.At
	}
	if out.Swept == nil {
		out.Swept = []tidy.Swept{}
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
