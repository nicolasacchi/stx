package client

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func newStatusServer(t *testing.T, statuses ...int) (*Client, *int32) {
	t.Helper()
	var n int32
	rs := newRecordingServer(t, 200, "{}")
	t.Cleanup(rs.close)
	for _, s := range statuses {
		rs.respQueue = append(rs.respQueue, responseSpec{status: s, body: "{}", header: http.Header{"Retry-After": {"0"}}})
	}
	c := rs.client("k", "")
	c.http.Transport = countingTransport{n: &n, next: http.DefaultTransport}
	return c, &n
}

type countingTransport struct {
	n    *int32
	next http.RoundTripper
}

func (ct countingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	atomic.AddInt32(ct.n, 1)
	return ct.next.RoundTrip(r)
}

func TestRetryRule_5xx(t *testing.T) {
	ctx := context.Background()
	// Non-idempotent writes must not be retried on 5xx (gateway may follow a commit).
	for _, m := range []string{http.MethodPost, http.MethodPatch} {
		c, n := newStatusServer(t, 502, 200)
		if _, err := c.Do(ctx, m, "/x", nil, nil); err == nil {
			t.Fatalf("%s: want error on 502", m)
		}
		if got := atomic.LoadInt32(n); got != 1 {
			t.Fatalf("%s retried on 5xx: %d attempts", m, got)
		}
	}
	// Idempotent methods and read-only POSTs are retried.
	c, n := newStatusServer(t, 503, 200)
	if _, err := c.Do(ctx, http.MethodPut, "/x", nil, nil); err != nil {
		t.Fatalf("PUT should recover: %v", err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("PUT attempts = %d, want 2", got)
	}
	c, n = newStatusServer(t, 503, 200)
	if _, err := c.PostRead(ctx, "/x", nil); err != nil {
		t.Fatalf("read POST should recover: %v", err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("read POST attempts = %d, want 2", got)
	}
}

func TestRetryRule_429RetriedForAnyMethod(t *testing.T) {
	c, n := newStatusServer(t, 429, 200)
	if _, err := c.Do(context.Background(), http.MethodPost, "/x", nil, nil); err != nil {
		t.Fatalf("POST should recover from 429: %v", err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("POST attempts = %d, want 2", got)
	}
}

func TestParseRetryAfter_Capped(t *testing.T) {
	if got := parseRetryAfter("3600"); got != MaxRetryAfter {
		t.Fatalf("Retry-After not capped: %s", got)
	}
	if got := parseRetryAfter("5"); got != 5*time.Second {
		t.Fatalf("got %s", got)
	}
}

func TestDryRun_BlocksWritesNotReads(t *testing.T) {
	ctx := context.Background()
	c, n := newStatusServer(t)
	c.SetDryRun(true)
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		_, err := c.Do(ctx, m, "/x", nil, map[string]int{"a": 1})
		var dry *DryRunError
		if !errors.As(err, &dry) || dry.Method != m || dry.Path != "/x" || string(dry.Body) != `{"a":1}` {
			t.Fatalf("%s: want DryRunError, got %v", m, err)
		}
	}
	if got := atomic.LoadInt32(n); got != 0 {
		t.Fatalf("dry-run sent %d requests", got)
	}
	if _, err := c.Get(ctx, "/x", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PostRead(ctx, "/x", nil); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(n); got != 2 {
		t.Fatalf("reads under dry-run: %d requests, want 2", got)
	}
}
