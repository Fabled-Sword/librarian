package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A reader's Hardcover reading goal, read live: shown when their
// sign-in may read it, and otherwise said — a missing read:goals never marks
// the sign-in for re-linking, since everything else they send still works.
func TestAReadersGoalIsShownWhenTheirSignInAllowsItPostgres(t *testing.T) {
	h := newHarness(t)
	readerID, reader := h.user(t, "goal-reader", "full")
	h.exec(t, `INSERT INTO hardcover_accounts (user_id, method, access_token, hc_user_id)
	           VALUES ($1, 'token', 'goal-token', 79345)`, readerID)
	h.finder.goals = []providers.HardcoverGoal{{ID: 73057, Goal: 30, Metric: "book", Progress: 13,
		StartDate: "2026-01-01", EndDate: "2026-12-31", Description: "2026 Reading Goal", State: "active"}}

	read := func() hardcoverGoalsJSON {
		t.Helper()
		rec := h.send(t, http.MethodGet, "/account/hardcover/goals", reader, nil)
		var out hardcoverGoalsJSON
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("goals: %d %s", rec.Code, rec.Body.String())
		}
		return out
	}
	// A pasted token: its grant is not known, so it is asked.
	if got := read(); len(got.Goals) != 1 || got.Goals[0].Goal != 30 || got.Unavailable != "" {
		t.Errorf("goals = %+v, want the 2026 goal", got)
	}
	// Hardcover refuses for want of the scope: said, and the sign-in stands.
	h.finder.goalsErr = fmt.Errorf("%w: %w: insufficient_scope", providers.ErrHardcoverRefused, providers.ErrHardcoverScope)
	if got := read(); len(got.Goals) != 0 || got.Unavailable != goalsNeedConnect {
		t.Errorf("without the scope = %+v", got)
	}
	if n := h.count(t, `SELECT count(*) FROM hardcover_accounts WHERE user_id = $1 AND state = 'relink'`, readerID); n != 0 {
		t.Error("a missing read:goals marked the sign-in for re-linking")
	}
	// A code sign-in that did not grant it is not asked at all.
	h.finder.goalsErr = nil
	h.exec(t, `UPDATE hardcover_accounts SET method = 'device', scope = 'read:me read:library write:library' WHERE user_id = $1`, readerID)
	if got := read(); len(got.Goals) != 0 || got.Unavailable != goalsNeedConnect {
		t.Errorf("a grant without read:goals = %+v", got)
	}
}
