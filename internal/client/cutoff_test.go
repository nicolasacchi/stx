package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// cutServer promises 100 bytes and closes the connection after a few, for the
// first cuts requests; then it answers in full.
func cutServer(t *testing.T, status int, cuts int32) (*Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) > cuts {
			_, _ = io.WriteString(w, `{"body":{"items":[1,2,3]}}`)
			return
		}
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"body":{"items":[1,2`)
	}))
	t.Cleanup(srv.Close)
	c := New("k", "eu", "", false, 0)
	c.baseURL = srv.URL
	return c, &n
}

func TestCutOffResponse(t *testing.T) {
	ctx := context.Background()

	// A write that was answered is never sent again.
	for _, m := range []string{http.MethodPost, http.MethodPatch} {
		c, n := cutServer(t, 200, 99)
		data, err := c.Do(ctx, m, "/x", nil, nil)
		if !errors.Is(err, io.ErrUnexpectedEOF) || data != nil || n.Load() != 1 {
			t.Errorf("%s: data=%q err=%v attempts=%d", m, data, err, n.Load())
		}
	}
	// A read is retried, a read-only POST like a GET.
	reads := map[string]func(*Client) ([]byte, error){
		"GET":            func(c *Client) ([]byte, error) { return c.Get(ctx, "/x", nil) },
		"read-only POST": func(c *Client) ([]byte, error) { return c.PostRead(ctx, "/x", nil) },
	}
	for name, read := range reads {
		c, n := cutServer(t, 200, 1)
		data, err := read(c)
		if err != nil || string(data) != `{"body":{"items":[1,2,3]}}` || n.Load() != 2 {
			t.Errorf("%s: data=%q err=%v attempts=%d", name, data, err, n.Load())
		}
	}
	// An error status is reported as such, even with its text cut.
	c, _ := cutServer(t, 404, 99)
	var apiErr *APIError
	if _, err := c.Get(ctx, "/x", nil); !errors.As(err, &apiErr) || apiErr.StatusCode != 404 {
		t.Errorf("want the 404, got %v", err)
	}
}

func TestCutOffResponse_EveryAttempt(t *testing.T) {
	c, n := cutServer(t, 200, 99)
	data, err := c.Get(context.Background(), "/x", nil)
	if data != nil || !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), "cut off") || n.Load() != MaxRetries+1 {
		t.Errorf("data=%q err=%v attempts=%d", data, err, n.Load())
	}
}
