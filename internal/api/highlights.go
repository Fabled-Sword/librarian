package api

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/auth"
	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
	"github.com/Fabled-Sword/librarian/internal/pointer"
)

// HIGHLIGHTS AND NOTES IN THE EBOOK READER, for book-club and study use. A
// highlight is a stretch of a book's text, in
// one of four colours, with the reader's note if they write one. Private by
// default; shared, it shows in the book for every reader who can see it,
// under the sharer's name — and on the book's page, and in its Markdown
// export, for study.
//
// Every statement carries the library ACL itself, as bookmarks do:
// a book the reader cannot see takes no highlight and lists none, shared or
// not. Only a highlight's own reader may change or remove it.

type highlightJSON struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`
	Value    string   `json:"value"`
	Color    string   `json:"color"`
	Shared   bool     `json:"shared"`
	Note     string   `json:"note,omitempty"`
	Excerpt  string   `json:"excerpt,omitempty"`
	Section  string   `json:"section,omitempty"`
	Fraction *float64 `json:"fraction,omitempty"`
	// Mine is whether the reader asking wrote it; By names who did when not.
	Mine      bool   `json:"mine"`
	By        string `json:"by,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func highlightFrom(h dbq.Highlight, mine bool, by string) highlightJSON {
	out := highlightJSON{
		ID:        db.UUIDString(h.ID),
		Kind:      h.Kind,
		Value:     h.Value,
		Color:     h.Color,
		Shared:    h.Shared,
		Note:      pointer.Val(h.Note),
		Excerpt:   pointer.Val(h.Excerpt),
		Section:   pointer.Val(h.Section),
		Fraction:  h.Fraction,
		Mine:      mine,
		CreatedAt: stamp(h.CreatedAt),
		UpdatedAt: stamp(h.UpdatedAt),
	}
	if !mine {
		out.By = by
	}
	return out
}

// highlightColors are the four a reader picks from, named rather than hex so
// the reader's theme decides how each is drawn.
var highlightColors = []string{"yellow", "green", "blue", "pink"}

// Room for a long passage and a page of thought, not for a payload.
const (
	maxHighlightExcerpt = 2000
	maxHighlightNote    = 10000
	maxHighlightSection = 300
)

type highlightRequest struct {
	Kind     string   `json:"kind"`
	Value    string   `json:"value"`
	Color    string   `json:"color"`
	Shared   bool     `json:"shared"`
	Note     string   `json:"note"`
	Excerpt  string   `json:"excerpt"`
	Section  string   `json:"section"`
	Fraction *float64 `json:"fraction"`
}

// highlightProblems are what a note, a colour or a place gets wrong. place is
// false for a change to an existing highlight, which names no place.
func (req *highlightRequest) problems(place bool) map[string]string {
	out := map[string]string{}
	if place {
		switch req.Kind {
		case "cfi":
			if _, _, p := positionPlace(setPositionRequest{Kind: "cfi", Value: req.Value}); p != "" {
				out["value"] = p
			}
		case "page":
			if p := pageAreaProblem(req.Value); p != "" {
				out["value"] = p
			}
		default:
			out["kind"] = "A highlight is a stretch of an EPUB's text (a CFI) or an area of a PDF's page."
		}
		if p := fractionProblem(req.Fraction); p != "" {
			out["fraction"] = p
		}
		req.Excerpt = clipLine(req.Excerpt, maxHighlightExcerpt)
		req.Section = clip(strings.TrimSpace(req.Section), maxHighlightSection)
	}
	if req.Color == "" {
		req.Color = "yellow"
	}
	if !slices.Contains(highlightColors, req.Color) {
		out["color"] = "A highlight is yellow, green, blue or pink."
	}
	req.Note = strings.TrimSpace(req.Note)
	if len([]rune(req.Note)) > maxHighlightNote {
		out["note"] = "A note is at most 10,000 characters."
	}
	return out
}

// A PDF highlight is its page and the areas of it covered, each a fraction
// of the page's width and height so it lands alike at any zoom:
// "12:0.1000,0.2000,0.3000,0.0150;…" (web/src/lib/reader/pdfplace.ts).
const maxHighlightAreas = 60

func pageAreaProblem(value string) string {
	const problem = "A PDF highlight is a page and the areas of it covered."
	page, areas, ok := strings.Cut(value, ":")
	if n, err := strconv.Atoi(page); !ok || err != nil || n < 1 || len(value) > maxCFI {
		return problem
	}
	rects := strings.Split(areas, ";")
	if len(rects) > maxHighlightAreas {
		return problem
	}
	for _, r := range rects {
		nums := strings.Split(r, ",")
		if len(nums) != 4 {
			return problem
		}
		for _, s := range nums {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil || f < 0 || f > 1 || math.IsNaN(f) {
				return problem
			}
		}
	}
	return ""
}

// clip shortens what the reader's page supplied rather than refusing it: the
// words under a highlight are the book's, not a choice they made.
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// clipLine is text as it reads — each run of whitespace one space, as a
// page's words come out of a selection — cut to n characters. What a
// bookmark's and a highlight's excerpt are kept as.
func clipLine(s string, n int) string {
	return clip(strings.Join(strings.Fields(s), " "), n)
}

// fractionProblem is what is wrong with how far through the book a mark
// says it is, or "" — absent is fine. A bookmark's and a highlight's.
func fractionProblem(f *float64) string {
	if f != nil && (*f < 0 || *f > 1 || math.IsNaN(*f)) {
		return "How far through the book is from 0 to 1."
	}
	return ""
}

func (s *service) handleListHighlights(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())
	rows, err := s.q.ListHighlightsInBook(r.Context(), dbq.ListHighlightsInBookParams{UserID: user.ID, EditionID: id})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: list highlights", err)
		return
	}
	out := make([]highlightJSON, 0, len(rows))
	for _, row := range rows {
		out = append(out, highlightFrom(row.Highlight, row.Mine, row.ByName))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"highlights": out})
}

func (s *service) handleAddHighlight(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	var req highlightRequest
	if !decode(w, r, &req) {
		return
	}
	if p := req.problems(true); len(p) > 0 {
		httpx.WriteFieldErrors(w, r, p)
		return
	}
	user, _ := auth.UserFrom(r.Context())
	row, err := s.q.AddMyHighlight(r.Context(), dbq.AddMyHighlightParams{
		UserID:    user.ID,
		EditionID: id,
		Kind:      req.Kind,
		Value:     req.Value,
		Color:     req.Color,
		Shared:    req.Shared,
		Note:      pointer.NonZero(req.Note),
		Excerpt:   pointer.NonZero(req.Excerpt),
		Section:   pointer.NonZero(req.Section),
		Fraction:  req.Fraction,
	})
	if s.queryFailed(w, r, err, "No such book.", "api: add highlight") {
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, highlightFrom(row, true, ""))
}

// handleUpdateHighlight takes the whole of what may change — note, colour,
// shared — as the reader's panel holds all three.
func (s *service) handleUpdateHighlight(w http.ResponseWriter, r *http.Request) {
	id, mark, ok := pathMark(w, r, "highlightID", "No such highlight.")
	if !ok {
		return
	}
	var req highlightRequest
	if !decode(w, r, &req) {
		return
	}
	if p := req.problems(false); len(p) > 0 {
		httpx.WriteFieldErrors(w, r, p)
		return
	}
	user, _ := auth.UserFrom(r.Context())
	row, err := s.q.UpdateMyHighlight(r.Context(), dbq.UpdateMyHighlightParams{
		ID: mark, UserID: user.ID, EditionID: id,
		Note: pointer.NonZero(req.Note), Color: req.Color, Shared: req.Shared,
	})
	if s.queryFailed(w, r, err, "No such highlight.", "api: update highlight") {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, highlightFrom(row, true, ""))
}

func (s *service) handleDeleteHighlight(w http.ResponseWriter, r *http.Request) {
	id, mark, ok := pathMark(w, r, "highlightID", "No such highlight.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())
	n, err := s.q.DeleteMyHighlight(r.Context(), dbq.DeleteMyHighlightParams{ID: mark, UserID: user.ID, EditionID: id})
	if s.changedNothing(w, r, n, err, "No such highlight.", "api: delete highlight") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHighlightsMarkdown is the book's notes as one Markdown file, for
// study: the reader's own highlights and notes and those others shared, in
// book order under their chapters, each shared one under its reader's name.
func (s *service) handleHighlightsMarkdown(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r, "editionID", "No such book.")
	if !ok {
		return
	}
	user, _ := auth.UserFrom(r.Context())
	book, ok := s.bookFor(w, r, user.ID, id, "api: book for notes")
	if !ok {
		return
	}
	rows, err := s.q.ListHighlightsInBook(r.Context(), dbq.ListHighlightsInBookParams{UserID: user.ID, EditionID: id})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: highlights for notes", err)
		return
	}
	list := make([]highlightJSON, 0, len(rows))
	for _, row := range rows {
		list = append(list, highlightFrom(row.Highlight, row.Mine, row.ByName))
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename=%q`, fileSafe(book.DisplayTitle)+" - notes.md"))
	_, _ = w.Write([]byte(notesMarkdown(book.DisplayTitle, list)))
}

// notesMarkdown writes a book's highlights as a study sheet: a heading per
// chapter, each passage quoted, its note beneath, and whose it is when it is
// not the reader's own.
func notesMarkdown(title string, list []highlightJSON) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Notes on %s\n", title)
	if len(list) == 0 {
		b.WriteString("\nNo highlights or notes in this book yet.\n")
		return b.String()
	}
	section := "\x00"
	for _, h := range list {
		if h.Section != section {
			section = h.Section
			if section != "" {
				fmt.Fprintf(&b, "\n## %s\n", section)
			}
		}
		b.WriteString("\n")
		if h.Excerpt != "" {
			b.WriteString("> " + strings.ReplaceAll(h.Excerpt, "\n", "\n> ") + "\n")
		}
		if h.Note != "" {
			if h.Excerpt != "" {
				b.WriteString("\n")
			}
			b.WriteString(h.Note + "\n")
		}
		if !h.Mine {
			fmt.Fprintf(&b, "\n— %s\n", h.By)
		}
	}
	return b.String()
}

// fileSafe is a title as a download's filename: what a file system or a
// header would choke on, gone.
func fileSafe(title string) string {
	out := strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return -1
		}
		return r
	}, title)
	if out = strings.TrimSpace(out); out == "" {
		return "book"
	}
	return out
}
