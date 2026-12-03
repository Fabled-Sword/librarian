package httpx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A wrapped error chain is the right thing in a log and the wrong thing in a
// toast. By the time a dial failure has passed through three packages it names
// all three, and the operator needs the first clause.
func TestFirstLineKeepsAWrappedErrorToOneSentence(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"provider unreachable: dial tcp\nsecond line\nthird", "provider unreachable: dial tcp"},
		{"  padded  ", "padded"},
		{"one line only", "one line only"},
		{"", ""},
		// A leading newline must not swallow the whole message into "".
		{"\nthe real message", ""},
	} {
		if got := FirstLine(tc.in); got != tc.want {
			t.Errorf("FirstLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A request whose client hung up is answered 499 and logged at debug, so a log
// read for real server errors shows none for it. A cancel the client did not
// cause, and a deadline the server set, are still the server's failure.
func TestWriteInternalTellsAClientThatLeftFromAServerError(t *testing.T) {
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	late, stop := context.WithTimeout(context.Background(), 0)
	defer stop()
	for _, tc := range []struct {
		name   string
		ctx    context.Context
		err    error
		status int
		level  string
	}{
		{"the client left", gone, fmt.Errorf("shelf search: %w", context.Canceled), StatusClientClosed, "DEBUG"},
		{"a cancel inside the server", context.Background(), context.Canceled, http.StatusInternalServerError, "ERROR"},
		{"the server's own deadline", late, context.DeadlineExceeded, http.StatusInternalServerError, "ERROR"},
		{"a real failure as the client left", gone, errors.New("relation does not exist"), http.StatusInternalServerError, "ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logged bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/search", nil).WithContext(tc.ctx)
			WriteInternal(w, r, logger, "api: shelf search", tc.err)
			if w.Code != tc.status {
				t.Errorf("status %d, want %d", w.Code, tc.status)
			}
			if !strings.Contains(logged.String(), "level="+tc.level) {
				t.Errorf("logged %q, want level %s", logged.String(), tc.level)
			}
		})
	}
}
