package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/email"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// recentDeliveries bounds the outbox listing. A diagnostic, not a mailbox —
// "did Sam get their invite" is answered by the last few dozen rows, and an
// operator scrolling months of send history is not a workflow worth building.
const recentDeliveries = 50

type delivery struct {
	ID       string `json:"id"`
	To       string `json:"to_address"`
	Kind     string `json:"kind"`
	Status   string `json:"status"`
	Attempts int32  `json:"attempts"`
	// LastError is the CLASSIFIED message — "the server rejected the username
	// or password", not a wrapped net.OpError. It is written for whoever has
	// to fix it.
	LastError   string     `json:"last_error,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

type emailStatus struct {
	// Configured says a send would be ATTEMPTED. Not configured is the
	// default and is not an error — invites work without it.
	Configured bool `json:"configured"`
}

func (s *service) handleEmailStatus(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		httpx.WriteJSON(w, http.StatusOK, emailStatus{Configured: false})
		return
	}
	ok, err := s.mailer.Configured(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: email status", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, emailStatus{Configured: ok})
}

type testEmailRequest struct {
	To string `json:"to"`
}

// handleTestEmail sends SYNCHRONOUSLY, and that is the deliberate exception to
// sending off the request path.
//
// A test exists to answer a question the admin is standing there waiting for.
// Queueing it would mean pressing a button, being told "queued", and having to
// look somewhere else for the answer — which is the opposite of what the
// button is for. The send carries its own deadline, so the request cannot hang.
func (s *service) handleTestEmail(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		httpx.WriteError(w, r, http.StatusConflict, httpx.CodeConflict,
			"Email is not set up on this instance.")
		return
	}

	var req testEmailRequest
	if !decode(w, r, &req) {
		return
	}
	req.To = strings.TrimSpace(req.To)
	if req.To == "" {
		httpx.WriteFieldErrors(w, r, map[string]string{"to": "Give an address to send the test to."})
		return
	}

	configured, err := s.mailer.Configured(r.Context())
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: email status", err)
		return
	}
	if !configured {
		httpx.WriteFieldErrors(w, r, map[string]string{
			"to": "Set an SMTP server and a From address first, then save.",
		})
		return
	}

	if err := s.mailer.SendNow(r.Context(), email.KindTest, email.TestMessage(req.To, s.fromName(r))); err != nil {
		// 422 with the classified reason, not a 500. The send failing is an
		// ANSWER to the question the button asked — the request itself worked
		// perfectly — and the message says which of the dozen SMTP failures
		// this was.
		httpx.WriteFieldErrors(w, r, map[string]string{"to": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *service) handleListDeliveries(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListRecentEmailDeliveries(r.Context(), recentDeliveries)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list deliveries", err)
		return
	}
	out := make([]delivery, 0, len(rows))
	for _, row := range rows {
		d := delivery{
			ID:        db.UUIDString(row.ID),
			To:        row.ToAddress,
			Kind:      row.Kind,
			Status:    row.Status,
			Attempts:  row.Attempts,
			LastError: row.LastError,
			CreatedAt: row.CreatedAt.Time,
		}
		if row.CompletedAt.Valid {
			t := row.CompletedAt.Time
			d.CompletedAt = &t
		}
		out = append(out, d)
	}
	httpx.WritePage(w, out, "")
}

// fromName is only used to address the test message. Read here rather than
// threaded through, because it is presentation and the mailer already owns the
// real templates.
func (s *service) fromName(r *http.Request) string {
	// The constant, not the literal: a renamed key would otherwise resolve to
	// ErrUnknownKey and silently fall back to the default forever.
	name, err := s.settings.Get(r.Context(), settings.KeyMailFromName)
	if err != nil || strings.TrimSpace(name) == "" {
		return "Fabled Librarian"
	}
	return name
}
