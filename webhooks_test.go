package posthaste

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// The fixtures are produced by the REAL TypeScript signer,
// packages/core/src/webhook-signature.ts — the implementation that signs live
// deliveries — via packages/sdk-python/scripts/generate-webhook-fixtures.ts.
//
// WHY THIS MATTERS MORE THAN IT LOOKS. webhooks.go is a reimplementation of the
// scheme, not a binding to it: a Go package cannot import a TypeScript workspace
// module. So a test that signed with this package and then verified with this
// package would prove only that the file agrees with itself. It would pass just
// as happily if BOTH halves were wrong, and the one case a customer actually
// cares about — verifying a genuine delivery from our webhook worker — is
// precisely the case it would not cover.
//
// The file is READ from the Python SDK rather than copied here. One set of
// fixtures, one regeneration command, and no way for two checked-in copies to
// drift apart while both look authoritative.
/*
 * VENDORED into testdata, not read across the monorepo.
 *
 * This pointed at ../sdk-python/tests/fixtures/…, which works here and breaks
 * the moment the module is mirrored to its own public repository — and a Go
 * module has to be mirrored, because `go get` fetches the VCS URL and this
 * monorepo is private. A test that only passes in one checkout is a test that
 * fails for the first outside contributor.
 *
 * `TestFixturesHaveNotDriftedFromTheSource` below keeps the copy honest while
 * both files exist.
 */
const fixturesPath = "testdata/webhook_signatures.json"

// The path the fixtures are generated at, present only in the monorepo.
const sourceFixturesPath = "../sdk-python/tests/fixtures/webhook_signatures.json"

type webhookFixture struct {
	Name      string `json:"name"`
	Note      string `json:"note"`
	Secret    string `json:"secret"`
	Timestamp int64  `json:"timestamp"`
	Body      string `json:"body"`
	Header    string `json:"header"`
}

func loadFixtures(t *testing.T) []webhookFixture {
	t.Helper()
	raw, err := os.ReadFile(fixturesPath)
	if err != nil {
		t.Fatalf("could not read the TypeScript-generated fixtures at %s: %v\n"+
			"Regenerate with: pnpm exec tsx packages/sdk-python/scripts/generate-webhook-fixtures.ts",
			fixturesPath, err)
	}
	var file struct {
		SignedBy string           `json:"_signedBy"`
		Fixtures []webhookFixture `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("the fixture file is not JSON: %v", err)
	}
	if len(file.Fixtures) == 0 {
		t.Fatal("the fixture file has no fixtures; this test would pass vacuously")
	}
	// The provenance claim is part of what the test asserts: if somebody ever
	// regenerates these from a Go signer, this is where it is caught.
	if !strings.Contains(file.SignedBy, "packages/core/src/webhook-signature.ts") {
		t.Fatalf("_signedBy = %q — these fixtures did not come from the live signer", file.SignedBy)
	}
	return file.Fixtures
}

func TestVerifiesSignaturesFromTheRealTypeScriptSigner(t *testing.T) {
	fixtures := loadFixtures(t)

	var checked int
	for _, fixture := range fixtures {
		if fixture.Name == "wrong_secret" {
			continue // asserted below, where failing is the pass condition
		}
		t.Run(fixture.Name, func(t *testing.T) {
			// Verify AS AT the moment the fixture was signed, so a checked-in
			// timestamp does not make the whole suite fail on a future date.
			at := time.Unix(fixture.Timestamp, 0)
			valid, reason := VerifyWebhook([]byte(fixture.Body), fixture.Header, fixture.Secret,
				&VerifyOptions{Now: at})
			if !valid {
				t.Fatalf("a genuine delivery was rejected as %q\n  note: %s\n  header: %s",
					reason, fixture.Note, fixture.Header)
			}
			if reason != "" {
				t.Fatalf("a valid result carried a reason: %q", reason)
			}
		})
		checked++
	}

	// Five of the six: an ordinary event, non-ASCII plus an emoji outside the
	// BMP, an embedded </script> with a lone backslash, a body whose whitespace
	// and key order would not survive a JSON round trip, and an empty body.
	if checked < 5 {
		t.Fatalf("only %d genuine fixtures were checked", checked)
	}
}

func TestAForgerySignedWithAnotherSecretIsRejected(t *testing.T) {
	var found bool
	for _, fixture := range loadFixtures(t) {
		if fixture.Name != "wrong_secret" {
			continue
		}
		found = true
		valid, reason := VerifyWebhook([]byte(fixture.Body), fixture.Header, fixture.Secret,
			&VerifyOptions{Now: time.Unix(fixture.Timestamp, 0)})
		if valid {
			t.Fatal("a payload signed with a different secret verified — this is the forgery case")
		}
		if reason != FailureSignatureMismatch {
			t.Fatalf("reason = %q, want %q", reason, FailureSignatureMismatch)
		}
	}
	if !found {
		t.Fatal("the wrong_secret fixture is missing")
	}
}

func TestAReserialisedBodyNeverVerifies(t *testing.T) {
	// The single most common reason verification "mysteriously" fails, and no
	// amount of correct key handling rescues it. The fixture is chosen for
	// exactly this: two spaces, a trailing newline, and keys in an order no
	// marshaller would reproduce.
	for _, fixture := range loadFixtures(t) {
		if fixture.Name != "reserialisation_trap" {
			continue
		}
		var decoded any
		if err := json.Unmarshal([]byte(fixture.Body), &decoded); err != nil {
			t.Fatal(err)
		}
		reserialised, err := json.Marshal(decoded)
		if err != nil {
			t.Fatal(err)
		}
		if string(reserialised) == fixture.Body {
			t.Skip("this Go version round-trips the fixture byte for byte; the trap needs a new body")
		}

		valid, reason := VerifyWebhook(reserialised, fixture.Header, fixture.Secret,
			&VerifyOptions{Now: time.Unix(fixture.Timestamp, 0)})
		if valid {
			t.Fatal("a parsed-then-re-serialised body verified; the signature covers the BYTES")
		}
		if reason != FailureSignatureMismatch {
			t.Fatalf("reason = %q", reason)
		}
		// And the raw bytes still do verify, so the test is about the
		// re-serialisation and not about a broken fixture.
		if ok, _ := VerifyWebhook([]byte(fixture.Body), fixture.Header, fixture.Secret,
			&VerifyOptions{Now: time.Unix(fixture.Timestamp, 0)}); !ok {
			t.Fatal("the raw fixture body does not verify either")
		}
		return
	}
	t.Fatal("the reserialisation_trap fixture is missing")
}

func TestTimestampToleranceRejectsStaleAndFutureDeliveries(t *testing.T) {
	fixture := loadFixtures(t)[0]
	signedAt := time.Unix(fixture.Timestamp, 0)

	cases := []struct {
		name string
		now  time.Time
		want VerifyFailure
	}{
		{"just inside the window", signedAt.Add(4 * time.Minute), ""},
		{"stale", signedAt.Add(6 * time.Minute), FailureTimestampTooOld},
		// A signature dated an hour ahead is not clock skew to be generous
		// about; it is an attacker buying an hour-long replay window with a
		// request you would otherwise accept the whole time.
		{"from the future", signedAt.Add(-time.Hour), FailureTimestampInFuture},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			valid, reason := VerifyWebhook([]byte(fixture.Body), fixture.Header, fixture.Secret,
				&VerifyOptions{Now: tc.now})
			if tc.want == "" {
				if !valid {
					t.Fatalf("rejected as %q", reason)
				}
				return
			}
			if valid {
				t.Fatal("accepted")
			}
			if reason != tc.want {
				t.Fatalf("reason = %q, want %q", reason, tc.want)
			}
		})
	}
}

func TestACustomToleranceIsHonoured(t *testing.T) {
	fixture := loadFixtures(t)[0]
	signedAt := time.Unix(fixture.Timestamp, 0)

	valid, _ := VerifyWebhook([]byte(fixture.Body), fixture.Header, fixture.Secret,
		&VerifyOptions{Now: signedAt.Add(30 * time.Minute), Tolerance: time.Hour})
	if !valid {
		t.Fatal("a widened tolerance was ignored")
	}
}

func TestMalformedHeaders(t *testing.T) {
	fixture := loadFixtures(t)[0]
	now := time.Unix(fixture.Timestamp, 0)

	cases := []struct {
		name   string
		header string
		want   VerifyFailure
	}{
		{"empty", "", FailureMalformedHeader},
		{"no timestamp", "v1=abc", FailureMalformedHeader},
		{"non-numeric timestamp", "t=yesterday,v1=abc", FailureMalformedHeader},
		{"timestamp only", "t=1760000000", FailureMalformedHeader},
		// A timestamp plus other fields but no v1: either a newer scheme we do
		// not implement or a truncated header. Worth telling apart.
		{"a scheme we do not implement", "t=1760000000,v2=abc", FailureUnsupportedVersion},
		{"garbage signature", "t=1760000000,v1=deadbeef", FailureSignatureMismatch},
		// Attacker-controlled input. A verifier that panicked or crashed on a
		// non-ASCII signature would turn a forgery into a 500 from the
		// customer's handler instead of a clean rejection.
		{"non-ASCII signature", "t=1760000000,v1=déadbeef", FailureSignatureMismatch},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			valid, reason := VerifyWebhook([]byte(fixture.Body), tc.header, fixture.Secret,
				&VerifyOptions{Now: now})
			if valid {
				t.Fatal("accepted")
			}
			if reason != tc.want {
				t.Fatalf("reason = %q, want %q", reason, tc.want)
			}
		})
	}
}

func TestTheHeaderIsParsedByKeyNotPositionally(t *testing.T) {
	// v1= is a version tag precisely so a v2= can be added beside it. A parser
	// that reads "the second comma-separated field" breaks the day the order
	// changes or a field is inserted.
	fixture := loadFixtures(t)[0]
	parts := strings.Split(fixture.Header, ",")
	if len(parts) != 2 {
		t.Fatalf("unexpected fixture header shape: %q", fixture.Header)
	}
	reordered := parts[1] + ",extra=1," + parts[0]

	valid, reason := VerifyWebhook([]byte(fixture.Body), reordered, fixture.Secret,
		&VerifyOptions{Now: time.Unix(fixture.Timestamp, 0)})
	if !valid {
		t.Fatalf("a reordered header was rejected as %q — the parser is positional", reason)
	}
}

func TestAnEmptySecretIsAMismatchNotACrash(t *testing.T) {
	fixture := loadFixtures(t)[0]
	valid, reason := VerifyWebhook([]byte(fixture.Body), fixture.Header, "",
		&VerifyOptions{Now: time.Unix(fixture.Timestamp, 0)})
	if valid {
		t.Fatal("an empty secret verified")
	}
	if reason != FailureSignatureMismatch {
		t.Fatalf("reason = %q", reason)
	}
}

func TestParseWebhookEventVerifiesAndDecodes(t *testing.T) {
	fixtures := loadFixtures(t)
	var delivered webhookFixture
	for _, f := range fixtures {
		if f.Name == "delivered" {
			delivered = f
		}
	}
	if delivered.Name == "" {
		t.Fatal("the delivered fixture is missing")
	}

	event, err := ParseWebhookEvent([]byte(delivered.Body), delivered.Header, delivered.Secret,
		&VerifyOptions{Now: time.Unix(delivered.Timestamp, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if event.Type != "delivered" || event.ID == "" {
		t.Fatalf("event = %+v", event)
	}

	// And a forgery gets an error rather than an event.
	_, err = ParseWebhookEvent([]byte(delivered.Body), "t=1760000000,v1=deadbeef", delivered.Secret,
		&VerifyOptions{Now: time.Unix(delivered.Timestamp, 0)})
	if err == nil {
		t.Fatal("ParseWebhookEvent accepted a forged signature")
	}
	if !strings.Contains(err.Error(), string(FailureSignatureMismatch)) {
		t.Fatalf("err = %v, want it to name the reason", err)
	}
}

func TestSignedTimestamp(t *testing.T) {
	at, ok := SignedTimestamp("t=1760000000,v1=abc")
	if !ok || at.Unix() != 1760000000 {
		t.Fatalf("SignedTimestamp = %v, %v", at, ok)
	}
	if _, ok := SignedTimestamp("v1=abc"); ok {
		t.Fatal("SignedTimestamp read a timestamp that is not there")
	}
}

func TestHeaderConstantsAreCanonicalSoHeaderGetFindsThem(t *testing.T) {
	// A caller reads these off an http.Header, which stores keys canonicalised.
	// A constant spelled "posthaste-signature" would look right, compile, and
	// return "" from Get on every real request — the worst kind of wrong.
	incoming := http.Header{}
	incoming.Set("posthaste-signature", "t=1,v1=abc")
	incoming.Set("POSTHASTE-DELIVERY-ID", "whd_1")
	incoming.Set("Posthaste-Attempt", "2")

	if got := incoming.Get(SignatureHeader); got != "t=1,v1=abc" {
		t.Fatalf("Get(SignatureHeader) = %q; the constant is not canonical", got)
	}
	if got := incoming.Get(DeliveryIDHeader); got != "whd_1" {
		t.Fatalf("Get(DeliveryIDHeader) = %q", got)
	}
	if got := incoming.Get(AttemptHeader); got != "2" {
		t.Fatalf("Get(AttemptHeader) = %q", got)
	}
	for _, name := range []string{SignatureHeader, DeliveryIDHeader, AttemptHeader} {
		if http.CanonicalHeaderKey(name) != name {
			t.Errorf("%q is not in canonical form", name)
		}
	}
}

// TestFixturesHaveNotDriftedFromTheSource guards the vendored copy.
//
// The fixtures are generated from the REAL TypeScript signer
// (packages/core/src/webhook-signature.ts) into the Python SDK's tree. This
// module keeps its own copy so it can stand alone once mirrored, and a copy is
// a thing that goes stale — so while the source is present, the two must be
// byte-identical.
//
// SKIPS when the source is absent, which is exactly the mirrored checkout:
// there is nothing to drift from there, and failing would make the public
// repository's suite red for a reason its readers cannot act on.
func TestFixturesHaveNotDriftedFromTheSource(t *testing.T) {
	source, err := os.ReadFile(sourceFixturesPath)
	if err != nil {
		t.Skip("source fixtures absent — this is the mirrored checkout, nothing to compare")
	}
	vendored, err := os.ReadFile(fixturesPath)
	if err != nil {
		t.Fatalf("vendored fixtures missing: %v", err)
	}
	if !bytes.Equal(source, vendored) {
		t.Fatalf("testdata/webhook_signatures.json has drifted from %s.\n"+
			"Regenerate with `pnpm exec tsx packages/sdk-python/scripts/generate-webhook-fixtures.ts` "+
			"and copy the result into packages/sdk-go/testdata/.", sourceFixturesPath)
	}
}
