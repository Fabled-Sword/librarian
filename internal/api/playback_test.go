package api

import "testing"

func TestATracksBitrateIsTheKilobitsAPersonReads(t *testing.T) {
	bps := func(n int32) *int32 { return &n }
	for _, c := range []struct {
		bps  *int32
		want int
	}{
		{bps(64_000), 64},
		{bps(63_999), 64}, // what an encoder's average leaves just under
		{bps(127_400), 127},
		{bps(0), 0},
		{nil, 0}, // a scan that read none says none, not zero kbps
	} {
		if got := kbps(c.bps); got != c.want {
			t.Errorf("kbps(%v) = %d, want %d", c.bps, got, c.want)
		}
	}
}
