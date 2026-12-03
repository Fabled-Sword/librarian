package email

import (
	"context"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/sched"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// Delivery kinds. Mirrors the table's CHECK; adding one needs a migration.
const (
	KindInvite = "invite"
	KindTest   = "test"
)

// Retry schedule. Bounded and short, because the thing being retried is a
// convenience: the admin already has the copy link, so a message that never
// arrives costs a paste rather than an invite.
//
// Attempts happen IN MEMORY within one goroutine. They cannot outlive the
// process, and that is deliberate — see the note on Queue.
var retryDelays = []time.Duration{0, 15 * time.Second, 60 * time.Second}

// Outbox sends in the background and records what happened.
type Outbox struct {
	sender *Sender
	q      *dbq.Queries
	logger *slog.Logger
}

func NewOutbox(pool *pgxpool.Pool, sender *Sender, logger *slog.Logger) *Outbox {
	if logger == nil {
		logger = slog.Default()
	}
	return &Outbox{sender: sender, q: dbq.New(pool), logger: logger}
}

// Queue records the attempt and delivers in the background.
//
// OFF THE REQUEST PATH, deliberately. An SMTP dial inside an HTTP handler makes
// "create invite" as slow and as failure-prone as the mail server — and the
// invite itself has already succeeded by then. The handler returns the token
// and the copy link immediately; delivery is a separate thing that may fail.
//
// The message is NOT persisted. It carries the invite token, and writing that
// to a table would defeat storing only its hash. The consequence: a send in
// flight when the process stops cannot be resumed, and startup marks such rows
// failed rather than pretending otherwise.
//
// ctx bounds the background work rather than the request — passing the
// request's context would cancel the send the moment the HTTP response is
// written, which is a delivery that never happens and a log line that says the
// operator cancelled it.
func (o *Outbox) Queue(ctx context.Context, kind string, msg Message) {
	row, err := o.q.CreateEmailDelivery(ctx, dbq.CreateEmailDeliveryParams{
		ToAddress: msg.To,
		Kind:      kind,
	})
	if err != nil {
		// Recording failed, so there is nowhere to report the outcome. Log and
		// give up rather than send something nobody can see the result of.
		o.logger.Error("email: could not record a delivery", "err", err, "kind", kind)
		return
	}
	go o.attempt(ctx, row.ID, msg)
}

func (o *Outbox) attempt(ctx context.Context, id pgtype.UUID, msg Message) {
	var lastErr error
	attempts := 0

	// The final status is written in a defer, so every path out of this
	// function — including a panic — leaves a row that says what happened.
	// The bookkeeping is not contingent on the work
	// finishing the way it was expected to.
	defer func() {
		status, detail := "sent", ""
		if lastErr != nil {
			status, detail = "failed", lastErr.Error()
		}
		// A FRESH context. ctx may already be cancelled by a shutdown, and a
		// cancelled context here would lose the outcome of a send that
		// actually completed.
		wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := o.q.CompleteEmailDelivery(wctx, dbq.CompleteEmailDeliveryParams{
			Status:     status,
			Attempts:   int32(attempts),
			LastError:  detail,
			DeliveryID: id,
		}); err != nil {
			o.logger.Error("email: could not record the delivery outcome", "err", err)
		}
	}()

	for _, delay := range retryDelays {
		if delay > 0 {
			if err := sched.Sleep(ctx, delay); err != nil {
				lastErr = err
				return
			}
		}
		attempts++
		lastErr = o.sender.Send(ctx, msg)
		if lastErr == nil {
			return
		}
		// Logged WITHOUT the message: the body carries the invite token, and
		// printing it defeats hashing it. The classified error names the
		// problem without quoting anything sensitive.
		o.logger.Warn("email: delivery attempt failed",
			"to", msg.To, "attempt", attempts, "err", lastErr)
	}
}

// FailStalePending is called once at startup.
//
// A delivery in flight when the process stopped cannot be
// resumed, because the token lived only in that goroutine's memory. A row that
// says "pending" forever is an operator waiting for something that will never
// happen, so it is marked failed with a message saying the link still works.
func (o *Outbox) FailStalePending(ctx context.Context) {
	if err := o.q.FailStalePendingDeliveries(ctx); err != nil {
		o.logger.Warn("email: could not clear stale pending deliveries", "err", err)
	}
}

// ---------- the invite message ----------

// InviteMessage renders the one email this service sends.
//
// Both bodies carry the SAME url, and neither references anything remote: the
// product loads no third-party asset, and a mail client fetching an image from
// someone else's host is precisely that — it is also how open-tracking works,
// which is not a thing this product does to its own users.
//
// The HTML is deliberately plain. Mail clients support roughly the CSS of 2003,
// so anything elaborate renders differently everywhere and worse somewhere.
func InviteMessage(to, url, fromName string, expires time.Time) Message {
	when := expires.Format("2 January 2006")
	safeURL := html.EscapeString(url)

	text := strings.Join([]string{
		"You have been invited to " + fromName + ".",
		"",
		"Create your account here:",
		url,
		"",
		"The link works once and expires on " + when + ".",
		"If you were not expecting this, you can ignore it.",
	}, "\r\n")

	htmlBody := strings.Join([]string{
		`<!doctype html><html><body style="font-family: Georgia, serif; line-height: 1.5; color: #14171A;">`,
		`<p>You have been invited to <strong>` + html.EscapeString(fromName) + `</strong>.</p>`,
		`<p><a href="` + safeURL + `">Create your account</a></p>`,
		// The bare URL as well as the link: a client that strips anchors, or a
		// reader who forwards the message as plain text, still has something
		// usable.
		`<p style="word-break: break-all; font-size: 13px; color: #5A5852;">` + safeURL + `</p>`,
		`<p style="font-size: 13px; color: #5A5852;">The link works once and expires on ` + when + `. ` +
			`If you were not expecting this, you can ignore it.</p>`,
		`</body></html>`,
	}, "\n")

	return Message{
		To:      to,
		Subject: "Your invitation to " + fromName,
		Text:    text,
		HTML:    htmlBody,
	}
}

// TestMessage proves the configuration works, and says so in a way that is
// obvious when it lands in an inbox next to real mail.
func TestMessage(to, fromName string) Message {
	text := "This is a test from " + fromName + ".\r\n\r\n" +
		"If you are reading this, outgoing email is configured correctly."
	return Message{
		To:      to,
		Subject: fromName + " — test message",
		Text:    text,
		HTML: `<!doctype html><html><body style="font-family: Georgia, serif; line-height: 1.5;">` +
			`<p>This is a test from <strong>` + html.EscapeString(fromName) + `</strong>.</p>` +
			`<p>If you are reading this, outgoing email is configured correctly.</p>` +
			`</body></html>`,
	}
}

// Configured reports whether email can be attempted at all. Exposed here so a
// caller needs only the Outbox, not the Sender underneath it.
func (o *Outbox) Configured(ctx context.Context) (bool, error) {
	return o.sender.Configured(ctx)
}

// SendNow delivers synchronously and returns the classified failure.
//
// The deliberate exception to Queue's rule. A test send exists to ANSWER A
// QUESTION the admin is waiting for — "is this configured correctly" — and
// answering it asynchronously would mean they press a button, get "queued",
// and go looking somewhere else for the result.
func (o *Outbox) SendNow(ctx context.Context, kind string, msg Message) error {
	row, err := o.q.CreateEmailDelivery(ctx, dbq.CreateEmailDeliveryParams{
		ToAddress: msg.To,
		Kind:      kind,
	})
	if err != nil {
		return err
	}

	sendErr := o.sender.Send(ctx, msg)

	status, detail := "sent", ""
	if sendErr != nil {
		status, detail = "failed", sendErr.Error()
	}
	if err := o.q.CompleteEmailDelivery(ctx, dbq.CompleteEmailDeliveryParams{
		Status:     status,
		Attempts:   1,
		LastError:  detail,
		DeliveryID: row.ID,
	}); err != nil {
		o.logger.Error("email: could not record the test outcome", "err", err)
	}
	return sendErr
}

// QueueInvite is the auth package's whole view of this package.
//
// Narrow on purpose: internal/auth needs to send one kind of message and should
// not have to know what a Message is, how it is rendered, or that an outbox
// exists. That keeps the dependency one-directional and the seam testable.
func (o *Outbox) QueueInvite(ctx context.Context, to, url string, expires time.Time) {
	name := o.fromName(ctx)
	o.Queue(ctx, KindInvite, InviteMessage(to, url, name, expires))
}

// fromName is the display name used in templates, falling back to the product
// name so a message is never addressed from an empty string.
func (o *Outbox) fromName(ctx context.Context) string {
	name, err := o.sender.settings.Get(ctx, settings.KeyMailFromName)
	if err != nil || strings.TrimSpace(name) == "" {
		return "Fabled Librarian"
	}
	return name
}
