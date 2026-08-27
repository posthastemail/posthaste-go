package posthaste

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A key is a bearer credential: whoever holds it can send mail from every
// verified domain on the account. It escapes through a %+v in a debug session
// pasted into a ticket, and through an error message that quoted the request —
// far more often than through a deliberate log line. These tests are the
// mechanical version of "do not do that".

func TestTheClientNeverPrintsTheKey(t *testing.T) {
	client, err := New(testKey, WithBaseURL("https://mail.internal.example"))
	if err != nil {
		t.Fatal(err)
	}

	for _, format := range []string{"%v", "%+v", "%s", "%#v"} {
		printed := fmt.Sprintf(format, client)
		if strings.Contains(printed, testKey) {
			t.Errorf("fmt.Sprintf(%q, client) leaked the key: %s", format, printed)
		}
	}

	// %v on the value, not the pointer, is the other way somebody prints a
	// client. Client holds only a pointer to the transport, whose own String
	// method redacts.
	printed := fmt.Sprintf("%v", *client.http)
	if strings.Contains(printed, testKey) {
		t.Errorf("printing the transport leaked the key: %s", printed)
	}
}

func TestTheKeyLabelKeepsThePrefixAndNothingElse(t *testing.T) {
	// The prefix is not secret — it is printed in the dashboard beside every key
	// — and it is the one piece that helps somebody staring at a 401 work out
	// that they pasted the test key into production. Deliberately NOT the usual
	// "last four characters": four characters of a token this size is not enough
	// to authenticate with, but it is enough to confirm a guess.
	if got := describeKey(testKey); got != "ph_test_"+redacted {
		t.Fatalf("describeKey = %q", got)
	}
	if got := describeKey("ph_live_abcdefghijklmnop"); got != "ph_live_"+redacted {
		t.Fatalf("describeKey = %q", got)
	}
	if got := describeKey("something-else"); got != redacted {
		t.Fatalf("describeKey = %q", got)
	}
	if strings.Contains(describeKey(testKey), testKey[8:12]) {
		t.Fatal("describeKey leaked characters of the key itself")
	}
}

func TestAServerThatEchoesTheKeyBackDoesNotGetItIntoAnErrorMessage(t *testing.T) {
	// Not hypothetical: an API that logs the failing Authorization header into
	// its 401 message is a real thing, and the SDK's error is what an error
	// reporter uploads to a third party.
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"type":"unauthorized","message":"the key ` + testKey + ` is revoked"}}`))
	})
	client, _ := newTestClient(t, s)

	_, err := client.Account.Me(context.Background(), nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatalf("the key survived into Error(): %s", err.Error())
	}
	if !strings.Contains(err.Error(), redacted) {
		t.Fatalf("nothing was redacted: %s", err.Error())
	}

	var phErr *Error
	if !errors.As(err, &phErr) {
		t.Fatal("errors.As failed")
	}
	if strings.Contains(phErr.Message, testKey) {
		t.Fatalf("Message leaked the key: %q", phErr.Message)
	}
	// Body deliberately keeps the server's bytes verbatim — that is what it is
	// for — which is exactly why Error() prints Message and never Body.
	if strings.Contains(fmt.Sprintf("%v", phErr), testKey) {
		t.Fatalf("formatting the error leaked the key: %v", phErr)
	}
}

func TestADifferentAccountsKeyEchoedBackIsAlsoRedacted(t *testing.T) {
	// The second redaction pass: anything key-shaped, wherever it turns up.
	// There is no client key to compare against here.
	other := "ph_live_someoneelses_key_9z8y7x6w"
	got := redact("upstream said: "+other, testKey)
	if strings.Contains(got, other) {
		t.Fatalf("redact left another account's key in place: %q", got)
	}
}

func TestATransportFailureQuotingTheURLIsRedacted(t *testing.T) {
	// A key in a query string would be a bug in this SDK — it never puts one
	// there — but a proxy wrapper or a caller-supplied base URL could, and the
	// error text comes from net/http, which quotes the URL.
	// A short timeout: some hosts blackhole port 1 rather than refusing, and a
	// redaction test has no business waiting out the 30-second default.
	client, err := New(testKey,
		WithBaseURL("http://127.0.0.1:1/"+testKey),
		WithMaxRetries(0),
		WithTimeout(250*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	_, callErr := client.Account.Me(context.Background(), nil)
	if callErr == nil {
		t.Fatal("want a connection error")
	}
	if strings.Contains(callErr.Error(), testKey) {
		t.Fatalf("a transport error quoted the credential: %s", callErr.Error())
	}
}

func TestNoExportedAccessorReturnsTheKey(t *testing.T) {
	// The structural half of the guarantee: there is nowhere to read it back
	// from, so no amount of well-meaning logging can reach it.
	client, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(client.BaseURL(), testKey) {
		t.Fatal("BaseURL returned the key")
	}
	// A compile-time fact stated as a test so it is not lost in review: Client's
	// only exported methods are BaseURL and String, and neither yields the key.
	// The transport field is unexported.
	if got := fmt.Sprint(client); strings.Contains(got, testKey) {
		t.Fatalf("Sprint(client) = %s", got)
	}
}

func TestRedactHandlesAnEmptyKey(t *testing.T) {
	if got := redact("nothing secret here", ""); got != "nothing secret here" {
		t.Fatalf("redact = %q", got)
	}
}
