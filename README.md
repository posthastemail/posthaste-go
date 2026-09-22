# posthaste-go

The official Go SDK for the [Posthaste](https://posthastemail.dev) transactional email API.

**No third-party dependencies.** `net/http` and `crypto/hmac`, nothing else — so it adds nothing to
your `go.sum` beyond itself, and brings no transitive supply chain for your security team to audit.

```bash
go get github.com/posthastemail/posthaste-go
```

Requires Go 1.23 or newer, for the range-over-func iterators the pagination helpers return.

---

## Quickstart

```go
package main

import (
	"context"
	"log"
	"os"

	posthaste "github.com/posthastemail/posthaste-go"
)

func main() {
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
```

`Status` tells you which kind of success this was. A new send answers `202` with
`status: "queued"`; a replay of the same `IdempotencyKey` answers `200` with `status: "duplicate"`
and the id of the message we accepted the first time. Both are success, and the SDK surfaces the
difference as `Duplicate` rather than hiding it — if you count, bill or log per send, that
distinction is the difference between an accurate number and a drifting one. It is read from the
**body**, not from the HTTP status, so a proxy that normalises a `202` to a `200` cannot change the
answer.

`IdempotencyKey` is a field in the JSON body, and the SDK maps it there. The `Idempotency-Key` HTTP
header is in the API's CORS allowlist but no handler reads it, so a client that sends the header and
not the field gets no idempotency at all and no warning that it has none. **This SDK never sends the
header.**

## Every method takes a context

`context.Context` is the first argument everywhere, and it bounds the whole call — including the
waits between retries. A cancelled context ends a retry backoff immediately rather than keeping a
dead request alive for up to eight seconds, which is the difference between a shutdown that drains
and one that hangs.

The last argument is always `*RequestOptions`, for per-call headers and a per-call timeout. `nil` is
the ordinary case.

## Configuring the client

```go
ph, err := posthaste.New(
	os.Getenv("POSTHASTE_API_KEY"),           // ph_live_… or ph_test_…
	posthaste.WithBaseURL("https://api.posthastemail.dev"), // the default
	posthaste.WithTimeout(30*time.Second),    // per ATTEMPT, not per call
	posthaste.WithMaxRetries(2),              // retries after the first attempt
	posthaste.WithMaxRetryDelay(time.Minute), // longest Retry-After it will sit through
	posthaste.WithHeader("X-Trace-Id", traceID),
	posthaste.WithHTTPClient(myClient),       // your own transport, pool or proxy
)
```

A key is server-side only: it carries no user identity and must never reach a browser. It carries
**scopes**, and a call that needs one the key does not hold returns an error matching
`ErrPermissionDenied` naming the missing scope.

A `*Client` is safe for concurrent use and is meant to be built once and shared — it holds an
`*http.Client`, whose connection pool is the thing you want reused.

**The key is never printed.** It is not in `fmt.Sprintf("%+v", ph)`, not in any error message, and
not in a formatted error chain — including when a server echoes it back inside a `401`. There is no
exported accessor that returns it. That matters more than it sounds: a credential escapes through a
debug print pasted into a ticket, and through an error an aggregator uploaded, far more often than
through a deliberate log line.

### Self-hosting

Point `WithBaseURL` at your own deployment. Trailing slashes are stripped.

```go
ph, err := posthaste.New(key, posthaste.WithBaseURL("https://mail.internal.example/api"))
```

### Bringing your own HTTP client

```go
ph, err := posthaste.New(key, posthaste.WithHTTPClient(&http.Client{
	Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
}))
```

The client you pass is **copied**, and the copy's `CheckRedirect` is replaced. Following a redirect
would re-send the `Authorization` header to whatever host the `Location` names, and a misconfigured
proxy, a hijacked DNS answer or a compromised edge could collect the API key with a single `302`.
Everything else about your client — transport, jar, timeout — is kept, and your own client value is
not mutated.

## Errors

Every failure is an `*Error`, including the ones that never reached a server. Classify with
`errors.Is` against the exported sentinels; recover the detail with `errors.As`.

```go
sent, err := ph.Emails.Send(ctx, params, nil)

var phErr *posthaste.Error
switch {
case err == nil:
	// ...

case errors.Is(err, posthaste.ErrSuppressed):
	errors.As(err, &phErr)
	// Permanent. Reason is hard_bounce | complaint | spam_trap | manual | unsubscribe.
	drop(phErr.Suppression())

case errors.Is(err, posthaste.ErrDomainNotVerified):
	askThemToPublishTheDKIMRecord()

case errors.Is(err, posthaste.ErrContentBlocked):
	errors.As(err, &phErr)
	// LintCheck() names the check; LintFindings() is the whole report, warnings
	// included, so one fix pass can address everything.
	show(phErr.LintFindings())

case errors.Is(err, posthaste.ErrRateLimited):
	errors.As(err, &phErr)
	// Transient, measured in seconds. Covers rate_limited (your request rate)
	// and platform_paused (our own daily send ceiling, which is not yours and
	// which no plan change touches).
	retryAfter(phErr.RetryAfter)

case errors.Is(err, posthaste.ErrQuotaExhausted):
	// Hours or days away. Not a retry — an alert.
	alertOps(err)

default:
	errors.As(err, &phErr)
	log.Printf("posthaste refused: %d %s", phErr.Status, phErr.Type)
}
```

**Branch on the class or the type, never on the status.** Four different refusals arrive as `429`.
`ErrRateLimited` and `ErrQuotaExhausted` are deliberately **disjoint** — no `errors.Is` check should
ever match one while meaning the other — because that confusion is exactly what makes a naive retry
loop hammer a wall for the rest of the month.

Every `*Error` carries `Status`, `Type`, `Message`, `Fields` when the server sent them, `RetryAfter`
when the server said, and `Body` for the extra keys a refusal carries.

| Sentinel                       | Covers                                                   |
| ------------------------------ | -------------------------------------------------------- |
| `ErrAuthentication`            | `unauthorized`, `unauthenticated`, `email_unverified`    |
| `ErrPermissionDenied`          | `forbidden` — a real key missing a scope                 |
| `ErrInvalidRequest`            | `invalid_request`; read `.Fields`                        |
| `ErrNotFound`                  | `not_found`                                              |
| `ErrConflict`                  | `conflict`, `address_taken`                              |
| `ErrUnprocessable`             | every other 422 — permanent, never retried               |
| `ErrSuppressed`                | `suppressed`; read `.Suppression()`                      |
| `ErrDomainNotVerified`         | `domain_not_verified`                                    |
| `ErrContentBlocked`            | `content_blocked`; read `.LintCheck()`/`.LintFindings()` |
| `ErrAttachment`                | the four attachment refusals                             |
| `ErrSchedule`                  | `schedule_too_far`, `not_scheduled`                      |
| `ErrTemplate` / `ErrStream`    | unknown or unusable template / stream                    |
| `ErrRateLimited`               | `rate_limited`, `platform_paused`                        |
| `ErrQuotaExhausted`            | `daily_limit_reached`, `monthly_limit_reached`           |
| `ErrServer`                    | 5xx                                                      |
| `ErrConnection` / `ErrTimeout` | never reached the server; `Status` is `0`                |
| `ErrPosthaste`                 | all of the above                                         |

The classes nest where the API's vocabulary does: a suppressed recipient matches **both**
`ErrSuppressed` and `ErrUnprocessable`, and a timeout matches both `ErrTimeout` and `ErrConnection`,
so a caller handling the general case does not have to enumerate every specific one.

A refusal reason added to the API after your SDK version still arrives as a classified error — the
class is chosen from the HTTP status when the `Type` is unrecognised, and the `Type` string itself is
preserved verbatim. An unhandled `500`, which does not use the error envelope, becomes an
`ErrServer` with the server's message intact rather than an unreadable one.

The transport error underneath a connection failure is available through `errors.Unwrap`, so
`errors.Is(err, context.Canceled)` and `errors.Is(err, context.DeadlineExceeded)` keep working
through the wrapper.

## Retries

The SDK retries `408`, `429` and `5xx`, and connection failures, with exponential backoff and full
jitter, honouring `Retry-After`. Two rules make that safe rather than merely automatic.

- **Quota is never retried in process.** `daily_limit_reached` and `monthly_limit_reached` return
  immediately with the wait attached, so you can queue, delay or alert instead of hammering a wall
  the calendar has to move before it opens.
- **Nothing is repeated that repeating could duplicate.** A send is retried _only_ when you supplied
  an `IdempotencyKey`; `Emails.SendBatch`, `Webhooks.Create`, `Streams.Create`, `Templates.Create`
  and `Templates.Update` are never retried. Reads, deletes, `Domains.Create` (a duplicate is a
  `409`) and `Suppressions.Create` (an upsert) are all safe, and are retried.

A `Retry-After` longer than `WithMaxRetryDelay` (60s by default) is honoured by **not** retrying: a
quota that frees at midnight is not something to block a request handler on, and sleeping through it
would look like a hang.

The timeout is **per attempt**, not per call — a call that retries twice may take longer than it.
The context is what bounds the whole call.

## Pagination

Every list on the API pages. `List` returns one page; `All` is a range-over-func iterator across
every page; `ListAll` drains it into a slice up to a ceiling you choose.

```go
// One page.
page, err := ph.Messages.List(ctx, &posthaste.ListMessagesParams{Limit: 50, Status: "bounced"}, nil)
page.Data        // []MessageSummary
page.HasMore
page.NextCursor  // pass as Before on the next request

// Every page, as an ordinary for loop. Breaking out stops fetching.
for message, err := range ph.Messages.All(ctx, &posthaste.ListMessagesParams{Status: "bounced"}, nil) {
	if err != nil {
		return err
	}
	suppress(message.To)
}

// Or into a slice, with a ceiling you choose.
recent, err := ph.Messages.ListAll(ctx, nil, 500, nil)

// Every list has the same three, including the ones that send no hasMore at all
// — domains, webhooks, API keys and invoices. This is all sixty invoices, not
// the first fifty.
invoices, err := ph.Billing.ListAllInvoices(ctx, nil, posthaste.DefaultMaxItems, nil)

// Billing history is the odd one out: it pages FORWARD from a sequence number in
// `after`, oldest first. Hence the different names — the helper knows.
for event, err := range ph.Billing.AllHistory(ctx, nil, nil) {
	if err != nil {
		return err
	}
	record(event.Seq, event.Type)
}
```

**Neither stopping rule is correct on its own, which is why the helper exists.** `for cursor != ""`
never terminates on the endpoints that return a non-null cursor on their last page: the loop asks
for the page after the last one, gets an empty page carrying the same cursor, and spins for ever
without erroring. And `if !page.HasMore { break }` stops after **one** page on `/v1/domains`,
`/v1/webhooks`, `/v1/api-keys`, `/v1/billing/invoices` and `/v1/billing/history`, because those send
no `hasMore` at all — the field decodes to Go's zero value, `false`, which looks exactly like "that
was everything". `All` consults both signals and treats each as authoritative only where the server
actually sends it.

An error inside the walk is **yielded**, not swallowed. A caller must never mistake "we stopped" for
"that was all of them", so `ListAll` returns the items it had gathered alongside the error rather
than pretending the short list is complete.

The ceiling on `ListAll` is not garnish. Draining an unbounded list into memory is how a convenience
helper becomes an incident on the one account with four million messages, so the caller chooses the
bound.

## Verifying webhooks

`VerifyWebhook` parses the signature header **by key** rather than positionally (`v1=` exists so a
`v2=` can be added beside it), compares in constant time, and rejects a timestamp more than 300
seconds old _or_ more than 300 seconds in the future — a future timestamp is not clock skew to be
generous about, it is an attacker buying an unlimited replay window.

```go
func handleWebhook(w http.ResponseWriter, r *http.Request) {
	// THE RAW BYTES. json.NewDecoder(r.Body) would hand you an object, and the
	// signature covers the bytes we sent — not the object they decode to.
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
```

`ParseWebhookEvent` verifies and decodes in one step, returning an error naming the reason, for the
common case where a bad delivery just gets a `400`. Use `VerifyWebhook` directly when you want to
branch on the reason.

**Verify over the raw bytes.** A body that has been decoded and re-encoded will never verify —
`json.Unmarshal` followed by `json.Marshal` is not a byte-level round trip, and the signature covers
the bytes we sent, not the object they decode to. This is the single most common reason verification
"mysteriously" fails, and no amount of correct key handling rescues it.

The signing secret is the one returned once when the endpoint was created. It is shown exactly once
and is not retrievable afterwards.

## Contacts and broadcasts

A broadcast is one message to every contact on a list — for **operational mail to your own users**
(outage notices, terms changes, release notes), never marketing. Every contact records where
permission to mail them came from (`Consent`), and a send skips anybody on the suppression list.

```go
ctx := context.Background()

// 1. A list, and your users on it. Up to 1,000 rows per import call, merged by address.
customers, err := ph.Lists.Create(ctx, posthaste.CreateListParams{Name: "Customers"}, nil)
if err != nil {
	return err
}

report, err := ph.Contacts.Import(ctx, posthaste.ImportContactsParams{
	Contacts: []posthaste.ImportContactRow{
		{Email: "ada@example.com", Name: "Ada", Fields: map[string]string{"plan": "pro"}},
		{Email: "grace@example.com", Name: "Grace"},
	},
	Consent: "customer",
	ListID:  customers.ID,
}, nil)
if err != nil {
	return err
}
// Bad rows come back by index rather than failing the batch; rows past your plan's limit are counted.
log.Println(report.Created, report.Updated, len(report.Invalid), report.OverLimit)

// 2. A draft. Nothing is sent yet. Merge {{name}}, {{email}} or any contact field.
draft, err := ph.Broadcasts.Create(ctx, posthaste.CreateBroadcastParams{
	Name:    "September outage notice",
	ListID:  customers.ID,
	From:    "Acme <status@example.com>",
	Subject: "We were down for 20 minutes",
	Text:    "Hi {{name}}, here is what happened.",
}, nil)
if err != nil {
	return err
}

// 3. Send it — now, or set ScheduledAt for later.
if _, err := ph.Broadcasts.Send(ctx, draft.ID, posthaste.SendBroadcastParams{}, nil); err != nil {
	return err
}

// 4. The mail goes out in the background. Poll for progress.
for {
	b, err := ph.Broadcasts.Get(ctx, draft.ID, nil)
	if err != nil {
		return err
	}
	log.Println(b.Status, b.Progress.Accepted, "/", b.Progress.Targeted, b.Delivery.Delivered)
	if b.Status != "scheduled" && b.Status != "sending" {
		break // "sent" — or "paused", with b.PauseReason saying why
	}
	time.Sleep(5 * time.Second)
}
```

`ListID` and `ListIDs` are the wire's `list` and `lists`. A broadcast paused for `high_bounce_rate`
or `high_complaint_rate` **cannot be resumed** (`ErrConflict`, type `quality_pause`): cancel it,
clean the list, and send a new one. An account's first broadcast to more than 1,000 people waits
with `ReviewState` `"pending"` until we have looked at it.

`Send` and `Resume` are **not** retried automatically and `Pause` and `Cancel` are. None of them can
send twice — the state change is guarded server-side — but a retried `Send` after a lost response
would come back `not_a_draft` and hide the success, so read `Get` instead.

## Every method

```text
Account.Me(ctx, opts)                             GET    /v1/me
Account.Verify(ctx, opts)                         GET    /v1/account/verify
Account.Usage(ctx, opts)                          GET    /v1/usage

Domains.Create(ctx, name, opts)                   POST   /v1/domains
Domains.List(ctx, params, opts)                   GET    /v1/domains
Domains.All(ctx, params, opts)                    GET    /v1/domains          (all pages)
Domains.ListAll(ctx, params, max, opts)           GET    /v1/domains          (all pages)
Domains.Verify(ctx, id, opts)                     POST   /v1/domains/:id/verify
Domains.Delete(ctx, id, opts)                     DELETE /v1/domains/:id
Domains.Setup(ctx, id, opts)                      GET    /v1/domains/:id/setup
Domains.ConnectCloudflare(ctx, id, params, opts)  POST   /v1/domains/:id/cloudflare
Domains.DisconnectCloudflare(ctx, opts)           DELETE /v1/account/cloudflare

Emails.Send(ctx, params, opts)                    POST   /v1/emails
Emails.SendBatch(ctx, messages, opts)             POST   /v1/emails/batch
Emails.CancelSchedule(ctx, id, opts)              DELETE /v1/emails/:id/schedule

Messages.List(ctx, params, opts)                  GET    /v1/messages
Messages.All(ctx, params, opts)                   GET    /v1/messages         (all pages)
Messages.ListAll(ctx, params, max, opts)          GET    /v1/messages         (all pages)
Messages.Get(ctx, id, opts)                       GET    /v1/messages/:id
Messages.DownloadAttachment(ctx, id, att, opts)   GET    /v1/messages/:id/attachments/:attachmentId
Messages.Stats(ctx, params, opts)                 GET    /v1/stats/messages

Suppressions.List(ctx, params, opts)              GET    /v1/suppressions
Suppressions.All(ctx, params, opts)               GET    /v1/suppressions     (all pages)
Suppressions.ListAll(ctx, params, max, opts)      GET    /v1/suppressions     (all pages)
Suppressions.Create(ctx, address, detail, opts)   POST   /v1/suppressions
Suppressions.Delete(ctx, address, opts)           DELETE /v1/suppressions/:address

Webhooks.Create(ctx, url, eventTypes, opts)       POST   /v1/webhooks
Webhooks.List(ctx, params, opts)                  GET    /v1/webhooks
Webhooks.All(ctx, params, opts)                   GET    /v1/webhooks         (all pages)
Webhooks.ListAll(ctx, params, max, opts)          GET    /v1/webhooks         (all pages)
Webhooks.Delete(ctx, id, opts)                    DELETE /v1/webhooks/:id

Templates.List(ctx, opts)                         GET    /v1/templates
Templates.Get(ctx, id, opts)                      GET    /v1/templates/:id
Templates.Versions(ctx, id, opts)                 GET    /v1/templates/:id/versions
Templates.Preview(ctx, id, params, opts)          POST   /v1/templates/:id/preview
Templates.Create(ctx, params, opts)               POST   /v1/templates
Templates.Update(ctx, id, params, opts)           PATCH  /v1/templates/:id
Templates.Delete(ctx, id, opts)                   DELETE /v1/templates/:id

Streams.List(ctx, opts)                           GET    /v1/streams
Streams.Create(ctx, slug, name, opts)             POST   /v1/streams

Verifications.Start(ctx, params, opts)            POST   /v1/verifications
Verifications.Check(ctx, id, code, opts)          POST   /v1/verifications/:id/check
Verifications.Resend(ctx, id, to, opts)           POST   /v1/verifications/:id/resend
Verifications.Cancel(ctx, id, opts)               POST   /v1/verifications/:id/cancel
Verifications.Get(ctx, id, opts)                  GET    /v1/verifications/:id
Verifications.Settings(ctx, opts)                 GET    /v1/verifications/settings
Verifications.UpdateSettings(ctx, params, opts)   PUT    /v1/verifications/settings

Contacts.List(ctx, params, opts)                  GET    /v1/contacts
Contacts.All(ctx, params, opts)                   GET    /v1/contacts         (all pages)
Contacts.ListAll(ctx, params, max, opts)          GET    /v1/contacts         (all pages)
Contacts.Create(ctx, params, opts)                POST   /v1/contacts
Contacts.Import(ctx, params, opts)                POST   /v1/contacts/import
Contacts.Get(ctx, id, opts)                       GET    /v1/contacts/:id
Contacts.Update(ctx, id, params, opts)            PATCH  /v1/contacts/:id
Contacts.Delete(ctx, id, opts)                    DELETE /v1/contacts/:id

Lists.List(ctx, opts)                             GET    /v1/lists            (not paged)
Lists.Create(ctx, params, opts)                   POST   /v1/lists
Lists.Get(ctx, id, opts)                          GET    /v1/lists/:id
Lists.Update(ctx, id, params, opts)               PATCH  /v1/lists/:id
Lists.Delete(ctx, id, opts)                       DELETE /v1/lists/:id
Lists.AddMembers(ctx, id, contactIDs, opts)       POST   /v1/lists/:id/members
Lists.RemoveMember(ctx, id, contactID, opts)      DELETE /v1/lists/:id/members/:contactId

Broadcasts.List(ctx, params, opts)                GET    /v1/broadcasts
Broadcasts.All(ctx, params, opts)                 GET    /v1/broadcasts       (all pages)
Broadcasts.ListAll(ctx, params, max, opts)        GET    /v1/broadcasts       (all pages)
Broadcasts.Create(ctx, params, opts)              POST   /v1/broadcasts
Broadcasts.Get(ctx, id, opts)                     GET    /v1/broadcasts/:id
Broadcasts.Update(ctx, id, params, opts)          PATCH  /v1/broadcasts/:id
Broadcasts.Delete(ctx, id, opts)                  DELETE /v1/broadcasts/:id
Broadcasts.Send(ctx, id, params, opts)            POST   /v1/broadcasts/:id/send
Broadcasts.Pause(ctx, id, opts)                   POST   /v1/broadcasts/:id/pause
Broadcasts.Resume(ctx, id, opts)                  POST   /v1/broadcasts/:id/resume
Broadcasts.Cancel(ctx, id, opts)                  POST   /v1/broadcasts/:id/cancel
Broadcasts.Test(ctx, id, to, opts)                POST   /v1/broadcasts/:id/test

APIKeys.List(ctx, params, opts)                   GET    /v1/api-keys
APIKeys.All(ctx, params, opts)                    GET    /v1/api-keys         (all pages)
APIKeys.ListAll(ctx, params, max, opts)           GET    /v1/api-keys         (all pages)

Billing.Get(ctx, opts)                            GET    /v1/billing
Billing.History(ctx, params, opts)                GET    /v1/billing/history
Billing.AllHistory(ctx, params, opts)             GET    /v1/billing/history  (all pages)
Billing.ListAllHistory(ctx, params, max, opts)    GET    /v1/billing/history  (all pages)
Billing.Invoices(ctx, params, opts)               GET    /v1/billing/invoices
Billing.AllInvoices(ctx, params, opts)            GET    /v1/billing/invoices (all pages)
Billing.ListAllInvoices(ctx, params, max, opts)   GET    /v1/billing/invoices (all pages)
Billing.Invoice(ctx, id, opts)                    GET    /v1/billing/invoices/:id
```

The surface matches the [TypeScript](https://posthastemail.dev/docs/sdk) and
[Python](https://posthastemail.dev/docs/python) SDKs method for method, so a team running more than
one does not have to hold several mental models. `Templates.List`, `Streams.List` and `Lists.List`
take no pagination arguments because those endpoints do not page — inventing an `All` for them would
imply a cursor that does not exist.

`Verifications.Check` **returns no error for a wrong code** — a nil `err` with `Status` `"pending"`
and the attempts left, because a mistyped digit is the commonest outcome in the product and this
client returns an error for every 4xx. It does return one for a `409`, which is terminal: expired,
cancelled, already used, or out of attempts. Only `Start` is retried, and only when
`StartVerification.IdempotencyKey` is set; a blind retry would mail a second code that supersedes
the one the user is at that moment typing in.

**Deliberately absent:** creating and revoking API keys, and everything else that requires a
signed-in person rather than a key — checkout, plan changes, profile edits, team management. Those
endpoints refuse a bearer token outright, and a method that can only ever return
`ErrPermissionDenied` is worse than no method. `/admin/v1/*` is not part of the public surface at
all, and `/v1/inbound/*` is absent because a customer cannot use it: the DNS records handed out on
domain verification contain no MX, so nothing would arrive.

Also absent, and for a different reason: `/v1/analytics/delivery`, `/v1/audit/*`,
`/v1/messages/tail` and `/v1/sub-accounts`. Those are real API-key endpoints that neither the
TypeScript nor the Python SDK covers; this package is at parity with them rather than ahead of them,
and adding endpoints here first would put the three clients out of step.

## Development

The source of truth for this package lives in the Posthaste monorepo at `packages/sdk-go` and is
mirrored to its own public repository for `go get`.

```bash
go test ./...
go vet ./...
gofmt -l .
```

The suite makes **no outbound network calls**. `TestMain` replaces the dialer under
`http.DefaultTransport` — which is what this SDK's own default client uses — with one that refuses
anything that is not loopback, and a test asserts that the guard is load-bearing rather than
decorative by pointing a default client at the real API and requiring the refusal. Everything else
goes through `httptest`. A second guard scans every file in the package and fails on an address at
any domain we do not own: a test that sends to a mailbox we do not control is a spam-trap risk, and
the reputation of the sending IP is shared by every customer on it.

The webhook fixtures are generated by the **TypeScript** signer that signs live deliveries, so the
Go verifier is checked against real signatures rather than against itself. The Go suite reads the
same checked-in file the Python suite does, so there is one set of fixtures and no way for two copies
to drift apart while both look authoritative:

```bash
pnpm exec tsx packages/sdk-python/scripts/generate-webhook-fixtures.ts
```

## Licence

MIT.
