package grouping

import (
	"html"
	"regexp"
	"strings"
)

// PlainDescription turns a publisher's blurb into plain text in paragraphs.
//
// The need: a large share of descriptions arrive as HTML — Audible's markup, carried through the sidecar verbatim — and the book page
// printed `<p><b>From #1 <i>New York Times</i> bestselling author…` as text.
// Only four tags occur in practice (p, br, b, i) plus a handful of entities
// (&amp;, &#8212;, &#160;, &ldquo;).
//
// Plain text rather than sanitised HTML, deliberately: the emphasis is lost,
// and in exchange nothing from a sidecar or a provider is ever rendered as
// markup in the page. A blurb is not worth an injection surface.
//
// Paragraphs are separated by a blank line, which is what the page already
// splits on; a single <br> is a line break inside one.
func PlainDescription(s string) string {
	if !strings.ContainsAny(s, "<&") {
		return strings.TrimSpace(s)
	}
	s = paragraphTag.ReplaceAllString(s, "\n\n")
	s = breakTag.ReplaceAllString(s, "\n")
	// Only something shaped like a tag — a letter or slash after the '<' — so
	// "a < b" in a blurb survives.
	s = anyTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	// &#160; unescapes to a no-break space, which is still a space to a reader.
	s = strings.ReplaceAll(s, "\u00a0", " ")

	var paras []string
	for _, block := range strings.Split(s, "\n\n") {
		var lines []string
		for _, line := range strings.Split(block, "\n") {
			if line = strings.Join(strings.Fields(line), " "); line != "" {
				lines = append(lines, line)
			}
		}
		// <p></p> and <br /><br /> leave empty blocks; they are spacing, not
		// paragraphs.
		if len(lines) > 0 {
			paras = append(paras, strings.Join(lines, "\n"))
		}
	}
	return strings.Join(paras, "\n\n")
}

var (
	// A block element, or two breaks in a row — Audible writes <br /><br />
	// where it means a new paragraph.
	paragraphTag = regexp.MustCompile(`(?i)<\s*/?\s*(?:p|div|h[1-6]|li|ul|ol|blockquote)\b[^>]*>|(?:<\s*br\s*/?\s*>\s*){2,}`)
	breakTag     = regexp.MustCompile(`(?i)<\s*br\s*/?\s*>`)
	anyTag       = regexp.MustCompile(`<\s*/?\s*[a-zA-Z][^>]*>`)
)
