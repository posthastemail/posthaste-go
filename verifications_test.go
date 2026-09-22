package posthaste

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// The Verify service, at the wire.
//
// Two properties matter more than the URLs, and both are about RETRIES — this
// client retries on its own, so "is this request safe to repeat" is a decision
// the SDK makes for the caller and can be wrong about:
//
//	A CHECK MUST NEVER BE RETRIED. It consumes an attempt whether or not the
//	response arrives, so a retry spends somebody's guesses for them.
//
//	A START IS RETRIED ONLY WITH AN IDEMPOTENCY KEY, because a second code
//	SUPERSEDES the first: the retry would invalidate the code the user is at
//	that moment typing in, and nothing would report an error.

func TestStartPostsTheAddressAndSender(t *testing.T) {
	s := jsonStub(t, 201, `{"id":"ver_x","status":"pending","attemptsRemaining":5}`)
	client, _ := newTestClient(t, s)

	got, err := client.Verifications.Start(context.Background(), StartVerification{
		To:   "user@example.test",
		From: "security@acme.test",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "ver_x" || got.AttemptsRemaining != 5 {
		t.Fatalf("Start() = %+v", got)
	}

	req := s.at(0)
	if req.Method != http.MethodPost || req.Path != "/v1/verifications" {
		t.Fatalf("sent %s %s", req.Method, req.Path)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
		t.Fatal(err)
	}
	if body["to"] != "user@example.test" || body["from"] != "security@acme.test" {
		t.Fatalf("body = %v", body)
	}
	// Zero-valued optionals must not reach the wire as 0 — a codeLength of 0
	// would be rejected, and the caller never asked for one.
	if _, ok := body["codeLength"]; ok {
		t.Fatalf("codeLength was sent unasked: %v", body)
	}
}

func TestStartIsNotRetriedWithoutAnIdempotencyKey(t *testing.T) {
	// The failure this prevents: a 500 arrives, the client helpfully retries,
	// and the second start supersedes the first code — so the user is typing a
	// code our own retry has just killed.
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ver_x"}`))
	})
	client, _ := newTestClient(t, s)

	if _, err := client.Verifications.Start(context.Background(), StartVerification{
		To: "user@example.test", From: "a@acme.test",
	}, nil); err == nil {
		t.Fatal("Start() succeeded through a retry it should not have made")
	}
	if s.count() != 1 {
		t.Fatalf("sent %d requests, want 1", s.count())
	}
}

func TestStartIsRetriedWhenTheCallerMadeItSafe(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ver_x"}`))
	})
	client, _ := newTestClient(t, s)

	got, err := client.Verifications.Start(context.Background(), StartVerification{
		To: "user@example.test", From: "a@acme.test", IdempotencyKey: "signup-42",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "ver_x" || s.count() != 2 {
		t.Fatalf("got %+v after %d requests", got, s.count())
	}
}

func TestCheckSendsTheCodeAsAString(t *testing.T) {
	// As a number, "012345" becomes 12345, the digest stops matching, and one
	// caller in ten can never verify anybody — while every test written with a
	// code starting 1-9 passes.
	s := jsonStub(t, 200, `{"id":"ver_x","status":"approved"}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Verifications.Check(context.Background(), "ver_x", "012345", nil); err != nil {
		t.Fatal(err)
	}
	req := s.at(0)
	if req.Path != "/v1/verifications/ver_x/check" {
		t.Fatalf("sent to %s", req.Path)
	}
	if !strings.Contains(req.Body, `"012345"`) {
		t.Fatalf("body = %s", req.Body)
	}
}

func TestAWrongCodeIsNotAnError(t *testing.T) {
	// The contract this SDK exists to keep pleasant: a wrong code is a 200 with
	// `pending`, so the most common outcome in the product does not arrive as
	// an error and does not put the happy path behind an err check.
	s := jsonStub(t, 200, `{"id":"ver_x","status":"pending","attemptsRemaining":4}`)
	client, _ := newTestClient(t, s)

	got, err := client.Verifications.Check(context.Background(), "ver_x", "000000", nil)
	if err != nil {
		t.Fatalf("a wrong code returned an error: %v", err)
	}
	if got.Status != "pending" || got.AttemptsRemaining != 4 {
		t.Fatalf("Check() = %+v", got)
	}
}

func TestATerminalConflictIsAnError(t *testing.T) {
	s := jsonStub(t, 409, `{"error":{"type":"verification_max_attempts","message":"closed"}}`)
	client, _ := newTestClient(t, s)

	_, err := client.Verifications.Check(context.Background(), "ver_x", "000000", nil)
	if err == nil {
		t.Fatal("a terminal 409 returned no error")
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Type != "verification_max_attempts" {
		t.Fatalf("err = %v", err)
	}
}

func TestACheckIsNeverRetried(t *testing.T) {
	// The sharpest of the three: an attempt is consumed server-side whether or
	// not the response reaches us, so a retry on a timeout would close a
	// verification the person never got wrong.
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ver_x","status":"approved"}`))
	})
	client, _ := newTestClient(t, s)

	if _, err := client.Verifications.Check(context.Background(), "ver_x", "318204", nil); err == nil {
		t.Fatal("Check() succeeded through a retry it should not have made")
	}
	if s.count() != 1 {
		t.Fatalf("sent %d requests, want 1", s.count())
	}
}

func TestResendSendsTheAddress(t *testing.T) {
	s := jsonStub(t, 200, `{"id":"ver_x","status":"pending"}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Verifications.Resend(context.Background(), "ver_x", "user@example.test", nil); err != nil {
		t.Fatal(err)
	}
	req := s.at(0)
	if req.Path != "/v1/verifications/ver_x/resend" {
		t.Fatalf("sent to %s", req.Path)
	}
	if !strings.Contains(req.Body, "user@example.test") {
		t.Fatalf("body = %s", req.Body)
	}
}

func TestCancelIsRetriedBecauseCancellingTwiceIsFine(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"ver_x","status":"canceled"}`))
	})
	client, _ := newTestClient(t, s)

	got, err := client.Verifications.Cancel(context.Background(), "ver_x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "canceled" || s.count() != 2 {
		t.Fatalf("got %+v after %d requests", got, s.count())
	}
}

func TestAnIDIsEscapedRatherThanPastedIntoThePath(t *testing.T) {
	s := jsonStub(t, 200, `{}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Verifications.Get(context.Background(), "ver_x/../../admin", nil); err != nil {
		t.Fatal(err)
	}
	if got := s.at(0).Path; got == "/v1/admin" {
		t.Fatalf("an id escaped its segment and reached %s", got)
	}
}

func TestSettingsDistinguishLeaveAloneFromClear(t *testing.T) {
	// Collapsing the two would make "remove my logo" inexpressible, and would
	// mean fixing a typo in a brand name silently dropped the logo.
	s := jsonStub(t, 200, `{"brandName":"Acme","logoUrl":null}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Verifications.UpdateSettings(context.Background(),
		UpdateVerificationSettings{BrandName: ptr("Acme")}, nil); err != nil {
		t.Fatal(err)
	}
	if body := s.at(0).Body; !strings.Contains(body, `"brandName":"Acme"`) ||
		strings.Contains(body, "logo") {
		t.Fatalf("naming the brand touched the logo: %s", body)
	}

	if _, err := client.Verifications.UpdateSettings(context.Background(),
		UpdateVerificationSettings{ClearLogo: true}, nil); err != nil {
		t.Fatal(err)
	}
	if body := s.at(1).Body; !strings.Contains(body, `"logo":null`) {
		t.Fatalf("clearing the logo sent %s", body)
	}
	if s.at(1).Method != http.MethodPut {
		t.Fatalf("settings were written with %s", s.at(1).Method)
	}
}

// ---------------------------------------------------------------------------
// Address checks
// ---------------------------------------------------------------------------

func TestAddressCheckIsPostedNotQueried(t *testing.T) {
	// An address in a URL is personal data in every access log between the
	// caller and us.
	s := jsonStub(t, 200, `{"address":"sam@example.test","verdict":"deliverable"}`)
	client, _ := newTestClient(t, s)

	got, err := client.Addresses.Check(context.Background(), "sam@example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Verdict != "deliverable" {
		t.Fatalf("Check() = %+v", got)
	}
	req := s.at(0)
	if req.Method != http.MethodPost || req.Path != "/v1/address-checks" {
		t.Fatalf("sent %s %s", req.Method, req.Path)
	}
	if !strings.Contains(req.Body, `"address":"sam@example.test"`) {
		t.Fatalf("body = %s", req.Body)
	}
}

func TestAddressBatchIsOneRequest(t *testing.T) {
	// One request is what makes the server-side dedupe by domain possible.
	s := jsonStub(t, 200, `{"data":[],"summary":{}}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Addresses.CheckMany(context.Background(),
		[]string{"a@example.test", "b@example.test"}, nil); err != nil {
		t.Fatal(err)
	}
	if s.count() != 1 {
		t.Fatalf("sent %d requests, want 1", s.count())
	}
	if !strings.Contains(s.at(0).Body, `"addresses":["a@example.test","b@example.test"]`) {
		t.Fatalf("body = %s", s.at(0).Body)
	}
}

func TestUnknownIsAResultNotAnError(t *testing.T) {
	// `unknown` means DNS did not answer. Returning an error would invite a
	// caller to treat it as a bad address, which is the one thing it never means.
	s := jsonStub(t, 200, `{"address":"sam@example.test","verdict":"unknown","retryable":true}`)
	client, _ := newTestClient(t, s)

	got, err := client.Addresses.Check(context.Background(), "sam@example.test", nil)
	if err != nil {
		t.Fatalf("an unknown verdict returned an error: %v", err)
	}
	if got.Verdict != "unknown" || !got.Retryable {
		t.Fatalf("Check() = %+v", got)
	}
}
