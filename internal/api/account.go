package api

import (
	"net/http"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/httpx"
)

// defaultLanguage is what a person reads when nothing says otherwise. It
// matches the column default, so the API and the schema cannot disagree.
//
// English, and that is a DEFAULT rather than an assumption: every
// language-aware part of the system takes another.
const defaultLanguage = "en"

// validLanguage mirrors the column's CHECK, so a bad value is a field error the
// person can fix rather than a 500 from a constraint they cannot see.
func validLanguage(s string) bool {
	if len(s) != 2 {
		return false
	}
	return s[0] >= 'a' && s[0] <= 'z' && s[1] >= 'a' && s[1] <= 'z'
}

// cleanLanguages folds a requested set into what users.languages accepts.
//
// Folded rather than taken literally, so "English", "eng" and "en-US" all
// arrive as "en". Duplicates go, because {en, en-US} is one language written
// twice. ORDER SURVIVES: the first entry is the primary, the one a provider
// lookup asks for.
//
// An empty request means the default rather than an error: a person who reads
// no language would see no book at all.
func cleanLanguages(requested []string) ([]string, string) {
	seen := map[string]bool{}
	out := make([]string, 0, len(requested))
	for _, raw := range requested {
		code := grouping.NormalizeLanguage(raw)
		if code == "" {
			// Unreadable or "und". Dropped rather than refused: a client
			// sending one bad entry beside three good ones meant the three.
			continue
		}
		if !validLanguage(code) {
			return nil, "Language codes are two letters, like en or es."
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	if len(out) == 0 {
		return []string{defaultLanguage}, ""
	}
	return out, ""
}

type languagesRequest struct {
	Languages []string `json:"languages"`
}

type languagesResponse struct {
	Languages []string `json:"languages"`
}

// handleSetMyLanguages sets the languages the signed-in person reads. Their own
// and nobody else's: the account comes from the credential, never the body, so
// there is no id here for a caller to change.
//
// What this changes is what their shelves, search and series lists show.
func (s *service) handleSetMyLanguages(w http.ResponseWriter, r *http.Request) {
	user, ok := signedIn(w, r)
	if !ok {
		return
	}
	var req languagesRequest
	if !decode(w, r, &req) {
		return
	}
	languages, problem := cleanLanguages(req.Languages)
	if problem != "" {
		httpx.WriteFieldErrors(w, r, map[string]string{"languages": problem})
		return
	}
	updated, err := s.q.SetUserLanguages(r.Context(), dbq.SetUserLanguagesParams{
		Languages: languages, UserID: user.ID,
	})
	if err != nil {
		httpx.WriteInternal(w, r, s.logger, "api: set languages", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, languagesResponse{Languages: updated.Languages})
}
