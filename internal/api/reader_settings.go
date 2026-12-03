package api

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// HOW A READER LIKES A BOOK DRAWN: kept on the server so every
// device opens a book the same way. Stored as one jsonb on the
// user; every field is checked here, and a missing one is its default, so a
// setting added later needs no migration and an old row reads complete.
//
// The defaults are chosen for reading without strain:
// Atkinson Hyperlegible, a little letter spacing, left-aligned lines, and a
// dark ground drawn in the softer text colour.
type readerSettings struct {
	// Theme: auto follows the device; light is the parchment ground; dark
	// draws in the softer text colour, and contrast in the brightest.
	Theme string `json:"theme"`
	// Font: book keeps the publisher's type; the rest are faces the app
	// carries.
	Font string `json:"font"`
	// Size is a percentage of the book's own size.
	Size int `json:"size"`
	// LineHeight is the space between lines, as a multiple of the size.
	LineHeight float64 `json:"line_height"`
	// LetterSpacing and WordSpacing: book keeps the publisher's.
	LetterSpacing string `json:"letter_spacing"`
	WordSpacing   string `json:"word_spacing"`
	// Align: left runs every line from the same edge; justify fills the line.
	Align string `json:"align"`
	// Margins: how wide a line may run.
	Margins string `json:"margins"`
	// Flow: paginated turns pages; scrolled runs a section top to bottom.
	Flow string `json:"flow"`
}

var defaultReaderSettings = readerSettings{
	Theme: "auto", Font: "atkinson", Size: 100, LineHeight: 1.5,
	LetterSpacing: "little", WordSpacing: "book", Align: "left",
	Margins: "normal", Flow: "paginated",
}

// readerChoice is one setting that is picked from a list: what it may be, and
// what a save is told when it is none of them.
type readerChoice struct {
	field   string
	value   func(*readerSettings) *string
	allowed []string
	problem string
}

var readerChoices = []readerChoice{
	{"theme", func(s *readerSettings) *string { return &s.Theme },
		[]string{"auto", "light", "dark", "contrast"}, "A theme is auto, light, dark or contrast."},
	{"font", func(s *readerSettings) *string { return &s.Font },
		[]string{"book", "atkinson", "inter", "lexend", "literata"}, "A typeface is the book's, atkinson, inter, lexend or literata."},
	{"letter_spacing", func(s *readerSettings) *string { return &s.LetterSpacing },
		[]string{"book", "little", "more"}, "Letter spacing is the book's, little or more."},
	{"word_spacing", func(s *readerSettings) *string { return &s.WordSpacing },
		[]string{"book", "wider"}, "Word spacing is the book's or wider."},
	{"align", func(s *readerSettings) *string { return &s.Align },
		[]string{"left", "justify"}, "Lines are aligned left or justified."},
	{"margins", func(s *readerSettings) *string { return &s.Margins },
		[]string{"narrow", "normal", "wide"}, "Margins are narrow, normal or wide."},
	{"flow", func(s *readerSettings) *string { return &s.Flow },
		[]string{"paginated", "scrolled"}, "A book is paged or scrolled."},
}

// withDefaults fills what a stored row leaves out, and replaces what it holds
// that is no longer allowed — a setting is a preference, so a stale one (the
// serif and sans of before the faces were named) is read as the default
// rather than refused.
func (s readerSettings) withDefaults() readerSettings {
	d := defaultReaderSettings
	for _, c := range readerChoices {
		if v := c.value(&s); !slices.Contains(c.allowed, *v) {
			*v = *c.value(&d)
		}
	}
	if s.Size < 50 || s.Size > 250 {
		s.Size = d.Size
	}
	if s.LineHeight < 1 || s.LineHeight > 2.5 {
		s.LineHeight = d.LineHeight
	}
	return s
}

// problems are what a save gets wrong, field by field. Unlike a stored row,
// a save is refused rather than quietly mended: the reader just chose it.
func (s readerSettings) problems() map[string]string {
	out := map[string]string{}
	for _, c := range readerChoices {
		if !slices.Contains(c.allowed, *c.value(&s)) {
			out[c.field] = c.problem
		}
	}
	if s.Size < 50 || s.Size > 250 {
		out["size"] = "Text size is from 50% to 250%."
	}
	if s.LineHeight < 1 || s.LineHeight > 2.5 {
		out["line_height"] = "Line spacing is from 1 to 2.5."
	}
	return out
}

func (s *service) handleGetMyReaderSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	raw, err := s.q.GetMyReaderSettings(r.Context(), user.ID)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: read reader settings", err)
		return
	}
	var stored readerSettings
	if err := json.Unmarshal(raw, &stored); err != nil {
		// A row that does not parse is the defaults, not a broken reader.
		s.logger.Warn("api: reader settings do not parse", "error", err)
	}
	httpx.WriteJSON(w, http.StatusOK, stored.withDefaults())
}

// handleSetMyReaderSettings takes the whole set: the reader's panel always
// holds all of it, so a partial save has no caller.
func (s *service) handleSetMyReaderSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	var req readerSettings
	if !decode(w, r, &req) {
		return
	}
	if p := req.problems(); len(p) > 0 {
		httpx.WriteFieldErrors(w, r, p)
		return
	}
	raw, err := json.Marshal(req)
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: encode reader settings", err)
		return
	}
	if err := s.q.SetMyReaderSettings(r.Context(), dbq.SetMyReaderSettingsParams{
		UserID: user.ID, Settings: raw,
	}); err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: save reader settings", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, req)
}
