package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// setting is one tunable as the admin screen needs it: what it is, what it is
// set to, and whether that is an override or the built-in default.
type setting struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Help  string `json:"help"`
	// Warning is what changing it does to files, said where it is set rather
	// than folded into Help: the screen keeps it in sight under the control
	// while Help sits behind a (?).
	Warning string `json:"warning,omitempty"`
	// Kind drives which control the UI renders, so the field and its
	// validation can never disagree about what it accepts.
	Kind    string   `json:"kind"`
	Value   string   `json:"value"`
	Default string   `json:"default"`
	Min     string   `json:"min,omitempty"`
	Max     string   `json:"max,omitempty"`
	Options []string `json:"options,omitempty"`
	// Secret says the value is write-only: Value is always empty and HasValue
	// is the only thing reported about it. Sent explicitly rather than left for
	// the client to infer from the key name, which would silently stop working
	// the first time a secret is named something unexpected.
	Secret bool `json:"secret"`
	// HasValue means something is stored. For a secret it is the whole of what
	// the screen can know.
	HasValue bool `json:"has_value"`
	// IsDefault is what lets the screen mark a field as untouched and offer
	// Reset only where there is something to reset.
	IsDefault bool   `json:"is_default"`
	UpdatedBy string `json:"updated_by,omitempty"`
}

// settingOf is one resolved setting as the screen reads it.
func settingOf(item settings.Resolved) setting {
	return setting{
		Key:       item.Key,
		Label:     item.Label,
		Help:      item.Help,
		Warning:   item.Warning,
		Kind:      string(item.Kind),
		Value:     item.Value,
		Default:   item.Default,
		Min:       item.Min,
		Max:       item.Max,
		Options:   item.Options,
		Secret:    item.Secret,
		HasValue:  item.HasValue,
		IsDefault: item.IsDefault,
		UpdatedBy: item.UpdatedBy,
	}
}

func (s *service) handleListSettings(w http.ResponseWriter, r *http.Request) {
	resolved, err := s.settings.All(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list settings", err)
		return
	}
	out := make([]setting, 0, len(resolved))
	for _, item := range resolved {
		out = append(out, settingOf(item))
	}
	httpx.WritePage(w, out, "")
}

type setSettingRequest struct {
	Value string `json:"value"`
}

// handleSetSetting stores an override.
//
// Validation happens on WRITE, in the settings package, and the error comes
// back as a field message. That ordering is the whole design: a value the UI
// accepted but the service cannot parse would be a restart-to-recover bug, and
// the point of the settings package is that no setting needs a restart.
func (s *service) handleSetSetting(w http.ResponseWriter, r *http.Request) {
	admin, _ := auth.UserFrom(r.Context())
	key := chi.URLParam(r, "key")

	var req setSettingRequest
	if !decode(w, r, &req) {
		return
	}
	req.Value = strings.TrimSpace(req.Value)

	err := s.settings.Set(r.Context(), key, req.Value, admin.ID)
	switch {
	case errors.Is(err, settings.ErrUnknownKey):
		// A key not in the registry is a stale client or a typo, not a
		// validation failure — 404 says so, where a 422 would suggest the
		// value was the problem.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such setting.")
		return
	case err != nil:
		// Everything else from Set is a validation message written for a
		// person ("must be at least 5m"), so it goes back as one.
		httpx.WriteFieldErrors(w, r, map[string]string{"value": err.Error()})
		return
	}

	s.respondWithSetting(w, r, key)
}

// handleResetSetting drops the override, returning the setting to its built-in
// default. Deleting the row IS the reset — the default is not stored, so there
// is no value to write back.
func (s *service) handleResetSetting(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")

	err := s.settings.Reset(r.Context(), key)
	switch {
	case errors.Is(err, settings.ErrUnknownKey):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such setting.")
		return
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, "api: reset setting", err)
		return
	}

	s.respondWithSetting(w, r, key)
}

// respondWithSetting returns the setting as it now stands.
//
// Re-read rather than echoed back from the request, so the client shows what
// the service will actually use. An echo would look identical right up until
// something normalised the value on the way in, at which point the screen and
// the server quietly disagree.
func (s *service) respondWithSetting(w http.ResponseWriter, r *http.Request, key string) {
	resolved, err := s.settings.All(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: re-read setting", err)
		return
	}
	for _, item := range resolved {
		if item.Key != key {
			continue
		}
		httpx.WriteJSON(w, http.StatusOK, settingOf(item))
		return
	}
	httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such setting.")
}
