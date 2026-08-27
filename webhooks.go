// Webhook signature verification.
//
// A webhook endpoint is a URL on the public internet. Anyone who learns it can
// POST to it, so without a signature you cannot tell our delivery from a forgery
// — and a forged `bounced` event would make you suppress an address that is
// perfectly fine, while a forged `delivered` would hide a failure.
//
// The scheme:
//
//	posthaste-signature: t=<unix seconds>,v1=<hex>
//	signed payload      = "<t>.<raw body>"
//	signature           = HMAC-SHA256(secret, signed payload), lower-case hex
//
// Signing the body alone would be replayable for ever. Binding the timestamp is
// what lets a receiver reject something stale, and `v1=` is a version tag so the
// scheme can change without breaking every receiver on the same day.
//
// This is a REIMPLEMENTATION of packages/core/src/webhook-signature.ts, not a
// binding to it. The test suite verifies signatures produced by the real
// TypeScript signer, checked in as fixtures, so the two cannot drift apart
// silently — a customer verifying a genuine delivery is exactly the case that a
// test signing with this same file would fail to cover.

package posthaste

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

const (
	// SignatureHeader is the header the signature arrives in. HTTP header names
	// are not case-sensitive, and http.Header.Get canonicalises, so either
	// spelling finds it.
	SignatureHeader = "Posthaste-Signature"

	// DeliveryIDHeader is stable across every retry of the same event.
	// Deduplicate on it.
	DeliveryIDHeader = "Posthaste-Delivery-Id"

	// AttemptHeader says which attempt this is, starting at 1.
	AttemptHeader = "Posthaste-Attempt"

	schemeVersion = "v1"

	// DefaultTolerance is how far either side of now a timestamp may sit.
	DefaultTolerance = 5 * time.Minute
)

// VerifyFailure says why a delivery was rejected.
type VerifyFailure string

const (
	// FailureMalformedHeader — no header, no timestamp, or a timestamp that is
	// not digits.
	FailureMalformedHeader VerifyFailure = "malformed_header"
	// FailureUnsupportedVersion — a timestamp and other fields, but no v1. Either
	// a newer scheme this SDK does not implement, or a mangled header.
	FailureUnsupportedVersion VerifyFailure = "unsupported_version"
	// FailureTimestampTooOld — outside the tolerance, in the past. A replay.
	FailureTimestampTooOld VerifyFailure = "timestamp_too_old"
	// FailureTimestampInFuture — outside the tolerance, in the future.
	FailureTimestampInFuture VerifyFailure = "timestamp_in_future"
	// FailureSignatureMismatch — the HMAC does not match. A forgery, or the wrong
	// secret, or a body that was parsed and re-serialised before verifying.
	FailureSignatureMismatch VerifyFailure = "signature_mismatch"
)

// VerifyOptions tunes verification. The zero value is the right answer.
type VerifyOptions struct {
	// Tolerance is how far either side of Now a timestamp may sit. Zero means
	// DefaultTolerance.
	Tolerance time.Duration
	// Now is injectable so the replay window can actually be tested. Zero means
	// time.Now().
	Now time.Time
}

// VerifyWebhook checks a webhook delivery's signature.
//
// rawBody MUST be the exact bytes we sent — io.ReadAll(r.Body) in net/http, and
// nothing that has been through a JSON decoder. A parsed-then-re-serialised body
// will NEVER verify: encoding/json is free to reorder keys, change spacing and
// re-escape strings, and the signature covers the bytes, not the object they
// decode to. This is the single most common reason verification "mysteriously"
// fails, and no amount of correct key handling rescues it.
//
// signatureHeader is the Posthaste-Signature header value; secret is the
// signingSecret returned once when the webhook was created.
//
// The failure reason is returned alongside so it can be logged. On success it is
// the empty string, so there is nothing to accidentally log on the happy path.
func VerifyWebhook(
	rawBody []byte,
	signatureHeader, secret string,
	opts *VerifyOptions,
) (bool, VerifyFailure) {
	tolerance := DefaultTolerance
	now := time.Now()
	if opts != nil {
		if opts.Tolerance > 0 {
			tolerance = opts.Tolerance
		}
		if !opts.Now.IsZero() {
			now = opts.Now
		}
	}

	if signatureHeader == "" {
		return false, FailureMalformedHeader
	}
	if secret == "" {
		// No secret means nothing can verify. Reported as a mismatch rather than
		// as a malformed header, because the header may be perfectly good — the
		// caller's configuration is what is missing.
		return false, FailureSignatureMismatch
	}

	// Parsed BY KEY, never positionally.
	//
	// `v1=` is a version tag precisely so a `v2=` can be added beside it. A
	// parser that reads "the second comma-separated field" breaks the day the
	// order changes or a field is inserted — and breaks by reading the wrong
	// value into the signature comparison, which fails closed but for the wrong
	// reason and is maddening to debug.
	parts := make(map[string]string, 2)
	for _, piece := range strings.Split(signatureHeader, ",") {
		if idx := strings.Index(piece, "="); idx > 0 {
			parts[strings.TrimSpace(piece[:idx])] = strings.TrimSpace(piece[idx+1:])
		}
	}

	stamp, hasStamp := parts["t"]
	if !hasStamp || !allDigits(stamp) {
		return false, FailureMalformedHeader
	}
	provided, hasSignature := parts[schemeVersion]
	if !hasSignature || provided == "" {
		// A timestamp with no v1 is either a newer scheme we do not implement or
		// a truncated header. Neither is acceptable, and they are worth telling
		// apart.
		if len(parts) > 1 {
			return false, FailureUnsupportedVersion
		}
		return false, FailureMalformedHeader
	}

	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil {
		// allDigits already passed, so this is an integer too large to hold.
		// Malformed is the honest answer.
		return false, FailureMalformedHeader
	}

	age := now.Sub(time.Unix(seconds, 0))
	if age > tolerance {
		return false, FailureTimestampTooOld
	}
	// A future timestamp is rejected too, and by the same tolerance.
	//
	// It is tempting to be generous about this on the grounds of clock skew. Do
	// not: a signature dated an hour ahead is not skew, it is an attacker buying
	// themselves an hour-long replay window with a request you would otherwise
	// accept the whole time.
	if -age > tolerance {
		return false, FailureTimestampInFuture
	}

	mac := hmac.New(sha256.New, []byte(secret))
	// The NORMALISED timestamp, not the raw substring. The signer builds its
	// payload from a number, so `t=01760000000` signs "1760000000." there and
	// would sign "01760000000." here if the header text were used directly —
	// a mismatch on a delivery that is in fact genuine.
	mac.Write([]byte(strconv.FormatInt(seconds, 10)))
	mac.Write([]byte{'.'})
	mac.Write(rawBody)
	expected := hex.EncodeToString(mac.Sum(nil))

	// Constant time. A == here would leak how many leading hex characters
	// matched, which is enough to forge a signature one character at a time.
	// hmac.Equal is constant time in the contents and already handles unequal
	// lengths without branching on the contents.
	if !hmac.Equal([]byte(provided), []byte(expected)) {
		return false, FailureSignatureMismatch
	}

	return true, ""
}

// ParseWebhookEvent verifies and decodes in one step.
//
// It returns the decoded event on success and an error on any failure, for the
// common case where the only thing a handler does with a bad delivery is answer
// 400. Use VerifyWebhook directly when the reason matters in a form you want to
// branch on.
//
// A verification failure comes back as an *Error with Type set to the
// VerifyFailure, matching ErrInvalidRequest, so one errors.Is covers it.
func ParseWebhookEvent(
	rawBody []byte,
	signatureHeader, secret string,
	opts *VerifyOptions,
) (*WebhookEvent, error) {
	valid, reason := VerifyWebhook(rawBody, signatureHeader, secret, opts)
	if !valid {
		return nil, &Error{
			Status:  0,
			Type:    "invalid_request",
			Message: "the webhook signature did not verify: " + string(reason),
		}
	}
	event := &WebhookEvent{}
	if err := json.Unmarshal(rawBody, event); err != nil {
		return nil, &Error{
			Status:  0,
			Type:    "invalid_request",
			Message: "the webhook signature verified but the body is not a Posthaste event.",
			Err:     err,
		}
	}
	return event, nil
}

// SignedTimestamp reports the timestamp a signature header claims, without
// verifying anything.
//
// Useful for logging why a delivery was rejected as stale. Never branch on it
// for an authorisation decision — an unverified header is attacker input.
func SignedTimestamp(signatureHeader string) (time.Time, bool) {
	for _, piece := range strings.Split(signatureHeader, ",") {
		idx := strings.Index(piece, "=")
		if idx <= 0 || strings.TrimSpace(piece[:idx]) != "t" {
			continue
		}
		stamp := strings.TrimSpace(piece[idx+1:])
		if !allDigits(stamp) {
			return time.Time{}, false
		}
		seconds, err := strconv.ParseInt(stamp, 10, 64)
		if err != nil {
			return time.Time{}, false
		}
		return time.Unix(seconds, 0).UTC(), true
	}
	return time.Time{}, false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
