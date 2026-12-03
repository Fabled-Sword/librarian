package cast

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var secret = []byte("0123456789abcdef0123456789abcdef")

func claim() Claim {
	return Claim{File: "f1", User: "u1", Speed: "1.5", Exp: time.Now().Add(time.Hour).Unix()}
}

func TestALinkGrantsWhatItWasSignedForAndNothingElse(t *testing.T) {
	c := claim()
	token := Sign(secret, c)
	if err := Verify(secret, c, token, time.Now()); err != nil {
		t.Fatalf("its own link: %v", err)
	}
	for name, altered := range map[string]Claim{
		"another file":   {File: "f2", User: c.User, Speed: c.Speed, Exp: c.Exp},
		"another reader": {File: c.File, User: "u2", Speed: c.Speed, Exp: c.Exp},
		"another speed":  {File: c.File, User: c.User, Speed: "2", Exp: c.Exp},
		"a later expiry": {File: c.File, User: c.User, Speed: c.Speed, Exp: c.Exp + 3600},
	} {
		if err := Verify(secret, altered, token, time.Now()); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: %v, want ErrBadToken", name, err)
		}
	}
	if err := Verify([]byte("another server's key, 32 bytes.."), c, token, time.Now()); !errors.Is(err, ErrBadToken) {
		t.Errorf("another key: %v", err)
	}
	if err := Verify(secret, c, "not hex", time.Now()); !errors.Is(err, ErrBadToken) {
		t.Errorf("garbage: %v", err)
	}
}

func TestAnExpiredLinkSaysSoRatherThanReadingAsTampered(t *testing.T) {
	c := claim()
	if err := Verify(secret, c, Sign(secret, c), time.Unix(c.Exp, 0)); !errors.Is(err, ErrExpired) {
		t.Errorf("at expiry: %v, want ErrExpired", err)
	}
}

func TestASpeedHasOneSpelling(t *testing.T) {
	for in, want := range map[float64]string{
		1: "1", 1.5: "1.5", 1.25: "1.25", 1.333333: "1.33", 0: "1", -2: "1", 0.1: "0.5", 9: "4",
	} {
		if got := Speed(in); got != want {
			t.Errorf("Speed(%v) = %q, want %q", in, got, want)
		}
	}
	if got := SpeedValue("nonsense"); got != 1 {
		t.Errorf("SpeedValue(nonsense) = %v", got)
	}
}

func TestALinkOutlivesTheListeningItIsFor(t *testing.T) {
	// A twenty-hour book at 1x: the listening and the slack.
	if got := Lifetime(20*3600, 1); got != 32*time.Hour {
		t.Errorf("20 h at 1x = %v", got)
	}
	// Faster listening needs less.
	if got := Lifetime(20*3600, 2); got != 22*time.Hour {
		t.Errorf("20 h at 2x = %v", got)
	}
	if got := Lifetime(60, 1); got != lifetimeSlack+time.Minute {
		t.Errorf("a minute left = %v, want the minute and the slack", got)
	}
	if got := Lifetime(400*3600, 1); got != maxLifetime {
		t.Errorf("400 h = %v, want the ceiling", got)
	}
}

func TestAFileGoesAsItIsOnlyAt1xToARendererThatTakesItAndNeverAsMP4(t *testing.T) {
	sonos := []string{"audio/mpeg", "audio/mp4", "audio/flac", "audio/x-ms-wma"}
	cases := []struct {
		path     string
		speed    float64
		accepts  []string
		rendered bool
		ext      string
	}{
		{"/b/Part 01.mp3", 1, sonos, false, "mp3"},
		{"/b/The Monster Men.m4b", 1, sonos, true, "wav"},
		{"/b/The Monster Men.M4A", 1, []string{"audio/x-m4a"}, true, "wav"},
		{"/b/The Monster Men.m4b", 1.5, sonos, true, "wav"},
		{"/b/Book.opus", 1, []string{"audio/ogg"}, true, "wav"},
		{"/b/Book.ogg", 1, sonos, true, "wav"},
		{"/b/Book.flac", 1, []string{"audio/mpeg"}, true, "wav"},
		{"/b/Book.mp3", 1, nil, true, "wav"},
		{"/b/Book.wma", 1, sonos, true, "wav"},
	}
	for _, c := range cases {
		got := ShapeFor(c.path, c.speed, c.accepts)
		if got.Rendered != c.rendered || got.Ext != c.ext {
			t.Errorf("%s at %v to %v = %+v, want rendered=%v .%s", c.path, c.speed, c.accepts, got, c.rendered, c.ext)
		}
	}
}

func TestTheHeaderStatesTheLengthTheBodyWillHave(t *testing.T) {
	l := LayoutFor(2)
	data := l.DataBytes(10)
	if data != 10*44100*4 {
		t.Fatalf("10 s of stereo = %d bytes", data)
	}
	h := l.Header(data)
	if len(h) != 44 || string(h[0:4]) != "RIFF" || string(h[8:12]) != "WAVE" || string(h[36:40]) != "data" {
		t.Fatalf("not a WAV header: %q", h)
	}
	if got := binary.LittleEndian.Uint32(h[40:]); int64(got) != data {
		t.Errorf("data chunk says %d, want %d", got, data)
	}
	if got := binary.LittleEndian.Uint32(h[4:]); int64(got) != data+36 {
		t.Errorf("RIFF chunk says %d, want %d", got, data+36)
	}
	if got := binary.LittleEndian.Uint16(h[22:]); got != 2 {
		t.Errorf("channels %d", got)
	}
	if LayoutFor(1).Channels != 1 || LayoutFor(0).Channels != 2 || LayoutFor(6).Channels != 2 {
		t.Error("a mono source renders mono; anything else, or nothing known, stereo")
	}
}

func TestARangeStartsOnAFrameAndAMomentInTheBook(t *testing.T) {
	l := LayoutFor(2)
	data := l.DataBytes(60)
	// Inside the header: the rest of it, then the data from its start.
	s := l.SeekTo(10, data)
	if len(s.Header) != 34 || s.DataFrom != 0 || s.SkipBytes != 0 {
		t.Errorf("from byte 10: %+v", s)
	}
	// One second in, and one byte past a frame boundary.
	s = l.SeekTo(44+l.ByteRate()+1, data)
	if s.Header != nil || s.DataFrom != l.ByteRate() || s.SkipBytes != 1 {
		t.Errorf("a second in: %+v", s)
	}
	if got := l.SecondsAt(s.DataFrom); got != 1 {
		t.Errorf("a second in reads as %v s", got)
	}
}

func TestALongFileIsCutIntoPartsUnderWAVsLimit(t *testing.T) {
	parts := Parts(7.5 * 3600)
	if len(parts) != 3 || parts[2].From != 6*3600 || parts[2].Seconds != 1.5*3600 {
		t.Fatalf("7.5 h = %+v", parts)
	}
	// The slowest speed doubles a part's rendered length; it must still fit.
	if l := LayoutFor(2); l.Size(PartSeconds/MinSpeed) >= 1<<32 {
		t.Errorf("a part at the slowest speed is %d bytes, past WAV's 4 GiB", l.Size(PartSeconds/MinSpeed))
	}
	if got := Parts(0); len(got) != 1 || got[0].Seconds != 0 {
		t.Errorf("no duration = %+v", got)
	}
}

func TestRangeHeaders(t *testing.T) {
	const size = 1000
	cases := map[string]ByteRange{
		"":                {0, 999, false},
		"bytes=0-":        {0, 999, true},
		"bytes=100-199":   {100, 199, true},
		"bytes=900-":      {900, 999, true},
		"bytes=-100":      {900, 999, true},
		"bytes=990-5000":  {990, 999, true},
		"bytes=0-9,20-29": {0, 9, true},
	}
	for header, want := range cases {
		got, ok := ParseRange(header, size)
		if !ok || got != want {
			t.Errorf("%q = %+v %v, want %+v", header, got, ok, want)
		}
	}
	for _, bad := range []string{"bytes=1000-", "bytes=500-100", "bytes=-0", "bytes=x-"} {
		if _, ok := ParseRange(bad, size); ok {
			t.Errorf("%q satisfied", bad)
		}
	}
}

func TestTheBodyIsExactlyTheLengthDeclared(t *testing.T) {
	var out bytes.Buffer
	// A decoder that runs short is padded with silence.
	if err := Exactly(&out, strings.NewReader("abcdef"), 2, 8); err != nil {
		t.Fatal(err)
	}
	if got := out.Bytes(); !bytes.Equal(got, []byte("cdef\x00\x00\x00\x00")) {
		t.Errorf("short = %q", got)
	}
	// One that runs long is cut.
	out.Reset()
	if err := Exactly(&out, strings.NewReader("abcdefghij"), 0, 3); err != nil {
		t.Fatal(err)
	}
	if out.String() != "abc" {
		t.Errorf("long = %q", out.String())
	}
}

func TestTheRenderAsksFFmpegForTheStretchAndTheSpeed(t *testing.T) {
	args := Render{Path: "/b/x.opus", Layout: LayoutFor(1), Speed: 1.5, SourceFrom: 61.25, Seconds: 30}.Args()
	joined := strings.Join(args, " ")
	for _, want := range []string{"-ss 61.250 -i /b/x.opus", "-map 0:a:0", "-t 30.000", "-af atempo=1.5", "-ac 1", "-ar 44100", "-f s16le -"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args %q lack %q", joined, want)
		}
	}
	if slices.Contains(Render{Path: "x", Layout: LayoutFor(2), Speed: 1}.Args(), "-af") {
		t.Error("1x asks for a tempo filter it does not need")
	}
}

// A render that yields no audio is an error before anything is sent, so the
// speaker gets a refusal rather than a WAV header promising audio that never
// comes; one that yields audio starts. The renderer is a stand-in script, so
// this runs where ffmpeg is not installed.
func TestARenderWithNoAudioIsAnErrorBeforeAnythingIsSent(t *testing.T) {
	for _, c := range []struct {
		name, script string
		starts       bool
	}{
		{"nothing", "exit 1", false},
		{"audio", "while :; do printf 'pcm-'; done", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			stand := filepath.Join(t.TempDir(), "ffmpeg")
			if err := os.WriteFile(stand, []byte("#!/bin/sh\n"+c.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			was := FFmpeg
			FFmpeg = stand
			t.Cleanup(func() { FFmpeg = was })
			l := LayoutFor(2)
			run, err := Render{Path: "/books/not-audio.mp3", Layout: l, Speed: 1, Seconds: 1}.Start(context.Background())
			if !c.starts {
				if err == nil {
					t.Fatal("a render that produced nothing started")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := run.Copy(&out, 0, 64); err != nil || out.Len() != 64 {
				t.Errorf("copied %d bytes, %v; want 64", out.Len(), err)
			}
		})
	}
}

func allZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}
