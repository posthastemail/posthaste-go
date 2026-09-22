// Errors.
//
// Every failure this SDK can produce is an *Error, including the ones that
// never touched the server — a socket that would not open, a request that timed
// out. One errors.As call gets you the whole thing.
//
// Classification is exposed as sentinel values that work with errors.Is, because
// that is what a Go caller reaches for: errors.Is(err, posthaste.ErrRateLimited)
// reads better than a string comparison on err.Type and is harder to get wrong.
// The Type string is still on every error, so a switch on it remains possible
// and a refusal reason this SDK version has never heard of still arrives as an
// *Error rather than disappearing.
//
// THE ONE DISTINCTION THAT MATTERS MOST is the split between ErrRateLimited and
// ErrQuotaExhausted. Both arrive as HTTP 429 with a Retry-After, and the status
// alone cannot tell them apart — which is exactly the trap that makes a naive
// retry loop hammer a wall for the rest of the month. They are deliberately
// DISJOINT: no errors.Is check should ever match one while meaning the other.

package posthaste

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The error classes, as sentinels for errors.Is.
//
// An *Error matches more than one of these where the API's own vocabulary is
// nested: a suppressed recipient is both ErrSuppressed and ErrUnprocessable, and
// a timeout is both ErrTimeout and ErrConnection. See (*Error).Is.
var (
	// ErrPosthaste matches every error this package produces. Useful as a
	// catch-all when a caller wants to tell "the mail API refused" apart from
	// "something else in my handler went wrong".
	ErrPosthaste = classError("posthaste: request failed")

	// ErrConnection — the request never produced a response. Status is 0.
	ErrConnection = classError("posthaste: could not reach the API")
	// ErrTimeout — the request opened and the server never answered in time.
	// Also matches ErrConnection.
	ErrTimeout = classError("posthaste: request timed out")

	// ErrAuthentication — 401. The key is missing, malformed, revoked, or from
	// another account.
	ErrAuthentication = classError("posthaste: authentication failed")
	// ErrPermissionDenied — 403. A real key that does not hold the scope this
	// call needs.
	ErrPermissionDenied = classError("posthaste: permission denied")
	// ErrInvalidRequest — 400. The body or query is wrong; Fields often says
	// where.
	ErrInvalidRequest = classError("posthaste: invalid request")
	// ErrNotFound — 404. No such id, on this account.
	ErrNotFound = classError("posthaste: not found")
	// ErrConflict — 409. It already exists. Frequently the correct answer to a
	// retry.
	ErrConflict = classError("posthaste: conflict")

	// ErrUnprocessable — 422. Well formed, and we will not act on it. Permanent
	// by construction: the same bytes get the same answer, so nothing under this
	// class is ever retried automatically.
	ErrUnprocessable = classError("posthaste: unprocessable")
	// ErrSuppressed — the recipient is on the suppression list. Read
	// (*Error).Suppression. Never work around this: sending to a suppressed
	// address is how a sending IP gets blocklisted, and the block lands on every
	// other customer sharing it, which is why the API refuses rather than warns.
	ErrSuppressed = classError("posthaste: recipient is suppressed")
	// ErrDomainNotVerified — the From domain has not had its DKIM record
	// verified.
	ErrDomainNotVerified = classError("posthaste: sending domain is not verified")
	// ErrContentBlocked — the pre-send lint refused the CONTENT. Read
	// (*Error).LintCheck and (*Error).LintFindings.
	ErrContentBlocked = classError("posthaste: content blocked")
	// ErrAttachment — too many files, too many bytes, a blocked type, or
	// unreadable content.
	ErrAttachment = classError("posthaste: attachment refused")
	// ErrSchedule — ScheduledAt is out of range, or the message already left.
	ErrSchedule = classError("posthaste: schedule refused")
	// ErrTemplate — the named template is unknown, invalid, or still in use.
	ErrTemplate = classError("posthaste: template refused")
	// ErrStream — the named message stream does not exist on this account.
	ErrStream = classError("posthaste: stream refused")

	// ErrRateLimited — a transient throttle. Honour RetryAfter and come back.
	// Covers rate_limited (this key's request rate) and platform_paused (the
	// platform's own daily send ceiling). Both clear on their own.
	ErrRateLimited = classError("posthaste: rate limited")
	// ErrQuotaExhausted — the account's allowance is spent; Retry-After is hours
	// or days. DISJOINT from ErrRateLimited, never nested under it. Retrying this
	// in process burns your own request budget on calls that are all going to be
	// refused until the calendar moves. Queue it, or alert.
	ErrQuotaExhausted = classError("posthaste: quota exhausted")

	// ErrServer — 5xx. Safe to retry, if the request is one that repeating
	// cannot duplicate.
	ErrServer = classError("posthaste: server error")
)

type classErr string

func classError(s string) error { return classErr(s) }

func (c classErr) Error() string { return string(c) }

// IsKnownErrorType reports whether an error.type is one this SDK version has
// heard of.
//
// An unrecognised type is NOT an error: the API is allowed to add refusal
// reasons, and one that arrives here unknown is classified from its HTTP status
// instead of being mistaken for a documented one. This exists so a caller that
// wants to log "a refusal reason newer than my SDK" can tell the difference.
//
// A function rather than an exported map, deliberately: Go has no immutable
// map, so an exported one is a package-level variable any dependency in the
// process could delete an entry from — and the failure would show up as a
// misclassified error somewhere else entirely.
func IsKnownErrorType(errorType string) bool {
	_, known := knownErrorTypes[errorType]
	return known
}

// Every error.type the API emits, plus the three this SDK synthesises.
var knownErrorTypes = map[string]struct{}{
	// Authentication and authorisation
	"unauthorized": {}, "unauthenticated": {}, "forbidden": {},
	"csrf_failed": {}, "email_unverified": {},
	// Request shape
	"invalid_request": {}, "not_found": {}, "conflict": {}, "address_taken": {},
	// Sending refusals — 422, well-formed but we will not act on it
	"batch_too_large": {}, "fanout_too_large": {}, "unknown_template": {},
	"invalid_template": {}, "template_in_use": {}, "unknown_stream": {},
	"reserved_slug": {}, "slug_taken": {}, "invalid_address": {},
	"domain_not_found": {}, "domain_not_verified": {}, "suppressed": {},
	// Quota and throttling — 429
	"rate_limited": {}, "daily_limit_reached": {}, "monthly_limit_reached": {},
	"platform_paused": {}, "bulk_send_refused": {},
	// Attachments — permanent 422s
	"attachments_too_many": {}, "attachments_too_large": {},
	"attachment_type_blocked": {}, "attachment_invalid": {},
	// Scheduling
	"schedule_too_far": {}, "not_scheduled": {},
	// The pre-send content lint
	"content_blocked": {},
	// Domains
	"domain_limit_reached": {}, "domain_in_use": {}, "token_required": {},
	"cloudflare_token_invalid": {}, "cloudflare_zone_not_found": {},
	"cloudflare_write_failed": {},
	// Suppressions
	"suppression_protected": {}, "suppression_platform": {},
	"suppression_hard_bounce": {},
	// Contacts and lists. contact_exists carries the existing contact's id; the
	// two limit types carry limit and used.
	"contact_exists": {}, "contact_limit_reached": {}, "list_limit_reached": {},
	"name_taken": {},
	// Broadcasts. quality_pause is the one to handle deliberately: a send
	// stopped for high bounce or complaint rates cannot be resumed, only
	// canceled and replaced.
	"too_many_drafts": {}, "not_a_draft": {}, "broadcast_has_history": {},
	"transactional_stream": {}, "list_missing": {}, "list_empty": {},
	"template_unpublished": {}, "not_running": {}, "not_paused": {},
	"quality_pause": {}, "finished": {}, "not_a_team_member": {},
	// Billing. Session-only, so an API-key caller never sees them.
	"not_configured": {}, "provider_error": {}, "already_subscribed": {},
	// Server-side
	"internal": {},
	// Synthesised by this SDK, never sent by the API.
	"unknown_error": {}, "connection_error": {}, "timeout": {},
}

// FieldError is one entry of error.fields, present on some — not all — 400s.
type FieldError struct {
	// Path is a dotted path into the request body, e.g. "headers.x-thing".
	Path    string `json:"path"`
	Message string `json:"message"`
}

// SuppressionInfo says which address was suppressed, and why.
type SuppressionInfo struct {
	Address string
	// Reason is hard_bounce | complaint | spam_trap | manual | unsubscribe.
	//
	// The distinction is not cosmetic. A complaint or a spam_trap is permanent
	// and must never be retried or cleared; a hard_bounce or a manual entry can
	// legitimately go stale.
	Reason string
}

// Error is every failure this SDK produces.
//
// Recover it with errors.As:
//
//	var phErr *posthaste.Error
//	if errors.As(err, &phErr) { log.Print(phErr.Status, phErr.Type) }
//
// Classify it with errors.Is:
//
//	if errors.Is(err, posthaste.ErrRateLimited) { ... }
type Error struct {
	// Status is the HTTP status. 0 when the request never got a response at all
	// — a DNS failure, a refused connection, a cancelled context. Checking
	// Status >= 500 is therefore not a substitute for checking Type.
	Status int

	// Type is the machine-readable refusal reason. Branch on this, or on the
	// errors.Is classes, never on Status.
	Type string

	// Message is safe to show a human: the API key has already been removed from
	// it, including when a server echoed the credential back.
	Message string

	// Fields carries field-level detail when the server sent any. Present on the
	// 400s produced by the shared body validator and ABSENT on the several 400s
	// that are hand-written with a message only — always treat it as optional.
	Fields []FieldError

	// RetryAfter is how long to wait, when the server said. Zero when it did not.
	// Taken from error.retryAfterSeconds (the per-key rate limiter puts it in
	// the body) or the Retry-After header (quota exhaustion and platform_paused
	// use the header), in that order — the body wins because only it is specific
	// to the one refusal you got.
	RetryAfter time.Duration

	// Body is the raw response body, exactly as it arrived. Nil when there was
	// nothing to keep.
	Body json.RawMessage

	// Err is the underlying transport failure, for the errors that never reached
	// the server. Nil otherwise.
	Err error
}

func (e *Error) Error() string {
	// The key is removed at construction, so there is nothing to strip here —
	// but Message is the only field printed, deliberately. Body can contain
	// whatever a server chose to echo, and a String() that pasted it into every
	// log line would undo the redaction done above it.
	return fmt.Sprintf("posthaste: [%d %s] %s", e.Status, e.Type, e.Message)
}

// Unwrap exposes the transport failure underneath a connection error, so
// errors.Is(err, context.Canceled) and errors.Is(err, os.ErrDeadlineExceeded)
// keep working through this wrapper.
func (e *Error) Unwrap() error { return e.Err }

// Is reports whether this error belongs to one of the sentinel classes.
//
// More than one can match where the API's vocabulary nests — a suppressed
// recipient is both ErrSuppressed and ErrUnprocessable — and ErrPosthaste
// matches everything. ErrRateLimited and ErrQuotaExhausted never both match.
func (e *Error) Is(target error) bool {
	if target == ErrPosthaste {
		return true
	}
	for _, class := range e.classes() {
		if target == class {
			return true
		}
	}
	return false
}

func (e *Error) classes() []error {
	// By TYPE first, because the type is the stable contract and the status is
	// not specific enough. Only types that say more than their status does are
	// listed; everything else falls through to the status, which is the honest
	// answer for a refusal reason this SDK version has never seen.
	switch e.Type {
	case "unauthorized", "unauthenticated", "csrf_failed", "email_unverified":
		return []error{ErrAuthentication}
	case "forbidden":
		return []error{ErrPermissionDenied}
	case "invalid_request":
		return []error{ErrInvalidRequest}
	case "not_found":
		return []error{ErrNotFound}
	case "conflict", "address_taken":
		return []error{ErrConflict}
	case "suppressed":
		return []error{ErrSuppressed, ErrUnprocessable}
	case "suppression_protected", "suppression_platform", "suppression_hard_bounce":
		return []error{ErrUnprocessable}
	case "domain_not_verified":
		return []error{ErrDomainNotVerified, ErrUnprocessable}
	case "content_blocked":
		return []error{ErrContentBlocked, ErrUnprocessable}
	case "attachments_too_many", "attachments_too_large",
		"attachment_type_blocked", "attachment_invalid":
		return []error{ErrAttachment, ErrUnprocessable}
	case "schedule_too_far", "not_scheduled":
		return []error{ErrSchedule, ErrUnprocessable}
	case "unknown_template", "invalid_template", "template_in_use":
		return []error{ErrTemplate, ErrUnprocessable}
	case "unknown_stream":
		return []error{ErrStream, ErrUnprocessable}
	// The four 429s. Two transient, two not, and nothing about the status says
	// which is which.
	case "rate_limited", "platform_paused":
		return []error{ErrRateLimited}
	case "daily_limit_reached", "monthly_limit_reached":
		return []error{ErrQuotaExhausted}
	case "internal":
		return []error{ErrServer}
	case "timeout":
		// Both, because a timeout IS a connection failure — a caller that
		// handles "never reached the server" must not have to enumerate its
		// two spellings.
		return []error{ErrTimeout, ErrConnection}
	case "connection_error":
		return []error{ErrConnection}
	}

	if e.Status >= 500 {
		return []error{ErrServer}
	}
	switch e.Status {
	case http.StatusBadRequest:
		return []error{ErrInvalidRequest}
	case http.StatusUnauthorized:
		return []error{ErrAuthentication}
	case http.StatusForbidden:
		return []error{ErrPermissionDenied}
	case http.StatusNotFound:
		return []error{ErrNotFound}
	case http.StatusConflict:
		return []error{ErrConflict}
	case http.StatusUnprocessableEntity:
		return []error{ErrUnprocessable}
	case http.StatusTooManyRequests:
		// An unrecognised 429 is treated as transient rather than as spent
		// quota. That direction is the safe one: a wrongly-retried throttle
		// costs a few seconds, while a wrongly-abandoned one drops mail that
		// would have gone.
		return []error{ErrRateLimited}
	}
	return nil
}

// IsRateLimited reports the short, transient throttles.
//
// The per-key request-rate limiter and the platform-wide daily send ceiling.
// Grouped because a caller treats them identically: honour RetryAfter and come
// back.
//
// platform_paused must never be folded in with the quota refusals just because
// it is also a 429. It says the PLATFORM's daily total is full, not that this
// account has spent anything — nothing about the account changes it, upgrading
// does not clear it, and it frees as the day's total drains rather than on a
// calendar boundary. Telling a customer to upgrade for it would be wrong twice
// over.
func (e *Error) IsRateLimited() bool {
	return e.Type == "rate_limited" || e.Type == "platform_paused"
}

// IsQuotaExhausted reports the two refusals that mean "your allowance is spent",
// as opposed to "you are going too fast". This SDK never retries these in
// process, whatever Retry-After says.
func (e *Error) IsQuotaExhausted() bool {
	return e.Type == "daily_limit_reached" || e.Type == "monthly_limit_reached"
}

// errorEnvelope is the documented refusal shape, `{"error": {...}}`.
type errorEnvelope struct {
	Type              string          `json:"type"`
	Message           string          `json:"message"`
	Fields            []FieldError    `json:"fields"`
	RetryAfterSeconds *float64        `json:"retryAfterSeconds"`
	Address           string          `json:"address"`
	Reason            string          `json:"reason"`
	Check             string          `json:"check"`
	Findings          json.RawMessage `json:"findings"`
}

// Suppression returns which address was suppressed and why — nil on every other
// error.
//
// The distinction in Reason is the one that matters, and it is not cosmetic: a
// complaint or a spam_trap is permanent and must never be retried or cleared,
// while a hard_bounce (a mailbox that was full) or a manual entry can
// legitimately go stale. Reading it off Body by hand is exactly the kind of
// untyped digging this SDK exists to remove.
func (e *Error) Suppression() *SuppressionInfo {
	if e.Type != "suppressed" {
		return nil
	}
	envelope := e.envelope()
	if envelope == nil || envelope.Address == "" || envelope.Reason == "" {
		// An older API deployment that predates the structured fields. Absent is
		// the honest answer; a fabricated reason would be worse than none.
		return nil
	}
	return &SuppressionInfo{Address: envelope.Address, Reason: envelope.Reason}
}

// LintCheck names which pre-send check refused the content, e.g. dangerous_link
// or empty_body. Empty on every other error.
func (e *Error) LintCheck() string {
	if e.Type != "content_blocked" {
		return ""
	}
	if envelope := e.envelope(); envelope != nil {
		return envelope.Check
	}
	return ""
}

// LintFindings is the whole lint report, warnings included, so one fix pass can
// address everything rather than playing whack-a-mole with one refusal at a
// time. Nil on every other error.
func (e *Error) LintFindings() []LintFinding {
	if e.Type != "content_blocked" {
		return nil
	}
	envelope := e.envelope()
	if envelope == nil || len(envelope.Findings) == 0 {
		return nil
	}
	var findings []LintFinding
	if err := json.Unmarshal(envelope.Findings, &findings); err != nil {
		return nil
	}
	return findings
}

func (e *Error) envelope() *errorEnvelope {
	if len(e.Body) == 0 {
		return nil
	}
	var wrapper struct {
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(e.Body, &wrapper); err != nil || len(wrapper.Error) == 0 {
		return nil
	}
	var envelope errorEnvelope
	if err := json.Unmarshal(wrapper.Error, &envelope); err != nil {
		return nil
	}
	return &envelope
}

// errorFromResponse turns a response body into an *Error.
//
// The API's own refusals use {"error": {"type", "message", ...}}. Two kinds of
// response do NOT, and both are parsed defensively here rather than assumed
// away:
//
//	An UNHANDLED 500. There is no setErrorHandler on the API, so a thrown
//	exception is serialised by Fastify's default handler as
//	{"statusCode", "error": "Internal Server Error", "message"} — `error` is a
//	STRING. Unmarshalling that into an object fails, which would turn the one
//	response where a caller most needs a clear message into a useless one.
//
//	Anything that never reached the application at all — a proxy's HTML error
//	page, an empty body, a truncated response.
//
// Neither invents a Type: both become unknown_error, so nothing downstream can
// mistake an unclassified failure for a documented one.
func errorFromResponse(status int, rawBody []byte, retryAfterHeader, apiKey string) *Error {
	var body json.RawMessage
	if len(rawBody) > 0 && json.Valid(rawBody) {
		body = json.RawMessage(rawBody)
	}

	headerRetry := parseRetryAfter(retryAfterHeader, time.Now())

	var wrapper struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &wrapper)
	}

	var envelope errorEnvelope
	if len(wrapper.Error) > 0 && json.Unmarshal(wrapper.Error, &envelope) == nil {
		errType := envelope.Type
		if errType == "" {
			errType = "unknown_error"
		}
		message := envelope.Message
		if message == "" {
			message = fmt.Sprintf("Posthaste request failed with status %d", status)
		}

		// The rate limiter puts its wait INSIDE the error object; the quota
		// refusals put theirs in a Retry-After header. Prefer the body, because
		// only it is specific to this refusal.
		retry := headerRetry
		if envelope.RetryAfterSeconds != nil {
			retry = time.Duration(*envelope.RetryAfterSeconds * float64(time.Second))
		}

		return &Error{
			Status:     status,
			Type:       errType,
			Message:    redact(message, apiKey),
			Fields:     envelope.Fields,
			RetryAfter: retry,
			Body:       body,
		}
	}

	// Not the envelope. `error` may be a string ("Internal Server Error"), or
	// there may be no body at all. Use whatever human-readable text exists.
	message := wrapper.Message
	if message == "" {
		var asString string
		if len(wrapper.Error) > 0 && json.Unmarshal(wrapper.Error, &asString) == nil {
			message = asString
		}
	}
	if message == "" {
		if trimmed := strings.TrimSpace(string(rawBody)); len(trimmed) > 0 && len(trimmed) <= 300 {
			message = trimmed
		}
	}
	if message == "" {
		message = fmt.Sprintf("Posthaste request failed with status %d", status)
	}

	return &Error{
		Status:     status,
		Type:       "unknown_error",
		Message:    redact(message, apiKey),
		RetryAfter: headerRetry,
		Body:       body,
	}
}

// parseRetryAfter reads a Retry-After header, which is either a number of
// seconds or an HTTP date. The API sends seconds; a proxy in front of it may
// not. Returns 0 when there is nothing usable.
func parseRetryAfter(header string, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(header)
	if trimmed == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(trimmed, 10, 64); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	at, err := http.ParseTime(trimmed)
	if err != nil {
		return 0
	}
	if wait := at.Sub(now); wait > 0 {
		return wait
	}
	return 0
}
