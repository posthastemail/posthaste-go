package posthaste

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestErrorClassification(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		is      []error
		isNot   []error
		errType string
	}{
		{
			name: "401 unauthorized", status: 401,
			body: `{"error":{"type":"unauthorized","message":"no"}}`,
			is:   []error{ErrAuthentication, ErrPosthaste}, isNot: []error{ErrPermissionDenied},
			errType: "unauthorized",
		},
		{
			name: "403 forbidden names the missing scope", status: 403,
			body: `{"error":{"type":"forbidden","message":"missing scope emails:send"}}`,
			is:   []error{ErrPermissionDenied}, isNot: []error{ErrAuthentication},
			errType: "forbidden",
		},
		{
			name: "400 invalid_request", status: 400,
			body:    `{"error":{"type":"invalid_request","message":"bad","fields":[{"path":"to","message":"required"}]}}`,
			is:      []error{ErrInvalidRequest},
			errType: "invalid_request",
		},
		{
			name: "404", status: 404, body: `{"error":{"type":"not_found","message":"nope"}}`,
			is: []error{ErrNotFound}, errType: "not_found",
		},
		{
			name: "409", status: 409, body: `{"error":{"type":"conflict","message":"exists"}}`,
			is: []error{ErrConflict}, errType: "conflict",
		},
		{
			// The nesting: a suppressed recipient is BOTH, so a caller handling
			// "permanent 422" does not have to enumerate every 422 type.
			name: "suppressed is also unprocessable", status: 422,
			body: `{"error":{"type":"suppressed","message":"no","address":"gone@example.com","reason":"complaint"}}`,
			is:   []error{ErrSuppressed, ErrUnprocessable}, isNot: []error{ErrRateLimited},
			errType: "suppressed",
		},
		{
			name: "domain not verified", status: 422,
			body: `{"error":{"type":"domain_not_verified","message":"publish dkim"}}`,
			is:   []error{ErrDomainNotVerified, ErrUnprocessable}, errType: "domain_not_verified",
		},
		{
			name: "content blocked", status: 422,
			body: `{"error":{"type":"content_blocked","message":"no","check":"dangerous_link","findings":[{"check":"dangerous_link","severity":"block","message":"a link points at a known phishing host"}]}}`,
			is:   []error{ErrContentBlocked, ErrUnprocessable}, errType: "content_blocked",
		},
		{
			name: "attachment refused", status: 422,
			body: `{"error":{"type":"attachments_too_large","message":"11 MiB"}}`,
			is:   []error{ErrAttachment, ErrUnprocessable}, errType: "attachments_too_large",
		},
		{
			name: "schedule refused", status: 422,
			body: `{"error":{"type":"not_scheduled","message":"already sent"}}`,
			is:   []error{ErrSchedule, ErrUnprocessable}, errType: "not_scheduled",
		},
		{
			name: "template refused", status: 422,
			body: `{"error":{"type":"unknown_template","message":"no such slug"}}`,
			is:   []error{ErrTemplate, ErrUnprocessable}, errType: "unknown_template",
		},
		{
			name: "stream refused", status: 422,
			body: `{"error":{"type":"unknown_stream","message":"no such slug"}}`,
			is:   []error{ErrStream, ErrUnprocessable}, errType: "unknown_stream",
		},
		{
			name: "internal", status: 500, body: `{"error":{"type":"internal","message":"boom"}}`,
			is: []error{ErrServer}, errType: "internal",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := errorFromResponse(tc.status, []byte(tc.body), "", testKey)
			if err.Type != tc.errType {
				t.Fatalf("Type = %q, want %q", err.Type, tc.errType)
			}
			if err.Status != tc.status {
				t.Fatalf("Status = %d, want %d", err.Status, tc.status)
			}
			for _, class := range tc.is {
				if !errors.Is(err, class) {
					t.Errorf("errors.Is(err, %v) = false", class)
				}
			}
			for _, class := range tc.isNot {
				if errors.Is(err, class) {
					t.Errorf("errors.Is(err, %v) = true, want false", class)
				}
			}
		})
	}
}

// The distinction the whole retry policy turns on. All four are 429.
func TestTheFour429sAreClassifiedByTypeNotStatus(t *testing.T) {
	cases := []struct {
		errType     string
		rateLimited bool
	}{
		{"rate_limited", true},
		// The platform's own daily ceiling. Transient, and NOT a statement about
		// this account — telling a customer to upgrade for it would be wrong
		// twice over.
		{"platform_paused", true},
		{"daily_limit_reached", false},
		{"monthly_limit_reached", false},
	}

	for _, tc := range cases {
		t.Run(tc.errType, func(t *testing.T) {
			err := errorFromResponse(429, []byte(`{"error":{"type":"`+tc.errType+`","message":"slow down"}}`), "", testKey)

			if err.IsRateLimited() != tc.rateLimited {
				t.Errorf("IsRateLimited() = %v, want %v", err.IsRateLimited(), tc.rateLimited)
			}
			if err.IsQuotaExhausted() == tc.rateLimited {
				t.Errorf("IsQuotaExhausted() = %v", err.IsQuotaExhausted())
			}

			// Siblings, never nested: an errors.Is written for one must never
			// match the other.
			if tc.rateLimited {
				if !errors.Is(err, ErrRateLimited) || errors.Is(err, ErrQuotaExhausted) {
					t.Error("a transient throttle matched ErrQuotaExhausted")
				}
			} else {
				if !errors.Is(err, ErrQuotaExhausted) || errors.Is(err, ErrRateLimited) {
					t.Error("spent quota matched ErrRateLimited")
				}
			}
		})
	}
}

func TestAnUnrecognised429IsTreatedAsTransient(t *testing.T) {
	// The safe direction: a wrongly-retried throttle costs a few seconds, while
	// a wrongly-abandoned one drops mail that would have gone.
	err := errorFromResponse(429, []byte(`{"error":{"type":"some_new_throttle","message":"wait"}}`), "", testKey)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatal("an unknown 429 must classify as transient")
	}
	if IsKnownErrorType(err.Type) {
		t.Fatal("the fixture picked a type this SDK already knows; the test proves nothing")
	}
}

func TestAnUnrecognisedTypeStillGetsAClassFromItsStatus(t *testing.T) {
	err := errorFromResponse(404, []byte(`{"error":{"type":"brand_new_reason","message":"gone"}}`), "", testKey)
	if err.Type != "brand_new_reason" {
		t.Fatalf("Type = %q — the type must be preserved verbatim", err.Type)
	}
	if !errors.Is(err, ErrNotFound) {
		t.Fatal("an unknown type on a 404 must still classify as ErrNotFound")
	}
}

func TestAnUnhandledFastify500IsNotACrash(t *testing.T) {
	// Fastify's default handler serialises a thrown exception with `error` as a
	// STRING. Reading body.error.type off that yields nothing, and this is the
	// one response where a caller most needs a clear message.
	body := `{"statusCode":500,"error":"Internal Server Error","message":"connect ECONNREFUSED"}`
	err := errorFromResponse(500, []byte(body), "", testKey)

	if err.Type != "unknown_error" {
		t.Fatalf("Type = %q — an unclassified failure must not be mistaken for a documented one", err.Type)
	}
	if err.Message != "connect ECONNREFUSED" {
		t.Fatalf("Message = %q, want the server's own text", err.Message)
	}
	if !errors.Is(err, ErrServer) {
		t.Fatal("a 500 must classify as ErrServer whatever its body looks like")
	}
}

func TestANonJSONErrorPageBecomesAReadableError(t *testing.T) {
	err := errorFromResponse(502, []byte("<html><body>Bad Gateway</body></html>"), "", testKey)
	if err.Type != "unknown_error" {
		t.Fatalf("Type = %q", err.Type)
	}
	if err.Message == "" {
		t.Fatal("Message is empty")
	}
	if !errors.Is(err, ErrServer) {
		t.Fatal("want ErrServer")
	}
}

func TestAnEmptyBodyBecomesAReadableError(t *testing.T) {
	err := errorFromResponse(503, nil, "", testKey)
	if err.Message != "Posthaste request failed with status 503" {
		t.Fatalf("Message = %q", err.Message)
	}
}

func TestFieldsAreParsed(t *testing.T) {
	err := errorFromResponse(400, []byte(
		`{"error":{"type":"invalid_request","message":"bad","fields":[{"path":"headers.x-thing","message":"too long"}]}}`,
	), "", testKey)
	if len(err.Fields) != 1 || err.Fields[0].Path != "headers.x-thing" {
		t.Fatalf("Fields = %+v", err.Fields)
	}
}

func TestSuppressionDetail(t *testing.T) {
	err := errorFromResponse(422, []byte(
		`{"error":{"type":"suppressed","message":"no","address":"gone@example.com","reason":"complaint"}}`,
	), "", testKey)

	info := err.Suppression()
	if info == nil {
		t.Fatal("Suppression() = nil")
	}
	if info.Address != "gone@example.com" || info.Reason != "complaint" {
		t.Fatalf("Suppression() = %+v", info)
	}

	// An older deployment that predates the structured fields: absent is the
	// honest answer, a fabricated reason would be worse.
	older := errorFromResponse(422, []byte(`{"error":{"type":"suppressed","message":"no"}}`), "", testKey)
	if older.Suppression() != nil {
		t.Fatal("Suppression() invented a reason")
	}

	// And nothing on any other error.
	other := errorFromResponse(404, []byte(`{"error":{"type":"not_found","message":"no"}}`), "", testKey)
	if other.Suppression() != nil {
		t.Fatal("Suppression() is set on a non-suppression error")
	}
}

func TestLintDetail(t *testing.T) {
	err := errorFromResponse(422, []byte(
		`{"error":{"type":"content_blocked","message":"no","check":"dangerous_link","findings":[`+
			`{"check":"dangerous_link","severity":"block","message":"a link points at a known phishing host"},`+
			`{"check":"missing_text","severity":"warn","message":"no plain-text alternative"}]}}`,
	), "", testKey)

	if err.LintCheck() != "dangerous_link" {
		t.Fatalf("LintCheck() = %q", err.LintCheck())
	}
	findings := err.LintFindings()
	// The WHOLE report, warnings included, so one fix pass can address
	// everything rather than playing whack-a-mole with one refusal at a time.
	if len(findings) != 2 {
		t.Fatalf("LintFindings() = %+v, want both the block and the warning", findings)
	}
	if findings[1].Severity != "warn" {
		t.Fatalf("findings[1] = %+v", findings[1])
	}
}

func TestRetryAfterPrefersTheBodyOverTheHeader(t *testing.T) {
	// The rate limiter puts its wait INSIDE the error object; the quota refusals
	// put theirs in a Retry-After header. The body wins, because only it is
	// specific to this refusal.
	err := errorFromResponse(429,
		[]byte(`{"error":{"type":"rate_limited","message":"slow","retryAfterSeconds":3}}`),
		"120", testKey)
	if err.RetryAfter != 3*time.Second {
		t.Fatalf("RetryAfter = %v, want 3s from the body", err.RetryAfter)
	}
}

func TestRetryAfterFallsBackToTheHeader(t *testing.T) {
	err := errorFromResponse(429,
		[]byte(`{"error":{"type":"daily_limit_reached","message":"spent"}}`), "3600", testKey)
	if err.RetryAfter != time.Hour {
		t.Fatalf("RetryAfter = %v", err.RetryAfter)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		header string
		want   time.Duration
	}{
		{"", 0},
		{"  ", 0},
		{"30", 30 * time.Second},
		{"0", 0},
		{"not a number", 0},
		// An HTTP date. The API sends seconds; a proxy in front of it may not.
		{"Thu, 27 Aug 2026 12:02:00 GMT", 2 * time.Minute},
		// Already in the past — never a negative wait.
		{"Thu, 27 Aug 2026 11:00:00 GMT", 0},
	}
	for _, tc := range cases {
		if got := parseRetryAfter(tc.header, now); got != tc.want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", tc.header, got, tc.want)
		}
	}
}

func TestErrorsAsRecoversTheStruct(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Retry-After", "12")
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"error":{"type":"monthly_limit_reached","message":"allowance spent"}}`))
	})
	client, _ := newTestClient(t, s)

	_, err := client.Account.Me(context.Background(), nil)
	var phErr *Error
	if !errors.As(err, &phErr) {
		t.Fatalf("errors.As failed on %T", err)
	}
	if phErr.Status != 429 || phErr.Type != "monthly_limit_reached" {
		t.Fatalf("phErr = %+v", phErr)
	}
	if phErr.RetryAfter != 12*time.Second {
		t.Fatalf("RetryAfter = %v", phErr.RetryAfter)
	}
	if !errors.Is(err, ErrQuotaExhausted) {
		t.Fatal("want ErrQuotaExhausted")
	}
}

func TestTimeoutIsAlsoAConnectionError(t *testing.T) {
	// A caller that handles "never reached the server" must not have to
	// enumerate its two spellings.
	err := &Error{Status: 0, Type: "timeout", Message: "timed out"}
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, ErrConnection) {
		t.Fatal("a timeout must match both ErrTimeout and ErrConnection")
	}
	if errors.Is(err, ErrServer) {
		t.Fatal("status 0 is not a server error")
	}
}

func TestIsKnownErrorType(t *testing.T) {
	for _, errType := range []string{"suppressed", "rate_limited", "internal", "timeout"} {
		if !IsKnownErrorType(errType) {
			t.Errorf("IsKnownErrorType(%q) = false", errType)
		}
	}
	if IsKnownErrorType("a_reason_from_a_newer_api") {
		t.Error("IsKnownErrorType claimed to know an invented type")
	}
}

func TestEveryErrorMatchesErrPosthaste(t *testing.T) {
	for _, err := range []*Error{
		{Status: 0, Type: "connection_error"},
		{Status: 418, Type: "something_new"},
		{Status: 429, Type: "rate_limited"},
	} {
		if !errors.Is(err, ErrPosthaste) {
			t.Errorf("%v does not match ErrPosthaste", err)
		}
	}
}
