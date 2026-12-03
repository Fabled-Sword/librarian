// Package email sends the one message this service has to send: an invite.
//
// OPTIONAL, ALWAYS. With no SMTP host configured, Configured() is false, nothing
// is sent, and nothing breaks — the admin copies the invite link and sends it
// however they like. That is the floor, and this package only ever makes it
// nicer. An invite system that could not issue an invite without a mail server
// would be exactly the coupling this project keeps refusing.
package email

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/Fabled-Sword/librarian/internal/settings"
)

// dialTimeout bounds reaching the server, and sendTimeout bounds the whole
// conversation. Separate because they fail differently and the
// operator needs to be told which: a dial that times out is a wrong host or a
// blocked port; a send that times out is a server that accepted the connection
// and then stopped answering.
const (
	dialTimeout = 10 * time.Second
	sendTimeout = 30 * time.Second
)

// Config is the resolved SMTP configuration.
type Config struct {
	Host     string
	Port     int
	Security string
	Username string
	Password string
	From     string
	FromName string
}

// Addr is host:port, ready to dial.
func (c Config) Addr() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// Sender reads its configuration on every send rather than caching it.
//
// Settings promise no restart is needed, and a cached config would break that
// promise in the least obvious way: the operator fixes a typo in the password,
// the screen saves it, and delivery keeps failing with the old one.
type Sender struct {
	settings *settings.Store
	logger   *slog.Logger
}

func New(store *settings.Store, logger *slog.Logger) *Sender {
	if logger == nil {
		logger = slog.Default()
	}
	return &Sender{settings: store, logger: logger}
}

// Config resolves the current settings.
func (s *Sender) Config(ctx context.Context) (Config, error) {
	get := func(key string) (string, error) { return s.settings.Get(ctx, key) }

	host, err := get(settings.KeySMTPHost)
	if err != nil {
		return Config{}, err
	}
	// Through the store's Int rather than parsing here: Store.Int falls back
	// to the DECLARED default, so the port's default is written in one place.
	port, err := s.settings.Int(ctx, settings.KeySMTPPort)
	if err != nil {
		return Config{}, err
	}
	security, err := get(settings.KeySMTPSecurity)
	if err != nil {
		return Config{}, err
	}
	username, err := get(settings.KeySMTPUsername)
	if err != nil {
		return Config{}, err
	}
	password, err := get(settings.KeySMTPPassword)
	if err != nil {
		return Config{}, err
	}
	from, err := get(settings.KeyMailFrom)
	if err != nil {
		return Config{}, err
	}
	fromName, err := get(settings.KeyMailFromName)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Host:     strings.TrimSpace(host),
		Port:     port,
		Security: security,
		Username: username,
		Password: password,
		From:     strings.TrimSpace(from),
		FromName: fromName,
	}, nil
}

// Configured reports whether there is enough to attempt a send.
//
// Host AND from-address, because a message with no From is refused by every
// server and the resulting error would name TLS or relaying rather than the
// field that is actually empty.
func (s *Sender) Configured(ctx context.Context) (bool, error) {
	cfg, err := s.Config(ctx)
	if err != nil {
		return false, err
	}
	return cfg.Host != "" && cfg.From != "", nil
}

// Message is what to send. Both bodies carry the same information; a client
// that refuses HTML still gets the link.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

// Send delivers one message, synchronously, with a deadline.
//
// The returned error is already written FOR A PERSON — see classify. Callers
// put it straight in front of the operator rather than wrapping it further.
func (s *Sender) Send(ctx context.Context, msg Message) error {
	cfg, err := s.Config(ctx)
	if err != nil {
		return err
	}
	if cfg.Host == "" {
		return errors.New("no SMTP server is configured")
	}
	if cfg.From == "" {
		return errors.New("no From address is configured — most servers refuse a message without one")
	}
	if _, err := mail.ParseAddress(msg.To); err != nil {
		return fmt.Errorf("%q is not a valid email address", msg.To)
	}

	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()

	return s.deliver(ctx, cfg, msg)
}

func (s *Sender) deliver(ctx context.Context, cfg Config, msg Message) error {
	dialer := &net.Dialer{Timeout: dialTimeout}

	var conn net.Conn
	var err error
	if cfg.Security == settings.SecurityImplicit {
		// TLS from the first byte — port 465's convention. tls.Dialer rather
		// than tls.Dial so the context's deadline applies to the handshake as
		// well as the connect.
		td := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: cfg.Host}}
		conn, err = td.DialContext(ctx, "tcp", cfg.Addr())
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", cfg.Addr())
	}
	if err != nil {
		return classifyDial(err, cfg)
	}
	defer func() { _ = conn.Close() }()

	// The context bounds the whole conversation, not just the dial. Without
	// this a server that accepts the connection and then goes quiet holds the
	// goroutine until the process dies.
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("%s answered, but not like an SMTP server: %w", cfg.Addr(), err)
	}
	defer func() { _ = c.Quit() }()

	if cfg.Security == settings.SecurityStartTLS {
		ok, _ := c.Extension("STARTTLS")
		if !ok {
			return fmt.Errorf("%s does not offer STARTTLS — try implicit TLS on port 465, or set encryption to none if this is a local relay", cfg.Addr())
		}
		if err := c.StartTLS(&tls.Config{ServerName: cfg.Host}); err != nil {
			return fmt.Errorf("TLS negotiation with %s failed: %w — check the port matches the encryption mode, and that the server's certificate names %s", cfg.Addr(), err, cfg.Host)
		}
	}

	if cfg.Username != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := c.Auth(auth); err != nil {
			// net/smtp refuses PLAIN over an unencrypted link to anything but
			// localhost, and its message ("unencrypted connection") names the
			// mechanism rather than the fix. Say the fix.
			if strings.Contains(err.Error(), "unencrypted") {
				return errors.New("refusing to send the password over an unencrypted connection — set encryption to STARTTLS or implicit TLS, or clear the username if the server needs no login")
			}
			return fmt.Errorf("%s rejected the username or password: %w", cfg.Host, err)
		}
	}

	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("%s refused the From address %q: %w — many providers require it to be an account you own", cfg.Host, cfg.From, err)
	}
	if err := c.Rcpt(msg.To); err != nil {
		return fmt.Errorf("%s refused to deliver to %q: %w — if this is an outside address, the server may not relay for you", cfg.Host, msg.To, err)
	}

	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("%s refused the message: %w", cfg.Host, err)
	}
	if _, err := w.Write(render(cfg, msg)); err != nil {
		return fmt.Errorf("the connection to %s dropped while sending: %w", cfg.Host, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("%s did not accept the message: %w", cfg.Host, err)
	}
	return nil
}

// classifyDial turns a connection failure into a sentence naming what to check.
//
// This is the case the task calls out: SMTP fails in a dozen distinct ways and
// "sending failed" is useless to whoever has to fix it. A wrong hostname, a
// blocked port and a firewall that drops packets all surface as *net.OpError,
// and they need three different responses.
func classifyDial(err error, cfg Config) error {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return fmt.Errorf("no server found at %q — check the hostname", cfg.Host)
	}
	if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
		return fmt.Errorf("timed out connecting to %s — the port may be blocked by a firewall, or the encryption mode may not match the port", cfg.Addr())
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return fmt.Errorf("could not connect to %s: %w — check the port and that the server accepts connections from here", cfg.Addr(), err)
	}
	return fmt.Errorf("could not connect to %s: %w", cfg.Addr(), err)
}

func isTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// render builds the RFC 5322 message.
//
// Hand-built rather than reached for a library: it is thirty lines, the shape
// is fixed, and a dependency here would be one more thing to keep current for
// no capability we need.
func render(cfg Config, msg Message) []byte {
	from := (&mail.Address{Name: cfg.FromName, Address: cfg.From}).String()
	boundary := "fl-boundary-" + strconv.FormatInt(time.Now().UnixNano(), 36)

	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + msg.To + "\r\n")
	// Encoded, so a subject with a non-ASCII character does not arrive as
	// mojibake. mime.QEncoding leaves plain ASCII untouched.
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", msg.Subject) + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	// `alternative`, not `mixed`: the two parts are the SAME message, and a
	// client shows whichever it prefers. `mixed` would show both.
	b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n")
	b.WriteString("\r\n")

	// Plain text FIRST. In multipart/alternative the last part a client
	// understands wins, so the richest version goes last — putting HTML first
	// would show the plain text to everybody.
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n\r\n")
	b.WriteString(msg.Text)
	b.WriteString("\r\n")

	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/html; charset=utf-8\r\n\r\n")
	b.WriteString(msg.HTML)
	b.WriteString("\r\n")

	b.WriteString("--" + boundary + "--\r\n")
	return []byte(b.String())
}
