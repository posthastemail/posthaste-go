package posthaste

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// The test API key.
//
// It says "example" in the value itself, on purpose. A realistic-looking
// ph_live_ blob would trip the repo's gitleaks scan for ever and earn itself an
// allowlist entry — and an allowlist entry is exactly what stops the scan
// noticing the day somebody pastes a live key in here.
const testKey = "ph_test_example_key_a1b2c3d4e5f6"

// recorded is one request the stub server saw.
type recorded struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

// stub is an httptest server plus the log of what reached it.
//
// The log is mutex-guarded. Handlers run on their own goroutines, so a test
// that watches the log WHILE a call is in flight — the cancellation tests do —
// races the append otherwise. Reads made after a call has returned are already
// ordered by the HTTP response and can use the field directly.
type stub struct {
	*httptest.Server
	mu       sync.Mutex
	requests []recorded
}

// count and at are the only ways a test reads the log.
//
// Going through the mutex unconditionally is deliberate. The alternative is
// reasoning per test about whether a completed HTTP response established a
// happens-before edge — and that reasoning is wrong exactly where it matters:
// the test whose handler HIJACKS the connection and closes it never completes a
// response, so there is no edge at all.
func (s *stub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func (s *stub) at(i int) recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests[i]
}

// newStub starts a local test server driven by handle.
//
// handle is called once per attempt and is given the attempt index, so a test
// can answer 500 then 200 without hand-rolling a counter.
func newStub(t *testing.T, handle func(w http.ResponseWriter, r *http.Request, attempt int)) *stub {
	t.Helper()
	s := &stub{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			// ReadAll, not one Read: a single Read is allowed to return a short
			// buffer, and a body compared byte-for-byte in an assertion would
			// then fail on a payload that was in fact correct.
			body, _ = io.ReadAll(r.Body)
		}
		s.mu.Lock()
		attempt := len(s.requests)
		s.requests = append(s.requests, recorded{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Header: r.Header.Clone(),
			Body:   string(body),
		})
		s.mu.Unlock()
		handle(w, r, attempt)
	}))
	t.Cleanup(s.Close)
	return s
}

// jsonStub answers every request with one status and one body.
func jsonStub(t *testing.T, status int, body string) *stub {
	t.Helper()
	return newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

// slept records what the client waited for, without waiting.
type slept struct{ waits []time.Duration }

// newTestClient points a client at a stub and removes the real clock from the
// retry path.
//
// The sleep seam matters: without it a test of the backoff either spends real
// seconds or asserts nothing. random is pinned to 1.0 so the full-jitter ceiling
// is what gets recorded, which is the value a test can reason about.
func newTestClient(t *testing.T, s *stub, opts ...Option) (*Client, *slept) {
	t.Helper()
	waits := &slept{}
	all := append([]Option{WithBaseURL(s.URL)}, opts...)
	all = append(all, func(c *httpClient) {
		c.sleep = func(ctx context.Context, d time.Duration) error {
			waits.waits = append(waits.waits, d)
			return ctx.Err()
		}
		c.random = func() float64 { return 1.0 }
	})
	client, err := New(testKey, all...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client, waits
}

func ptr[T any](v T) *T { return &v }
