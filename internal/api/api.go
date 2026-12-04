// Package api is the whole /api/* JSON surface.
//
// It owns the subtree rather than letting server.New mount pieces of it, so
// there is one place that knows what endpoints exist and one place that decides
// what an unknown /api path does. It also keeps internal/server from importing
// internal/auth: the server assembles, this package routes.
//
// THE GATING RULE, and it is worth stating once here rather than per handler:
// admin surfaces are `is_admin`, catalogue reads are library-scoped. Those are
// different questions — `can_manage` means "may change this
// library's roots", `is_admin` means "may create libraries, configure providers
// and manage users". A handler that confuses them either locks the operator out
// of their own settings or hands a household member the provider keys.
package api

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/assets"
	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/courtesy"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/email"
	"github.com/Fabled-Sword/librarian/internal/enrich"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pace"
	"github.com/Fabled-Sword/librarian/internal/scan"
	"github.com/Fabled-Sword/librarian/internal/secret"
	"github.com/Fabled-Sword/librarian/internal/settings"
	"github.com/Fabled-Sword/librarian/internal/tidy"
)

// maxBodyBytes bounds a request body. Larger than the auth package's limit
// because these bodies carry paths and base URLs, and still small enough that
// an authenticated caller cannot exhaust memory with one.
const maxBodyBytes = 64 << 10

// Mailer is the slice of email delivery this package uses. An interface, and
// nil is a supported value: email is optional everywhere, and the endpoints
// below answer "not configured" rather than failing when it is absent.
type Mailer interface {
	Configured(ctx context.Context) (bool, error)
	SendNow(ctx context.Context, kind string, msg email.Message) error
}

type Deps struct {
	Pool *pgxpool.Pool
	// Lanes is every remote host's turn and rest, read so a page
	// listing a service can say it is resting and until when. Nil reads as
	// nothing resting.
	Lanes    *courtesy.Lanes
	Auth     *auth.Service
	Settings *settings.Store
	Mailer   Mailer
	Scans    *scan.Service
	// Assets serves cover art. Nil is supported and answers 500 on the one
	// endpoint that needs it, rather than failing startup: an instance whose
	// DataDir is unwritable should still serve the catalogue.
	Assets *assets.Store
	// Lookups is the provider lookup that runs after scans, and the fetcher
	// of a book's provider cover on the first request for it. Nil is
	// supported: the status reads as never run, a request to start one is
	// refused, and a book with no picture of its own draws its placeholder.
	Lookups Lookups
	// Tidy is the daily trim of old history. Nil reads as a pass that
	// has not run yet.
	Tidy *tidy.Poller
	// Finder searches the metadata provider for books, for the picker that
	// links a book on the shelf to its Hardcover record. enrich.Service in a
	// running server. Nil is supported: the picker then says no provider is
	// set up.
	Finder BookFinder
	// HardcoverSync is woken when a reader's status is queued for their
	// Hardcover, so it goes now rather than at the next tick. Nil is
	// fine: the loop's own ticker sends it.
	HardcoverSync Waker
	// Hardcover is the provider client for readers' own Hardcover accounts:
	// who a token is, and signing in with a code. Nil falls back to
	// the Finder for `me` and turns signing in off.
	Hardcover HardcoverClient
	// HardcoverTokens hands out readers' access tokens, renewing a signed-in
	// one near its end. Nil uses the stored token as it is.
	HardcoverTokens HardcoverTokens
	// ClientDir holds the Android app this server offers. Empty means
	// /app/client, where the image puts it; tests point it at a temp dir.
	ClientDir string
	// Web is the built web app, listed for a client that keeps the reader's
	// files to read offline. Nil means there is no build to list.
	Web fs.FS
	// Keys seals the credentials a request stores: a reader's Hardcover
	// sign-in and a provider's API key.
	Keys   secret.Keys
	Logger *slog.Logger
}

// HardcoverTokens is a working access token for a reader.
type HardcoverTokens interface {
	For(ctx context.Context, user pgtype.UUID) (string, error)
}

// Waker is a background loop a request can prompt.
type Waker interface{ Wake() }

// Lookups is what the API needs of the provider lookup: to start one, and to
// say how it is going.
type Lookups interface {
	Kick()
	Status() enrich.Status
	// RematchBook is one book's lookup, on demand and without a provider call.
	// Here rather than behind Kick because it is the opposite shape:
	// Kick starts a whole-library pass and returns immediately, and this
	// answers about one book, synchronously, because a person is waiting.
	RematchBook(ctx context.Context, editionID pgtype.UUID) (enrich.Rematch, error)
	// Reread takes a copy off the record it is catalogued as and reads it
	// again from its own files, synchronously for the same reason.
	Reread(ctx context.Context, editionID, userID pgtype.UUID) (enrich.Rematch, error)
	// FetchCatalogueCover and FetchHardcoverCover fetch and keep a book's
	// provider cover the first time a page shows it, through the pass's own
	// client and store. A host that could not be reached comes back as
	// providers.ErrUnreachable and is not remembered; the caller decides.
	//
	// The url is NEVER one a caller invented: catalogueCoverAsset reads it
	// back out of catalogue_facts, which only the bibliography pass writes.
	// Narrow on purpose: a general fetcher reachable from a request handler
	// would be an open proxy inside the operator's network.
	FetchCatalogueCover(ctx context.Context, workID pgtype.UUID, url string) (pgtype.UUID, error)
	FetchHardcoverCover(ctx context.Context, hardcoverID string) (pgtype.UUID, error)
}

type service struct {
	// pool, as well as q, because creating a library and its first folder is
	// two writes that must not half-happen. Everything else here is a single
	// statement and goes through q.
	pool      *pgxpool.Pool
	q         *dbq.Queries
	settings  *settings.Store
	mailer    Mailer
	scans     *scan.Service
	assets    *assets.Store
	lookups   Lookups
	tidy      *tidy.Poller
	finder    BookFinder
	hcsync    Waker
	hardcover HardcoverClient
	hcTokens  HardcoverTokens
	keys      secret.Keys
	client    *clientAssets
	lanes     *courtesy.Lanes
	// pace holds every file sent to a listener under the operator's ceiling.
	// One per process, so streams share it.
	pace *pace.Pacer
	// castKey signs the links a speaker fetches; renders bounds the ffmpeg
	// renders running for speakers at once; origin is how the phone reached
	// this server, which is how its speaker must too.
	castKey castKey
	renders chan struct{}
	origin  func(*http.Request) string
	web     fs.FS
	logger  *slog.Logger
}

// New returns the handler for everything under /api.
func New(deps Deps) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	s := &service{
		pool:      deps.Pool,
		q:         dbq.New(deps.Pool),
		settings:  deps.Settings,
		mailer:    deps.Mailer,
		scans:     deps.Scans,
		assets:    deps.Assets,
		lookups:   deps.Lookups,
		tidy:      deps.Tidy,
		finder:    deps.Finder,
		hcsync:    deps.HardcoverSync,
		hardcover: deps.Hardcover,
		hcTokens:  deps.HardcoverTokens,
		keys:      deps.Keys,
		client:    newClientAssets(deps.ClientDir, logger),
		lanes:     deps.Lanes,
		pace:      &pace.Pacer{},
		renders:   make(chan struct{}, castRenders),
		origin:    deps.Auth.RequestOrigin,
		web:       deps.Web,
		logger:    logger,
	}

	r := chi.NewRouter()

	// Both handlers return JSON, which is the whole reason this subtree is a
	// router of its own. Falling through to the SPA would answer an unknown
	// API path with the HTML shell at 200 — a client then reports a parse
	// error naming no endpoint, and a typo in a fetch URL costs an afternoon.
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such endpoint.")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, http.StatusMethodNotAllowed, httpx.CodeBadRequest,
			"That method is not allowed here.")
	})

	// Unauthenticated by necessity — this is how you become authenticated.
	r.Mount("/auth", deps.Auth.Routes())
	// Admin-gated inside the subrouter.
	r.Mount("/invites", deps.Auth.InviteRoutes())
	// Addresses blocked from signing in after repeated wrong passwords, and the
	// admin's Unblock. Admin-only.
	r.Mount("/sign-in-blocks", deps.Auth.BlockRoutes())
	// Per-user, and behind a SESSION rather than RequireUser: a token may not
	// mint or revoke tokens, or revoking a leaked one would not end the access.
	r.Mount("/tokens", deps.Auth.TokenRoutes())
	// Where you are signed in, ended one at a time or all but this one.
	// Behind a session, as tokens are.
	r.Mount("/sessions", deps.Auth.SessionRoutes())

	r.Route("/libraries", func(lib chi.Router) {
		// The LIST is library-scoped rather than admin-only: every signed-in
		// user needs to see the libraries they hold a row for. Everything that
		// MUTATES a library is admin — creating one is a global act, and
		// can_manage is scoped to a library that may not exist yet.
		lib.With(deps.Auth.RequireUser).Get("/", s.handleListLibraries)

		lib.Group(func(admin chi.Router) {
			admin.Use(deps.Auth.RequireAdmin)
			admin.Post("/", s.handleCreateLibrary)
			admin.Patch("/{libraryID}", s.handleUpdateLibrary)
			admin.Delete("/{libraryID}", s.handleDeleteLibrary)

			// Every scannable root in the library, in one press. The common
			// case is one folder, and making the operator find and click each
			// one is the same failure as making them configure storage on a
			// different tab from the library.
			admin.Post("/{libraryID}/scan", s.handleScanLibrary)

			admin.Get("/{libraryID}/access", s.handleListLibraryAccess)
			// PUT because GrantLibraryAccess upserts — clicking a toggle twice
			// must be harmless.
			admin.Put("/{libraryID}/access/{userID}", s.handleGrantLibraryAccess)
			admin.Delete("/{libraryID}/access/{userID}", s.handleRevokeLibraryAccess)
		})
	})

	// A series is not library-scoped, so it hangs off the root rather than
	// under /books. RequireUser as its own middleware and not merely a check
	// inside the handler: an anonymous caller must be refused BEFORE any
	// handler runs, which is the property server_test asserts by giving the
	// service a nil pool.
	r.Route("/series", func(sr chi.Router) {
		sr.Use(deps.Auth.RequireUser)
		sr.Get("/", s.handleSearchSeries)
		sr.Get("/{seriesID}", s.handleGetSeries)
		sr.Get("/{seriesID}/books", s.handleListSeriesBooks)
	})

	// The catalogue. Signed-in rather than admin: reading the library is what
	// most users are here for, and every query is ACL-scoped by its own
	// library_access JOIN rather than by a check in the handler.
	r.Route("/books", func(b chi.Router) {
		b.Use(deps.Auth.RequireUser)
		b.Get("/", s.handleListBooks)
		b.Get("/{editionID}", s.handleGetBook)
		// The player's two reads: what to play, and where you were.
		b.Get("/{editionID}/tracks", s.handleListTracks)
		// Separate from /tracks on purpose: that one is content-only for the
		// player, this one is every file for a person checking the grouping.
		b.Get("/{editionID}/files", s.handleListFiles)
		b.Get("/{editionID}/position", s.handleGetPosition)
		// PUT, not POST: writing where you are is idempotent, and a retried
		// request must not create a second anything.
		b.Put("/{editionID}/position", s.handleSetPosition)
		// A reader's bookmarks in the book.
		b.Get("/{editionID}/bookmarks", s.handleListBookmarks)
		b.Post("/{editionID}/bookmarks", s.handleAddBookmark)
		b.Delete("/{editionID}/bookmarks/{bookmarkID}", s.handleDeleteBookmark)
		// Highlights and notes, private or shared with the book's other
		// readers, and the lot as Markdown for study.
		b.Get("/{editionID}/highlights", s.handleListHighlights)
		b.Post("/{editionID}/highlights", s.handleAddHighlight)
		b.Put("/{editionID}/highlights/{highlightID}", s.handleUpdateHighlight)
		b.Delete("/{editionID}/highlights/{highlightID}", s.handleDeleteHighlight)
		b.Get("/{editionID}/notes.md", s.handleHighlightsMarkdown)
		// Every picture the scan found beside this book, and the one press
		// that says which of them is right. The read is plain access; the
		// write is gated on can_manage inside the statement, because a cover
		// is one row that everyone in the library then sees.
		b.Post("/{editionID}/finished", s.handleMarkFinished)
		b.Delete("/{editionID}/finished", s.handleUnmarkFinished)
		// Did not finish: giving up on a book, and taking it back.
		b.Post("/{editionID}/dnf", s.handleMarkDNF)
		b.Delete("/{editionID}/dnf", s.handleUnmarkDNF)
		// The reader's rating of the book, in half stars.
		b.Put("/{editionID}/rating", s.handleSetMyRating)
		// Leaves this book out of the reader's Hardcover sync.
		b.Put("/{editionID}/hardcover/skip", s.handleSkipHardcoverSync)
		b.Delete("/{editionID}/hardcover/skip", s.handleUnskipHardcoverSync)
		b.Get("/{editionID}/covers", s.handleListCovers)
		// The one picture a card draws for this book: its own, else
		// its work's. Beside /covers, which lists every candidate.
		b.Get("/{editionID}/cover", s.handleBookCover)
		b.Put("/{editionID}/cover", s.handleSetCover)
		// A person correcting title, subtitle, authors, narrators or series.
		// Gated inside on can_manage for the book's library, like cover.
		b.Put("/{editionID}/details", s.handleCorrectBook)
		// The book's Hardcover book: a person naming it when the
		// resolver could not, and forgetting that pick. can_manage inside.
		b.Put("/{editionID}/hardcover", s.handlePickHardcover)
		b.Delete("/{editionID}/hardcover", s.handleClearHardcover)
		// Take back the provider match. DELETE on the match rather
		// than POST /detach, because that is what it is: one row removed, and
		// a second press on a book with no match left is correctly a 404
		// rather than a second nothing reported as success.
		//
		// Gated inside on can_manage, like cover and details: the title and
		// series this releases are shared rows every reader of the library
		// then sees.
		b.Delete("/{editionID}/match", s.handleDetachBook)
		// And ask for a new one. POST on the match rather than DELETE:
		// the detach removes a row, this one asks for a row to be decided, and
		// the two being the same path is the point — the dialog offers exactly
		// one of them depending on whether the book is matched.
		//
		// Synchronous, unlike POST /providers/lookup. This does no provider
		// call at all, so there is nothing to wait on and nothing to poll; a
		// person pressing it gets the answer in the response.
		b.Post("/{editionID}/match", s.handleRematchBook)
		// Read it again from its own files: a copy catalogued as
		// another book leaves that record — files, place and all kept — and
		// is looked up afresh. POST on its own path, because it is neither
		// taking back a match nor asking for one: it changes which book the
		// copy is. can_manage inside, as the match's two.
		b.Post("/{editionID}/reread", s.handleRereadBook)
		// "This is wrong" — the one mark a person can make without knowing what
		// the right answer is. Manager-only, like every other book mutation.
		b.Post("/{editionID}/flag", s.handleFlagBook)
		b.Delete("/{editionID}/flag", s.handleUnflagBook)
		// Delete this edition, its files and its rows. ADMIN, not
		// can_manage: it removes files from the library's disk.
		b.With(deps.Auth.RequireAdmin).Delete("/{editionID}", s.handleDeleteEdition)
	})

	// Authors as the shelf knows them: the people credited on a book this
	// reader can open, and their books on the shelf. RequireUser for the whole
	// subtree; the ACL is each query's, through library_access.
	r.Route("/authors", func(a chi.Router) {
		a.Use(deps.Auth.RequireUser)
		a.Get("/", s.handleShelfAuthors)
		// One author, with how many of their books this reader can open. Its
		// own read because an author's page is deep-linkable and has no list
		// to find them in.
		a.Get("/{personID}", s.handleShelfAuthor)
		a.Get("/{personID}/books", s.handleShelfAuthorBooks)
		// Two rows, one human. ADMIN: this edits the shared record itself,
		// irreversibly, and changes the folder every book by that author is
		// filed into.
		a.With(deps.Auth.RequireAdmin).
			Post("/{personID}/merge", s.handleMergePeople)
		// How the name is written, locked against a provider's spelling.
		// Admin for the same reason as merge.
		a.With(deps.Auth.RequireAdmin).
			Put("/{personID}/name", s.handleRenamePerson)
		// A pen name the enrichment run joined by itself, taken apart.
		// Admin for the same reason as merge.
		a.With(deps.Auth.RequireAdmin).
			Post("/{personID}/joined/{joinID}/undo", s.handleUndoJoin)
	})

	// Narrators as the shelf knows them: the people whose voice is on an
	// audiobook this reader can open, and the books they read. The ACL is
	// each query's, through library_access.
	r.Route("/narrators", func(n chi.Router) {
		n.Use(deps.Auth.RequireUser)
		n.Get("/", s.handleShelfNarrators)
		n.Get("/{personID}", s.handleShelfNarrator)
		n.Get("/{personID}/books", s.handleShelfNarratorBooks)
	})

	// The shelf by edition, found by the work's title or authors, the
	// edition's own title, or its narrator: the navbar's search.
	r.With(deps.Auth.RequireUser).Get("/search", s.handleShelfSearch)

	// A book's cover by its work: the shelf's own picture first, then the one
	// its Hardcover record names, fetched the first time anybody asks and
	// served from the asset store afterwards. By work rather than edition,
	// because a card about a book has no one edition to ask for.
	r.With(deps.Auth.RequireUser).Get("/works/{workID}/cover", s.handleWorkCover)

	// Hardcover's books matching typed words, for linking a book on the shelf
	// to its Hardcover record by hand.
	r.With(deps.Auth.RequireUser).Get("/hardcover/search", s.handleHardcoverSearch)

	// The review queue. RequireUser, not RequireAdmin — the queue is scoped to
	// libraries the caller can MANAGE, which is a per-library grant an admin
	// may not hold and a non-admin may. Gating on `is_admin` would answer the
	// wrong question and lock out the very people the ACL was built for.
	r.Route("/review", func(rv chi.Router) {
		rv.Use(deps.Auth.RequireUser)
		rv.Get("/", s.handleReviewQueue)
		rv.Get("/groupings/{groupingID}/files", s.handleGroupingFiles)
		// One endpoint for a one-question card, shaped like the pair resolver
		// below it: the answer travels in the body. A `/confirm` route with no
		// `/reject` beside it was a yes/no question with only a yes button.
		rv.Post("/groupings/{groupingID}", s.handleResolveGrouping)
		rv.Post("/pairs/{pairID}", s.handleResolvePair)
		// The verb is in the ROUTE, not in the body: a review card can only
		// dismiss, and the word it files belongs to the server (see
		// alertDismissed).
		rv.Post("/alerts/{alertID}/dismiss", s.handleDismissAlert)
		// What became of the alerts that left the queue — see
		// handleResolvedAlerts. Beside the queue because it answers the queue's
		// own question after the fact, for the same managers.
		rv.Get("/alerts/resolved", s.handleResolvedAlerts)
	})

	r.Route("/root-folders", func(rf chi.Router) {
		rf.Use(deps.Auth.RequireAdmin)
		rf.Get("/", s.handleListRootFolders)
		rf.Post("/", s.handleCreateRootFolder)
		rf.Patch("/{rootID}", s.handleUpdateRootFolder)
		rf.Delete("/{rootID}", s.handleDeleteRootFolder)
		rf.Post("/{rootID}/scan", s.handleScanRootFolder)
	})

	r.Route("/scans", func(sc chi.Router) {
		sc.Use(deps.Auth.RequireAdmin)
		// Latest per root, which is what the folder list renders beside each
		// row, and the recent tail for the history view.
		sc.Get("/", s.handleListScans)
		sc.Get("/{scanID}", s.handleGetScan)
		sc.Delete("/{scanID}", s.handleCancelScan)
	})

	// The library describing itself on disk: Calibre-style metadata.opf
	// sidecars beside each book, so the shelf survives without Librarian. And
	// reading them back: what a moved tree's sidecars say, put back onto the
	// books the scan built from it — the GET says what a press would do and
	// changes nothing. Admin-only: both reach every book in every library.
	r.Route("/sidecars", func(sc chi.Router) {
		sc.Use(deps.Auth.RequireAdmin)
		sc.Post("/", s.handleWriteSidecars)
		sc.Get("/adopt", s.handleAdoptPreview)
		sc.Post("/adopt", s.handleAdopt)
	})

	r.Route("/providers", func(p chi.Router) {
		p.Use(deps.Auth.RequireAdmin)
		p.Get("/", s.handleListProviders)
		// The lookup that asks them. Beside the providers rather than under
		// maintenance: it is how an operator sees whether the settings above
		// are working, and starting one changes nothing that cannot be undone.
		p.Get("/lookup", s.handleLookupStatus)
		p.Post("/lookup", s.handleStartLookup)
		// Which source wins each field. Read-only: the ranking is not
		// yet editable from the page.
		p.Get("/ranking", s.handleListRanking)
		// Which shelf books the lookup found nothing for, and why.
		// Behind the number it explains: the adoption summary above prints
		// "19 unmatched" and until this existed nothing could name the 19.
		p.Get("/unmatched", s.handleUnmatchedBooks)
		// How much of the shelf can sync with Hardcover.
		p.Get("/hardcover/coverage", s.handleHardcoverCoverage)
		// "Test" beside the Hardcover app's client ID.
		p.Post("/hardcover/app-check", s.handleCheckHardcoverApp)
		p.Patch("/{code}", s.handleUpdateProvider)
		// The key has its own endpoints so that saving an unrelated tunable
		// can never blank a credential, and so that clearing one is an
		// explicit DELETE rather than a PUT of an empty string.
		p.Put("/{code}/api-key", s.handleSetProviderAPIKey)
		p.Delete("/{code}/api-key", s.handleClearProviderAPIKey)
	})

	r.Route("/settings", func(st chi.Router) {
		st.Use(deps.Auth.RequireAdmin)
		st.Get("/", s.handleListSettings)
		st.Put("/{key}", s.handleSetSetting)
		// DELETE is "revert to the built-in default". There is no default to
		// PUT — it is not stored — so removing the override IS the reset.
		st.Delete("/{key}", s.handleResetSetting)
		// What the server makes of the admin's own request by the trusted
		// proxy hops: the address it would record and limit, and the
		// chain it read it from. A wrong count shows here — as the proxy's
		// address, or as one the admin never had — before it matters.
		st.Get("/forwarding", func(w http.ResponseWriter, r *http.Request) {
			httpx.WriteJSON(w, http.StatusOK, deps.Auth.ForwardingOf(r))
		})
	})

	r.Route("/email", func(e chi.Router) {
		e.Use(deps.Auth.RequireAdmin)
		e.Get("/status", s.handleEmailStatus)
		e.Get("/deliveries", s.handleListDeliveries)
		// POST rather than GET: it sends a message, which is not something a
		// link preview or a prefetch should be able to trigger.
		e.Post("/test", s.handleTestEmail)
	})

	// The Android app this server offers, and the app itself.
	// Signed-in, and nothing more: there is no library in it to scope.
	r.Route("/client", func(c chi.Router) {
		c.Use(deps.Auth.RequireUser)
		c.Get("/version", s.client.handleVersion)
		c.Get("/apk", s.handleClientAPK)
		c.Get("/web", s.handleWebCopy)
	})

	// Signed-in, not admin, and not library-scoped in the router: the ACL for
	// an image is "can you see something that points at it", which only the
	// query can answer. See handleGetAsset.
	r.With(deps.Auth.RequireUser).Get("/assets/{assetID}", s.handleGetAsset)

	// A shelf, not a filter of the catalogue: ordered by when you last
	// listened rather than by title, and scoped to one person rather than to a
	// library. Its own path for that reason.
	r.With(deps.Auth.RequireUser).Get("/continuing", s.handleContinuing)
	r.With(deps.Auth.RequireUser).Get("/new-arrivals", s.handleNewArrivals)
	r.With(deps.Auth.RequireUser).Get("/series-shelf", s.handleSeriesShelf)
	r.With(deps.Auth.RequireUser).Get("/suggestions", s.handleSuggestions)
	r.With(deps.Auth.RequireUser).Get("/up-next", s.handleUpNext)

	// The audio itself. Signed-in, and library-scoped by the query rather than
	// by the router — a media file is reachable when the caller can see the
	// book that contains it.
	//
	// Cookie auth rather than a signed URL: <audio src> sends same-origin
	// cookies, so a token scheme would be a second way to be authorised, kept
	// correct forever, for no gain.
	r.With(deps.Auth.RequireUser).Get("/media/{fileID}/stream", s.handleStream)
	// The same bytes, told to SAVE rather than open. Two routes because they
	// are contradictory instructions to the browser and both are permanent:
	// the player and the reader want inline, and a MOBI has nowhere to go but
	// the filesystem. Same ACL, same handler body — see serveMediaFile.
	r.With(deps.Auth.RequireUser).Get("/media/{fileID}/download", s.handleDownload)

	// The OPDS catalogue, for e-reader apps (opds.go). Its own guard: the apps
	// sign in only with HTTP Basic, the password a read-only token. Downloads
	// and covers are the same handlers as above, mounted again here so the
	// app's sign-in reaches them; the ACL is theirs, unchanged.
	r.Route("/opds", func(o chi.Router) {
		o.Use(deps.Auth.RequireReadingApp)
		o.Get("/", s.handleOPDSRoot)
		o.Get("/new", s.handleOPDSNew)
		o.Get("/books", s.handleOPDSBooks)
		o.Get("/search", s.handleOPDSSearch)
		o.Get("/opensearch.xml", s.handleOPDSOpenSearch)
		o.Get("/authors", s.handleOPDSAuthors)
		o.Get("/authors/{personID}", s.handleOPDSAuthorBooks)
		o.Get("/series", s.handleOPDSSeries)
		o.Get("/series/{seriesID}", s.handleOPDSSeriesBooks)
		o.Get("/media/{fileID}/download", s.handleDownload)
		o.Get("/assets/{assetID}", s.handleGetAsset)
	})

	// A book on a speaker. The phone asks for a book's links,
	// signed in; the speaker fetches them with no session at all, because it
	// cannot carry one — the link's own signature is its authority, checked
	// before anything is looked up, and the file is read as the reader the
	// link names. HEAD too: renderers ask what a link is before fetching it.
	r.With(deps.Auth.RequireUser).Post("/cast/links", s.handleCastLinks)
	r.Get("/cast/{name}", s.handleCastStream)
	r.Head("/cast/{name}", s.handleCastStream)

	// Maintenance is destructive operator ACTIONS, which is why they are not
	// under /settings: a setting is a value you change and can change back,
	// and none of this can be changed back.
	//
	// The catalogue checks live here too. They are not a setting either, and
	// what they find is exactly what the erase beside them rebuilds from disk.
	// Settings → Log: the books earlier versions moved, newest first.
	// Admin, as each of its sources is.
	r.With(deps.Auth.RequireAdmin).Get("/log", s.handleLog)

	r.Route("/maintenance", func(m chi.Router) {
		m.Use(deps.Auth.RequireAdmin)
		m.Get("/integrity", s.handleIntegrityReport)
		m.Post("/reset-catalogue", s.handleResetCatalogue)
		// What the daily tidy last removed.
		m.Get("/tidy", s.handleTidyStatus)
		// The one press that forgets a book whose files are gone: a
		// scan never does, because a share that did not come back looks the
		// same as a folder somebody deleted.
		m.Post("/forget-gone-books", s.handleForgetGoneBooks)
	})

	// The signed-in person's own settings. Their own only: the account comes
	// from the credential, so there is no id in the path to change.
	r.With(deps.Auth.RequireUser).Put("/account/languages", s.handleSetMyLanguages)
	// How they like a book drawn in the reader.
	r.With(deps.Auth.RequireUser).Get("/account/reader", s.handleGetMyReaderSettings)
	r.With(deps.Auth.RequireUser).Put("/account/reader", s.handleSetMyReaderSettings)
	// Their own Hardcover account: the token is theirs, stored here
	// and never sent back.
	r.Route("/account/hardcover", func(a chi.Router) {
		a.Use(deps.Auth.RequireUser)
		a.Get("/", s.handleGetMyHardcover)
		// Their Hardcover reading goal, read live.
		a.Get("/goals", s.handleMyHardcoverGoals)
		a.Put("/", s.handleLinkMyHardcover)
		a.Post("/check", s.handleCheckMyHardcover)
		a.Put("/sync", s.handleSetMyHardcoverSync)
		// Read their shelves back now rather than at the next schedule.
		a.Post("/pull", s.handleReadMyHardcoverNow)
		// What was sent, what Hardcover said, and a retry for what failed.
		// Their own sends only.
		a.Get("/ledger", s.handleMyHardcoverLedger)
		a.Post("/ledger/{sendID}/retry", s.handleRetryMyHardcoverSend)
		a.Post("/progress/{editionID}/retry", s.handleRetryMyHardcoverProgress)
		// Signing in with a code at hardcover.app/link.
		a.Post("/device", s.handleStartHardcoverDevice)
		a.Post("/device/poll", s.handlePollHardcoverDevice)
		a.Delete("/device", s.handleCancelHardcoverDevice)
		a.Delete("/", s.handleUnlinkMyHardcover)
	})

	r.Route("/users", func(u chi.Router) {
		u.Use(deps.Auth.RequireAdmin)
		u.Get("/", s.handleListUsers)
		// Every library, with what this one person may do in it. Granting
		// and revoking stay on /libraries/{libraryID}/access/{userID}, so one
		// pair of writes serves both the library's view and the person's.
		u.Get("/{userID}/libraries", s.handleListUserLibraries)
	})

	return r
}

// decode reads a JSON body and answers a 400 when it cannot, returning false so
// the caller just returns.
//
// Wrapped because the alternative is the same six lines in every handler, and
// the version that gets copied is the one that eventually forgets the size
// bound or the unknown-field rejection.
func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := httpx.DecodeJSON(w, r, maxBodyBytes, dst); err != nil {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest,
			"That request could not be read.")
		return false
	}
	return true
}

// queryFailed answers a query that did not give back its row, and says
// whether it did. No row is a 404 saying notFound — "no such row" and "not
// yours" are one answer, so a caller cannot map what exists — and anything
// else a 500 logged as `doing`. False when err is nil: carry on.
//
// The same seven lines followed twenty queries.
func (s *service) queryFailed(w http.ResponseWriter, r *http.Request, err error, notFound, doing string) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, pgx.ErrNoRows):
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, notFound)
	default:
		httpx.WriteInternal(w, r, s.logger, doing, err)
	}
	return true
}

// changedNothing is queryFailed for a write that counts the rows it touched:
// an error is a 500, and touching none is the not-found answer, since the
// thing named is not there (or not the caller's). True means the response is
// written.
func (s *service) changedNothing(w http.ResponseWriter, r *http.Request, n int64, err error, notFound, doing string) bool {
	switch {
	case err != nil:
		httpx.WriteInternal(w, r, s.logger, doing, err)
	case n == 0:
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, notFound)
	default:
		return false
	}
	return true
}

// signedIn is the account the request is from, or a 401 when there is none.
// The routes are behind the session middleware, so the refusal is a guard
// for a route wired without it; it is written once so every handler words
// it alike.
func signedIn(w http.ResponseWriter, r *http.Request) (dbq.User, bool) {
	user, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, r, http.StatusUnauthorized, httpx.CodeUnauthorized, "Sign in to continue.")
	}
	return user, ok
}
