package api

import (
	"fmt"
	"net/http"

	"github.com/Fabled-Sword/librarian/internal/forget"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// FORGETTING A COPY WHOSE FILES ARE GONE.
//
// The press on the Integrity tab, beside "Files the last scan did not find"
// and "Books with no files". It runs internal/forget — the same step every
// scan that finishes and sees files now runs on its own — so a person can
// clear the list without waiting for the next scan. Forgetting lets go of the
// COPY: the book's corrections stay, and a reader's place is set aside for
// when a copy comes back. Package forget says
// why, and what guards it.

// forgetGoneEndpoint is where the action on the missed-files check posts.
const forgetGoneEndpoint = "/api/maintenance/forget-gone-books"

type forgetGoneResponse struct {
	Forgotten int `json:"forgotten"`
	// StillOnDisk is the copies the scan missed whose files are in fact there.
	StillOnDisk int `json:"still_on_disk"`
	// Unchecked is the copies with a file that could not be stat'd.
	Unchecked int `json:"unchecked"`
	// FilesForgotten is the file rows of no book whose files are gone.
	FilesForgotten int `json:"files_forgotten"`
	// SetAside is the forgotten copies someone had a place, bookmark,
	// highlight or finished date in. Theirs was kept, and goes back on the
	// book when it is catalogued again.
	SetAside int `json:"set_aside"`
	// Refused is a press that forgot nothing because a library folder looked
	// unmounted. Said names the folder.
	Refused bool `json:"refused,omitempty"`
	// Said is the whole answer in one sentence, for the page to show.
	Said string `json:"said"`
}

// handleForgetGoneBooks lets go of the copies whose every file is gone, and
// the files of no book that are gone.
func (s *service) handleForgetGoneBooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := signedIn(w, r); !ok {
		return
	}
	// The press outlives the request (pressContext). On the request's own
	// context, a press over a shelf's gone books stopped after 30
	// seconds, and every book left was counted as not checked.
	ctx, cancel := pressContext(r)
	defer cancel()

	got, err := forget.Run(ctx, s.pool, s.logger)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: forget copies whose files are gone", err)
		return
	}
	res := forgetGoneResponse{
		Forgotten: got.Forgotten, StillOnDisk: got.StillOnDisk, Unchecked: got.Unchecked,
		FilesForgotten: got.FilesForgotten, SetAside: got.SetAside, Refused: got.Refused,
	}
	if got.Refused {
		res.Said = got.Why
	} else {
		res.Said = forgetGoneSentence(res)
	}
	s.logger.Info("api: forgot copies whose files are gone",
		"forgotten", res.Forgotten, "set_aside", res.SetAside,
		"still_on_disk", res.StillOnDisk, "unchecked", res.Unchecked,
		"files_forgotten", res.FilesForgotten, "refused", res.Refused)
	httpx.WriteJSON(w, http.StatusOK, res)
}

// forgetGoneSentence says what a press did, the reasons a book stayed included.
func forgetGoneSentence(r forgetGoneResponse) string {
	books := func(n int) string {
		if n == 1 {
			return "1 book"
		}
		return fmt.Sprintf("%d books", n)
	}
	said := "Let go of " + books(r.Forgotten) + " whose files are all gone; your place in each is kept for when a copy comes back."
	if r.Forgotten == 0 {
		said = "Nothing was let go of."
	}
	if r.SetAside > 0 {
		said += " What people had in " + books(r.SetAside) + " — their place, bookmarks, highlights and finished dates — " +
			"was kept, and goes back on the book if it is added to the library again."
	}
	if r.StillOnDisk > 0 {
		said += " " + books(r.StillOnDisk) + " the last scan missed still have files on disk, so they were left; scanning again will see them."
	}
	if r.Unchecked > 0 {
		said += " " + books(r.Unchecked) + " could not be checked on disk and were left alone."
	}
	switch {
	case r.FilesForgotten == 1:
		said += " Forgot 1 file that was part of no book and is gone from disk."
	case r.FilesForgotten > 1:
		said += fmt.Sprintf(" Forgot %d files that were part of no book and are gone from disk.", r.FilesForgotten)
	}
	return said
}
