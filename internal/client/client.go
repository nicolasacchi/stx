// Package client wraps the Stape API.
//
// Auth: X-AUTH-TOKEN header (Stape's only securityScheme).
// Optional X-WORKSPACE header for multi-workspace accounts (56/83 endpoints reference it).
// Region routing: eu -> https://api.app.eu.stape.io, global -> https://api.app.stape.io.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/nicolasacchi/clicore/httpclient"
)

const (
	DefaultTimeout = 30 * time.Second
	MaxRetries     = 3
	// MaxRetryAfter caps how long a server-supplied Retry-After may stall us.
	MaxRetryAfter = 60 * time.Second
)

type Client struct {
	http      *http.Client
	apiKey    string
	workspace string
	baseURL   string
	verbose   bool
	dryRun    bool
}

// SetDryRun makes every state-changing request fail with *DryRunError instead
// of being sent. Reads (GET and read-only POSTs) are unaffected.
func (c *Client) SetDryRun(v bool) { c.dryRun = v }

// DryRunError is returned instead of sending a write when dry-run is on.
// The command layer reports it as the intended mutation and exits 0.
type DryRunError struct {
	Method string
	Path   string
	Body   json.RawMessage
}

func (e *DryRunError) Error() string {
	return fmt.Sprintf("--dry-run: would %s %s, no changes made", e.Method, e.Path)
}

// New constructs a Client for the given region.
// region must be "eu" (default) or "global". workspace may be empty.
// timeout=0 falls back to DefaultTimeout.
func New(apiKey, region, workspace string, verbose bool, timeout time.Duration) *Client {
	base := "https://api.app.eu.stape.io"
	if region == "global" {
		base = "https://api.app.stape.io"
	}
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		http:      &http.Client{Timeout: timeout, Transport: Transport},
		apiKey:    apiKey,
		workspace: workspace,
		baseURL:   base,
		verbose:   verbose,
	}
}

// Transport, when non-nil, replaces the default HTTP transport of every new
// Client. It exists so tests can run whole commands against a fake transport.
var Transport http.RoundTripper

func (c *Client) BaseURL() string { return c.baseURL }

// Get performs a GET request. params may be nil.
func (c *Client) Get(ctx context.Context, path string, params url.Values) ([]byte, error) {
	return c.Do(ctx, http.MethodGet, path, params, nil)
}

// Post performs a POST with a JSON body (body=nil sends empty body).
func (c *Client) Post(ctx context.Context, path string, body any) ([]byte, error) {
	return c.Do(ctx, http.MethodPost, path, nil, body)
}

func (c *Client) Put(ctx context.Context, path string, body any) ([]byte, error) {
	return c.Do(ctx, http.MethodPut, path, nil, body)
}

func (c *Client) Patch(ctx context.Context, path string, body any) ([]byte, error) {
	return c.Do(ctx, http.MethodPatch, path, nil, body)
}

func (c *Client) Delete(ctx context.Context, path string, body any) ([]byte, error) {
	return c.Do(ctx, http.MethodDelete, path, nil, body)
}

// Do is the workhorse. method/path required, query and body optional.
// Honors Retry-After on 429; otherwise exponential backoff 1s/2s/4s + jitter on 5xx/429.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	return c.do(ctx, method, path, query, body, false)
}

// PostRead performs a POST that does not change state (validate / generate
// endpoints). It is treated as a read: it runs under --dry-run and may be
// retried like a GET.
func (c *Client) PostRead(ctx context.Context, path string, body any) ([]byte, error) {
	return c.do(ctx, http.MethodPost, path, nil, body, true)
}

// isWrite reports whether the request changes state. Explicit, never a blanket
// "non-GET" rule: read-only POSTs are flagged by the caller.
func isWrite(method string, readOnly bool) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return !readOnly
}

// canRetry applies the fleet retry rule for 5xx and network failures:
// idempotent methods and read-only POSTs only.
func canRetry(method string, readOnly bool) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete, http.MethodOptions:
		return true
	}
	return readOnly
}

// canRetryNetwork applies clicore's canonical policy: never retry a permanent
// error or a non-idempotent verb (POST/PATCH) on a network failure, since the
// write may already have committed. A read-only POST is retried as a GET.
func canRetryNetwork(method string, readOnly bool, err error) bool {
	if readOnly {
		method = http.MethodGet
	}
	return httpclient.ShouldRetryNetwork(method, err)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, readOnly bool) ([]byte, error) {
	full := c.baseURL + path
	if len(query) > 0 {
		full += "?" + query.Encode()
	}

	var bodyBytes []byte
	if body != nil {
		var err error
		bodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal body: %w", err)
		}
	}

	if c.dryRun && isWrite(method, readOnly) {
		return nil, &DryRunError{Method: method, Path: path, Body: bodyBytes}
	}

	var lastErr error
	for attempt := 0; attempt <= MaxRetries; attempt++ {
		if attempt > 0 {
			delay := backoffDelay(lastErr, attempt)
			if c.verbose {
				_, _ = fmt.Fprintf(httpStderr(), "stx: retry %d/%d after %s\n", attempt, MaxRetries, delay)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(delay):
			}
		}

		req, err := http.NewRequestWithContext(ctx, method, full, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-AUTH-TOKEN", c.apiKey)
		req.Header.Set("Accept", "application/json")
		if c.workspace != "" {
			req.Header.Set("X-WORKSPACE", c.workspace)
		}
		if len(bodyBytes) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}

		if c.verbose {
			_, _ = fmt.Fprintf(httpStderr(), "stx: %s %s\n", method, full)
		}

		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			if !canRetryNetwork(method, readOnly, err) {
				return nil, err
			}
			continue
		}

		respBody, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if c.verbose {
			_, _ = fmt.Fprintf(httpStderr(), "stx: -> %d (%d bytes)\n", resp.StatusCode, len(respBody))
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			// A body cut off in transit is a network failure, not an answer.
			// (For an error status the status says more than the lost text.)
			if readErr != nil {
				lastErr = fmt.Errorf("%s %s: response cut off after %d bytes (HTTP %d): %w", method, path, len(respBody), resp.StatusCode, readErr)
				if !canRetryNetwork(method, readOnly, readErr) {
					return nil, lastErr
				}
				continue
			}
			return respBody, nil
		}

		apiErr := &APIError{
			StatusCode: resp.StatusCode,
			Method:     method,
			URL:        full,
			Body:       string(respBody),
		}
		if shouldRetryStatus(resp.StatusCode, method, readOnly) && attempt < MaxRetries {
			lastErr = retryableErr{apiErr: apiErr, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
			continue
		}
		return nil, apiErr
	}

	return nil, fmt.Errorf("max retries exceeded: %w", lastErr)
}

type retryableErr struct {
	apiErr     *APIError
	retryAfter time.Duration
}

func (r retryableErr) Error() string { return r.apiErr.Error() }

func backoffDelay(lastErr error, attempt int) time.Duration {
	if r, ok := lastErr.(retryableErr); ok && r.retryAfter > 0 {
		return r.retryAfter
	}
	base := time.Duration(1<<(attempt-1)) * time.Second // 1s, 2s, 4s
	jitter := time.Duration(rand.Int63n(int64(500 * time.Millisecond)))
	return base + jitter
}

// shouldRetryStatus: 429 is safe for any method (rejected before acting);
// 5xx only for idempotent methods and read-only POSTs, since a gateway 502/504
// can follow a committed write.
func shouldRetryStatus(code int, method string, readOnly bool) bool {
	if code == 429 {
		return true
	}
	return code >= 500 && code < 600 && canRetry(method, readOnly)
}

func parseRetryAfter(s string) time.Duration {
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		d := time.Duration(secs) * time.Second
		if d > MaxRetryAfter {
			d = MaxRetryAfter
		}
		return d
	}
	return 0
}

// httpStderr is a var so tests can swap it.
var httpStderr = func() io.Writer { return verboseDest }

var verboseDest io.Writer = io.Discard

// SetVerboseDest lets the command layer route verbose output (default: io.Discard).
func SetVerboseDest(w io.Writer) { verboseDest = w }
