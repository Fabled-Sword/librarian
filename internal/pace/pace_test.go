package pace

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"testing"
	"time"
)

// The ceiling on what the server sends: one clock for every response,
// slots in the order they are asked for, and no idle time banked into a burst.

// clock is a Pacer's time, moved only by the sleeps it is asked for.
type clock struct {
	at    time.Time
	slept []time.Duration
}

func (c *clock) pacer(mbps float64) *Pacer {
	p := &Pacer{
		Now: func() time.Time { return c.at },
		Sleep: func(ctx context.Context, d time.Duration) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			c.slept = append(c.slept, d)
			c.at = c.at.Add(d)
			return nil
		},
	}
	p.SetMbps(mbps)
	return p
}

func start() *clock {
	return &clock{at: time.Date(2026, 10, 19, 19, 0, 0, 0, time.UTC)}
}

// slot is how long one chunk holds the line at mbps.
func slot(mbps float64) time.Duration {
	return time.Duration(float64(chunk) / (mbps * 1e6 / 8) * float64(time.Second))
}

func TestASecondOfTheCeilingTakesASecondToSend(t *testing.T) {
	c := start()
	began := c.at
	p := c.pacer(5)
	rec := httptest.NewRecorder()
	body := bytes.Repeat([]byte("a"), 625_000) // 5 Mbit

	n, err := p.Writer(context.Background(), rec).Write(body)
	if err != nil || n != len(body) {
		t.Fatalf("wrote %d of %d: %v", n, len(body), err)
	}
	if !bytes.Equal(rec.Body.Bytes(), body) {
		t.Fatal("the body arrived changed")
	}
	// The last chunk starts when everything before it has had its time; the
	// line is free again a second after the first byte.
	if got := p.free.Sub(began); got < 999*time.Millisecond || got > time.Second+time.Millisecond {
		t.Fatalf("the line is free %v after the first byte, want 1s", got)
	}
}

func TestNoCeilingNeverWaits(t *testing.T) {
	c := start()
	p := c.pacer(0)
	if _, err := p.Writer(context.Background(), httptest.NewRecorder()).Write(make([]byte, 10*chunk)); err != nil {
		t.Fatal(err)
	}
	if len(c.slept) != 0 {
		t.Fatalf("waited %v with no ceiling", c.slept)
	}
}

func TestTwoListenersShareTheCeiling(t *testing.T) {
	c := start()
	p := c.pacer(5)
	// One listener's chunk, then another's: the second waits for the first
	// rather than both going at once.
	if wait := p.take(chunk); wait != 0 {
		t.Fatalf("the first chunk waited %v", wait)
	}
	if wait := p.take(chunk); wait != slot(5) {
		t.Fatalf("the second listener's chunk waited %v, want %v", wait, slot(5))
	}
}

func TestAnIdleLineBanksNoBurst(t *testing.T) {
	c := start()
	p := c.pacer(5)
	p.take(chunk)
	c.at = c.at.Add(time.Minute)
	// A minute of quiet buys the next response its first chunk at once, and
	// nothing more: the second still waits its slot.
	if wait := p.take(chunk); wait != 0 {
		t.Fatalf("the first chunk after a quiet minute waited %v", wait)
	}
	if wait := p.take(chunk); wait != slot(5) {
		t.Fatalf("the second chunk after a quiet minute waited %v, want %v", wait, slot(5))
	}
}

func TestAChangedCeilingAppliesToTheNextChunk(t *testing.T) {
	c := start()
	p := c.pacer(5)
	p.take(chunk)
	p.SetMbps(10)
	free := p.free
	p.take(chunk)
	if got := p.free.Sub(free); got != slot(10) {
		t.Fatalf("a chunk at 10 Mbit/s held the line %v, want %v", got, slot(10))
	}
}

func TestAListenerWhoLeavesStopsWaiting(t *testing.T) {
	c := start()
	p := c.pacer(5)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()

	n, err := p.Writer(ctx, rec).Write(make([]byte, 3*chunk))
	if err == nil {
		t.Fatal("a write for a listener who left went on")
	}
	// The first chunk had the line free and went; the second had to wait.
	if n != chunk || rec.Body.Len() != chunk {
		t.Fatalf("sent %d bytes (%d arrived), want one chunk", n, rec.Body.Len())
	}
}

// io.Copy takes ReaderFrom when the writer has it, and on a real connection
// that is sendfile: the whole file at line rate, past the pacer.
func TestThePacedWriterOffersNoWayAroundIt(t *testing.T) {
	w := (&Pacer{}).Writer(context.Background(), httptest.NewRecorder())
	if _, ok := w.(io.ReaderFrom); ok {
		t.Fatal("the paced writer is an io.ReaderFrom, so io.Copy would skip the pacing")
	}
}
