package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/enrich"
)

type fakeLookups struct {
	kicks  int
	status enrich.Status
	// rematched records the books asked for by the per-book lookup, and
	// rematch is what to answer. The handler's own behaviour — the ACL and the
	// shape of the reply — is what the api tests check; what a rematch
	// actually decides is enrich's, against a real database.
	rematched  []pgtype.UUID
	rematch    enrich.Rematch
	rematchErr error
	// reread records the books read again, and by whom.
	reread    []pgtype.UUID
	rereadBy  []pgtype.UUID
	rereadErr error
}

func (f *fakeLookups) Kick()                 { f.kicks++; f.status.Running = true }
func (f *fakeLookups) Status() enrich.Status { return f.status }

func (f *fakeLookups) RematchBook(_ context.Context, editionID pgtype.UUID) (enrich.Rematch, error) {
	f.rematched = append(f.rematched, editionID)
	return f.rematch, f.rematchErr
}

func (f *fakeLookups) Reread(_ context.Context, editionID, userID pgtype.UUID) (enrich.Rematch, error) {
	f.reread = append(f.reread, editionID)
	f.rereadBy = append(f.rereadBy, userID)
	return f.rematch, f.rereadErr
}

// The covers a page asks for are never fetched in these tests: a book with
// no stored picture draws its placeholder, as it does with no network.
func (f *fakeLookups) FetchCatalogueCover(context.Context, pgtype.UUID, string) (pgtype.UUID, error) {
	return pgtype.UUID{}, nil
}

func (f *fakeLookups) FetchHardcoverCover(context.Context, string) (pgtype.UUID, error) {
	return pgtype.UUID{}, nil
}

func TestStartLookupKicksAndAnswersWithTheStatus(t *testing.T) {
	f := &fakeLookups{}
	s := &service{lookups: f, logger: slog.Default()}

	rec := httptest.NewRecorder()
	s.handleStartLookup(rec, httptest.NewRequest(http.MethodPost, "/api/providers/lookup", nil))

	if rec.Code != http.StatusAccepted || f.kicks != 1 {
		t.Fatalf("status %d, kicks %d; want 202 and one kick", rec.Code, f.kicks)
	}
	var got enrich.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Running {
		t.Errorf("body = %s (%v), want the running status", rec.Body.String(), err)
	}
}

// No lookup wired: the status reads as never run, and a request to start one is
// refused rather than silently accepted.
func TestWithoutALookupTheEndpointsSaySo(t *testing.T) {
	s := &service{logger: slog.Default()}

	rec := httptest.NewRecorder()
	s.handleLookupStatus(rec, httptest.NewRequest(http.MethodGet, "/api/providers/lookup", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("status read = %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.handleStartLookup(rec, httptest.NewRequest(http.MethodPost, "/api/providers/lookup", nil))
	if rec.Code == http.StatusAccepted {
		t.Error("accepted a lookup that nothing will run")
	}
}
