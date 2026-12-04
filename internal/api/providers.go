package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// provider is a metadata provider's configuration as the API returns it.
//
// THERE IS NO ApiKey FIELD, and there must never be one. ListProviders returns
// `has_api_key` instead — the operator needs to know whether a key is present,
// not to have it echoed back into a page, a log, or a screenshot. Adding the
// key here would leak it into the browser's memory, the network tab, and any
// error reporting the page ever gains.
type provider struct {
	Code    string `json:"code"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	BaseURL string `json:"base_url"`
	// RequiresAPIKey says the provider cannot work without one. Combined with
	// HasAPIKey it drives the honest message: "add a key to enable this",
	// never a warning.
	RequiresAPIKey bool `json:"requires_api_key"`
	HasAPIKey      bool `json:"has_api_key"`

	RateLimitPerMin  int32 `json:"rate_limit_per_min"`
	TimeoutMs        int32 `json:"timeout_ms"`
	TTLDays          int32 `json:"ttl_days"`
	NegativeTTLHours int32 `json:"negative_ttl_hours"`
	// DailyReserve is how much of a shared daily quota is left unused.
	DailyReserve int32 `json:"daily_reserve"`

	Usage providerUsage `json:"usage"`
}

// providerUsage is today's calls to a provider, so "what spent the
// day" has an answer on the page rather than in a log nobody can read back.
type providerUsage struct {
	// Calls and Refused are today's, by UTC date: the day a quota counts.
	Calls   int32           `json:"calls"`
	Refused int32           `json:"refused"`
	ByKind  []endpointCalls `json:"by_kind"`
	// Left is what the provider last said remains of its day, and ResetsAt
	// when that day ends. Absent for a provider that states no daily quota,
	// and once the day it was said about has ended.
	Left     *int32     `json:"left,omitempty"`
	ResetsAt *time.Time `json:"resets_at,omitempty"`
	// HeldUntil is a refusal still in force: nothing is asked before then.
	HeldUntil *time.Time `json:"held_until,omitempty"`
	// RestingUntil is the provider's host resting after it strained — no
	// answer, or a 5xx — and RestingWhy what it did.
	RestingUntil *time.Time `json:"resting_until,omitempty"`
	RestingWhy   string     `json:"resting_why,omitempty"`
}

type endpointCalls struct {
	Kind    string `json:"kind"`
	Calls   int32  `json:"calls"`
	Refused int32  `json:"refused"`
}

func (s *service) handleListProviders(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListProviders(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list providers", err)
		return
	}
	calls, err := s.q.ListProviderCallsToday(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list provider calls", err)
		return
	}
	usage := map[string]*providerUsage{}
	for _, c := range calls {
		u := usage[c.ProviderCode]
		if u == nil {
			u = &providerUsage{}
			usage[c.ProviderCode] = u
		}
		u.Calls += c.Calls
		u.Refused += c.Refused
		u.ByKind = append(u.ByKind, endpointCalls{Kind: c.Endpoint, Calls: c.Calls, Refused: c.Refused})
	}

	now := time.Now()
	out := make([]provider, 0, len(rows))
	for _, p := range rows {
		u := providerUsage{ByKind: []endpointCalls{}}
		if got := usage[p.Code]; got != nil {
			u = *got
		}
		if p.DailyRemaining != nil && p.DailyResetsAt.Valid && p.DailyResetsAt.Time.After(now) {
			u.Left, u.ResetsAt = p.DailyRemaining, &p.DailyResetsAt.Time
		}
		if p.HeldUntil.Valid && p.HeldUntil.Time.After(now) {
			u.HeldUntil = &p.HeldUntil.Time
		}
		if r, ok := s.lanes.RestingAt(p.BaseUrl); ok {
			u.RestingUntil, u.RestingWhy = &r.Until, r.Why
		}
		out = append(out, provider{
			Code:             p.Code,
			Label:            p.Label,
			Enabled:          p.Enabled,
			BaseURL:          p.BaseUrl,
			RequiresAPIKey:   p.RequiresApiKey,
			HasAPIKey:        p.HasApiKey,
			RateLimitPerMin:  p.RateLimitPerMin,
			TimeoutMs:        p.TimeoutMs,
			TTLDays:          p.TtlDays,
			NegativeTTLHours: p.NegativeTtlHours,
			DailyReserve:     p.DailyReserve,
			Usage:            u,
		})
	}
	httpx.WritePage(w, out, "")
}

type updateProviderRequest struct {
	Enabled          bool   `json:"enabled"`
	BaseURL          string `json:"base_url"`
	RateLimitPerMin  int32  `json:"rate_limit_per_min"`
	TimeoutMs        int32  `json:"timeout_ms"`
	TTLDays          int32  `json:"ttl_days"`
	NegativeTTLHours int32  `json:"negative_ttl_hours"`
	// DailyReserve is optional: a client that predates it leaves it as it is.
	DailyReserve *int32 `json:"daily_reserve"`
}

// handleUpdateProvider saves the tunables. It CANNOT touch the API key — that
// has its own endpoint, and the split is the point: saving an unrelated
// setting must never be able to blank a credential, which is exactly what a
// single form PUT with an empty key field would do.
func (s *service) handleUpdateProvider(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")

	var req updateProviderRequest
	if !decode(w, r, &req) {
		return
	}
	req.BaseURL = strings.TrimSpace(req.BaseURL)

	fields := map[string]string{}
	if req.BaseURL == "" {
		fields["base_url"] = "Give the provider's base URL."
	} else if !strings.HasPrefix(req.BaseURL, "http://") && !strings.HasPrefix(req.BaseURL, "https://") {
		fields["base_url"] = "Start with http:// or https://."
	}
	// Bounds, because each of these is a foot-gun at zero. A rate limit of 0
	// would mean no requests at all; a timeout of 0 means every call fails
	// instantly (the opposite failure to waiting forever); a TTL of 0 turns the cache off
	// and hammers the provider on every scan.
	if req.RateLimitPerMin < 1 {
		fields["rate_limit_per_min"] = "At least 1 request per minute."
	}
	if req.TimeoutMs < 100 {
		fields["timeout_ms"] = "At least 100ms — anything shorter fails before a response can arrive."
	}
	if req.TTLDays < 1 {
		fields["ttl_days"] = "At least 1 day. A zero-day cache re-fetches every record on every scan."
	}
	if req.NegativeTTLHours < 1 {
		fields["negative_ttl_hours"] = "At least 1 hour."
	}
	if req.DailyReserve != nil && *req.DailyReserve < 0 {
		fields["daily_reserve"] = "Zero or more. Zero lets this server use the whole day."
	}
	if len(fields) > 0 {
		httpx.WriteFieldErrors(w, r, fields)
		return
	}

	updated, err := s.q.UpdateProviderConfig(r.Context(), dbq.UpdateProviderConfigParams{
		Enabled:          req.Enabled,
		BaseUrl:          req.BaseURL,
		RateLimitPerMin:  req.RateLimitPerMin,
		TimeoutMs:        req.TimeoutMs,
		TtlDays:          req.TTLDays,
		NegativeTtlHours: req.NegativeTTLHours,
		DailyReserve:     req.DailyReserve,
		Code:             code,
	})
	if s.queryFailed(w, r, err, "No such provider.", "api: update provider") {
		return
	}

	httpx.WriteJSON(w, http.StatusOK, provider{
		Code:             updated.Code,
		Label:            updated.Label,
		Enabled:          updated.Enabled,
		BaseURL:          updated.BaseUrl,
		RequiresAPIKey:   updated.RequiresApiKey,
		HasAPIKey:        updated.ApiKey != "",
		RateLimitPerMin:  updated.RateLimitPerMin,
		TimeoutMs:        updated.TimeoutMs,
		TTLDays:          updated.TtlDays,
		NegativeTTLHours: updated.NegativeTtlHours,
		DailyReserve:     updated.DailyReserve,
		Usage:            providerUsage{ByKind: []endpointCalls{}},
	})
}

type setAPIKeyRequest struct {
	APIKey string `json:"api_key"`
}

// handleSetProviderAPIKey replaces a key. Write-only by design: there is no
// endpoint that reads one back, so a key can be set and cleared but never
// revealed. "Configured — replace it" is the only state the UI can offer, and
// that is the correct one.
func (s *service) handleSetProviderAPIKey(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")

	var req setAPIKeyRequest
	if !decode(w, r, &req) {
		return
	}
	req.APIKey = strings.TrimSpace(req.APIKey)
	if req.APIKey == "" {
		// Clearing is a DELETE, not a PUT of "". Making an empty PUT clear the
		// key would mean a form submitted with the field untouched silently
		// revokes it.
		httpx.WriteFieldErrors(w, r, map[string]string{
			"api_key": "Paste a key, or use Remove to clear the one that is set.",
		})
		return
	}

	sealed, err := s.keys.Providers.Seal(req.APIKey, code)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: seal provider key", err)
		return
	}
	if err := s.q.SetProviderApiKey(r.Context(), dbq.SetProviderApiKeyParams{
		ApiKey: sealed,
		Code:   code,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: set provider key", err)
		return
	}
	// 204 with no body. Echoing anything back here is how a key ends up in a
	// response.
	w.WriteHeader(http.StatusNoContent)
}

// handleClearProviderAPIKey removes a key. Not an error when none was set —
// the caller asked for a state, and that state is now true.
func (s *service) handleClearProviderAPIKey(w http.ResponseWriter, r *http.Request) {
	if err := s.q.SetProviderApiKey(r.Context(), dbq.SetProviderApiKeyParams{
		ApiKey: "",
		Code:   chi.URLParam(r, "code"),
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: clear provider key", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleLookupStatus says whether a provider lookup is running, how the last one
// went, and how each provider answered most recently.
//
// Everything here is since the server started. Without it the lookup's only
// trace is a log line, and "no provider could be reached" — the ordinary state
// of an instance with no network — looks exactly like a feature that does
// nothing.
func (s *service) handleLookupStatus(w http.ResponseWriter, _ *http.Request) {
	if s.lookups == nil {
		httpx.WriteJSON(w, http.StatusOK, enrich.Status{Providers: map[string]providers.Outcome{}})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s.lookups.Status())
}

// lookupNotRunning is the answer when this server has no provider lookup.
func lookupNotRunning(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
		"The provider lookup is not running on this server.")
}

// handleStartLookup asks for a lookup now rather than after the next scan.
//
// 202 and the status, not a wait for the result: a lookup over a whole library
// takes minutes at a free provider's pace, and the page polls the status.
func (s *service) handleStartLookup(w http.ResponseWriter, r *http.Request) {
	if s.lookups == nil {
		lookupNotRunning(w, r)
		return
	}
	s.lookups.Kick()
	httpx.WriteJSON(w, http.StatusAccepted, s.lookups.Status())
}

// unmatchedPage is how many books one read of the unmatched list returns.
//
// Generous because the list is a diagnostic read by a person scrolling it once,
// not a shelf they live in: 19 real ones fit in one page, and a library
// where this number is large is exactly the case where paging matters least.
const unmatchedPage = 50

// unmatchedBook is one shelf book the provider has no record for, and why.
type unmatchedBook struct {
	WorkID    string   `json:"work_id"`
	EditionID string   `json:"edition_id,omitempty"`
	Title     string   `json:"title"`
	Authors   []string `json:"authors"`
	// Reason is one of fragment, collection, no_author, author_unknown,
	// no_title_match. The WORDING belongs to the page, not here: the same
	// reason reads differently to an operator looking at their own shelf than
	// it would in a log line, and the server has no business deciding that.
	Reason string `json:"reason"`
}

// handleUnmatchedBooks lists the shelf books no provider record was found for,
// with the reason for each.
//
// THE GAP THIS CLOSES: adoption reported "19 unmatched" in the Providers card
// and nothing anywhere named the 19. Worse, a sweep of /api/books could not
// find them either — a work sitting inside a collection edition is not listed
// there at all, and that is itself one of the reasons a book lands here, so the
// books missing from the list were disproportionately the unfindable ones.
//
// Beside the lookup status rather than on the catalogue page, for two reasons:
// the count it explains is printed here, so the list belongs behind the number;
// and /providers is RequireAdmin, which settles who may read a list of every
// book on every library's shelf without inventing a second ACL for it.
func (s *service) handleUnmatchedBooks(w http.ResponseWriter, r *http.Request) {
	afterTitle, afterID, ok := unmatchedCursor(w, r)
	if !ok {
		return
	}

	rows, err := s.q.ListUnmatchedShelfBooks(r.Context(), dbq.ListUnmatchedShelfBooksParams{
		ProviderCode: providers.CatalogueProvider,
		AfterTitle:   afterTitle,
		AfterID:      afterID,
		PageLimit:    unmatchedPage,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list unmatched books", err)
		return
	}

	out := make([]unmatchedBook, 0, len(rows))
	for _, row := range rows {
		b := unmatchedBook{
			WorkID:  db.UUIDString(row.WorkID),
			Title:   row.Title,
			Authors: row.Authors,
			Reason:  row.Reason,
		}
		if row.EditionID.Valid {
			b.EditionID = db.UUIDString(row.EditionID)
		}
		if b.Authors == nil {
			b.Authors = []string{}
		}
		out = append(out, b)
	}

	next := ""
	if len(rows) == unmatchedPage {
		last := rows[len(rows)-1]
		next = encodeUnmatchedCursor(last.SortTitle, last.WorkID)
	}

	// The total last and best-effort, as the shelf's is: a count that fails
	// must not cost the page the rows it already has.
	total, err := s.q.CountUnmatchedShelfBooks(r.Context(), providers.CatalogueProvider)
	if err != nil {
		s.logger.Warn("api: count unmatched books", "err", err)
		httpx.WritePage(w, out, next)
		return
	}
	httpx.WritePageTotal(w, out, next, total)
}

// unmatchedCursor reads the keyset cursor, or the start of the list.
//
// A KEYSET, not an offset, and unlike the shelf's page number this one has to
// be: the population shrinks as books get matched, so an offset would skip a
// book each time a page boundary moved under the scroll — and a list whose
// purpose is "which books are missing" must not be the thing that hides one.
func unmatchedCursor(w http.ResponseWriter, r *http.Request) (string, pgtype.UUID, bool) {
	raw := cursorParam(r)
	// The zero uuid sorts before every real one, so an empty cursor is the
	// start of the list rather than a special case in the SQL.
	start := pgtype.UUID{Valid: true}
	if raw == "" {
		return "", start, true
	}
	parts, ok := cursorParts(raw, 2)
	var id pgtype.UUID
	if ok {
		// The id is the LAST part, so a title holding \x1f would fail here
		// rather than be read short.
		id, ok = db.ParseUUID(parts[1])
	}
	if !ok {
		badCursor(w, r)
		return "", start, false
	}
	return parts[0], id, true
}

func encodeUnmatchedCursor(sortTitle string, id pgtype.UUID) string {
	return encodeCursor(sortTitle, db.UUIDString(id))
}
