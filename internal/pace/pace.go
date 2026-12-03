// Package pace holds every file this server sends to a listener under one
// ceiling.
//
// An audiobook is 500 MB and the player asks for it with an open range, so
// left alone the server answers at whatever the line will carry: 4.27 MB/s
// from one container, enough to fill a home uplink and
// hurt everything else on the network. Listening needs a tiny fraction of
// that — a 128 kbit/s book is 2.5% of 5 Mbit/s — so a ceiling costs a
// listener nothing and costs a whole-book download only time.
//
// ONE clock for the whole server, not one per response. The thing being
// protected is the connection, and two listeners each held to the ceiling
// would still send twice it. Chunks take their slots in the order they ask,
// so concurrent responses share the ceiling rather than one starving the
// rest.
//
// A SPACING, NOT A BURST BUCKET, the choice internal/acquire made for the
// same reason: a bucket that fills while the server is idle spends what it
// saved at line rate, and that burst is the thing this exists to stop.
package pace

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/Fabled-Sword/librarian/internal/sched"
)

// chunk is the most one response sends before taking its turn again. At
// 5 Mbit/s it is about a twentieth of a second of the line.
const chunk = 32 << 10

// stalled is how long one chunk may take to leave once its turn comes. The
// routes this paces have no request deadline — a whole book at the
// ceiling takes minutes — so a listener whose connection stops taking bytes
// would otherwise hold the response open for good.
const stalled = time.Minute

// Pacer is the ceiling. The zero value has none.
type Pacer struct {
	// Now and Sleep are the clock, replaceable in tests.
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error

	mu sync.Mutex
	// perSec is the ceiling in bytes a second; zero is none.
	perSec float64
	// free is when the line is next free: the end of the last slot given out.
	free time.Time
}

// SetMbps sets the ceiling in megabits a second. Zero or less lifts it.
// Called with the setting's value on every response it paces, so a change in
// Settings applies from the next request without a restart.
func (p *Pacer) SetMbps(mbps float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.perSec = max(mbps, 0) * 1e6 / 8
}

func (p *Pacer) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *Pacer) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	return sched.Sleep(ctx, d)
}

// take gives n bytes the next slot on the line and says how long until it
// starts.
func (p *Pacer) take(n int) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.perSec <= 0 {
		return 0
	}
	now := p.now()
	// A line idle since its last slot starts the next one now. It does not
	// bank the idle time: that would be the burst again.
	if p.free.Before(now) {
		p.free = now
	}
	start := p.free
	p.free = start.Add(time.Duration(float64(n) / p.perSec * float64(time.Second)))
	return start.Sub(now)
}

// Writer wraps w so that what is written through it waits its turn under the
// ceiling. ctx ends the wait — the request's own, so a listener who leaves
// stops queueing for bytes nobody will read.
//
// It does not implement io.ReaderFrom on purpose: io.Copy would take that
// path to sendfile and hand the whole file to the kernel unpaced.
func (p *Pacer) Writer(ctx context.Context, w http.ResponseWriter) http.ResponseWriter {
	return &writer{ResponseWriter: w, ctx: ctx, p: p, rc: http.NewResponseController(w)}
}

type writer struct {
	http.ResponseWriter
	ctx context.Context
	p   *Pacer
	rc  *http.ResponseController
}

func (w *writer) Write(b []byte) (int, error) {
	sent := 0
	for len(b) > 0 {
		n := min(len(b), chunk)
		if wait := w.p.take(n); wait > 0 {
			if err := w.p.sleep(w.ctx, wait); err != nil {
				return sent, err
			}
		}
		// Best effort: a writer that cannot take a deadline (a test's
		// recorder, a wrapper with no Unwrap) is written without one. Cleared
		// after each chunk, because the server sets no write deadline of its
		// own between requests: one left behind would end the next answer on
		// this kept-alive connection a minute from now.
		_ = w.rc.SetWriteDeadline(time.Now().Add(stalled))
		m, err := w.ResponseWriter.Write(b[:n])
		_ = w.rc.SetWriteDeadline(time.Time{})
		sent += m
		if err != nil {
			return sent, err
		}
		b = b[n:]
	}
	return sent, nil
}

// Unwrap lets http.ResponseController reach the connection underneath.
func (w *writer) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
