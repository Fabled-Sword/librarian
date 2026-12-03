package grouping

import "testing"

// Audible's HTML blurbs read as plain text.
func TestPlainDescription(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain text is left alone", "The house stood empty for many years.", "The house stood empty for many years."},
		{"paragraphs and emphasis",
			"<p><b>From #1 <i>New York Times</i> bestselling author Edgar Rice Burroughs.</b><br /><br />The house stood empty for many years.</p>",
			"From #1 New York Times bestselling author Edgar Rice Burroughs.\n\nThe house stood empty for many years."},
		{"empty paragraphs are spacing, not paragraphs",
			"<p><b>Audie Award Nominee, 2013</b></p> <p></p> <p>A locked door. A light left burning. </p>",
			"Audie Award Nominee, 2013\n\nA locked door. A light left burning."},
		{"a single break stays inside its paragraph", "<p>Line one<br>Line two</p>", "Line one\nLine two"},
		{"entities", "Tor &amp; Forge &#8212; &ldquo;quoted&rdquo;&#160;here", "Tor & Forge — “quoted” here"},
		{"a less-than that is not a tag survives", "<p>If a < b then</p>", "If a < b then"},
		{"blank-line paragraphs from a plain sidecar keep their breaks", "One.\n\nTwo.", "One.\n\nTwo."},
	}
	for _, c := range cases {
		if got := PlainDescription(c.in); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}
