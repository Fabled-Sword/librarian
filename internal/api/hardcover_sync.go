package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/hcsync"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A READER'S STATUS TO THEIR HARDCOVER.
//
// The handlers that change reading — first play, finished, did not finish —
// queue the new status in hardcover_outbox and wake internal/hcsync, which
// sends it. Queuing never fails the request: the reading is what the reader
// asked for, and a status that could not be queued is logged, not answered.
// The queue itself refuses rows for a reader who has not linked Hardcover,
// has turned sending off, or keeps this book off it.

// queueHardcover queues a status for the reader's book and wakes the sender.
func (s *service) queueHardcover(ctx context.Context, user, edition pgtype.UUID, status int) {
	if err := s.q.QueueHardcoverStatus(ctx, dbq.QueueHardcoverStatusParams{
		UserID: user, EditionID: edition, StatusID: int32(status),
	}); err != nil {
		s.logger.Warn("api: could not queue a Hardcover status", "status", status, "error", err)
		return
	}
	s.wakeHardcover()
}

// queueHardcoverStarted queues "currently reading" the first time a reader
// plays or opens a book.
func (s *service) queueHardcoverStarted(ctx context.Context, user, edition pgtype.UUID) {
	if err := s.q.QueueHardcoverStarted(ctx, dbq.QueueHardcoverStartedParams{
		UserID: user, EditionID: edition,
	}); err != nil {
		s.logger.Warn("api: could not queue a Hardcover start", "error", err)
		return
	}
	s.wakeHardcover()
}

// queueHardcoverUndone is what taking back a finish or a did-not-finish sends:
// back to "currently reading" if the reader has started the book, and nothing
// if they had not — Hardcover then keeps what it had, since there is no
// status meaning "never mind".
func (s *service) queueHardcoverUndone(ctx context.Context, user, edition pgtype.UUID) {
	started, err := s.q.HasReadingPosition(ctx, dbq.HasReadingPositionParams{UserID: user, EditionID: edition})
	if err != nil || !started {
		return
	}
	s.queueHardcover(ctx, user, edition, providers.HardcoverStatusReading)
}

// markHardcoverProgress records that the reader's position moved, for their
// Hardcover: due in a few minutes while they play, at once on a stop.
// A no-op in SQL for a reader not sending to Hardcover.
func (s *service) markHardcoverProgress(ctx context.Context, user, edition pgtype.UUID, stopped bool) {
	if err := s.q.MarkHardcoverProgress(ctx, dbq.MarkHardcoverProgressParams{
		UserID: user, EditionID: edition, Stopped: stopped, DebounceSeconds: hcsync.DebounceSeconds,
	}); err != nil {
		s.logger.Warn("api: could not mark Hardcover progress", "error", err)
		return
	}
	if stopped {
		s.wakeHardcover()
	}
}

func (s *service) wakeHardcover() {
	if s.hcsync != nil {
		s.hcsync.Wake()
	}
}

// ---------- did not finish ----------

type dnfJSON struct {
	DNF bool `json:"did_not_finish"`
}

// handleMarkDNF records that the reader gave up on this book. The ACL is the
// statement's, as with finishing: a book they cannot see is "no such book".
func (s *service) handleMarkDNF(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	if _, ok := s.bookFor(w, r, user.ID, id, "api: check book before did-not-finish"); !ok {
		return
	}
	if _, err := s.q.MarkDNF(r.Context(), dbq.MarkDNFParams{UserID: user.ID, EditionID: id}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: mark did not finish", err)
		return
	}
	s.queueHardcover(r.Context(), user.ID, id, providers.HardcoverStatusDNF)
	httpx.WriteJSON(w, http.StatusOK, dnfJSON{DNF: true})
}

// handleUnmarkDNF takes it back. The caller's own row, so no ACL: losing a
// library must not strand a mark they cannot remove.
func (s *service) handleUnmarkDNF(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	n, err := s.q.UnmarkDNF(r.Context(), dbq.UnmarkDNFParams{UserID: user.ID, EditionID: id})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: unmark did not finish", err)
		return
	}
	if n > 0 {
		s.queueHardcoverUndone(r.Context(), user.ID, id)
	}
	httpx.WriteJSON(w, http.StatusOK, dnfJSON{DNF: false})
}

// ---------- the reader's switches ----------

// hardcoverSyncJSON is a book's Hardcover sending, on the detail read. Absent
// for a reader who has not linked Hardcover: there is nothing to say.
type hardcoverSyncJSON struct {
	// Sending is the reader's own switch, account-wide.
	Sending bool `json:"sending"`
	// Skipped is this book kept off Hardcover.
	Skipped bool `json:"skipped"`
	// LastState and LastResult are what happened to the latest status queued
	// for this book: pending, sent, unchanged, skipped or failed, and why.
	LastState  string `json:"last_state,omitempty"`
	LastResult string `json:"last_result,omitempty"`
	// ProgressSeconds or ProgressPages is the progress last sent:
	// seconds for audio, pages for text, where pages are worked out from how
	// far through the reader is. ProgressResult is why the last one did not
	// go, when it did not.
	ProgressSeconds *int32 `json:"progress_seconds,omitempty"`
	ProgressPages   *int32 `json:"progress_pages,omitempty"`
	ProgressResult  string `json:"progress_result,omitempty"`
	// OnHardcover is where the reader's own Hardcover has this book, when they
	// read their shelves back: want_to_read, reading, read, paused or
	// did_not_finish. Conflict says, in a sentence, when that disagrees with
	// what they did here. Shown, never resolved: neither side is changed.
	OnHardcover string `json:"on_hardcover,omitempty"`
	Conflict    string `json:"conflict,omitempty"`
}

// shelfStatusWords is Hardcover's status ids as the API names them.
var shelfStatusWords = map[int32]string{
	1: "want_to_read", 2: "reading", 3: "read", 4: "paused", 5: "did_not_finish",
}

// shelfConflict is the one sentence a disagreement gets, or "".
//
// Two, and only two, because only these two are a reader being told
// something false by one side: a book finished here that Hardcover has as
// unread, and a book Hardcover has as read that they are partway through
// here. Reading here while Hardcover says "want to read" is just the status
// not having gone yet, and the outbox says that already.
func shelfConflict(hcStatus int32, finishedHere, startedHere, dnfHere bool) string {
	switch {
	case hcStatus == 0:
		return ""
	case finishedHere && hcStatus != 3:
		return "You finished this here, but your Hardcover has it as " + shelfStatusPhrase(hcStatus) + "."
	case hcStatus == 3 && startedHere && !finishedHere && !dnfHere:
		return "Your Hardcover has this as read, and you are partway through it here."
	}
	return ""
}

func shelfStatusPhrase(id int32) string {
	switch id {
	case 1:
		return "want to read"
	case 2:
		return "currently reading"
	case 4:
		return "paused"
	case 5:
		return "did not finish"
	}
	return "read"
}

// bookHardcoverSync is the detail read's did-not-finish and Hardcover
// sending for one book.
func (s *service) bookHardcoverSync(ctx context.Context, user, edition pgtype.UUID) (bool, *hardcoverSyncJSON) {
	row, err := s.q.GetBookHardcoverSync(ctx, dbq.GetBookHardcoverSyncParams{UserID: user, EditionID: edition})
	if err != nil {
		s.logger.Warn("api: read a book's Hardcover sending", "error", err)
		return false, nil
	}
	if !row.Linked {
		return row.Dnf, nil
	}
	return row.Dnf, &hardcoverSyncJSON{
		Sending: row.SyncStatus, Skipped: row.Skipped,
		LastState: row.LastState, LastResult: row.LastResult,
		ProgressSeconds: row.ProgressSeconds, ProgressPages: row.ProgressPages,
		ProgressResult: row.ProgressResult,
		OnHardcover:    shelfStatusWords[row.HcStatus],
		Conflict:       shelfConflict(row.HcStatus, row.FinishedHere, row.StartedHere, row.Dnf),
	}
}

// handleSetMyHardcoverSync turns sending on or off for the reader. Off drops
// what had not gone yet: off means nothing more is sent, not "later".
func (s *service) handleSetMyHardcoverSync(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	// Each switch is optional, so a page can turn one without restating the
	// others; at least one must be said.
	var body struct {
		SendStatus  *bool `json:"send_status"`
		PullShelves *bool `json:"pull_shelves"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.SendStatus == nil && body.PullShelves == nil {
		httpx.WriteFieldErrors(w, r, map[string]string{"send_status": "Say whether to send your reading to Hardcover."})
		return
	}
	if body.SendStatus != nil {
		n, err := s.q.SetHardcoverSyncStatus(r.Context(), dbq.SetHardcoverSyncStatusParams{
			UserID: user.ID, SyncStatus: *body.SendStatus,
		})
		if s.changedNothing(w, r, n, err, "No Hardcover account is linked.", "api: set hardcover sending") {
			return
		}
		if !*body.SendStatus {
			if err := s.q.SkipPendingHardcoverSends(r.Context(), dbq.SkipPendingHardcoverSendsParams{
				UserID: user.ID, Result: "Sending to Hardcover was turned off.",
			}); err != nil {
				s.logger.Warn("api: drop unsent Hardcover statuses", "error", err)
			}
		}
	}
	if body.PullShelves != nil {
		n, err := s.q.SetHardcoverPullSwitches(r.Context(), dbq.SetHardcoverPullSwitchesParams{
			UserID: user.ID, PullShelves: body.PullShelves,
		})
		if s.changedNothing(w, r, n, err, "No Hardcover account is linked.", "api: set hardcover reading back") {
			return
		}
		// Off forgets the copy of their shelves: it is kept only while they
		// want one. On is read at the next pass.
		if body.PullShelves != nil && !*body.PullShelves {
			if err := s.q.ForgetHardcoverShelf(r.Context(), user.ID); err != nil {
				s.logger.Warn("api: forget a reader's Hardcover shelves", "error", err)
			}
		} else {
			s.wakeHardcover()
		}
	}
	s.writeMyHardcover(w, r, user)
}

// handleSkipHardcoverSync keeps one book off the reader's Hardcover, and drops
// its unsent status.
func (s *service) handleSkipHardcoverSync(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	n, err := s.q.AddHardcoverSyncSkip(r.Context(), dbq.AddHardcoverSyncSkipParams{UserID: user.ID, EditionID: id})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: keep a book off hardcover", err)
		return
	}
	if n == 0 {
		// Either already kept off, or not a book they can see. Tell them apart
		// only for the second, and only as "no such book".
		if _, err := s.q.GetEditionForUser(r.Context(), dbq.GetEditionForUserParams{
			UserID: user.ID, EditionID: id,
		}); errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
			return
		}
	}
	if err := s.q.SkipPendingHardcoverSends(r.Context(), dbq.SkipPendingHardcoverSendsParams{
		UserID: user.ID, EditionID: id, Result: hcsync.ReasonKeptOff,
	}); err != nil {
		s.logger.Warn("api: drop a book's unsent Hardcover status", "error", err)
	}
	s.writeBookHardcoverSync(w, r, user.ID, id)
}

// handleUnskipHardcoverSync lets a book reach Hardcover again. What was
// dropped while it was kept off is not re-sent: the next change to its
// reading is.
func (s *service) handleUnskipHardcoverSync(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	if err := s.q.RemoveHardcoverSyncSkip(r.Context(), dbq.RemoveHardcoverSyncSkipParams{UserID: user.ID, EditionID: id}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: let a book reach hardcover", err)
		return
	}
	s.writeBookHardcoverSync(w, r, user.ID, id)
}

// handleReadMyHardcoverNow asks for the reader's shelves to be read at the
// next pass, which it wakes. Only while reading back is on.
func (s *service) handleReadMyHardcoverNow(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	n, err := s.q.RequestHardcoverPull(r.Context(), user.ID)
	if s.changedNothing(w, r, n, err, "Reading your Hardcover shelves is not turned on.", "api: ask for a hardcover pull") {
		return
	}
	s.wakeHardcover()
	s.writeMyHardcover(w, r, user)
}

func (s *service) writeBookHardcoverSync(w http.ResponseWriter, r *http.Request, user, edition pgtype.UUID) {
	_, sync := s.bookHardcoverSync(r.Context(), user, edition)
	if sync == nil {
		sync = &hardcoverSyncJSON{}
	}
	httpx.WriteJSON(w, http.StatusOK, sync)
}
