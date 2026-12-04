package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/secret"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// The API's Postgres tests mount the real /api over a real database and
// authenticate through an API TOKEN rather than a forged context: auth keeps
// its context key unexported, and a token row plus `Authorization: Bearer`
// goes through the real middleware, so the tests also prove each route is
// protected.

// harness is a mounted /api with a real database behind it.
type harness struct {
	pool    *pgxpool.Pool
	q       *dbq.Queries
	handler http.Handler
	// lookups is wired for every harness because the per-book lookup route
	// refuses outright without one, and a test about that route's ACL
	// must be able to reach the ACL. What a rematch decides is enrich's, and
	// is tested there against a real database.
	lookups *fakeLookups
	// finder stands in for the metadata provider's book search, so
	// the catalogue search's provider half and Add can be driven offline.
	finder *fakeFinder
	// keys seals what the API stores. Zero (nothing sealed) unless the
	// harness was made with sealingHarness.
	keys secret.Keys
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return harnessWith(t, secret.Keys{})
}

// sealingHarness is a harness whose API stores credentials sealed, as the
// server does, for the tests about what is stored. The other tests write
// their fixtures' tokens straight into the tables, in the clear.
func sealingHarness(t *testing.T) *harness {
	t.Helper()
	keys, err := secret.NewKeys(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return harnessWith(t, keys)
}

func harnessWith(t *testing.T, keys secret.Keys) *harness {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE users, libraries CASCADE")

	q := dbq.New(pool)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	// Scans and Assets are nil. Every path under test returns before either is
	// reached, and a nil here is a loud crash rather than a quiet pass if one
	// of them ever stops being true.
	lookups := &fakeLookups{}
	finder := &fakeFinder{}
	return &harness{pool: pool, q: q, lookups: lookups, finder: finder, keys: keys, handler: New(Deps{
		Pool:      pool,
		Auth:      auth.New(pool, settings.New(q, quiet), nil, quiet),
		Settings:  settings.New(q, quiet),
		Lookups:   lookups,
		Finder:    finder,
		Hardcover: finder,
		Keys:      keys,
		Logger:    quiet,
	})}
}

// one runs an INSERT … RETURNING id and hands back the id.
func (h *harness) one(t *testing.T, sql string, args ...any) pgtype.UUID {
	t.Helper()
	return dbtest.On(t, h.pool).One(sql, args...)
}

// adminFull is an administrator whose token can write. h.admin mints a
// read-only one, and a read-only token held by an administrator is still
// read-only.
func (h *harness) adminFull(t *testing.T, name string) (pgtype.UUID, string) {
	t.Helper()
	id, token := h.user(t, name, "full")
	h.exec(t, `UPDATE users SET is_admin = true WHERE id = $1`, id)
	return id, token
}

// user creates a user and a bearer token for them, through the real token
// helper so the hash matches what the middleware will compute.
func (h *harness) user(t *testing.T, name, scope string) (pgtype.UUID, string) {
	t.Helper()
	ctx := context.Background()
	var id pgtype.UUID
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO users (username, display_name, password_hash, is_admin)
		 VALUES ($1, $1, 'x', false) RETURNING id`, name).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	raw, hash, err := auth.NewAPIToken()
	if err != nil {
		t.Fatalf("mint token: %v", err)
	}
	if _, err := h.q.CreateAPIToken(ctx, dbq.CreateAPITokenParams{
		UserID: id, Name: "test", TokenHash: hash, Scope: scope,
	}); err != nil {
		t.Fatalf("store token: %v", err)
	}
	return id, raw
}

func (h *harness) grant(t *testing.T, user, library pgtype.UUID, manage bool) {
	t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO library_access (user_id, library_id, can_manage) VALUES ($1, $2, $3)`,
		user, library, manage); err != nil {
		t.Fatalf("grant: %v", err)
	}
}

// misfiledBook is a catalogued audiobook sitting in an EBOOK library, one
// file under /media/books, with a second library of destFormat beside it.
//
// Not `book`: internal/api already has a type of that name, which is the
// catalogue's response shape.
type misfiledBook struct {
	SrcLib, DstLib   pgtype.UUID
	SrcRoot, DstRoot pgtype.UUID
	Edition          pgtype.UUID
}

func (h *harness) book(t *testing.T, destFormat string) misfiledBook {
	t.Helper()
	ctx := context.Background()
	var b misfiledBook
	one := dbtest.On(t, h.pool).One

	b.SrcLib = one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	b.DstLib = one(`INSERT INTO libraries (name, format) VALUES ('Other', $1) RETURNING id`, destFormat)
	b.SrcRoot = one(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/books') RETURNING id`, b.SrcLib)
	b.DstRoot = one(`INSERT INTO root_folders (library_id, path) VALUES ($1, '/media/other') RETURNING id`, b.DstLib)

	// GetEditionForUser joins edition_works ordinal 0 and works, so the book
	// needs a work to be readable at all.
	work := one(`INSERT INTO works (title, sort_title) VALUES ('Driftwood', 'driftwood') RETURNING id`)
	// format 'audiobook' while the library is 'ebook': the misfile itself.
	b.Edition = one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, b.SrcLib)
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`,
		b.Edition, work); err != nil {
		t.Fatalf("link work: %v", err)
	}

	grouping := one(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                 VALUES ($1, 'confirmed', 'auto') RETURNING id`, b.Edition)
	file := one(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
	             VALUES ('hash-01', '/media/books/E. Nesbit/Driftwood/01.mp3', $1, 1024)
	             RETURNING id`, b.SrcRoot)
	if _, err := h.pool.Exec(ctx,
		`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal) VALUES ($1, $2, 0)`,
		grouping, file); err != nil {
		t.Fatalf("add member: %v", err)
	}
	return b
}
