package api

import (
	"context"
	"net/http"
	"time"

	"github.com/Fabled-Sword/librarian/internal/adopt"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/sidecar"
)

// pressDeadline bounds one press that works through the whole shelf.
const pressDeadline = 30 * time.Minute

// pressContext is the context a whole-shelf press runs under: NOT the
// request's, and with a deadline of its own.
//
// The request's context carries the server's 30-second limit
// (internal/server's requestTimeout) and ends when the browser stops waiting.
// Both would cut a press off part-way: thirty seconds in, every book left would
// log "context deadline exceeded" and count as not checked. Work like this is
// not abandoned because nobody is watching. It runs to the end, and the next
// look at the page says what happened.
func pressContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), pressDeadline)
}

// handleWriteSidecars describes every book the catalogue knows enough about,
// beside the book.
//
// The point is that this data survives a migration without Librarian still
// being up.
//
// A POST, because it writes — but an IDEMPOTENT one, and that is what makes it
// safe to press twice. Each file is written only when its content differs, so a
// second press on a settled library reports every book unchanged and touches
// nothing. The number worth reading is therefore `wrote`: on a library that has
// already been described, zero means the tree agrees with the catalogue.
//
// NOT SCHEDULED, deliberately, and not part of a scan: a person's own
// reassurance before a migration is a moment they choose rather than one a
// timer picks.
func (s *service) handleWriteSidecars(w http.ResponseWriter, r *http.Request) {
	sum, err := sidecar.Refresh(r.Context(), s.q, s.logger)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: write sidecars", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, sum)
}

// handleAdoptPreview says what reading the tree's sidecars back would do,
// book by book, and changes nothing.
func (s *service) handleAdoptPreview(w http.ResponseWriter, r *http.Request) {
	s.adoptSidecars(w, r, false)
}

// handleAdopt puts what each sidecar says back onto the book the scan built
// from the same files — the migration case, after a tree has been
// moved to an instance that catalogued it from its tags.
//
// It fills in what the scan built, knowing it rewrites records the scan made. A
// book a person has already corrected here is refused and left as it is: the
// database wins.
//
// SYNCHRONOUS, like File everything: it reads one small file per folder and
// writes only for books it adopts, which on any library the preview has just
// counted is bounded and quick.
func (s *service) handleAdopt(w http.ResponseWriter, r *http.Request) {
	s.adoptSidecars(w, r, true)
}

func (s *service) adoptSidecars(w http.ResponseWriter, r *http.Request, apply bool) {
	ctx, cancel := pressContext(r)
	defer cancel()
	rep, err := adopt.Run(ctx, s.pool, apply, s.logger)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: adopt sidecars", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}
