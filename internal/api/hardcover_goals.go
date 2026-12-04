package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A READER'S READING GOAL: Hardcover's own count — "30 books in 2026,
// 18 read" — shown here. A book finished in Librarian already counts toward it,
// through the status sync; this only lets them see it without leaving.
//
// Read live, not stored: it is a few numbers Hardcover keeps current, asked
// for when they open their account page, and a copy here would only go stale.
//
// It needs read:goals, which is asked for and not required (HardcoverExtraScopes).
// A sign-in without it is told so, and nothing else about their link changes.

type hardcoverGoalReader interface {
	HardcoverGoals(ctx context.Context, token string, hcUserID int) ([]providers.HardcoverGoal, error)
}

type hardcoverGoalsJSON struct {
	Goals []providers.HardcoverGoal `json:"goals"`
	// Unavailable says why there are none to show, when that is not "they set
	// none".
	Unavailable string `json:"unavailable,omitempty"`
}

// goalsNeedConnect is said when the sign-in may not read goals.
const goalsNeedConnect = "Your Hardcover sign-in does not allow reading your goal. Connect again to show it here."

func (s *service) handleMyHardcoverGoals(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	acct, err := s.q.GetMyHardcoverAccount(r.Context(), user.ID)
	if s.queryFailed(w, r, err, "No Hardcover account is linked.", "api: read hardcover account for goals") {
		return
	}
	out := hardcoverGoalsJSON{Goals: []providers.HardcoverGoal{}}
	reader, ok := s.hardcover.(hardcoverGoalReader)
	if !ok {
		reader, ok = s.finder.(hardcoverGoalReader)
	}
	switch {
	case !ok:
		out.Unavailable = "Hardcover isn't available on this server."
	case acct.State == "relink":
		out.Unavailable = "Link Hardcover again to show your reading goal."
	case !providers.HardcoverGrantAllows(acct.Scope, "read:goals"):
		out.Unavailable = goalsNeedConnect
	}
	if out.Unavailable != "" {
		httpx.WriteJSON(w, http.StatusOK, out)
		return
	}

	token, err := s.q.GetHardcoverAccountToken(r.Context(), user.ID)
	if err == nil && s.hcTokens != nil {
		token, err = s.hcTokens.For(r.Context(), user.ID)
	} else if err == nil {
		token, _, err = s.keys.OpenHardcover(db.UUIDString(user.ID), token, "")
	}
	var goals []providers.HardcoverGoal
	if err == nil {
		goals, err = reader.HardcoverGoals(r.Context(), token, int(acct.HcUserID))
	}
	switch {
	case err == nil:
		out.Goals = append(out.Goals, goals...)
	case errors.Is(err, providers.ErrHardcoverScope):
		out.Unavailable = goalsNeedConnect
	default:
		// A goal is a nicety on a page about something else: said, not an
		// error, and never a reason to mark the sign-in for re-linking.
		out.Unavailable = "Hardcover could not be asked for your goal: " + httpx.FirstLine(err.Error())
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
