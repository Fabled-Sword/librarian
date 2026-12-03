package api

import (
	"net/http"
	"path/filepath"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// cleanFolderPath normalises an operator-typed path, and names what is wrong
// with it rather than returning a bare bool.
//
// Trailing slashes would make two rows for one directory, which then scans
// everything twice. Cleaned here rather than trusted from a text input.
func cleanFolderPath(raw string) (path, problem string) {
	path = filepath.Clean(strings.TrimSpace(raw))
	switch {
	case path == "" || path == ".":
		return path, "Give the folder's full path."
	case !filepath.IsAbs(path):
		// A relative path resolves against the container's working directory,
		// which is not a place any media lives.
		return path, "Use an absolute path, starting with /."
	}
	return path, ""
}

// rootFolder is a root folder as the API returns one.
type rootFolder struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
	// LibraryID and LibraryName name the library the folder belongs to.
	LibraryID     string `json:"library_id,omitempty"`
	LibraryName   string `json:"library_name,omitempty"`
	LibraryFormat string `json:"library_format,omitempty"`
	// RescanQueued means a walk of this folder has been asked for and has not
	// happened yet — the concurrency cap was full when it was requested, and
	// the scheduler will start it as a slot frees.
	//
	// COMPUTED BY THE SERVER, from the same query the scheduler drains, so
	// there is one definition of "still wanted" rather than a second one in
	// the client comparing a watermark against the last scan it happens to
	// have polled.
	RescanQueued bool `json:"rescan_queued,omitempty"`
}

func (s *service) handleListRootFolders(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListAllRootFolders(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list root folders", err)
		return
	}

	// The scheduler's own predicate, asked here rather than re-derived: it
	// returns the roots still waiting for a walk, which is at most one row per
	// folder and usually none. Best-effort — a folder list that cannot say
	// "queued" is worth rendering, and the badge is the least important thing
	// on the row.
	queued := map[string]bool{}
	if wanting, err := s.q.RootsWantingRescan(r.Context()); err != nil {
		s.logger.Warn("api: could not ask which folders want a rescan", "err", err)
	} else {
		for _, root := range wanting {
			queued[db.UUIDString(root.ID)] = true
		}
	}

	out := make([]rootFolder, 0, len(rows))
	for _, row := range rows {
		rf := rootFolder{
			ID:        db.UUIDString(row.ID),
			Path:      row.Path,
			Enabled:   row.Enabled,
			LibraryID: db.UUIDString(row.LibraryID),
		}
		if row.LibraryName != nil {
			rf.LibraryName = *row.LibraryName
		}
		if row.LibraryFormat != nil {
			rf.LibraryFormat = *row.LibraryFormat
		}
		rf.RescanQueued = queued[rf.ID]
		out = append(out, rf)
	}
	httpx.WritePage(w, out, "")
}

type createRootFolderRequest struct {
	Path      string `json:"path"`
	LibraryID string `json:"library_id"`
}

func (s *service) handleCreateRootFolder(w http.ResponseWriter, r *http.Request) {
	var req createRootFolderRequest
	if !decode(w, r, &req) {
		return
	}
	fields := map[string]string{}
	cleaned, problem := cleanFolderPath(req.Path)
	if problem != "" {
		fields["path"] = problem
	}
	req.Path = cleaned

	libID, ok := db.ParseUUID(req.LibraryID)
	if !ok {
		fields["library_id"] = "Choose which library this folder belongs to."
	}

	if len(fields) > 0 {
		httpx.WriteFieldErrors(w, r, fields)
		return
	}

	created, err := s.q.CreateRootFolder(r.Context(), dbq.CreateRootFolderParams{
		LibraryID: libID,
		Path:      req.Path,
	})
	if err != nil {
		// The schema enforces the same rules in CHECK constraints, and it
		// is the authority. Translating them back into field errors means a
		// database-level refusal still reaches the person as a sentence rather
		// than a 500 — and the constraint NAMES are why the message can say
		// which rule was broken (each rule is its own named constraint).
		if db.IsCheckViolation(err) && db.ConstraintName(err) == "root_folders_library_required" {
			httpx.WriteFieldErrors(w, r, map[string]string{
				"library_id": "Choose which library this folder belongs to.",
			})
			return
		}
		if db.IsUniqueViolation(err) {
			httpx.WriteFieldErrors(w, r, map[string]string{
				"path": "That folder is already registered.",
			})
			return
		}
		httpx.WriteInternal(w, r, s.logger, "api: create root folder", err)
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, rootFolder{
		ID:        db.UUIDString(created.ID),
		Path:      created.Path,
		Enabled:   created.Enabled,
		LibraryID: db.UUIDString(created.LibraryID),
	})
}

type updateRootFolderRequest struct {
	Enabled bool `json:"enabled"`
}

// handleUpdateRootFolder pauses or resumes a root.
//
// Enabling is the only mutable field on purpose. Changing a root's PATH after
// files have been scanned under it would leave every media_file row pointing at
// somewhere that no longer exists, with nothing to indicate why the library
// went empty — the honest operation is to add the new root and remove the old.
func (s *service) handleUpdateRootFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "rootID", "No such folder.")
	if !ok {
		return
	}
	var req updateRootFolderRequest
	if !decode(w, r, &req) {
		return
	}

	updated, err := s.q.SetRootFolderEnabled(r.Context(), dbq.SetRootFolderEnabledParams{
		Enabled:      req.Enabled,
		RootFolderID: id,
	})
	if s.queryFailed(w, r, err, "No such folder.", "api: update root folder") {
		return
	}

	httpx.WriteJSON(w, http.StatusOK, rootFolder{
		ID:        db.UUIDString(updated.ID),
		Path:      updated.Path,
		Enabled:   updated.Enabled,
		LibraryID: db.UUIDString(updated.LibraryID),
	})
}

// handleDeleteRootFolder forgets a folder. Files on disk are untouched — the
// UI has to say so, because "remove" reads as "delete my books" to anyone who
// has not thought about it.
func (s *service) handleDeleteRootFolder(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "rootID", "No such folder.")
	if !ok {
		return
	}
	if err := s.q.DeleteRootFolder(r.Context(), id); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: delete root folder", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
