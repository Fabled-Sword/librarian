package email

import (
	"strings"
	"testing"
	"time"
)

func TestRenderedMessageIsWellFormed(t *testing.T) {
	cfg := Config{From: "library@example.com", FromName: "Fabled Librarian"}
	msg := Message{To: "sam@example.com", Subject: "Hello", Text: "plain", HTML: "<p>rich</p>"}

	out := string(render(cfg, msg))

	// Headers are CRLF-separated and the body is split from them by a blank
	// line. LF alone is accepted by many servers and rejected by some, which is
	// the worst kind of bug: it works until it reaches the one that cares.
	if !strings.Contains(out, "\r\n\r\n") {
		t.Fatal("no blank line separating headers from the body")
	}
	// The bodies may carry bare newlines; the header block may not.
	headers, _, _ := strings.Cut(out, "\r\n\r\n")
	if strings.Contains(strings.ReplaceAll(headers, "\r\n", ""), "\n") {
		t.Fatal("a header line is not CRLF-terminated")
	}

	for _, want := range []string{
		`From: "Fabled Librarian" <library@example.com>`,
		"To: sam@example.com",
		"Subject: Hello",
		"MIME-Version: 1.0",
		"multipart/alternative",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestPlainTextComesBeforeHTML(t *testing.T) {
	// In multipart/alternative the LAST part a client understands wins, so the
	// richest version goes last. Reversed, every client would show the plain
	// text and the HTML would never be seen.
	out := string(render(
		Config{From: "a@b.c", FromName: "X"},
		Message{To: "d@e.f", Subject: "s", Text: "PLAINBODY", HTML: "<p>HTMLBODY</p>"},
	))

	textAt := strings.Index(out, "PLAINBODY")
	htmlAt := strings.Index(out, "HTMLBODY")
	if textAt < 0 || htmlAt < 0 {
		t.Fatal("both bodies should appear")
	}
	if textAt > htmlAt {
		t.Fatal("HTML precedes plain text — clients would show the plain version")
	}
}

func TestSubjectIsEncodedWhenItNeedsToBe(t *testing.T) {
	plain := string(render(Config{From: "a@b.c"}, Message{To: "d@e.f", Subject: "Plain ASCII"}))
	if !strings.Contains(plain, "Subject: Plain ASCII") {
		t.Error("an ASCII subject should not be encoded")
	}

	accented := string(render(Config{From: "a@b.c"}, Message{To: "d@e.f", Subject: "Café"}))
	if strings.Contains(accented, "Subject: Café") {
		t.Error("a non-ASCII subject must be encoded, or it arrives as mojibake")
	}
	if !strings.Contains(accented, "=?utf-8?") {
		t.Error("expected RFC 2047 encoding")
	}
}

func TestInviteMessageCarriesTheURLInBothBodies(t *testing.T) {
	const url = "https://library.example.com/register?invite=TOKEN123"
	msg := InviteMessage("sam@example.com", url, "Fabled Librarian", time.Now().Add(72*time.Hour))

	// A client that refuses HTML still has to be able to accept the invite.
	if !strings.Contains(msg.Text, url) {
		t.Error("the plain-text body does not carry the link")
	}
	if !strings.Contains(msg.HTML, url) {
		t.Error("the HTML body does not carry the link")
	}
	// The bare URL as well as the anchor, for a client that strips anchors or a
	// reader who forwards the message as plain text.
	if strings.Count(msg.HTML, url) < 2 {
		t.Error("the HTML should show the link as text as well as linking it")
	}
}

func TestInviteMessageReferencesNothingRemote(t *testing.T) {
	// No third party draws a pixel, in email too: a mail client fetching an image from
	// somebody else's host is exactly a third-party asset — and is how open
	// tracking works, which is not a thing this product does to its own users.
	msg := InviteMessage("sam@example.com", "https://library.example.com/register?invite=X",
		"Fabled Librarian", time.Now())

	body := msg.HTML
	for _, forbidden := range []string{"<img", "background:url", "@import", "<link", "<script"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Errorf("the invite email contains %q", forbidden)
		}
	}
	// The ONLY absolute URL in the message is the instance's own invite link.
	for _, chunk := range strings.Split(body, `"`) {
		if strings.HasPrefix(chunk, "http") && !strings.HasPrefix(chunk, "https://library.example.com/") {
			t.Errorf("unexpected remote URL in the invite email: %q", chunk)
		}
	}
}

func TestInviteMessageEscapesWhatItInterpolates(t *testing.T) {
	// The from-name is operator-supplied and lands in HTML.
	msg := InviteMessage("sam@example.com", "https://x/register?invite=Y",
		`Bad<script>alert(1)</script>`, time.Now())
	if strings.Contains(msg.HTML, "<script>") {
		t.Fatal("the from-name was interpolated into HTML unescaped")
	}
}

func TestConfigAddrJoinsHostAndPort(t *testing.T) {
	if got := (Config{Host: "smtp.example.com", Port: 587}).Addr(); got != "smtp.example.com:587" {
		t.Errorf("got %q", got)
	}
	// An IPv6 literal must be bracketed, or the port is unparseable.
	if got := (Config{Host: "::1", Port: 25}).Addr(); got != "[::1]:25" {
		t.Errorf("got %q, want a bracketed IPv6 host", got)
	}
}
