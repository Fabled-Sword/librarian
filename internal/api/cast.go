package api

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Fabled-Sword/librarian/internal/cast"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// A BOOK ON A SPEAKER. The phone asks for links to a book's
// files; the speaker fetches them. See internal/cast for why the link carries
// its own authority and why some files are rendered.

// castKeyName is the signing_keys row speaker links are signed with.
const castKeyName = "cast"

// castRenders is how many renders may run at once. Each is one ffmpeg
// decoding one file in real time or faster; a household has a speaker or
// three, and a fourth asking at once is more likely a renderer retrying in a
// loop than a fourth room.
const castRenders = 4

// castKey is the signing key, read once and kept.
type castKey struct {
	mu     sync.Mutex
	secret []byte
}

func (k *castKey) get(ctx context.Context, q *dbq.Queries) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.secret != nil {
		return k.secret, nil
	}
	candidate := make([]byte, 32)
	if _, err := rand.Read(candidate); err != nil {
		return nil, err
	}
	secret, err := q.SigningKey(ctx, dbq.SigningKeyParams{Name: castKeyName, Candidate: candidate})
	if err != nil {
		return nil, err
	}
	k.secret = secret
	return secret, nil
}

type castLinksRequest struct {
	BookID string `json:"book_id"`
	// FromSeconds is where in the book the speaker starts, which sets how long
	// the links must live.
	FromSeconds float64 `json:"from_seconds"`
	Speed       float64 `json:"speed"`
	// Accepts is the MIME types the renderer says it plays (its
	// ConnectionManager's Sink protocol info). Empty means none are trusted,
	// and every file is rendered.
	Accepts []string `json:"accepts"`
}

// castPart is one link: a stretch of one file, as the speaker will play it.
type castPart struct {
	URL      string `json:"url"`
	MIME     string `json:"mime"`
	Rendered bool   `json:"rendered"`
	// From and Seconds are the stretch of the FILE it covers, in source
	// seconds. RenderedSeconds is how long the speaker will take to play it:
	// Seconds over the speed when rendered, Seconds when sent as it is.
	From            float64 `json:"from"`
	Seconds         float64 `json:"seconds"`
	RenderedSeconds float64 `json:"rendered_seconds"`
}

type castTrack struct {
	FileID       string     `json:"file_id"`
	StartSeconds float64    `json:"start_seconds"`
	Parts        []castPart `json:"parts"`
}

type castLinksResponse struct {
	Speed  string      `json:"speed"`
	Exp    int64       `json:"exp"`
	Tracks []castTrack `json:"tracks"`
}

// handleCastLinks is the links for every file of a book, for one renderer at
// one speed. One call per book rather than one per track: a
// chapter-split rip is hundreds of files, and the speaker is waiting.
func (s *service) handleCastLinks(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	var req castLinksRequest
	if !decode(w, r, &req) {
		return
	}
	bookID, ok := db.ParseUUID(req.BookID)
	if !ok {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
		return
	}
	rows, err := s.q.ListEditionTracks(r.Context(), dbq.ListEditionTracksParams{UserID: user.ID, EditionID: bookID})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list tracks for a speaker", err)
		return
	}
	if len(rows) == 0 {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such book.")
		return
	}
	secret, err := s.castKey.get(r.Context(), s.q)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read the speaker signing key", err)
		return
	}

	speed := cast.Speed(req.Speed)
	speedValue := cast.SpeedValue(speed)
	var total float64
	for _, row := range rows {
		total += db.Float(row.MediaFile.DurationSeconds)
	}
	exp := time.Now().Add(cast.Lifetime(total-req.FromSeconds, speedValue)).Unix()
	origin := s.origin(r)
	userID := db.UUIDString(user.ID)

	out := castLinksResponse{Speed: speed, Exp: exp, Tracks: make([]castTrack, 0, len(rows))}
	var at float64
	for _, row := range rows {
		f := row.MediaFile
		duration := db.Float(f.DurationSeconds)
		shape := cast.ShapeFor(f.CurrentPath, speedValue, req.Accepts)
		if shape.Rendered && duration <= 0 {
			// A render declares its length before it starts, and with no
			// duration there is no length to declare.
			httpx.WriteError(w, r, http.StatusUnprocessableEntity, httpx.CodeValidation,
				"One of this book's files has no known length, so it cannot be sent to a speaker.")
			return
		}
		fileID := db.UUIDString(f.ID)
		claim := cast.Claim{File: fileID, User: userID, Speed: speed, Exp: exp}
		track := castTrack{FileID: fileID, StartSeconds: at}
		if !shape.Rendered {
			track.Parts = []castPart{{
				URL:  castURL(origin, claim, shape.Ext, secret, url.Values{}),
				MIME: shape.MIME, From: 0, Seconds: duration, RenderedSeconds: duration,
			}}
		} else {
			for _, p := range cast.Parts(duration) {
				extra := url.Values{"f": {strconv.FormatFloat(p.From, 'f', 3, 64)}, "l": {strconv.FormatFloat(p.Seconds, 'f', 3, 64)}}
				track.Parts = append(track.Parts, castPart{
					URL:  castURL(origin, claim, shape.Ext, secret, extra),
					MIME: shape.MIME, Rendered: true,
					From: p.From, Seconds: p.Seconds, RenderedSeconds: p.Seconds / speedValue,
				})
			}
		}
		out.Tracks = append(out.Tracks, track)
		at += duration
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// castURL is the link for claim. The stretch of a rendered file (f, l) is
// not signed: it only ever chooses part of a file the claim already grants.
func castURL(origin string, c cast.Claim, ext string, secret []byte, q url.Values) string {
	q.Set("u", c.User)
	q.Set("s", c.Speed)
	q.Set("exp", strconv.FormatInt(c.Exp, 10))
	q.Set("t", cast.Sign(secret, c))
	return origin + "/api/cast/" + c.File + "." + ext + "?" + q.Encode()
}

// handleCastStream is what a speaker fetches. No session: the link's
// signature is checked before anything is looked up, so a guessed or altered
// link learns nothing about which files exist, and the file is then read as
// the reader the link names, through the same ACL query the player's own
// stream uses.
func (s *service) handleCastStream(w http.ResponseWriter, r *http.Request) {
	fileID, ext, _ := strings.Cut(chi.URLParam(r, "name"), ".")
	q := r.URL.Query()
	exp, _ := strconv.ParseInt(q.Get("exp"), 10, 64)
	claim := cast.Claim{File: fileID, User: q.Get("u"), Speed: q.Get("s"), Exp: exp}
	if q.Get("t") == "" || claim.User == "" || exp == 0 {
		httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden, "That link is not valid.")
		return
	}
	secret, err := s.castKey.get(r.Context(), s.q)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read the speaker signing key", err)
		return
	}
	if err := cast.Verify(secret, claim, q.Get("t"), time.Now()); err != nil {
		msg := "That link is not valid."
		if errors.Is(err, cast.ErrExpired) {
			msg = "That link has expired; play the book on the speaker again."
		}
		httpx.WriteError(w, r, http.StatusForbidden, httpx.CodeForbidden, msg)
		return
	}
	userID, ok1 := db.ParseUUID(claim.User)
	mediaID, ok2 := db.ParseUUID(claim.File)
	if !ok1 || !ok2 {
		httpx.WriteError(w, r, http.StatusNotFound, httpx.CodeNotFound, "No such file.")
		return
	}
	file, err := s.q.GetMediaFileForUser(r.Context(), dbq.GetMediaFileForUserParams{UserID: userID, MediaFileID: mediaID})
	if s.queryFailed(w, r, err, "No such file.", "api: get media file for a speaker") {
		return
	}
	dlna(w, r)
	if ext != "wav" {
		mime := cast.ShapeFor(file.CurrentPath, 1, []string{"*"}).MIME
		if mime == "audio/wav" {
			// A file no longer sent as it is, on a link made before that:
			// it is still the stored file, and says what it is.
			mime = mediaType(file.Container, file.CurrentPath)
		}
		s.serveFile(w, r, file, mime, false)
		return
	}
	s.serveRender(w, r, file, cast.SpeedValue(claim.Speed))
}

// dlna answers the header a DLNA renderer sends to ask what it is fetching:
// a stream it may seek by byte. Some will not play a link that does not say.
func dlna(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("getcontentFeatures.dlna.org") == "1" {
		w.Header().Set("contentFeatures.dlna.org", "DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=01700000000000000000000000000000")
	}
	w.Header().Set("transferMode.dlna.org", "Streaming")
}

// serveRender answers a fetch of a rendered part: a WAV whose length is known
// before it is made, rendered from the byte the speaker asked for.
func (s *service) serveRender(w http.ResponseWriter, r *http.Request, file dbq.MediaFile, speed float64) {
	q := r.URL.Query()
	from, err1 := strconv.ParseFloat(q.Get("f"), 64)
	length, err2 := strconv.ParseFloat(q.Get("l"), 64)
	if err1 != nil || err2 != nil || from < 0 || length <= 0 || length > cast.PartSeconds+1 {
		httpx.WriteError(w, r, http.StatusBadRequest, httpx.CodeBadRequest, "That link names no stretch of the file.")
		return
	}
	layout := cast.LayoutFor(int(pointer.Val(file.Channels)))
	rendered := length / speed
	dataBytes := layout.DataBytes(rendered)
	size := 44 + dataBytes

	h := w.Header()
	h.Set("Content-Type", "audio/wav")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Cache-Control", "private, no-store")
	want, ok := cast.ParseRange(r.Header.Get("Range"), size)
	if !ok {
		h.Set("Content-Range", "bytes */"+strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	n := want.End - want.Start + 1
	h.Set("Content-Length", strconv.FormatInt(n, 10))
	status := http.StatusOK
	if want.Partial {
		status = http.StatusPartialContent
		h.Set("Content-Range", "bytes "+strconv.FormatInt(want.Start, 10)+"-"+
			strconv.FormatInt(want.End, 10)+"/"+strconv.FormatInt(size, 10))
	}
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}

	seek := layout.SeekTo(want.Start, dataBytes)
	header := seek.Header[:min(int64(len(seek.Header)), n)]
	pcm := n - int64(len(header))
	var running *cast.Running
	if pcm > 0 {
		select {
		case s.renders <- struct{}{}:
			defer func() { <-s.renders }()
		default:
			httpx.WriteError(w, r, http.StatusServiceUnavailable, httpx.CodeRateLimited,
				"Too many speakers are being sent books at once.")
			return
		}
		at := layout.SecondsAt(seek.DataFrom)
		job := cast.Render{
			Path: file.CurrentPath, Layout: layout, Speed: speed,
			SourceFrom: from + at*speed, Seconds: rendered - at,
		}
		// Started before the status is written, so a file ffmpeg cannot read
		// is a 500 the speaker can report rather than hours of silence.
		var err error
		running, err = job.Start(r.Context())
		if err != nil {
			s.logger.Error("api: render for a speaker", "file", db.UUIDString(file.ID), "err", err)
			httpx.WriteError(w, r, http.StatusInternalServerError, httpx.CodeInternal, "That file could not be prepared for the speaker.")
			return
		}
	}
	out := s.paced(w, r)
	w.WriteHeader(status)
	if _, err := out.Write(header); err != nil {
		if running != nil {
			running.Close()
		}
		return
	}
	if running == nil {
		return
	}
	if err := running.Copy(out, seek.SkipBytes, pcm); err != nil && r.Context().Err() == nil {
		s.logger.Warn("api: a speaker's render ended early", "file", db.UUIDString(file.ID), "err", err)
	}
}
