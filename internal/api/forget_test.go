package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A WHOLE-SHELF PRESS OUTLIVES ITS REQUEST. On the request's context, the
// server's 30-second limit would end it part-way and every book left would be
// counted as not checked. The press's context survives the request's end and
// still carries a deadline of its own.
func TestAPressOutlivesTheRequestThatStartedIt(t *testing.T) {
	reqCtx, end := context.WithTimeout(context.Background(), time.Millisecond)
	defer end()
	r := httptest.NewRequest(http.MethodPost, "/maintenance/forget-gone-books", nil).WithContext(reqCtx)
	<-reqCtx.Done()

	ctx, cancel := pressContext(r)
	defer cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("the press ended with its request: %v", err)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("the press has no deadline of its own")
	}
	if left := time.Until(deadline); left < pressDeadline-time.Minute {
		t.Errorf("the press has %s left, want about %s", left, pressDeadline)
	}
}
