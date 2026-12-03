package cast

import (
	"path/filepath"
	"strings"
)

// Shape is how one file goes to a speaker.
type Shape struct {
	// Rendered is a WAV made by ffmpeg; otherwise the file as stored.
	Rendered bool
	// MIME is what the speaker is told it is fetching.
	MIME string
	// Ext ends the link's path. A Sonos reads the extension, and without an
	// audio one reports a duration of 0 and skips the track on the first
	// seek past its start.
	Ext string
}

// directMIME is what a stored file is, by its extension, as a speaker should
// be told; "" for anything a speaker is never sent as it is.
//
// MP4 audio (m4b, m4a) is never sent as it is. Its index can sit at the
// front and run to megabytes for a long book, and a speaker reads all of it
// before it plays a second: through the server's bandwidth ceiling a Sonos
// gives up first. A render has a 44-byte header and plays at once.
var directMIME = map[string]struct{ mime, ext string }{
	".mp3":  {"audio/mpeg", "mp3"},
	".flac": {"audio/flac", "flac"},
	".ogg":  {"audio/ogg", "ogg"},
	".wav":  {"audio/wav", "wav"},
}

// ShapeFor decides how the file at path goes to a renderer that accepts the
// MIME types in accepts, at speed: as it is when it plays at 1× and the
// renderer takes its type, rendered otherwise. Opus is never sent as it is:
// it shares .ogg's MIME type with Vorbis, and a renderer that says it takes
// audio/ogg very often means Vorbis only.
func ShapeFor(path string, speed float64, accepts []string) Shape {
	ext := strings.ToLower(filepath.Ext(path))
	d, known := directMIME[ext]
	if speed == 1 && known && takes(accepts, d.mime) {
		return Shape{MIME: d.mime, Ext: d.ext}
	}
	return Shape{Rendered: true, MIME: "audio/wav", Ext: "wav"}
}

// takes says whether a renderer's list names mime. Renderers spell some types
// more than one way, so the usual aliases count.
func takes(accepts []string, mime string) bool {
	for _, a := range accepts {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == mime || a == "*" || a == "audio/*" {
			return true
		}
		for _, alias := range aliases[mime] {
			if a == alias {
				return true
			}
		}
	}
	return false
}

var aliases = map[string][]string{
	"audio/mpeg": {"audio/mp3", "audio/mpeg3", "audio/x-mpeg"},
	"audio/flac": {"audio/x-flac"},
	"audio/ogg":  {"audio/x-ogg", "application/ogg", "audio/vorbis"},
	"audio/wav":  {"audio/x-wav", "audio/wave", "audio/vnd.wave"},
}
