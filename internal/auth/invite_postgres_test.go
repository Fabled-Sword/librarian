package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// sentMail is a mail server that is set up, and keeps what it was asked to send.
type sentMail struct{ urls []string }

func (m *sentMail) Configured(context.Context) (bool, error) { return true, nil }
func (m *sentMail) QueueInvite(_ context.Context, _, url string, _ time.Time) {
	m.urls = append(m.urls, url)
}

// AN INVITE IS EMAILED ONLY TO THE ADDRESS THE OPERATOR SET. Built
// from the request, the link in an email is whatever host the request named —
// and the person reading it cannot see where it came from. Without a public
// address the invite is still made and its link shown; it is just not sent.
func TestPostgresAnInviteIsEmailedOnlyWithAPublicAddress(t *testing.T) {
	pool := dbtest.Pool(t, "TRUNCATE users, settings CASCADE")
	q := dbq.New(pool)
	ctx := context.Background()
	admin, err := q.CreateUser(ctx, dbq.CreateUserParams{Username: "admin", DisplayName: "Admin", PasswordHash: "x", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	store := settings.New(q, slog.Default())
	mail := &sentMail{}
	s := New(pool, store, mail, slog.Default())

	create := func() map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/invites", strings.NewReader(`{"email":"sam@example.com"}`))
		r.Host = "attacker.example"
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), userCtxKey, admin))
		w := httptest.NewRecorder()
		s.handleCreateInvite(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("create invite = %d %s", w.Code, w.Body)
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := create()
	if out["emailed"] != false || len(mail.urls) != 0 {
		t.Fatalf("emailed = %v, sent %v: want nothing sent without a public address", out["emailed"], mail.urls)
	}
	if reason, _ := out["not_emailed"].(string); !strings.Contains(reason, "public address") {
		t.Errorf("not_emailed = %q, want it to say what to set", reason)
	}
	if url, _ := out["url"].(string); !strings.Contains(url, "/register?invite=") {
		t.Errorf("url = %q, want the link shown anyway", url)
	}

	if err := store.Set(ctx, settings.KeyPublicURL, "https://library.example.com/", pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	out = create()
	if out["emailed"] != true || len(mail.urls) != 1 {
		t.Fatalf("emailed = %v, sent %v: want it sent once an address is set", out["emailed"], mail.urls)
	}
	if !strings.HasPrefix(mail.urls[0], "https://library.example.com/register?invite=") {
		t.Errorf("emailed link = %q, want the configured address and not the request's host", mail.urls[0])
	}
	if out["url"] != mail.urls[0] {
		t.Errorf("shown link %q differs from the emailed one %q", out["url"], mail.urls[0])
	}
}

// THE PUBLIC ADDRESS FILLS ITSELF IN from an admin's own visit, so the setting
// needs changing only when the address does. Only from a browser session of an
// admin, over HTTPS through the proxy; never from a token, a reader, or over
// the top of one already set.
func TestPostgresTheAdminsVisitTeachesThePublicAddress(t *testing.T) {
	pool := dbtest.Pool(t, "TRUNCATE users, settings CASCADE")
	q := dbq.New(pool)
	ctx := context.Background()
	user := func(name string, admin bool) dbq.User {
		t.Helper()
		u, err := q.CreateUser(ctx, dbq.CreateUserParams{Username: name, DisplayName: name, PasswordHash: "x", IsAdmin: admin})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	admin, reader := user("admin", true), user("reader", false)
	store := settings.New(q, slog.Default())
	s := New(pool, store, nil, slog.Default())

	visit := func(u dbq.User, kind, host string) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		r.RemoteAddr = "10.0.0.2:41234"
		r.Host = "app:8080"
		r.Header.Set("X-Forwarded-Host", host)
		r.Header.Set("X-Forwarded-Proto", "https")
		r = r.WithContext(context.WithValue(context.WithValue(r.Context(), userCtxKey, u),
			credentialCtxKey, Credential{Kind: kind}))
		w := httptest.NewRecorder()
		s.handleMe(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("/me = %d %s", w.Code, w.Body)
		}
		v, err := store.Get(ctx, settings.KeyPublicURL)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	if got := visit(admin, "token", "library.example.com"); got != "" {
		t.Errorf("a token's request set the address to %q; a read-only token must never write a setting", got)
	}
	if got := visit(reader, "session", "library.example.com"); got != "" {
		t.Errorf("a reader's visit set the address to %q", got)
	}
	if got := visit(admin, "session", "192.168.1.20:8080"); got != "" {
		t.Errorf("a LAN visit set the address to %q", got)
	}
	if got := visit(admin, "session", "library.example.com"); got != "https://library.example.com" {
		t.Fatalf("the admin's visit over https left the address %q", got)
	}
	// Once known, it is the operator's to change: another name does not move it.
	if got := visit(admin, "session", "other.example.com"); got != "https://library.example.com" {
		t.Errorf("a later visit moved the address to %q", got)
	}
}

// AN INVITE GRANTS ITS LIBRARIES to whoever registers with it, and nothing
// more: the library it names, with the right to manage it when the admin
// ticked that, and not the library it left out. The admin's list says what
// each pending invite grants.
func TestPostgresRegisteringByAnInviteGrantsItsLibraries(t *testing.T) {
	pool := dbtest.Pool(t, "TRUNCATE users, settings, libraries CASCADE")
	q := dbq.New(pool)
	ctx := context.Background()
	admin, err := q.CreateUser(ctx, dbq.CreateUserParams{Username: "admin", DisplayName: "Admin", PasswordHash: "x", IsAdmin: true})
	if err != nil {
		t.Fatal(err)
	}
	library := func(name, format string) dbq.Library {
		t.Helper()
		l, err := q.CreateLibrary(ctx, dbq.CreateLibraryParams{Name: name, Format: format})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	audio, ebooks, kept := library("Audiobooks", "audiobook"), library("Books", "ebook"), library("Private", "ebook")
	s := New(pool, settings.New(q, slog.Default()), nil, slog.Default())

	body := `{"note":"For a reader","libraries":[` +
		`{"id":"` + db.UUIDString(audio.ID) + `"},` +
		`{"id":"` + db.UUIDString(ebooks.ID) + `","can_manage":true},` +
		`{"id":"not-a-library"}]}`
	r := httptest.NewRequest(http.MethodPost, "/api/invites", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(context.WithValue(r.Context(), userCtxKey, admin))
	w := httptest.NewRecorder()
	s.handleCreateInvite(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("create invite = %d %s", w.Code, w.Body)
	}
	var created struct {
		Token  string         `json:"token"`
		Invite inviteResponse `json:"invite"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if got := len(created.Invite.Libraries); got != 2 {
		t.Fatalf("the new invite grants %d libraries %+v, want the 2 that exist", got, created.Invite.Libraries)
	}

	r = httptest.NewRequest(http.MethodGet, "/api/invites", nil)
	w = httptest.NewRecorder()
	s.handleListInvites(w, r)
	var listed struct {
		Items []inviteResponse `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || len(listed.Items[0].Libraries) != 2 ||
		listed.Items[0].Libraries[0].Name != "Audiobooks" || !listed.Items[0].Libraries[1].CanManage {
		t.Fatalf("pending list = %+v, want one invite granting Audiobooks, and Books to manage", listed.Items)
	}

	user, _, err := s.createUser(ctx, registerRequest{Username: "reader", DisplayName: "Reader", Invite: created.Token}, "x")
	if err != nil {
		t.Fatal(err)
	}
	granted := map[string]bool{}
	rows, err := q.ListVisibleLibraries(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		granted[row.Library.Name] = row.CanManage
	}
	if manage, ok := granted["Audiobooks"]; !ok || manage {
		t.Errorf("Audiobooks: granted %v, manage %v; want seen, not managed", ok, manage)
	}
	if manage, ok := granted["Books"]; !ok || !manage {
		t.Errorf("Books: granted %v, manage %v; want seen and managed", ok, manage)
	}
	if _, ok := granted[kept.Name]; ok {
		t.Errorf("the reader sees %q, which the invite did not grant", kept.Name)
	}

	r = httptest.NewRequest(http.MethodGet, "/api/invites", nil)
	w = httptest.NewRecorder()
	s.handleListInvites(w, r)
	if strings.Contains(w.Body.String(), "Audiobooks") {
		t.Errorf("a spent invite still lists its libraries: %s", w.Body)
	}
}
