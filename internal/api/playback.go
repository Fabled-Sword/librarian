package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
	"github.com/Fabled-Sword/librarian/internal/providers"
	"github.com/Fabled-Sword/librarian/internal/settings"
)

// track is one file of a book, with the two numbers a player needs: how long it
// runs, and where it starts in the BOOK.
type track struct {
	ID      string `json:"id"`
	Ordinal int32  `json:"ordinal"`
	// StreamURL rather than an id, for the reason assetURL exists: no client
	// ever builds a path.
	StreamURL string `json:"stream_url"`
	// StartSeconds is the cumulative offset. Computed here, once, rather than
	// by every client re-deriving the same running sum — and by the same code
	// that computes TotalSeconds, so the two can never disagree.
	StartSeconds    float64 `json:"start_seconds"`
	DurationSeconds float64 `json:"duration_seconds"`
	Codec           string  `json:"codec,omitempty"`
	SizeBytes       int64   `json:"size_bytes"`
	// BitrateKbps is what the player shows beside the codec. Kilobits, because
	// that is how a person reads a bitrate; the column holds bits per second.
	// Absent when the scan read none.
	BitrateKbps int `json:"bitrate_kbps,omitempty"`
	// Format names an ebook file for the reader — epub, mobi, azw3 or
	// pdf — so it can pick the copy it renders best. Empty for audio.
	Format string `json:"format,omitempty"`
}

// kbps is a scanned bitrate, in bits per second, as the kilobits a person reads,
// rounded to the nearest: a 63,999 bps file is a 64 kbps file.
func kbps(bps *int32) int {
	if bps == nil || *bps <= 0 {
		return 0
	}
	return (int(*bps) + 500) / 1000
}

type chapter struct {
	Ordinal      int32   `json:"ordinal"`
	Title        string  `json:"title"`
	StartSeconds float64 `json:"start_seconds"`
	EndSeconds   float64 `json:"end_seconds,omitempty"`
}

type tracksResponse struct {
	Tracks   []track   `json:"tracks"`
	Chapters []chapter `json:"chapters"`
	// TotalSeconds is the sum of the tracks, NOT editions.runtime_seconds.
	// The files are the truth about how long the book is; the edition's
	// runtime is a claim that may have come from a sidecar that disagreed by
	// a third. A scrubber built on the claim would run past the end of the audio.
	TotalSeconds float64 `json:"total_seconds"`
}

// handleListTracks returns the files that make up a book, in playback order.
func (s *service) handleListTracks(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())

	rows, err := s.q.ListEditionTracks(r.Context(), dbq.ListEditionTracksParams{
		UserID: user.ID, EditionID: id,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list tracks", err)
		return
	}
	if len(rows) == 0 {
		// No row means either no such book or one the caller cannot see, and
		// they are answered identically on purpose — see GetMediaFileForUser.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
		return
	}

	out := tracksResponse{Tracks: make([]track, 0, len(rows)), Chapters: []chapter{}}
	var at float64
	for _, row := range rows {
		d := numeric(row.MediaFile.DurationSeconds)
		out.Tracks = append(out.Tracks, track{
			ID:              db.UUIDString(row.MediaFile.ID),
			Ordinal:         row.Ordinal,
			StreamURL:       "/api/media/" + db.UUIDString(row.MediaFile.ID) + "/stream",
			StartSeconds:    at,
			DurationSeconds: d,
			Codec:           pointer.Val(row.MediaFile.Codec),
			SizeBytes:       row.MediaFile.SizeBytes,
			BitrateKbps:     kbps(row.MediaFile.Bitrate),
			Format:          ebookFormat(row.MediaFile.CurrentPath),
		})
		at += d
	}
	out.TotalSeconds = at

	chapters, err := s.q.ListChapters(r.Context(), id)
	if err != nil {
		// The tracks are the part you cannot play without. A chapter list that
		// failed to load is a navigation menu missing, not a book missing, so
		// this is logged and the book still plays.
		s.logger.Error("api: could not load chapters", "book", db.UUIDString(id), "err", err)
	}
	for _, c := range chapters {
		out.Chapters = append(out.Chapters, chapter{
			Ordinal:      c.Ordinal,
			Title:        c.Title,
			StartSeconds: numeric(c.StartSeconds),
			EndSeconds:   numeric(c.EndSeconds),
		})
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// handleStream serves the file INLINE — audio to the player, an EPUB or a PDF
// to the reader.
//
// http.ServeFile, so RANGE REQUESTS work. That is not an optimisation here: an
// audiobook file is routinely 500 MB and seeking is the whole interaction, so a
// server that only ever answers 200 makes every scrub redownload the book. The
// reader needs the same thing for a different reason — PDF.js fetches by range
// rather than pulling a whole book down to show page one.
func (s *service) handleStream(w http.ResponseWriter, r *http.Request) {
	s.serveMediaFile(w, r, false)
}

// handleDownload serves the file as a SAVE, for the formats nothing can render.
//
// A separate route rather than a flag on the stream, because the two are
// contradictory instructions to the browser and both callers are long-lived:
// the player and the reader need inline forever, and a MOBI needs to land in
// the filesystem forever.
//
// Without it the affordance was accidental. mediaType returns "" for .mobi and
// .azw3 — there is no registered type and nothing to sniff — so the browser got
// application/octet-stream and PROBABLY saved the file. A download that works
// by default rather than by instruction is not something to hand an operator,
// and some files have no other way out of the app.
func (s *service) handleDownload(w http.ResponseWriter, r *http.Request) {
	s.serveMediaFile(w, r, true)
}

// serveMediaFile is both of the above, so that the ACL, the missing-file case
// and the cache policy have exactly one implementation. Two copies of a handler
// that reads the operator's files behind a per-library grant is two places for
// the grant to be forgotten.
func (s *service) serveMediaFile(w http.ResponseWriter, r *http.Request, asAttachment bool) {
	id, ok := pathUUID(w, r, "fileID", "No such file.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())

	file, err := s.q.GetMediaFileForUser(r.Context(), dbq.GetMediaFileForUserParams{
		UserID: user.ID, MediaFileID: id,
	})
	if s.queryFailed(w, r, err, "No such file.", "api: get media file") {
		return
	}
	s.serveFile(w, r, file, mediaType(file.Container, file.CurrentPath), asAttachment)
}

// serveFile sends one file the caller has already been found allowed to read,
// as contentType, by Range, under the ceiling. The player's stream and
// download, and a speaker's link (cast.go), all end here.
func (s *service) serveFile(w http.ResponseWriter, r *http.Request, file dbq.MediaFile, contentType string, asAttachment bool) {
	f, err := os.Open(file.CurrentPath)
	if err != nil {
		// The row says the file is there and the disk disagrees — a vanished
		// file, an unmounted NFS export. 404 to the caller, loud in the log,
		// and never a 500: the catalogue is not broken, the storage is.
		s.logger.Error("api: media file is not on disk",
			"file", db.UUIDString(file.ID), "path", file.CurrentPath, "err", err)
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "That file is missing.")
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: stat media file", err)
		return
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if asAttachment {
		// The FILENAME, quoted, and the basename only — a Content-Disposition
		// carrying a directory would hand the reader a path off the operator's
		// server, and the library's real filenames contain spaces, commas,
		// brackets and apostrophes, all of which end the header value early
		// unquoted.
		//
		// Any quote or backslash inside the name is stripped rather than
		// escaped: `The Return of "Tarzan".epub` is not a filename
		// worth a second parser, and losing two characters from a download's
		// suggested name costs the reader nothing.
		name := strings.NewReplacer(`"`, "", `\`, "").Replace(filepath.Base(file.CurrentPath))
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	}
	// Private, not public: this is one user's licensed audio behind an ACL, and
	// a shared cache holding it would serve it to someone the ACL says no to.
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(s.paced(w, r), r, file.CurrentPath, info.ModTime(), f)
}

// paced is w held to the ceiling in Settings on what the server sends.
// The setting is read on every call, so a change applies from the
// next request; a read that fails keeps whichever ceiling was last set.
func (s *service) paced(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if s.settings != nil {
		mbps, err := s.settings.Float(r.Context(), settings.KeyServeMbps)
		if err != nil {
			s.logger.Warn("api: could not read the bandwidth ceiling; keeping the last one", "err", err)
		} else {
			s.pace.SetMbps(mbps)
		}
	}
	return s.pace.Writer(r.Context(), w)
}

// ---------- position ----------

type position struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	// Seconds is Value parsed, for the common case, so a client does not parse
	// a string it just asked the server to store as one.
	Seconds     float64 `json:"seconds"`
	ProgressPct float64 `json:"progress_pct"`
	UpdatedAt   string  `json:"updated_at"`
}

func (s *service) handleGetPosition(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())

	row, err := s.q.GetReadingPosition(r.Context(), dbq.GetReadingPositionParams{
		UserID: user.ID, EditionID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Never started is not an error, and a 404 would make the player treat
		// a fresh book as a failure. An explicit zero says "start at the
		// beginning".
		httpx.WriteJSON(w, http.StatusOK, position{Kind: "seconds", Value: "0"})
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: get position", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, positionFrom(row))
}

type setPositionRequest struct {
	Seconds     float64 `json:"seconds"`
	ProgressPct float64 `json:"progress_pct"`
	// Kind and Value are a READER'S place: kind "cfi" with an EPUB CFI
	// for a reflowable book, "page" with page-and-fraction ("12.35") for a
	// PDF. Left out, the place is Seconds, as the player has always sent it.
	Kind  string `json:"kind,omitempty"`
	Value string `json:"value,omitempty"`
	// At is when the position was OBSERVED, not when it was received. Optional,
	// defaulting to now.
	//
	// It matters for the case the schema was built for: a phone replaying
	// positions it queued while offline. If the server stamped everything with
	// its own clock, the replay would always look newer than the web session
	// that has since moved on, and last-writer-wins would hand the stale one
	// the win every time.
	At       string `json:"at,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	// Label is where the reader is in words — "Chapter 3", "page 12 of 300" —
	// shown on the Continuing shelf, since no one reads a CFI.
	Label string `json:"label,omitempty"`
	// Stopped says this save ends a stretch of listening or reading — a
	// pause, the end, the book closed — rather than one of the saves made
	// while it plays. The reader's progress goes to their Hardcover at once
	// on a stop, and every few minutes otherwise.
	Stopped bool `json:"stopped,omitempty"`
}

func (s *service) handleSetPosition(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var req setPositionRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Seconds < 0 || req.ProgressPct < 0 || req.ProgressPct > 100 {
		httpx.WriteFieldErrors(w, r, map[string]string{
			"seconds": "A position is between zero and the length of the book.",
		})
		return
	}
	kind, value, problem := positionPlace(req)
	if problem != "" {
		httpx.WriteFieldErrors(w, r, map[string]string{"value": problem})
		return
	}
	observed := time.Now()
	if req.At != "" {
		t, err := time.Parse(time.RFC3339, req.At)
		if err != nil {
			httpx.WriteFieldErrors(w, r, map[string]string{"at": "Not a valid RFC 3339 timestamp."})
			return
		}
		observed = t
	}
	user, _ := auth.UserFrom(r.Context())

	// The caller must be able to SEE the book. Without this a position could be
	// written against any uuid, which is both a way to probe for editions and a
	// way to fill someone else's Continuing shelf.
	if _, ok := s.bookFor(w, r, user.ID, id, "api: check book before position"); !ok {
		return
	}

	s.markPlaceBeforeJump(r.Context(), user.ID, id, kind, req.Seconds, observed)

	row, err := s.q.UpsertReadingPosition(r.Context(), dbq.UpsertReadingPositionParams{
		UserID:            user.ID,
		EditionID:         id,
		PositionKind:      kind,
		PositionValue:     value,
		ProgressPct:       numericFrom(req.ProgressPct),
		UpdatedAt:         pgtype.Timestamptz{Time: observed, Valid: true},
		UpdatedByDeviceID: optional(req.DeviceID),
		PositionLabel:     optional(clip(strings.TrimSpace(req.Label), maxPositionLabel)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// THE SUCCESS PATH FOR A STALE WRITE, documented on the query itself:
		// the DO UPDATE WHERE refused because the stored position is newer.
		// Answer with what is stored, so the caller adopts the winner instead
		// of retrying forever with a position that will never take.
		current, getErr := s.q.GetReadingPosition(r.Context(), dbq.GetReadingPositionParams{
			UserID: user.ID, EditionID: id,
		})
		if getErr != nil {
			httpx.WriteInternal(w, r, s.logger, "api: read back newer position", getErr)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, positionFrom(current))
		return
	}
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: set position", err)
		return
	}
	// Past the very start, the reader has begun this book. The query
	// queues it once, ever, and never over a finish or a did-not-finish.
	if req.Seconds > 0 || req.ProgressPct > 0 {
		s.queueHardcoverStarted(r.Context(), user.ID, id)
		s.markHardcoverProgress(r.Context(), user.ID, id, req.Stopped)
	}
	httpx.WriteJSON(w, http.StatusOK, positionFrom(row))
}

// A save that moves a listener's place further than listening since the last
// save could have is a jump: the place it leaves is kept as a bookmark. Fast
// listening covers jumpSpeed book seconds a second, and jumpSlack is more
// than any skip button goes, so a skip is not a jump and a chapter is.
const (
	jumpSpeed = 4
	jumpSlack = 5 * time.Minute
	// jumpFrom is how far into a book a place must be to be worth keeping.
	jumpFrom = time.Minute
)

// markPlaceBeforeJump keeps where a listener was when a save at seconds,
// observed then, jumps their place, replacing the last place it kept. It
// cannot fail the save: a place not kept is the loss this guards against,
// not a reason to lose the newer one too.
func (s *service) markPlaceBeforeJump(
	ctx context.Context, user, edition pgtype.UUID, kind string, seconds float64, observed time.Time,
) {
	if kind != "seconds" {
		return
	}
	was, err := s.q.GetReadingPosition(ctx, dbq.GetReadingPositionParams{UserID: user, EditionID: edition})
	if err != nil || was.PositionKind != "seconds" || !observed.After(was.UpdatedAt.Time) {
		return
	}
	from, err := strconv.ParseFloat(was.PositionValue, 64)
	if err != nil || from < jumpFrom.Seconds() {
		return
	}
	since := observed.Sub(was.UpdatedAt.Time).Seconds()
	if math.Abs(seconds-from) <= jumpSlack.Seconds()+jumpSpeed*since {
		return
	}
	fraction := min(max(numeric(was.ProgressPct)/100, 0), 1)
	if err := s.q.ForgetPlaceBeforeJump(ctx, dbq.ForgetPlaceBeforeJumpParams{UserID: user, EditionID: edition}); err != nil {
		s.logger.Warn("api: could not replace the place kept before a jump", "err", err)
		return
	}
	if err := s.q.MarkPlaceBeforeJump(ctx, dbq.MarkPlaceBeforeJumpParams{
		UserID: user, EditionID: edition, PositionValue: was.PositionValue,
		Label: "Before the jump to " + clock(seconds), Fraction: &fraction,
	}); err != nil {
		s.logger.Warn("api: could not keep the place before a jump", "err", err)
	}
}

// clock is seconds as a player shows them: 4:31:24, or 12:05 under an hour.
func clock(seconds float64) string {
	t := int(max(seconds, 0))
	h, m, sec := t/3600, t%3600/60, t%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%d:%02d", m, sec)
}

// maxPositionLabel is a chapter's title or a page, not a paragraph.
const maxPositionLabel = 200

// maxCFI bounds a stored place. A real CFI is a few dozen characters; this is
// room for a deep one, not for a payload.
const maxCFI = 2000

// positionPlace is the place a save names, as it is stored, or why it cannot
// be: seconds for the player, a CFI or a page for the reader.
func positionPlace(req setPositionRequest) (kind, value, problem string) {
	switch req.Kind {
	case "", "seconds":
		return "seconds", strconv.FormatFloat(req.Seconds, 'f', 3, 64), ""
	case "cfi":
		if !strings.HasPrefix(req.Value, "epubcfi(") || !strings.HasSuffix(req.Value, ")") || len(req.Value) > maxCFI {
			return "", "", "A reading place is an EPUB CFI, epubcfi(…)."
		}
		return "cfi", req.Value, ""
	case "page":
		page, err := strconv.ParseFloat(req.Value, 64)
		if err != nil || page < 1 || math.IsInf(page, 0) {
			return "", "", "A page place is a page number from 1, with its fraction."
		}
		return "page", strconv.FormatFloat(page, 'f', -1, 64), ""
	}
	return "", "", "A place is seconds, a CFI or a page."
}

func positionFrom(p dbq.ReadingPosition) position {
	secs, _ := strconv.ParseFloat(p.PositionValue, 64)
	return position{
		Kind:        p.PositionKind,
		Value:       p.PositionValue,
		Seconds:     secs,
		ProgressPct: numeric(p.ProgressPct),
		UpdatedAt:   stamp(p.UpdatedAt),
	}
}

// ---------- small conversions ----------
//
// Local to this file rather than shared: `numeric` above already goes
// pgtype.Numeric -> float64, and a package-level pair of functions differing
// only in direction is how someone eventually calls the wrong one.

// optional turns an empty string into nil, so an omitted device id is stored
// as NULL rather than as the empty string — which would otherwise become a
// device that every client without an id appears to share.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func numericFrom(f float64) pgtype.Numeric {
	var n pgtype.Numeric
	if err := n.Scan(strconv.FormatFloat(f, 'f', 2, 64)); err != nil {
		return pgtype.Numeric{}
	}
	return n
}

// mediaType names the audio explicitly rather than letting ServeContent sniff.
//
// mime.TypeByExtension does not know .m4b — it is an audiobook convention, not
// a registered type — and a browser handed an m4b as application/octet-stream
// offers to download the book instead of playing it.
// ebookFormat is the reader's name for an ebook file, by its extension, from
// the one list of what an ebook is (grouping.EbookContainers); "" for audio.
// AZW is MOBI under Amazon's older name, and the reader opens it as one.
func ebookFormat(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if !grouping.EbookContainers[ext] {
		return ""
	}
	if ext == ".azw" {
		return "mobi"
	}
	return ext[1:]
}

func mediaType(container *string, path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".mp3":
		return "audio/mpeg"
	case ".m4b", ".m4a", ".mp4":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".epub":
		return "application/epub+zip"
	case ".pdf":
		return "application/pdf"
	case ".mobi":
		return "application/x-mobipocket-ebook"
	case ".azw3":
		return "application/vnd.amazon.mobi8-ebook"
	case ".azw":
		return "application/vnd.amazon.ebook"
	}
	// The probe's own answer, when there is one and the extension was no help.
	if c := pointer.Val(container); c != "" {
		return "audio/" + c
	}
	return ""
}

// ---------- shelves ----------

// continuingLimit is how many books the "keep going" shelf holds.
//
// A shelf, not a list: it is a row you scan, and a row long enough to need
// scrolling has stopped being an answer to "what was I in the middle of".
const continuingLimit = 12

// displayTitle is the Go form of the COALESCE(editions.title, works.title) that
// every other catalogue query does in SQL.
//
// Written out here because ListContinueListening embeds both rows rather than
// computing the column, and NULL semantics are matched deliberately: an edition
// title that is present but empty wins in SQL, so it wins here too. Two
// different answers to "what is this book called" on two different shelves is
// exactly the kind of drift that made grouping hard.
func displayTitle(e dbq.Edition, w dbq.Work) string {
	if e.Title != nil {
		return *e.Title
	}
	return w.Title
}

// handleContinuing returns the books this user has started and not finished.
//
// Its own endpoint rather than a flag on /api/books, because it is a different
// question with a different shape: ordered by when you last listened, not by
// title, and scoped to one person. ?library_id= narrows it to one library, the
// one on screen, so choosing audiobooks or books on the shelf also chooses what
// Continue offers.
func (s *service) handleContinuing(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFrom(r.Context())
	libID, ok := libraryFilter(w, r)
	if !ok {
		return
	}

	rows, err := s.q.ListContinueListening(r.Context(), dbq.ListContinueListeningParams{
		UserID: user.ID, LibraryID: libID, PageLimit: continuingLimit,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list continuing", err)
		return
	}
	out := make([]book, 0, len(rows))
	for _, row := range rows {
		b := bookFrom(row.Edition, displayTitle(row.Edition, row.Work))
		b.ProgressPct = numeric(row.ReadingPosition.ProgressPct)
		b.ProgressLabel = pointer.Val(row.ReadingPosition.PositionLabel)
		out = append(out, b)
	}
	s.fillCovers(r.Context(), user.ID, out)
	httpx.WritePage(w, out, "")
}

// handleMarkFinished records that the reader has finished this book.
//
// POST and not PUT, and that is a claim about the data: finishing is an EVENT
// appended to a history, not a flag being set to true. A re-read is a second
// row, and the two together are the answer to "when did I last read this".
//
// The ACL is the statement's — MarkFinished writes nothing for an edition the
// caller cannot see — so a refusal and a missing book are one answer here, the
// same way handleGetBook treats them.
func (s *service) handleMarkFinished(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}

	if _, err := s.q.MarkFinished(r.Context(), dbq.MarkFinishedParams{
		UserID: user.ID, EditionID: id,
	}); errors.Is(err, pgx.ErrNoRows) {
		// The ACL refused it. Same answer as a book that does not exist, so an
		// unauthorised caller cannot map the library by writing to ids.
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
		return
	} else if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: mark finished", err)
		return
	}
	// Finishing a book is not giving up on it: a did-not-finish goes.
	if _, err := s.q.UnmarkDNF(r.Context(), dbq.UnmarkDNFParams{UserID: user.ID, EditionID: id}); err != nil {
		s.logger.Warn("api: clear did-not-finish on finishing", "error", err)
	}
	s.queueHardcover(r.Context(), user.ID, id, providers.HardcoverStatusRead)
	s.writeReadingState(w, r, user.ID, id)
}

// handleUnmarkFinished takes back the most recent finishing.
//
// The undo for a button pressed by mistake. It removes ONE record — see
// UnmarkFinished — so a reader who finished a book years ago and mis-clicks
// today does not lose the older reading.
//
// Deliberately NOT reporting whether a row was removed: "you had not marked
// this" is not something a reader pressing undo needs to hear, and the honest
// answer to the request either way is the state it left behind.
func (s *service) handleUnmarkFinished(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}

	if _, err := s.q.UnmarkFinished(r.Context(), dbq.UnmarkFinishedParams{
		UserID: user.ID, EditionID: id,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: unmark finished", err)
		return
	}
	// Still finished from an earlier reading: Hardcover's "read" stands.
	// Otherwise it goes back to where the reader actually is.
	if row, err := s.q.GetEditionForUser(r.Context(), dbq.GetEditionForUserParams{
		UserID: user.ID, EditionID: id,
	}); err == nil && row.TimesFinished == 0 {
		s.queueHardcoverUndone(r.Context(), user.ID, id)
	}
	s.writeReadingState(w, r, user.ID, id)
}

// writeReadingState answers both buttons with the state they left behind.
//
// A read-back rather than a value assembled from what we just wrote, and
// times_finished is why: a book finished twice is STILL FINISHED after one
// undo. A client flipping a boolean it guessed would clear the tick on a book
// the reader has read — so the server does the counting and the page believes
// it. It also means one round trip rather than a write followed by a refetch.
func (s *service) writeReadingState(w http.ResponseWriter, r *http.Request, userID, editionID pgtype.UUID) {
	row, ok := s.bookFor(w, r, userID, editionID, "api: read back reading state")
	if !ok {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"finished":       row.TimesFinished > 0,
		"finished_at":    stamp(row.FinishedAt),
		"times_finished": row.TimesFinished,
	})
}
