// The documented samples, as compiled code.
//
// Every block here is the code a reader is shown in README.md and on
// posthastemail.dev/docs/go. Written as Go examples rather than as fenced
// markdown alone, they are COMPILED by `go test` and rendered on pkg.go.dev, so
// a rename or a signature change breaks the build instead of leaving a snippet
// that quietly stops working — which is the usual fate of documentation code.
//
// They are deliberately in `package posthaste_test`, not `package posthaste`:
// an example that could reach an unexported identifier would compile while the
// same code in a customer's project did not.
//
// None of them has an "Output:" comment, so `go test` compiles them and does
// not run them. Nothing here opens a socket or sends mail.
package posthaste_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	posthaste "github.com/posthastemail/posthaste-go"
)

// Stand-ins for the caller's own code. Named for what a reader's function would
// do, so the examples read as they do in the docs.
func record(...any)                   {}
func suppress(string)                 {}
func drop(*posthaste.SuppressionInfo) {}
func show([]posthaste.LintFinding)    {}
func retryAfter(time.Duration)        {}
func alertOps(error)                  {}
func askThemToPublishTheDKIMRecord()  {}
func enqueue(string, any)             {}

// Six lines to a sent email, which is the bar the ticket set.
func Example() {
	ph, err := posthaste.New(os.Getenv("POSTHASTE_API_KEY"))
	if err != nil {
		log.Fatal(err)
	}

	sent, err := ph.Emails.Send(context.Background(), &posthaste.SendEmailParams{
		From:           "Acme <billing@acme.example>",
		To:             []string{"customer@example.com"},
		Subject:        "Your receipt",
		HTML:           "<p>Thanks for your order.</p>",
		Text:           "Thanks for your order.",
		IdempotencyKey: "receipt-4471",
	}, nil)
	if err != nil {
		log.Fatal(err)
	}

	log.Println(sent.ID)        // msg_AZLm3kQ8T2Sf9pXbNc7HrQ
	log.Println(sent.Status)    // "queued" | "duplicate"
	log.Println(sent.Duplicate) // false — a new send, not an idempotency replay
}

func ExampleNew() {
	ph, err := posthaste.New(
		os.Getenv("POSTHASTE_API_KEY"),                         // required
		posthaste.WithBaseURL("https://api.posthastemail.dev"), // the default
		posthaste.WithTimeout(30*time.Second),                  // per ATTEMPT, not per call
		posthaste.WithMaxRetries(2),                            // retries after the first attempt
		posthaste.WithMaxRetryDelay(time.Minute),               // longest Retry-After it will sit through
		posthaste.WithHeader("X-Trace-Id", "trace-1"),          // added to every request
	)
	if err != nil {
		log.Fatal(err)
	}
	record(ph.BaseURL())
}

// Self-hosting: point the client at your own deployment.
func ExampleWithBaseURL() {
	ph, err := posthaste.New(
		os.Getenv("POSTHASTE_API_KEY"),
		posthaste.WithBaseURL("https://mail.internal.example/api"),
	)
	if err != nil {
		log.Fatal(err)
	}
	record(ph.BaseURL())
}

// Behind a corporate proxy, with your own pool settings.
//
// The client is copied and the copy's CheckRedirect is replaced, so a redirect
// can never re-send the bearer token to whatever host the Location names. Your
// own client value is not mutated.
func ExampleWithHTTPClient() {
	ph, err := posthaste.New(os.Getenv("POSTHASTE_API_KEY"), posthaste.WithHTTPClient(&http.Client{
		Transport: &http.Transport{MaxIdleConnsPerHost: 32},
	}))
	if err != nil {
		log.Fatal(err)
	}
	record(ph.BaseURL())
}

// Branch on the class, never on the status: four different refusals arrive as
// 429, and ErrRateLimited and ErrQuotaExhausted are disjoint on purpose.
func ExampleError() {
	var ph *posthaste.Client
	var params *posthaste.SendEmailParams

	sent, err := ph.Emails.Send(context.Background(), params, nil)

	var phErr *posthaste.Error
	switch {
	case err == nil:
		record(sent.ID)

	case errors.Is(err, posthaste.ErrSuppressed):
		errors.As(err, &phErr)
		// Permanent. Reason is hard_bounce | complaint | spam_trap | manual
		// | unsubscribe.
		drop(phErr.Suppression())

	case errors.Is(err, posthaste.ErrDomainNotVerified):
		askThemToPublishTheDKIMRecord()

	case errors.Is(err, posthaste.ErrContentBlocked):
		errors.As(err, &phErr)
		// LintCheck names the check; LintFindings is the whole report, warnings
		// included, so one fix pass can address everything.
		show(phErr.LintFindings())

	case errors.Is(err, posthaste.ErrRateLimited):
		errors.As(err, &phErr)
		// Transient, measured in seconds. platform_paused is the platform's own
		// daily ceiling, not this account's — no plan change touches it.
		retryAfter(phErr.RetryAfter)

	case errors.Is(err, posthaste.ErrQuotaExhausted):
		// Hours or days away. Not a retry — an alert.
		alertOps(err)

	default:
		errors.As(err, &phErr)
		log.Printf("posthaste refused: %d %s", phErr.Status, phErr.Type)
	}
}

func ExampleMessagesService_List() {
	var ph *posthaste.Client
	ctx := context.Background()

	page, err := ph.Messages.List(ctx, &posthaste.ListMessagesParams{
		Limit:  50,
		Status: "bounced",
	}, nil)
	if err != nil {
		log.Fatal(err)
	}

	record(page.Data)       // []posthaste.MessageSummary
	record(page.HasMore)    // bool
	record(page.NextCursor) // *string — pass as Before on the next request
}

// Every page, as an ordinary for loop. Breaking out stops fetching.
func ExampleMessagesService_All() {
	var ph *posthaste.Client
	ctx := context.Background()

	for message, err := range ph.Messages.All(ctx, &posthaste.ListMessagesParams{
		Status: "bounced",
	}, nil) {
		if err != nil {
			// Yielded, not swallowed: never mistake "we stopped" for "that was
			// all of them".
			log.Fatal(err)
		}
		suppress(message.To)
	}
}

func ExampleMessagesService_ListAll() {
	var ph *posthaste.Client
	ctx := context.Background()

	recent, err := ph.Messages.ListAll(ctx, nil, 500, nil)
	if err != nil {
		log.Fatal(err)
	}
	record(recent)
}

// Every list has the same three, including the ones that send no hasMore at all
// — domains, webhooks, API keys and invoices. This is all sixty invoices, not
// the first fifty.
func ExampleBillingService_ListAllInvoices() {
	var ph *posthaste.Client
	ctx := context.Background()

	invoices, err := ph.Billing.ListAllInvoices(ctx, nil, posthaste.DefaultMaxItems, nil)
	if err != nil {
		log.Fatal(err)
	}
	record(invoices)
}

// Billing history is the odd one out: it pages FORWARD from a sequence number
// in `after`, oldest first. Hence the different name — the helper knows.
func ExampleBillingService_AllHistory() {
	var ph *posthaste.Client
	ctx := context.Background()

	for event, err := range ph.Billing.AllHistory(ctx, nil, nil) {
		if err != nil {
			log.Fatal(err)
		}
		record(event.Seq, event.Type)
	}
}

func ExampleVerifyWebhook() {
	handler := func(w http.ResponseWriter, r *http.Request) {
		// THE RAW BYTES. json.NewDecoder(r.Body) would hand you an object, and
		// the signature covers the bytes we sent — not the object they decode
		// to. Any framework helper that binds the body for you consumes the
		// stream too, so read the bytes first and decode from them.
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		ok, reason := posthaste.VerifyWebhook(
			raw,
			r.Header.Get(posthaste.SignatureHeader),
			os.Getenv("POSTHASTE_WEBHOOK_SECRET"),
			nil,
		)
		if !ok {
			// malformed_header | unsupported_version | timestamp_too_old
			// | timestamp_in_future | signature_mismatch
			log.Printf("rejected webhook: %s", reason)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		var event posthaste.WebhookEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		// Deduplicate on the delivery id — a retry is not a second event.
		enqueue(r.Header.Get(posthaste.DeliveryIDHeader), event)

		// Acknowledge fast; do the work elsewhere. We time out after 10 seconds.
		w.WriteHeader(http.StatusNoContent)
	}
	record(handler)
}

// Verify and decode in one step, for the common case where a bad delivery just
// gets a 400.
func ExampleParseWebhookEvent() {
	handler := func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		event, err := posthaste.ParseWebhookEvent(
			raw,
			r.Header.Get(posthaste.SignatureHeader),
			os.Getenv("POSTHASTE_WEBHOOK_SECRET"),
			nil,
		)
		if err != nil {
			// The error names the reason.
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		enqueue(r.Header.Get(posthaste.DeliveryIDHeader), event)
		w.WriteHeader(http.StatusNoContent)
	}
	record(handler)
}
