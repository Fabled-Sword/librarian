package cast

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
)

// Render is one stretch of a source file rendered for a speaker.
type Render struct {
	Path   string
	Layout Layout
	Speed  float64
	// SourceFrom is where in the source file the render starts, in source
	// seconds: the part's start plus how far into it a Range asked to begin.
	SourceFrom float64
	// Seconds is how much it renders, in RENDERED seconds; the output is cut
	// there whatever ffmpeg would have gone on to produce.
	Seconds float64
}

// Args is the ffmpeg command line for r. -ss before -i seeks the input, which
// ffmpeg does accurately by decoding from the keyframe before; -t after it
// bounds the output. The first audio stream only: an m4b's cover art is a
// video stream, and -vn says so twice.
func (r Render) Args() []string {
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-ss", seconds(r.SourceFrom),
		"-i", r.Path,
		"-map", "0:a:0", "-vn", "-sn",
		"-t", seconds(r.Seconds),
	}
	if r.Speed != 1 {
		args = append(args, "-af", "atempo="+strconv.FormatFloat(r.Speed, 'f', -1, 64))
	}
	return append(args,
		"-ac", strconv.Itoa(r.Layout.Channels),
		"-ar", strconv.Itoa(SampleRate),
		"-f", "s16le", "-")
}

func seconds(v float64) string { return strconv.FormatFloat(max(v, 0), 'f', 3, 64) }

// FFmpeg is the binary renders run. A variable so a test can point it at one
// that is not on PATH.
var FFmpeg = "ffmpeg"

// Available says whether renders can run on this host.
func Available() bool {
	_, err := exec.LookPath(FFmpeg)
	return err == nil
}

// Running is a render that has started and produced its first byte.
type Running struct {
	cmd *exec.Cmd
	out *bufio.Reader
}

// Start runs ffmpeg for r and waits for its first byte, so a file it cannot
// decode is an error the handler can still answer with a status, rather than
// hours of padded silence behind a 200 already sent. The context ends the
// render, which is how a speaker that hangs up stops ffmpeg.
func (r Render) Start(ctx context.Context) (*Running, error) {
	cmd := exec.CommandContext(ctx, FFmpeg, r.Args()...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr limited
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cast: start ffmpeg: %w", err)
	}
	out := bufio.NewReaderSize(pipe, 64<<10)
	if _, err := out.Peek(1); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("cast: ffmpeg produced no audio from %s: %s", r.Path, bytes.TrimSpace(stderr.b))
	}
	return &Running{cmd: cmd, out: out}, nil
}

// Copy writes exactly n bytes of the render to w after skipping the first
// skip, then stops ffmpeg. Exactly n because the length was declared before
// the render began: see Exactly.
func (r *Running) Copy(w io.Writer, skip, n int64) error {
	err := Exactly(w, r.out, skip, n)
	// Whatever is left unread is not wanted; stop ffmpeg rather than drain it.
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
	return err
}

// Close stops a render that will not be copied.
func (r *Running) Close() {
	_ = r.cmd.Process.Kill()
	_ = r.cmd.Wait()
}

// Exactly copies n bytes from src to w after discarding skip, padding with
// zeroes — silence, in PCM — when src ends first.
func Exactly(w io.Writer, src io.Reader, skip, n int64) error {
	if skip > 0 {
		if _, err := io.CopyN(io.Discard, src, skip); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
	copied, err := io.CopyN(w, src, n)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if left := n - copied; left > 0 {
		if _, err := io.CopyN(w, zeroes{}, left); err != nil {
			return err
		}
	}
	return nil
}

type zeroes struct{}

func (zeroes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// limited keeps the start of what ffmpeg says on stderr, for a log line,
// without letting a chatty decoder grow it without end.
type limited struct{ b []byte }

func (l *limited) Write(p []byte) (int, error) {
	if room := 4096 - len(l.b); room > 0 {
		l.b = append(l.b, p[:min(len(p), room)]...)
	}
	return len(p), nil
}
