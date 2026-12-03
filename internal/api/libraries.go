package api

import (
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// libraryFormats is the closed set. A library holds audiobooks or ebooks and
// never both — that is the model, not a limitation to work around, and
// it is why the format is fixed at creation rather than editable afterwards.
var libraryFormats = []string{"audiobook", "ebook"}

// library is a library as the API returns one.
type library struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Format is "audiobook" or "ebook".
	Format string `json:"format"`
	// IsDefault marks the library new books of this format land in: the first
	// one created for the format (DefaultLibraryForFormat). Languages are not a
	// library's any more — they belong to the people reading.
	IsDefault bool `json:"is_default"`
	// CanManage rides along from the ACL join so the client does not need a
	// second call to decide whether to render management affordances.
	CanManage bool `json:"can_manage"`
}

// handleListLibraries is the first ACL-scoped endpoint in the product, and it
// is deliberately the first one that was written.
//
// It goes through ListVisibleLibraries, whose JOIN against library_access IS
// the access control. A user with no row sees an empty list — not a
// 403, which would confirm libraries exist, and not everything, which is the
// failure the rule names as "works for one user".
func (s *service) handleListLibraries(w http.ResponseWriter, r *http.Request) {
	// Unreachable behind RequireUser. Handled rather than asserted so a
	// future refactor that drops the middleware fails closed instead of
	// listing every library in the database.
	user, ok := signedIn(w, r)
	if !ok {
		return
	}

	rows, err := s.q.ListVisibleLibraries(r.Context(), user.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list libraries", err)
		return
	}

	out := make([]library, 0, len(rows))
	for _, row := range rows {
		out = append(out, library{
			ID:        db.UUIDString(row.Library.ID),
			Name:      row.Library.Name,
			Format:    row.Library.Format,
			IsDefault: row.IsDefault,
			CanManage: row.CanManage,
		})
	}
	httpx.WritePage(w, out, "")
}

type createLibraryRequest struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	// Path is the library's first folder, created with it.
	//
	// Optional in the schema, always sent by the UI. A library and the folder
	// it reads from were two separate screens until an operator created two
	// libraries, went looking for "where does this store its data", and found
	// nothing — a library with no folder looks exactly like a configured one.
	Path string `json:"path"`
}

// handleCreateLibrary is admin-only, and that is `is_admin` rather than
// `can_manage`: creating a library is a global act, and can_manage is scoped to
// a library that by definition does not exist yet.
func (s *service) handleCreateLibrary(w http.ResponseWriter, r *http.Request) {
	admin, _ := auth.UserFrom(r.Context())

	var req createLibraryRequest
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)

	fields := map[string]string{}
	if req.Name == "" {
		fields["name"] = "Give the library a name."
	} else if len([]rune(req.Name)) > 100 {
		fields["name"] = "Names are at most 100 characters."
	}
	if !slices.Contains(libraryFormats, req.Format) {
		fields["format"] = "Choose audiobooks or ebooks. A library holds one or the other."
	}
	if req.Path != "" {
		cleaned, problem := cleanFolderPath(req.Path)
		if problem != "" {
			fields["path"] = problem
		}
		req.Path = cleaned
	}
	if len(fields) > 0 {
		httpx.WriteFieldErrors(w, r, fields)
		return
	}

	// ONE transaction for up to three writes. A library that exists without
	// the folder the operator gave it, or without the access grant that makes
	// it visible, is a half-created library nobody can tell apart from a
	// correct one — and both extra writes can fail on their own.
	tx, err := s.pool.Begin(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: begin create library", err)
		return
	}
	// Rollback after a successful Commit is a no-op, which is what makes the
	// unconditional defer safe and the early returns below correct.
	defer func() { _ = tx.Rollback(r.Context()) }()
	q := s.q.WithTx(tx)

	created, err := q.CreateLibrary(r.Context(), dbq.CreateLibraryParams{
		Name:   req.Name,
		Format: req.Format,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: create library", err)
		return
	}

	// Grant the creating admin access immediately, with can_manage.
	//
	// Without this a new library is invisible to the person who just made it —
	// admin is global but the CATALOGUE is scoped by library_access, and
	// nothing else grants a row. That reads as "creating a library did
	// nothing", which is the worst possible first impression of the ACL.
	if _, err := q.GrantLibraryAccess(r.Context(), dbq.GrantLibraryAccessParams{
		UserID:          admin.ID,
		LibraryID:       created.ID,
		CanManage:       true,
		GrantedByUserID: admin.ID,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: grant creator access", err)
		return
	}

	if req.Path != "" {
		if _, err := q.CreateRootFolder(r.Context(), dbq.CreateRootFolderParams{
			LibraryID: created.ID,
			Path:      req.Path,
		}); err != nil {
			// path is UNIQUE, because one directory registered twice would
			// catalogue every book in it twice. Reported against the field
			// rather than as a 500, since retyping the path is the fix.
			if db.IsUniqueViolation(err) {
				httpx.WriteFieldErrors(w, r, map[string]string{
					"path": "That folder is already registered. Check the Libraries tab.",
				})
				return
			}
			httpx.WriteInternal(w, r, s.logger, "api: create library root folder", err)
			return
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: commit create library", err)
		return
	}

	isDefault := false
	if first, err := s.q.DefaultLibraryForFormat(r.Context(), created.Format); err == nil {
		isDefault = first.ID == created.ID
	}
	httpx.WriteJSON(w, http.StatusCreated, library{
		ID:        db.UUIDString(created.ID),
		Name:      created.Name,
		Format:    created.Format,
		IsDefault: isDefault,
		CanManage: true,
	})
}

type updateLibraryRequest struct {
	Name string `json:"name"`
}

// handleUpdateLibrary renames. Format is deliberately not updatable: changing
// it would orphan every edition already filed under the library, and the honest
// operation for "I picked the wrong format" is to delete and recreate while it
// is still empty.
func (s *service) handleUpdateLibrary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "libraryID", "No such library.")
	if !ok {
		return
	}

	var req updateLibraryRequest
	if !decode(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		httpx.WriteFieldErrors(w, r, map[string]string{"name": "Give the library a name."})
		return
	}
	updated, err := s.q.UpdateLibrary(r.Context(), dbq.UpdateLibraryParams{
		Name:      req.Name,
		LibraryID: id,
	})
	if s.queryFailed(w, r, err, "No such library.", "api: update library") {
		return
	}

	isDefault := false
	if first, err := s.q.DefaultLibraryForFormat(r.Context(), updated.Format); err == nil {
		isDefault = first.ID == updated.ID
	}
	httpx.WriteJSON(w, http.StatusOK, library{
		ID:        db.UUIDString(updated.ID),
		Name:      updated.Name,
		Format:    updated.Format,
		IsDefault: isDefault,
		CanManage: true,
	})
}

// handleDeleteLibrary removes a library and, by cascade, its root folder rows
// and access grants.
//
// It does NOT touch a single file on disk, which is worth being loud about in
// the UI: an operator who reads "delete" as "delete my audiobooks" and one who
// reads it as "stop tracking these" need very different warnings, and only one
// of them is right.
func (s *service) handleDeleteLibrary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "libraryID", "No such library.")
	if !ok {
		return
	}
	if err := s.q.DeleteLibrary(r.Context(), id); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: delete library", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- access ----------

type libraryAccess struct {
	UserID      string `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	CanManage   bool   `json:"can_manage"`
}

func (s *service) handleListLibraryAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "libraryID", "No such library.")
	if !ok {
		return
	}
	rows, err := s.q.ListLibraryAccess(r.Context(), id)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list library access", err)
		return
	}
	out := make([]libraryAccess, 0, len(rows))
	for _, row := range rows {
		out = append(out, libraryAccess{
			UserID:      db.UUIDString(row.User.ID),
			Username:    row.User.Username,
			DisplayName: row.User.DisplayName,
			CanManage:   row.CanManage,
		})
	}
	httpx.WritePage(w, out, "")
}

type grantAccessRequest struct {
	CanManage bool `json:"can_manage"`
}

// handleGrantLibraryAccess is a PUT, not a POST, because GrantLibraryAccess is
// idempotent: it upserts and flips can_manage on conflict. That is exactly what
// a toggle in the UI needs, and it means clicking twice is harmless.
func (s *service) handleGrantLibraryAccess(w http.ResponseWriter, r *http.Request) {
	admin, _ := auth.UserFrom(r.Context())

	libID, ok := pathUUID(w, r, "libraryID", "No such library.")
	if !ok {
		return
	}
	userID, ok := pathUUID(w, r, "userID", "No such user.")
	if !ok {
		return
	}

	var req grantAccessRequest
	if !decode(w, r, &req) {
		return
	}

	if _, err := s.q.GrantLibraryAccess(r.Context(), dbq.GrantLibraryAccessParams{
		UserID:          userID,
		LibraryID:       libID,
		CanManage:       req.CanManage,
		GrantedByUserID: admin.ID,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: grant library access", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleRevokeLibraryAccess(w http.ResponseWriter, r *http.Request) {
	libID, ok := pathUUID(w, r, "libraryID", "No such library.")
	if !ok {
		return
	}
	userID, ok := pathUUID(w, r, "userID", "No such user.")
	if !ok {
		return
	}
	if err := s.q.RevokeLibraryAccess(r.Context(), dbq.RevokeLibraryAccessParams{
		UserID:    userID,
		LibraryID: libID,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: revoke library access", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---------- users ----------

// handleListUsers backs the access-granting picker. Admin-only, and the query
// selects columns explicitly so password_hash cannot reach a response body.
func (s *service) handleListUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListUsers(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list users", err)
		return
	}
	type apiUser struct {
		ID          string `json:"id"`
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		IsAdmin     bool   `json:"is_admin"`
		// Languages this person reads, first one primary.
		Languages []string `json:"languages"`
	}
	out := make([]apiUser, 0, len(rows))
	for _, u := range rows {
		out = append(out, apiUser{
			ID:          db.UUIDString(u.ID),
			Username:    u.Username,
			DisplayName: u.DisplayName,
			IsAdmin:     u.IsAdmin,
			Languages:   u.Languages,
		})
	}
	httpx.WritePage(w, out, "")
}

// userLibrary is one library as an admin sees it for one person: whether they
// can see it, and whether they manage it.
type userLibrary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Format    string `json:"format"`
	Granted   bool   `json:"granted"`
	CanManage bool   `json:"can_manage"`
}

// handleListUserLibraries backs a person's row under Settings → People: every
// library, granted or not, so the admin grants from the same list. Admin-only
// (the route's guard), and the person is named in the path, never assumed.
func (s *service) handleListUserLibraries(w http.ResponseWriter, r *http.Request) {
	userID, ok := pathUUID(w, r, "userID", "No such user.")
	if !ok {
		return
	}
	rows, err := s.q.ListLibrariesForUser(r.Context(), userID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list user libraries", err)
		return
	}
	out := make([]userLibrary, 0, len(rows))
	for _, row := range rows {
		out = append(out, userLibrary{
			ID:        db.UUIDString(row.Library.ID),
			Name:      row.Library.Name,
			Format:    row.Library.Format,
			Granted:   row.Granted,
			CanManage: row.CanManage,
		})
	}
	httpx.WritePage(w, out, "")
}

// ---------- shared ----------

// pathUUID parses a uuid out of a URL segment, answering 404 rather than 400
// when it is not one. A malformed id and a missing row are the same thing to
// the caller, and distinguishing them tells an unauthorised prober which ids
// have the right shape.
func pathUUID(w http.ResponseWriter, r *http.Request, param, notFound string) (pgtype.UUID, bool) {
	id, ok := db.ParseUUID(chi.URLParam(r, param))
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, notFound)
		return id, false
	}
	return id, true
}

// pathMark reads the {editionID} and the id of a mark on it (a bookmark or a
// highlight, under param) from the path. Whose mark it is, is the query's to
// check. False means the response is written.
func pathMark(w http.ResponseWriter, r *http.Request, param, notFound string) (edition, mark pgtype.UUID, ok bool) {
	if edition, ok = pathUUID(w, r, "editionID", "No such book."); !ok {
		return edition, mark, false
	}
	mark, ok = pathUUID(w, r, param, notFound)
	return edition, mark, ok
}

// libraryFilter reads the optional ?library_id= that narrows a shelf to one
// library. Absent is the zero UUID, which the queries' narg reads as every
// library the caller can see. False means the response is written.
func libraryFilter(w http.ResponseWriter, r *http.Request) (pgtype.UUID, bool) {
	v := r.URL.Query().Get("library_id")
	if v == "" {
		return pgtype.UUID{}, true
	}
	id, ok := db.ParseUUID(v)
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such library.")
	}
	return id, ok
}
