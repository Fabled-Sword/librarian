package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/ingest"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// reviewPageSize bounds each of the four queues.
//
// The whole point of a review queue is that it is answerable, so a page is
// what a person can work through rather than everything outstanding. Both list
// queries order least-confident first, so the top of the page is the part that
// most needs a human.
const reviewPageSize = 50

// relations is the closed set the column's CHECK allows. Validated here as
// well as in the database so a bad value gets a sentence rather than a
// constraint name — the database stays the authority.
var relations = []string{
	string(grouping.RelationSame),
	string(grouping.RelationVariant),
	string(grouping.RelationPartOf),
	string(grouping.RelationDistinct),
}

// reviewGrouping is "is this one book?" — a grouping the engine was not
// confident enough to confirm on its own.
type reviewGrouping struct {
	ID         string  `json:"id"`
	EditionID  string  `json:"edition_id"`
	LibraryID  string  `json:"library_id"`
	Title      string  `json:"title"`
	Format     string  `json:"format"`
	Status     string  `json:"status"`
	Confidence float64 `json:"confidence,omitempty"`
	// Signals is rendered, never queried into. Passed through as raw JSON so
	// the shape can change with the signal set without this struct or the
	// client needing to know.
	Signals json.RawMessage `json:"signals,omitempty"`
}

// reviewSide is one half of a proposed pair.
//
// THE LIBRARY IS PART OF THE QUESTION, not context. A scan withdraws a stale
// pair card only for groupings that scan itself saw, so "which library do I
// scan to clear this?" is answerable only if the card says where each side
// lives, without a grouping lookup per side to place it. The NAME travels with the id
// because the id is for the client and the name is for the person.
type reviewSide struct {
	GroupingID  string `json:"grouping_id"`
	EditionID   string `json:"edition_id"`
	Title       string `json:"title"`
	LibraryID   string `json:"library_id"`
	LibraryName string `json:"library_name"`
}

// reviewPair is "are these two the same book?"
type reviewPair struct {
	ID string `json:"id"`
	// Proposed is what the engine thinks: same | variant | part_of | distinct.
	Proposed   string     `json:"proposed"`
	Confidence float64    `json:"confidence,omitempty"`
	Left       reviewSide `json:"left"`
	Right      reviewSide `json:"right"`
	// Evidence must carry what SEPARATES the two candidates, not a verdict.
	// Confirming a guess you cannot inspect is not review.
	Evidence json.RawMessage `json:"evidence,omitempty"`
}

// reviewAlert is a disagreement raised during ingest.
type reviewAlert struct {
	ID         string          `json:"id"`
	LibraryID  string          `json:"library_id"`
	EntityKind string          `json:"entity_kind"`
	EntityID   string          `json:"entity_id"`
	FieldName  string          `json:"field_name"`
	Kind       string          `json:"kind"`
	Severity   string          `json:"severity"`
	Detail     json.RawMessage `json:"detail,omitempty"`
	RaisedAt   string          `json:"raised_at"`
	// BookTitle names what the alert is ABOUT. Omitted for an alert on a
	// person or a series, which reach no work — the card names the kind of
	// thing instead rather than showing an empty line.
	BookTitle string `json:"book_title,omitempty"`
	// BookFormat is the copy's format, audiobook or ebook, when the alert is
	// about an edition — for a card that acts on that copy.
	BookFormat string `json:"book_format,omitempty"`
}

// reviewQueue is all four in one payload.
//
// One request rather than four, because they are one question to the operator
// — what does this library need me to decide? — and four endpoints would make
// an empty queue arrive as four separate empties.
type reviewQueue struct {
	Groupings []reviewGrouping `json:"groupings"`
	Pairs     []reviewPair     `json:"pairs"`
	Alerts    []reviewAlert    `json:"alerts"`
	// Flags is the one list here nobody else raised: records a PERSON marked
	// as wrong. It belongs beside the other three because it is the same
	// question — what does this library need me to decide — and because a
	// flag with no queue behind it is a button that files things into a
	// drawer.
	Flags []dataFlag `json:"flags"`
	// Totals is how much is OUTSTANDING, which is not the length of the three
	// lists above — those are one page each. The nav badge summed the lengths
	// and so read far more than was really outstanding, and could
	// never move: clearing the visible fifty only pulls the next fifty into
	// the same cap.
	Totals reviewTotals `json:"totals"`
	// Page is which page of each queue this response carries.
	Page reviewPages `json:"page"`
}

// reviewPages is which page of each queue was returned, echoed back so a
// client never has to remember what it asked for.
type reviewPages struct {
	Groupings int `json:"groupings"`
	Pairs     int `json:"pairs"`
	Alerts    int `json:"alerts"`
	Flags     int `json:"flags"`
}

// reviewTotals is the size of each queue, page or no page.
type reviewTotals struct {
	Groupings int64 `json:"groupings"`
	Pairs     int64 `json:"pairs"`
	Alerts    int64 `json:"alerts"`
	Flags     int64 `json:"flags"`
	// All is the badge's number, summed HERE rather than by each client, so
	// three clients cannot disagree about what "waiting" means.
	All int64 `json:"all"`
}

func numeric(n pgtype.Numeric) float64 {
	if !n.Valid {
		return 0
	}
	f, err := n.Float64Value()
	if err != nil || !f.Valid {
		return 0
	}
	return f.Float64
}

// rawJSON passes a jsonb column straight through.
//
// Empty and `null` both become nothing rather than the literal "null", which a
// client would have to special-case on every read.
func rawJSON(b []byte) json.RawMessage {
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	return json.RawMessage(b)
}

// ---------- authorisation ----------
//
// Reads in this file are scoped structurally: every list query JOINs
// library_access, so it cannot return a row the caller may not see. WRITES are
// checked here with UserCanManageLibrary, which is the split this codebase
// already uses and which that function's own comment describes as "the single
// authorisation check every mutating library-scoped handler calls".
//
// Every failure answers 404 rather than 403, matching pathUUID: telling an
// unauthorised caller that a row exists is itself a disclosure.

// canManageGrouping resolves a grouping to its library and asks whether the
// caller may change it.
func (s *service) canManageGrouping(ctx context.Context, userID, groupingID pgtype.UUID) (dbq.GetEditionForGroupingRow, bool, error) {
	row, err := s.q.GetEditionForGrouping(ctx, groupingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, err
	}
	ok, err := s.q.UserCanManageLibrary(ctx, dbq.UserCanManageLibraryParams{
		UserID:    userID,
		LibraryID: row.Edition.LibraryID,
	})
	return row, ok, err
}

// groupingForManager is canManageGrouping answered: a grouping the caller
// cannot manage is the same 404 as one that does not exist, as bookForManager
// answers for a book. False means the response is written.
func (s *service) groupingForManager(w http.ResponseWriter, r *http.Request, userID, groupingID pgtype.UUID, notFound, doing string) (dbq.GetEditionForGroupingRow, bool) {
	row, allowed, err := s.canManageGrouping(r.Context(), userID, groupingID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, doing, err)
		return row, false
	}
	if !allowed {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, notFound)
	}
	return row, allowed
}

// ---------- reading the queue ----------

func (s *service) handleReviewQueue(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	out := reviewQueue{
		Groupings: []reviewGrouping{},
		Pairs:     []reviewPair{},
		Alerts:    []reviewAlert{},
		Flags:     []dataFlag{},
	}

	// PER-QUEUE paging, because the queues are wildly different sizes —
	// alerts can outnumber the other two many times over — and a
	// single page number across all three would drag two empty lists along
	// behind the one being read.
	//
	// An out-of-range page is an empty list rather than an error: the operator
	// working down a queue that shrinks as they answer it should reach the end
	// quietly, not be told they did something wrong.
	gPage := pageParam(r, "groupings_page")
	pPage := pageParam(r, "pairs_page")
	aPage := pageParam(r, "alerts_page")
	fPage := pageParam(r, "flags_page")
	out.Page = reviewPages{Groupings: gPage, Pairs: pPage, Alerts: aPage, Flags: fPage}

	groupings, err := s.q.ListGroupingsNeedingReview(r.Context(), dbq.ListGroupingsNeedingReviewParams{
		UserID:     user.ID,
		PageOffset: int32(gPage * reviewPageSize),
		PageLimit:  reviewPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list groupings needing review", err)
		return
	}
	for _, g := range groupings {
		title := g.Work.Title
		if g.Edition.Title != nil && *g.Edition.Title != "" {
			title = *g.Edition.Title
		}
		out.Groupings = append(out.Groupings, reviewGrouping{
			ID:         db.UUIDString(g.BookGrouping.ID),
			EditionID:  db.UUIDString(g.Edition.ID),
			LibraryID:  db.UUIDString(g.Edition.LibraryID),
			Title:      title,
			Format:     g.Edition.Format,
			Status:     g.BookGrouping.Status,
			Confidence: numeric(g.BookGrouping.Confidence),
			Signals:    rawJSON(g.BookGrouping.Signals),
		})
	}

	pairs, err := s.q.ListReconciliationsNeedingReview(r.Context(), dbq.ListReconciliationsNeedingReviewParams{
		UserID:     user.ID,
		PageOffset: int32(pPage * reviewPageSize),
		PageLimit:  reviewPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list reconciliations needing review", err)
		return
	}
	for _, p := range pairs {
		out.Pairs = append(out.Pairs, reviewPair{
			ID:         db.UUIDString(p.GroupingReconciliation.ID),
			Proposed:   p.GroupingReconciliation.Proposed,
			Confidence: numeric(p.GroupingReconciliation.Confidence),
			Left: reviewSide{
				GroupingID:  db.UUIDString(p.GroupingReconciliation.LeftID),
				EditionID:   db.UUIDString(p.LeftEditionID),
				Title:       p.LeftTitle,
				LibraryID:   db.UUIDString(p.LeftLibraryID),
				LibraryName: p.LeftLibraryName,
			},
			Right: reviewSide{
				GroupingID:  db.UUIDString(p.GroupingReconciliation.RightID),
				EditionID:   db.UUIDString(p.RightEditionID),
				Title:       p.RightTitle,
				LibraryID:   db.UUIDString(p.RightLibraryID),
				LibraryName: p.RightLibraryName,
			},
			Evidence: rawJSON(p.GroupingReconciliation.Evidence),
		})
	}

	alerts, err := s.q.ListOpenAlertsForManager(r.Context(), dbq.ListOpenAlertsForManagerParams{
		UserID:     user.ID,
		PageOffset: int32(aPage * reviewPageSize),
		PageLimit:  reviewPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list open alerts", err)
		return
	}
	for _, a := range alerts {
		card := alertCard(a.MetadataAlert, a.BookTitle)
		card.BookFormat = pointer.Val(a.BookFormat)
		out.Alerts = append(out.Alerts, card)
	}

	flags, err := s.q.ListOpenDataFlags(r.Context(), dbq.ListOpenDataFlagsParams{
		UserID:     user.ID,
		PageOffset: int32(fPage * reviewPageSize),
		PageLimit:  reviewPageSize,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list data flags", err)
		return
	}
	for _, f := range flags {
		card := flagFrom(f.DataFlag)
		card.BookTitle = f.BookTitle
		if f.RaisedBy != nil {
			card.RaisedBy = *f.RaisedBy
		}
		out.Flags = append(out.Flags, card)
	}

	// The totals LAST, and best-effort: a badge that failed to count is worth
	// less than a queue that failed to load, and refusing the whole response
	// over it would take the working part down with it. A zero total beside a
	// non-empty page is visibly wrong, which is the right way to fail.
	if n, err := s.q.CountGroupingsNeedingReview(r.Context(), user.ID); err == nil {
		out.Totals.Groupings = n
	} else {
		s.logger.Warn("api: count groupings needing review", "err", err)
	}
	if n, err := s.q.CountReconciliationsNeedingReview(r.Context(), user.ID); err == nil {
		out.Totals.Pairs = n
	} else {
		s.logger.Warn("api: count reconciliations needing review", "err", err)
	}
	if n, err := s.q.CountOpenAlertsForManager(r.Context(), user.ID); err == nil {
		out.Totals.Alerts = n
	} else {
		s.logger.Warn("api: count open alerts", "err", err)
	}
	if n, err := s.q.CountOpenDataFlags(r.Context(), user.ID); err == nil {
		out.Totals.Flags = n
	} else {
		s.logger.Warn("api: count data flags", "err", err)
	}
	out.Totals.All = out.Totals.Groupings + out.Totals.Pairs + out.Totals.Alerts + out.Totals.Flags

	httpx.WriteJSON(w, http.StatusOK, out)
}

// reviewFile is one member of a grouping — the evidence a person actually
// reads when deciding whether these files are one book.
type reviewFile struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	// Root is the library folder the file sits under, so the card can show
	// the path relative to it and group the files by folder: a card
	// of thirty-two files that all begin /media/audiobooks/ reads as
	// thirty-two copies of that prefix.
	Root      string  `json:"root,omitempty"`
	Ordinal   int32   `json:"ordinal"`
	Role      string  `json:"role"`
	SizeBytes int64   `json:"size_bytes"`
	Duration  float64 `json:"duration_seconds,omitempty"`
	Codec     string  `json:"codec,omitempty"`
	Bitrate   int32   `json:"bitrate,omitempty"`
	// Stated is what an ebook says about itself inside, read when the card
	// asks. Absent for audio, and for a file that could not be read.
	Stated *statedFile `json:"stated,omitempty"`
}

// rootPaths answers "which library folder is this file under?" by root folder
// id, for a page that shows paths relative to their library. One
// request's files almost always share a root or two, so each is read once.
// An unknown root is "", which a page shows as the path in full.
func (s *service) rootPaths(ctx context.Context) func(pgtype.UUID) string {
	seen := map[pgtype.UUID]string{}
	return func(id pgtype.UUID) string {
		if !id.Valid {
			return ""
		}
		if p, ok := seen[id]; ok {
			return p
		}
		rf, err := s.q.GetRootFolder(ctx, id)
		if err != nil {
			s.logger.Warn("api: file root", "err", err)
		}
		seen[id] = rf.Path
		return rf.Path
	}
}

// statedFile is the evidence a person needs to answer "is this one book?"
// for an ebook: which book the file says it is, by whom, and in what
// language, because without seeing the contents a person cannot pick between
// the options.
type statedFile struct {
	Title    string   `json:"title,omitempty"`
	Authors  []string `json:"authors,omitempty"`
	ISBN     string   `json:"isbn,omitempty"`
	Language string   `json:"language,omitempty"`
}

// statedAbout reads one ebook's own metadata, or nil. Best effort: a file
// that has moved or will not open is a card without this line, not an error.
func statedAbout(path string) *statedFile {
	if !grouping.EbookContainers[strings.ToLower(filepath.Ext(path))] {
		return nil
	}
	t, err := scanner.ReadStated(path)
	if err != nil {
		return nil
	}
	out := statedFile{Title: t.Title, Authors: t.Creators, Language: t.Language}
	if len(out.Authors) == 0 && t.Artist != "" {
		out.Authors = []string{t.Artist}
	}
	if len(t.ISBNs) > 0 {
		out.ISBN = t.ISBNs[0]
	}
	if out.Title == "" && len(out.Authors) == 0 && out.ISBN == "" && out.Language == "" {
		return nil
	}
	return &out
}

func (s *service) handleGroupingFiles(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "groupingID", "No such grouping.")
	if !ok {
		return
	}

	// Reading the files behind a decision is reading the decision, so this is
	// gated the same way changing it is.
	if _, ok := s.groupingForManager(w, r, user.ID, id, "No such grouping.", "api: grouping access"); !ok {
		return
	}

	rows, err := s.q.ListGroupingMembers(r.Context(), id)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: grouping members", err)
		return
	}
	out := make([]reviewFile, 0, len(rows))
	rootOf := s.rootPaths(r.Context())
	for _, m := range rows {
		f := reviewFile{
			ID: db.UUIDString(m.MediaFile.ID),
			// CurrentPath, not a stored "path": identity here is the content
			// hash, and the path is only where the file was last seen.
			Path:      m.MediaFile.CurrentPath,
			Root:      rootOf(m.MediaFile.RootFolderID),
			Ordinal:   m.Ordinal,
			Role:      m.Role,
			SizeBytes: m.MediaFile.SizeBytes,
			Duration:  numeric(m.MediaFile.DurationSeconds),
			Stated:    statedAbout(m.MediaFile.CurrentPath),
		}
		if m.MediaFile.Codec != nil {
			f.Codec = *m.MediaFile.Codec
		}
		if m.MediaFile.Bitrate != nil {
			f.Bitrate = *m.MediaFile.Bitrate
		}
		out = append(out, f)
	}
	httpx.WritePage(w, out, "")
}

// ---------- settling ----------

type resolveGroupingRequest struct {
	// Answer is one_book | not_one_book — the two halves of the question the
	// card asks, and nothing else.
	//
	// A body rather than two endpoints, matching the pair resolver next door:
	// the question is one question, and a client that can express "yes" but
	// not "no" is the defect this replaced.
	Answer string `json:"answer"`
}

// groupingStatusFor maps an answer to what it means in the schema.
//
// `quarantined` and not a deletion, ever. "These files are not one book" is a
// statement about how they are FILED, and the fix is on disk — several books
// share a folder, and no rule the engine has access to knows where one ends.
// So the answer is recorded, the queue stops asking, the audio stays exactly
// where it is, and the next scan of a re-filed directory decides again.
func groupingStatusFor(answer string) (string, bool) {
	switch answer {
	case "one_book":
		return "confirmed", true
	case "not_one_book":
		return "quarantined", true
	default:
		return "", false
	}
}

// handleResolveGrouping records a human's answer to "is this one book?".
//
// The confidence and signals are carried through unchanged: they are the
// EVIDENCE the decision was made on, and rewriting them would erase why a
// human answered either way. Only status and decided_by move.
func (s *service) handleResolveGrouping(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	id, ok := pathUUID(w, r, "groupingID", "No such grouping.")
	if !ok {
		return
	}
	var body resolveGroupingRequest
	if !decode(w, r, &body) {
		return
	}
	status, ok := groupingStatusFor(body.Answer)
	if !ok {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeValidation,
			"That is not an answer to this question.")
		return
	}

	row, ok := s.groupingForManager(w, r, user.ID, id, "No such grouping.", "api: grouping access")
	if !ok {
		return
	}

	current, err := s.q.GetGroupingForEdition(r.Context(), row.Edition.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: load grouping", err)
		return
	}

	updated, err := s.q.UpsertBookGrouping(r.Context(), dbq.UpsertBookGroupingParams{
		EditionID:  row.Edition.ID,
		Status:     status,
		Confidence: current.Confidence,
		Signals:    current.Signals,
		// 'human', so a later rescan can tell a person's decision from the
		// engine's and never overturn it.
		DecidedBy: "human",
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: resolve grouping", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, reviewGrouping{
		ID:         db.UUIDString(updated.ID),
		EditionID:  db.UUIDString(updated.EditionID),
		LibraryID:  db.UUIDString(row.Edition.LibraryID),
		Format:     row.Edition.Format,
		Status:     updated.Status,
		Confidence: numeric(updated.Confidence),
		Signals:    rawJSON(updated.Signals),
	})
}

type resolvePairRequest struct {
	// Resolution is same | variant | part_of | distinct.
	Resolution string `json:"resolution"`
	// Keep names the surviving grouping and must be one side of the pair.
	//
	// The caller chooses because for `part_of` the ORDER is meaning — part 1
	// before part 2 — and no rule the scanner has access to can infer intent.
	Keep string `json:"keep"`
}

// handleResolvePair settles "are these two the same book?" and carries out
// what the answer means.
func (s *service) handleResolvePair(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	id, ok := pathUUID(w, r, "pairID", "No such pair.")
	if !ok {
		return
	}

	var req resolvePairRequest
	if !decode(w, r, &req) {
		return
	}
	req.Resolution = strings.TrimSpace(req.Resolution)

	rec, err := s.q.GetReconciliation(r.Context(), id)
	if s.queryFailed(w, r, err, "No such pair.", "api: load reconciliation") {
		return
	}

	// BOTH sides, matching the two library_access joins the list query makes:
	// resolving one of these merges or splits books, so being able to manage
	// only half the question is not enough to answer it.
	for _, side := range []pgtype.UUID{rec.LeftID, rec.RightID} {
		if _, ok := s.groupingForManager(w, r, user.ID, side, "No such pair.", "api: pair access"); !ok {
			return
		}
	}

	fields := map[string]string{}
	if !slices.Contains(relations, req.Resolution) {
		fields["resolution"] = "Choose one of: same, variant, part_of, distinct."
	}
	keep, keepOK := db.ParseUUID(req.Keep)
	if !keepOK || (keep != rec.LeftID && keep != rec.RightID) {
		fields["keep"] = "Choose which of the two books survives."
	}
	if len(fields) > 0 {
		httpx.WriteFieldErrors(w, r, fields)
		return
	}

	// ONE transaction, the same shape ingest.Runner.reconcileOne uses: the
	// applier shares it so the merge and the row recording it commit together
	// or not at all.
	var applied ingest.Applied
	err = db.InTx(r.Context(), s.pool, func(q *dbq.Queries) error {
		var err error
		applied, err = (&ingest.Applier{Q: q}).Apply(r.Context(), id, grouping.Relation(req.Resolution), keep, "human", user.ID)
		return err
	})
	if errors.Is(err, ingest.ErrHasUserData) {
		// Refusing is correct and the message has to say why: the losing
		// edition carries somebody's progress, and merging would silently
		// discard it. Neither answer belongs to a scanner OR to a handler.
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"That book has reading progress, bookmarks or highlights on it. Merging would discard them, so it was not merged.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: apply resolution", err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"id":               db.UUIDString(applied.ReconciliationID),
		"resolution":       string(applied.Resolution),
		"kept_grouping":    db.UUIDString(applied.KeptGrouping),
		"removed_edition":  db.UUIDString(applied.RemovedEdition),
		"members_absorbed": applied.MembersAbsorbed,
		// True when somebody else answered it first. Reported rather than
		// hidden, so two operators working the queue together can see why the
		// row vanished.
		"already_settled": applied.AlreadySettled,
	})
}

// alertDismissed is the one resolution a review card can file.
//
// The column's CHECK takes four:
// accepted, dismissed, edited — and `withdrawn`, which is the ENGINE's word
// for "the condition this alert reported is gone" and is written by
// WithdrawScanAlert, never by a person. The other three describe what somebody
// DID about a disagreement, and only one of them is a thing a review card can
// do: accepting a provider's value or editing it by hand are acts of the
// metadata editor, which resolves the alert as part of the edit rather than by
// posting a word here.
//
// So the word lives HERE, once, and the route carries the intent: the client
// sends no resolution, so it cannot send a wrong one, and the vocabulary is
// not repeated in the handler, the web client and its tests.
const alertDismissed = "dismissed"

// handleDismissAlert records that a person looked at an alert and judged it not
// worth acting on. NO BODY: see alertDismissed.
func (s *service) handleDismissAlert(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	id, ok := pathUUID(w, r, "alertID", "No such alert.")
	if !ok {
		return
	}

	// ResolveMetadataAlert matches on id alone, so without this lookup the
	// endpoint would be reachable by anyone who can guess a uuid.
	alert, err := s.q.GetMetadataAlert(r.Context(), id)
	if s.queryFailed(w, r, err, "No such alert.", "api: load alert") {
		return
	}
	allowed, err := s.q.UserCanManageLibrary(r.Context(), dbq.UserCanManageLibraryParams{
		UserID:    user.ID,
		LibraryID: alert.LibraryID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: alert access", err)
		return
	}
	if !allowed {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such alert.")
		return
	}

	resolution := alertDismissed
	updated, err := s.q.ResolveMetadataAlert(r.Context(), dbq.ResolveMetadataAlertParams{
		AlertID:          id,
		ResolvedByUserID: user.ID,
		Resolution:       &resolution,
	})
	// `AND resolved_at IS NULL` makes the update idempotent, so no row means
	// somebody already dealt with it — a 409 rather than a 404, because the
	// alert exists and the caller can see it.
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict, "That alert has already been resolved.")
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: resolve alert", err)
		return
	}

	// Without the title, as this answer always was (book_title is omitempty).
	httpx.WriteJSON(w, http.StatusOK, alertCard(updated, nil))
}
