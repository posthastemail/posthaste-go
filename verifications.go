package posthaste

import (
	"context"
	"net/http"
)

// VerificationsService sends one-time codes and checks them.
//
// Two calls: Start mails a code and returns the handle, Check says whether the
// code typed back was the right one.
//
// THE SHAPE TO NOTICE: Check does NOT return an error for a wrong code. It
// returns a result with Status "pending" and the attempts left, because a
// mistyped digit is the most common outcome in the product and this client
// returns an error for every 4xx — so an error there would put the happy path
// behind an err check that means "they typed it wrong". It DOES return an error
// for a 409, which means terminal: expired, cancelled, already used, or out of
// attempts. That is genuinely a different branch, and the only way forward is a
// new verification.
type VerificationsService struct{ http *httpClient }

// StartVerification is the request. From must be a domain the account has
// verified: a code carries a brand claim, so it goes out under the customer's
// own name or not at all.
type StartVerification struct {
	// To is where the code goes. Stored only as a keyed digest, never in the clear.
	To string `json:"to"`
	// From must be a verified sending domain on the account.
	From string `json:"from"`
	// CodeLength is 4 to 8, overriding the account default for this call. Zero
	// means "use the account's setting", which itself defaults to 6.
	//
	// Before reaching for 4: the attack budget on one address is about 4,200
	// guesses a week, which breaks a four-digit code roughly 42% of the time. It
	// is an option only because three exhausted verifications lock a destination
	// for an hour.
	CodeLength int               `json:"codeLength,omitempty"`
	Stream     string            `json:"stream,omitempty"`
	Tags       []string          `json:"tags,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	// IdempotencyKey makes a retry safe.
	//
	// It also decides whether THIS CLIENT retries the request at all — see
	// Start. A replay is answered from the stored row and does not mail a
	// second code, which matters more here than anywhere else: a second code
	// supersedes the first, so it would invalidate the one the user is at that
	// moment typing in.
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
}

// Start mints a code, mails it, and returns the handle to check it against.
//
// Hold the returned ID. A verification is addressed by it and never by
// recipient — an endpoint keyed on the address would answer questions about
// addresses the caller was never given, and would make "wrong code" and "no
// pending verification for this address" impossible to tell apart.
//
// RETRIED ONLY WHEN IdempotencyKey IS SET. Without one, a retry after a
// timeout mails a second code that supersedes the first, leaving the user
// typing a code this client's own retry has just killed.
func (s *VerificationsService) Start(
	ctx context.Context,
	params StartVerification,
	opts *RequestOptions,
) (*Verification, error) {
	out := &Verification{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/verifications",
		body:       params,
		idempotent: params.IdempotencyKey != "",
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Check asks whether that was the code.
//
// code is a STRING. As an integer, "012345" becomes 12345, the digest stops
// matching, and one caller in ten can never verify anybody — while every test
// written with a code starting 1-9 passes.
//
// NEVER RETRIED. A check consumes an attempt whether or not the response
// reaches us, so an automatic retry would spend the user's guesses on their
// behalf: a flaky connection would close a verification they never got wrong.
//
// Running out of attempts BURNS the code — the correct one stops working too,
// which is what makes the cap a protection rather than a tally.
func (s *VerificationsService) Check(
	ctx context.Context,
	verificationID string,
	code string,
	opts *RequestOptions,
) (*VerificationCheck, error) {
	out := &VerificationCheck{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/verifications/" + pathSegment(verificationID) + "/check",
		body:       map[string]string{"code": code},
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Resend mails a FRESH code.
//
// Not the same one: only a digest of it is stored. The new code inherits the
// original deadline and the original attempt budget, so a resend is neither a
// way to hold a verification open forever nor a way to buy five more guesses.
//
// to is required. It is matched against the stored digest, so an id on its own
// — even a leaked one — can never redirect somebody's code to a new mailbox.
func (s *VerificationsService) Resend(
	ctx context.Context,
	verificationID string,
	to string,
	opts *RequestOptions,
) (*Verification, error) {
	out := &Verification{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/verifications/" + pathSegment(verificationID) + "/resend",
		body:       map[string]string{"to": to},
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Cancel closes a pending verification.
//
// Retried freely: cancelling twice is a 200, because this is the call most
// likely to be repeated after a timeout and the state asked for already holds.
// Cancelling one that finished some other way is a 409 — there it was used.
func (s *VerificationsService) Cancel(
	ctx context.Context,
	verificationID string,
	opts *RequestOptions,
) (*VerificationStatus, error) {
	out := &VerificationStatus{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/verifications/" + pathSegment(verificationID) + "/cancel",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Get reads where a verification got to.
//
// Verifications are kept for 48 hours after they finish and then purged — the
// row holds a credential digest and nothing needs it after a day. This returns
// a 404 for anything older, by contract rather than by accident.
func (s *VerificationsService) Get(
	ctx context.Context,
	verificationID string,
	opts *RequestOptions,
) (*VerificationStatus, error) {
	out := &VerificationStatus{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/verifications/" + pathSegment(verificationID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Settings reports the name and logo applied to every code.
func (s *VerificationsService) Settings(
	ctx context.Context,
	opts *RequestOptions,
) (*VerificationSettings, error) {
	out := &VerificationSettings{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/verifications/settings",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateVerificationSettings sets the branding.
//
// A NIL POINTER LEAVES A FIELD ALONE; A POINTER TO THE ZERO VALUE CLEARS IT.
// The two are different on purpose — collapsing them would make "remove my
// logo" inexpressible, and would mean fixing a typo in a brand name silently
// dropped the logo.
type UpdateVerificationSettings struct {
	BrandName *string `json:"brandName,omitempty"`
	// CodeLength is the account default, 4 to 8. Nil leaves it alone.
	CodeLength *int `json:"codeLength,omitempty"`
	// Logo carries base64 image bytes — PNG, JPEG or WebP, up to 512 KB. The
	// format is decided by reading the bytes, so SVG is refused however it is
	// declared: it can carry script, and the file is served from our domain to
	// the customer's recipients.
	Logo *VerificationLogo `json:"logo,omitempty"`
	// ClearLogo removes the logo. Separate from Logo because a nil Logo means
	// "leave it alone" and JSON has no third state for a pointer field.
	ClearLogo bool `json:"-"`
}

// VerificationLogo is base64 image bytes.
type VerificationLogo struct {
	Data string `json:"data"`
}

// UpdateSettings writes the branding.
//
// Design for the logo to be BLOCKED. Most mail clients block images by default,
// so the brand name is rendered as text and the logo carries that name as its
// alt text; a logo with no name set is dropped rather than shown as an
// unlabelled broken image.
func (s *VerificationsService) UpdateSettings(
	ctx context.Context,
	params UpdateVerificationSettings,
	opts *RequestOptions,
) (*VerificationSettings, error) {
	// `omitempty` cannot express "send an explicit null", so the body is built
	// as a map. A struct alone would make clearing a logo impossible.
	body := map[string]any{}
	if params.BrandName != nil {
		body["brandName"] = *params.BrandName
	}
	if params.CodeLength != nil {
		body["codeLength"] = *params.CodeLength
	}
	if params.ClearLogo {
		body["logo"] = nil
	} else if params.Logo != nil {
		body["logo"] = params.Logo
	}

	out := &VerificationSettings{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPut,
		path:       "/v1/verifications/settings",
		body:       body,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}
