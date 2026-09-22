// The transport.
//
// Zero dependencies: net/http and nothing else. Everything interesting lives
// here — authentication, query building, per-attempt timeouts, the retry policy
// and the error mapping — so every resource method is a one-liner and none of
// them can quietly disagree about how a failure is handled.

package posthaste

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the hosted API. Point a client somewhere else with
	// WithBaseURL when self-hosting.
	DefaultBaseURL = "https://api.posthastemail.dev"

	// Version is kept in step with the module tag — it is the only place the
	// version is stated twice.
	Version = "0.2.0"

	defaultTimeout       = 30 * time.Second
	defaultMaxRetries    = 2
	defaultMaxRetryDelay = 60 * time.Second

	// First backoff step. Doubles per attempt, with full jitter, capped at 8s.
	baseBackoff = 500 * time.Millisecond
	maxBackoff  = 8 * time.Second

	// The response body is read into memory to build an error from it, so it
	// needs a bound. A proxy's HTML error page is small; a misconfigured origin
	// streaming gigabytes into a client that only wanted a 404 message is not.
	maxErrorBodyBytes = 1 << 20
)

// request is one call, before the transport has done anything with it.
type request struct {
	method string
	path   string
	query  url.Values
	body   any

	// idempotent says whether repeating this request is harmless.
	//
	// GET and DELETE always are. A POST is only idempotent when the server makes
	// it so, and each call site says which it is — see Emails.Send, where the
	// answer depends on whether the caller supplied an IdempotencyKey.
	idempotent bool

	// binary asks for the raw bytes rather than JSON — attachment downloads.
	binary bool

	opts *RequestOptions
}

// RequestOptions are per-call overrides. Every resource method takes one, and
// nil is the ordinary case.
type RequestOptions struct {
	// Header carries extra headers for this one call. It cannot override
	// Authorization.
	Header http.Header
	// Timeout is a per-attempt timeout for this one call. Zero means "use the
	// client's".
	Timeout time.Duration
}

// httpClient owns authentication, retries, and the one place a failure becomes
// an error.
type httpClient struct {
	apiKey        string
	keyLabel      string
	baseURL       string
	http          *http.Client
	timeout       time.Duration
	maxRetries    int
	maxRetryDelay time.Duration
	header        http.Header
	userAgent     string

	// Injectable so the backoff can be asserted without spending real seconds on
	// it. Unexported: this is a testing seam, not API.
	sleep  func(ctx context.Context, d time.Duration) error
	random func() float64
}

// String keeps the key out of a %v on the transport.
//
// A VALUE receiver, deliberately. With a pointer receiver, `%v` on a
// dereferenced struct would fall back to the default formatter and print every
// field — including the key — while `%v` on the pointer looked clean. A value
// receiver puts the method in both method sets, so there is no spelling that
// prints the credential.
func (c httpClient) String() string {
	return fmt.Sprintf("posthaste.httpClient{baseURL: %q, apiKey: %q, maxRetries: %d}",
		c.baseURL, c.keyLabel, c.maxRetries)
}

type rawResponse struct {
	status int
	header http.Header
	body   []byte
}

// do sends, retries, and maps a failure onto an *Error.
//
// It returns the status alongside the body because the send path needs the
// status itself — 202 and 200 are both success there and mean different things —
// and a caller cannot recover it from the JSON.
func (c *httpClient) do(ctx context.Context, req request) (*rawResponse, error) {
	if ctx == nil {
		return nil, &Error{
			Status:  0,
			Type:    "invalid_request",
			Message: "a context is required: pass context.Background() if you have nothing better.",
		}
	}

	endpoint := c.buildURL(req.path, req.query)

	var payload []byte
	if req.body != nil {
		encoded, err := json.Marshal(req.body)
		if err != nil {
			return nil, &Error{
				Status:  0,
				Type:    "invalid_request",
				Message: redact(fmt.Sprintf("the request body could not be encoded as JSON: %v", err), c.apiKey),
				Err:     err,
			}
		}
		payload = encoded
	}

	header := c.buildHeader(req)

	for attempt := 0; ; attempt++ {
		response, err := c.attempt(ctx, req, endpoint, header, payload)
		if err != nil {
			transportErr := c.transportError(err)
			// A connection that never produced a response is safe to repeat only
			// under the same rule as everything else: the request has to be one
			// that repeating cannot duplicate. A cancelled or expired context is
			// never retried — the caller has already said to stop.
			if req.idempotent && attempt < c.maxRetries && ctx.Err() == nil {
				if waitErr := c.sleep(ctx, c.jitteredBackoff(attempt)); waitErr != nil {
					return nil, c.transportError(waitErr)
				}
				continue
			}
			return nil, transportErr
		}

		// < 300, not < 400. Redirects are not followed — they would re-send the
		// bearer token to whatever host the Location names — so a 3xx arrives
		// here as an unhandled answer rather than as a success, and reporting it
		// is far better than handing back an empty body as though the call had
		// worked.
		if response.status < 300 {
			return response, nil
		}

		apiErr := errorFromResponse(response.status, response.body,
			response.header.Get("Retry-After"), c.apiKey)

		wait, retry := c.retryDelayFor(apiErr, req, attempt)
		if !retry {
			return nil, apiErr
		}
		if waitErr := c.sleep(ctx, wait); waitErr != nil {
			return nil, c.transportError(waitErr)
		}
	}
}

// attempt performs exactly one HTTP round trip.
func (c *httpClient) attempt(
	ctx context.Context,
	req request,
	endpoint string,
	header http.Header,
	payload []byte,
) (*rawResponse, error) {
	timeout := c.timeout
	if req.opts != nil && req.opts.Timeout > 0 {
		timeout = req.opts.Timeout
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var reader io.Reader
	if payload != nil {
		// A fresh reader per attempt. Reusing one would send an empty body on
		// every retry after the first, which the server would answer with a
		// validation error that looks nothing like the transient failure that
		// caused the retry.
		reader = bytes.NewReader(payload)
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	httpReq.Header = header
	if payload != nil {
		httpReq.ContentLength = int64(len(payload))
	}

	response, err := c.http.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	limit := int64(maxErrorBodyBytes)
	if req.binary && response.StatusCode < 300 {
		// An attachment is a real payload rather than an error message, so the
		// error-page bound does not apply. The API caps attachments at 10 MiB.
		limit = 32 << 20
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit))
	if err != nil {
		return nil, err
	}

	return &rawResponse{status: response.StatusCode, header: response.Header, body: body}, nil
}

// retryDelayFor says how long to wait before repeating this request, and whether
// to repeat it at all.
//
// The decision branches on the error TYPE and NOT on the status, which is the
// whole point. All FOUR of these are 429, and they mean four different things:
//
//	rate_limited          the per-key request limiter. Transient, measured in
//	                      seconds, and exactly what a retry is for.
//	platform_paused       the platform-wide daily send ceiling. Also transient,
//	                      and NOT a statement about this account: nothing the
//	                      customer does clears it and upgrading does not help.
//	daily_limit_reached   the account's warmup cap. Retry-After is the seconds
//	                      until midnight UTC.
//	monthly_limit_reached the plan allowance. Retry-After can be weeks.
//
// A retry loop written against the status treats the last two as a hiccup and
// hammers a wall it cannot get through until the calendar moves — burning the
// caller's own rate limit on requests that are all going to be refused. The
// inverse mistake is just as bad: classing platform_paused with them tells a
// customer their allowance is spent when it is not, and stops a retry that would
// have succeeded a few minutes later.
//
// platform_paused is therefore retryable here. Whether it is retried IN PROCESS
// is a separate question, settled below by maxRetryDelay on the honest length of
// the wait rather than by the type: a several-minute Retry-After exceeds the 60s
// default, so the error comes back to the caller to schedule — which is right
// for a request handler, and different from the quota rule, which refuses
// in-process retries however short the wait.
func (c *httpClient) retryDelayFor(err *Error, req request, attempt int) (time.Duration, bool) {
	if attempt >= c.maxRetries {
		return 0, false
	}
	if !req.idempotent {
		return 0, false
	}
	// Quota exhaustion. Never in process, whatever Retry-After says.
	if err.IsQuotaExhausted() {
		return 0, false
	}

	retryable := err.IsRateLimited() ||
		err.Status == http.StatusRequestTimeout ||
		err.Status == http.StatusTooManyRequests ||
		err.Status >= 500
	if !retryable {
		return 0, false
	}

	if err.RetryAfter > 0 {
		// Honour it — unless honouring it would mean blocking for longer than a
		// caller could reasonably want, in which case give them the error back
		// and let them decide.
		if err.RetryAfter > c.maxRetryDelay {
			return 0, false
		}
		return err.RetryAfter, true
	}

	return c.jitteredBackoff(attempt), true
}

// jitteredBackoff is exponential with FULL jitter.
//
// Without jitter every client that failed on the same upstream blip retries in
// the same millisecond, and the recovery attempt is itself a thundering herd
// against a service that has only just come back.
func (c *httpClient) jitteredBackoff(attempt int) time.Duration {
	ceiling := float64(baseBackoff) * math.Pow(2, float64(attempt))
	if ceiling > float64(maxBackoff) {
		ceiling = float64(maxBackoff)
	}
	return time.Duration(c.random() * ceiling)
}

// sleepContext waits, and gives up the moment the caller's context does.
//
// A time.Sleep here would keep a cancelled request alive for up to eight
// seconds, which is the difference between a shutdown that drains and one that
// hangs.
func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *httpClient) buildHeader(req request) http.Header {
	header := make(http.Header, len(c.header)+4)
	for name, values := range c.header {
		header[name] = append([]string(nil), values...)
	}
	if req.opts != nil {
		for name, values := range req.opts.Header {
			header[http.CanonicalHeaderKey(name)] = append([]string(nil), values...)
		}
	}
	if !req.binary {
		header.Set("Accept", "application/json")
	}
	header.Set("User-Agent", c.userAgent)
	if req.body != nil {
		header.Set("Content-Type", "application/json")
	}
	// Last, so that neither the per-client nor the per-call headers can replace
	// it — not even by spelling it differently, since Header.Set canonicalises.
	header.Set("Authorization", "Bearer "+c.apiKey)
	return header
}

func (c *httpClient) buildURL(path string, query url.Values) string {
	if len(query) == 0 {
		return c.baseURL + path
	}
	// url.Values.Encode repeats a key that has several values, which is what the
	// API's array parameters expect. Joining them with a comma would be read as
	// one filter whose value happens to contain a comma, so tag=[welcome,billing]
	// would silently match nothing instead of matching both.
	return c.baseURL + path + "?" + query.Encode()
}

// transportError wraps whatever net/http returned, with the key scrubbed out.
//
// The message comes from a library underneath us and can quote the request URL.
// Passing it through redact unconditionally is cheap, and it is the difference
// between an error an aggregator can safely store and one that hands a third
// party a live credential.
func (c *httpClient) transportError(cause error) *Error {
	if errors.Is(cause, context.DeadlineExceeded) {
		return &Error{
			Status:  0,
			Type:    "timeout",
			Message: "the Posthaste request timed out before the server responded.",
			Err:     cause,
		}
	}
	return &Error{
		Status:  0,
		Type:    "connection_error",
		Message: redact(fmt.Sprintf("could not reach Posthaste: %v", cause), c.apiKey),
		Err:     cause,
	}
}

// decode runs a request and unmarshals its JSON body into out.
//
// out may be nil for the endpoints whose 204 or empty body is expected.
func (c *httpClient) decode(ctx context.Context, req request, out any) error {
	response, err := c.do(ctx, req)
	if err != nil {
		return err
	}
	if out == nil || response.status == http.StatusNoContent || len(response.body) == 0 {
		return nil
	}
	if err := json.Unmarshal(response.body, out); err != nil {
		return &Error{
			Status:  response.status,
			Type:    "unknown_error",
			Message: fmt.Sprintf("Posthaste returned a %d whose body is not the expected JSON.", response.status),
			Body:    json.RawMessage(response.body),
			Err:     err,
		}
	}
	return nil
}

// defaultRandom is the jitter source.
//
// math/rand/v2's top-level functions are seeded automatically and safe for
// concurrent use, so one Client shared across goroutines — which is the normal
// way to use it — needs no lock of our own here.
func defaultRandom() float64 { return rand.Float64() }

// trimTrailingSlashes normalises a base URL so callers may pass one either way.
func trimTrailingSlashes(s string) string { return strings.TrimRight(s, "/") }
