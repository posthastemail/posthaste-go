/*
Package posthaste is the official Go client for the Posthaste transactional
email API.

No third-party dependencies: net/http and crypto/hmac, nothing else. It adds
nothing to your go.sum beyond itself and brings no transitive supply chain for
your security team to audit.

# Six lines

	ph, _ := posthaste.New(os.Getenv("POSTHASTE_API_KEY"))
	sent, err := ph.Emails.Send(context.Background(), &posthaste.SendEmailParams{
	    From: "Acme <billing@acme.example>",
	    To:   []string{"customer@example.com"},
	    Subject: "Your receipt",
	    HTML: "<p>Thanks for your order.</p>",
	}, nil)

sent.ID is the message id; sent.Status is "queued" or "duplicate"; sent.Duplicate
tells the two apart without you reading an HTTP status you never see.

# Authentication

A ph_live_… or ph_test_… key, sent as a bearer token. It is server-side only: a
key carries no user identity and must never reach a browser.

The key is never printed. It is not in fmt.Sprintf("%+v", client), not in any
error message, and not in a formatted error chain — including when a server
echoes it back inside a 401. That matters more than it sounds: a credential
escapes through a debug print pasted into a ticket, and through an error an
aggregator uploaded, far more often than through a deliberate log line.

# Self-hosting

Point the client at your own deployment with WithBaseURL. Trailing slashes are
stripped.

	ph, err := posthaste.New(key, posthaste.WithBaseURL("https://mail.internal.example/api"))

# Errors

Every failure is an *Error, including the ones that never reached a server.
Classify with errors.Is against the exported sentinels; recover the detail with
errors.As.

	switch {
	case errors.Is(err, posthaste.ErrSuppressed):
	    // Permanent. phErr.Suppression().Reason is hard_bounce | complaint |
	    // spam_trap | manual | unsubscribe.
	case errors.Is(err, posthaste.ErrRateLimited):
	    // Transient, measured in seconds. Honour phErr.RetryAfter.
	case errors.Is(err, posthaste.ErrQuotaExhausted):
	    // Hours or days away. Not a retry — an alert.
	}

Branch on the class, never on the status. Four different refusals arrive as 429,
and ErrRateLimited and ErrQuotaExhausted are deliberately disjoint so a check
written for one can never match the other.

# Retries

408, 429 and 5xx, and connection failures, with exponential backoff and full
jitter, honouring Retry-After. Two rules make that safe rather than merely
automatic: quota exhaustion is never retried in process, and nothing is repeated
that repeating could duplicate — a send is retried only when you supplied an
IdempotencyKey.

# Pagination

Every list returns three things: List for one page, All for a range-over-func
iterator across every page, and ListAll to drain that iterator into a slice up
to a ceiling you choose.

	for message, err := range ph.Messages.All(ctx, &posthaste.ListMessagesParams{
	    Status: "bounced",
	}, nil) {
	    if err != nil {
	        return err
	    }
	    suppress(message.To)
	}

One page is in memory at a time, break stops fetching, and a cancelled context
ends the walk with its error rather than silently truncating.

# Webhooks

VerifyWebhook checks a delivery's signature over the RAW BYTES. A body that has
been decoded and re-encoded will never verify.

	raw, _ := io.ReadAll(r.Body)
	ok, reason := posthaste.VerifyWebhook(raw, r.Header.Get(posthaste.SignatureHeader), secret, nil)

# Scope

The API-key surface only. Endpoints that require a browser session — sign-in,
checkout, profile edits, minting keys — are deliberately absent, because they
refuse a bearer token and a method that can only ever return ErrPermissionDenied
is worse than no method.
*/
package posthaste
