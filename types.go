// The wire types.
//
// Every shape here was written from openapi.json and from packages/sdk/src/types.ts,
// which was in turn written from the handlers that produce it — so a field
// present here is a field the server actually sends.
//
// Timestamps are ISO-8601 strings, and are typed as strings. They are timestamptz
// in Postgres and JSON-serialised on the way out, so they arrive as strings
// however they were stored; typing them as time.Time would move a parse failure
// on one odd row from "a field you can look at" to "the whole call failed".
//
// A field the server can legitimately omit or send as null, where the difference
// from a zero value matters, is a pointer. Everything else is a plain type, so
// the common path does not read like a nil-check exercise. Open-ended blobs the
// API documents as objects without a fixed shape are json.RawMessage rather than
// map[string]any: keeping the bytes means a caller can decode them into their own
// struct, and means this SDK never has to guess at a shape it does not own.

package posthaste

import "encoding/json"

// The API's vocabularies, as data you can validate against.
//
// Reference only — no code in this package reads them, so they are exported as
// slices for convenience rather than guarded. Copy before sorting or filtering
// in place; a shared slice mutated by one caller is confusing for the next.

// MessageStatuses is message_status in the database: the lifecycle a message can
// be in.
var MessageStatuses = []string{
	"queued", "sending", "delivered", "bounced", "complained",
	"failed", "scheduled", "canceled", "rejected",
}

// EventTypes is the webhook event types (event_type in the database).
//
// NOT the same set as the message statuses: accepted, attempted, deferred and
// suppressed are things that happen to a message without changing the status it
// rests in.
var EventTypes = []string{
	"accepted", "queued", "attempted", "delivered", "deferred", "bounced",
	"complained", "failed", "rejected", "suppressed", "scheduled",
	"schedule_canceled", "schedule_failed",
}

// SuppressionReasons is suppression_reason, spelled exactly as the server spells
// it — guessing at "bounce" produces a filter that silently matches nothing
// rather than an error.
var SuppressionReasons = []string{
	"hard_bounce", "complaint", "manual", "unsubscribe", "spam_trap",
}

// Scopes is every scope an API key can be granted.
var Scopes = []string{
	"account:read", "domains:read", "domains:write", "emails:send",
	"messages:read", "analytics:read", "suppressions:read", "suppressions:write",
	"webhooks:read", "webhooks:write", "team:read", "streams:read",
	"streams:write", "templates:read", "templates:write",
}

// ---------------------------------------------------------------------------
// Requests
// ---------------------------------------------------------------------------

// Attachment is one file on a send.
//
// Up to 10 files, at most 10 MiB combined once decoded. Executable types (.exe,
// .js, .bat, …) are refused by the API — the big mailbox providers bounce them
// anyway.
type Attachment struct {
	// Filename is shown to the recipient. No path separators; 255 characters
	// maximum.
	Filename string `json:"filename"`
	// ContentType is type/subtype only — no parameters.
	ContentType string `json:"contentType"`
	// Content is the raw bytes. encoding/json base64-encodes a []byte on the way
	// out, which is exactly what the API expects, so there is nothing for a
	// caller to encode by hand — and therefore nothing to double-encode, which is
	// the mistake that corrupts a file on arrival with nothing anywhere
	// reporting a problem.
	Content []byte `json:"content"`
	// Disposition is "attachment" or "inline".
	Disposition string `json:"disposition,omitempty"`
	// CID is the Content-ID for an inline part, referenced from the HTML as
	// cid:logo.
	CID string `json:"cid,omitempty"`
}

// TemplateVariable is one declared variable on a template.
type TemplateVariable struct {
	Name string `json:"name"`
	// Required defaults to true server-side. An optional variable renders as
	// empty when absent.
	Required *bool `json:"required,omitempty"`
}

// SendEmailParams is the body of POST /v1/emails.
type SendEmailParams struct {
	From string   `json:"from"`
	To   []string `json:"to"`
	CC   []string `json:"cc,omitempty"`
	BCC  []string `json:"bcc,omitempty"`

	Subject string `json:"subject,omitempty"`
	Text    string `json:"text,omitempty"`
	HTML    string `json:"html,omitempty"`

	ReplyTo         string            `json:"replyTo,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	ListUnsubscribe string            `json:"listUnsubscribe,omitempty"`

	// Stream decides which suppressions apply to this message. See StreamsService.
	Stream string `json:"stream,omitempty"`

	Template        string            `json:"template,omitempty"`
	TemplateVersion int               `json:"templateVersion,omitempty"`
	Variables       map[string]string `json:"variables,omitempty"`

	Tags     []string          `json:"tags,omitempty"`
	Metadata map[string]string `json:"metadata,omitempty"`

	// IdempotencyKey is a BODY field, and the single most useful thing you can
	// set here. Without one, a retry after a lost response sends the email twice,
	// so this SDK does not retry a send that has no key.
	//
	// The Idempotency-Key HTTP header is in the API's CORS allowlist but no
	// handler reads it, so a client that sends the header and not the field gets
	// no idempotency at all and no warning that it has none. This SDK never sends
	// the header.
	IdempotencyKey string `json:"idempotencyKey,omitempty"`

	// ScheduledAt is RFC 3339 with an offset, e.g. 2026-09-01T09:00:00Z.
	ScheduledAt string `json:"scheduledAt,omitempty"`

	Attachments []Attachment `json:"attachments,omitempty"`
}

// CreateTemplateParams is the body of POST /v1/templates.
type CreateTemplateParams struct {
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Subject string `json:"subject,omitempty"`
	HTML    string `json:"html,omitempty"`
	Text    string `json:"text,omitempty"`
	// Variables is DECLARED, not inferred. Inferring the list from the body means
	// a typo silently becomes a new optional variable and the render then
	// succeeds with a blank where a name should be.
	Variables []TemplateVariable `json:"variables,omitempty"`
}

// UpdateTemplateParams is the body of PATCH /v1/templates/:id. A name on its own
// is a rename; anything touching content publishes a NEW version.
type UpdateTemplateParams struct {
	Name      string             `json:"name,omitempty"`
	Subject   string             `json:"subject,omitempty"`
	HTML      string             `json:"html,omitempty"`
	Text      string             `json:"text,omitempty"`
	Variables []TemplateVariable `json:"variables,omitempty"`
}

// PreviewTemplateParams is the body of POST /v1/templates/:id/preview.
type PreviewTemplateParams struct {
	Version   int               `json:"version,omitempty"`
	Variables map[string]string `json:"variables,omitempty"`
}

// ---------------------------------------------------------------------------
// Account
// ---------------------------------------------------------------------------

// AccountPlan is the plan an account is on.
type AccountPlan struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	MonthlyEmails int    `json:"monthlyEmails"`
	// MaxDomains is nil for unlimited.
	MaxDomains    *int `json:"maxDomains"`
	RetentionDays int  `json:"retentionDays"`
	DedicatedIP   bool `json:"dedicatedIp"`
}

// AccountSending is where the account stands against its caps right now.
type AccountSending struct {
	DailyLimit         int `json:"dailyLimit"`
	SentToday          int `json:"sentToday"`
	RemainingToday     int `json:"remainingToday"`
	WarmupTier         int `json:"warmupTier"`
	SentThisMonth      int `json:"sentThisMonth"`
	RemainingThisMonth int `json:"remainingThisMonth"`
}

// Account is GET /v1/me — who this key belongs to, its scopes, plan and caps.
type Account struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	Slug         string          `json:"slug"`
	Status       string          `json:"status"`
	Environment  string          `json:"environment"`
	Scopes       []string        `json:"scopes"`
	Plan         *AccountPlan    `json:"plan"`
	Subscription json.RawMessage `json:"subscription"`
	Sending      *AccountSending `json:"sending"`
}

// ChainVerification is GET /v1/account/verify — a replay of the whole event
// chain.
type ChainVerification struct {
	Intact bool `json:"intact"`
	// BrokenAt is the sequence number at which the record stops being
	// trustworthy.
	BrokenAt *int    `json:"brokenAt"`
	Problem  *string `json:"problem"`
	Checked  string  `json:"checked"`
}

// UsageDay is one day of the current month's series.
type UsageDay struct {
	Day        string `json:"day"`
	Sent       int    `json:"sent"`
	Delivered  int    `json:"delivered"`
	Bounced    int    `json:"bounced"`
	Complained int    `json:"complained"`
}

// Usage is GET /v1/usage — the current UTC month, with the daily series.
//
// The rates here are FRACTIONS over everything sent. MessageStats reports its
// rates as PERCENTAGES over settled mail. The two endpoints genuinely differ,
// and dividing one by 100 to compare them is not enough.
type Usage struct {
	PeriodStart string `json:"periodStart"`
	PeriodEnd   string `json:"periodEnd"`
	Sent        int    `json:"sent"`
	Delivered   int    `json:"delivered"`
	Bounced     int    `json:"bounced"`
	Complained  int    `json:"complained"`
	// Nil while nothing has been sent — not zero, which would be a claim.
	DeliveryRate  *float64   `json:"deliveryRate"`
	ComplaintRate *float64   `json:"complaintRate"`
	BounceRate    *float64   `json:"bounceRate"`
	Days          []UsageDay `json:"days"`
}

// ---------------------------------------------------------------------------
// Domains
// ---------------------------------------------------------------------------

// DNSRecord is one record to publish at the domain's DNS host.
type DNSRecord struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Value string `json:"value"`
	// Chunks is set when the TXT value is over 255 characters and has to be
	// published as split strings.
	Chunks []string `json:"chunks,omitempty"`
	// Required marks the records that gate verification. Only DKIM is required.
	Required bool   `json:"required"`
	Purpose  string `json:"purpose,omitempty"`
	// Warning is present when publishing the record carries a risk (SPF, DMARC).
	Warning string `json:"warning,omitempty"`
}

// Domain is one sending domain.
type Domain struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	VerifiedAt *string `json:"verifiedAt"`
	CreatedAt  string  `json:"createdAt"`
	// Selector says which DKIM key signs this domain's mail, so a rotation is
	// visible.
	Selector string `json:"selector"`
	// MessagesSent is messages ever sent from it. Non-zero is what makes deletion
	// refused.
	MessagesSent  int         `json:"messagesSent"`
	LastCheckedAt *string     `json:"lastCheckedAt"`
	Records       []DNSRecord `json:"records"`
}

// CreatedDomain is the 201 from POST /v1/domains, carrying the records to
// publish.
type CreatedDomain struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Status  string      `json:"status"`
	Records []DNSRecord `json:"records"`
}

// RecordCheck is one record's result from a verification run.
type RecordCheck struct {
	Record   string `json:"record"`
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Status   string `json:"status"`
	Detail   string `json:"detail"`
}

// DomainVerification is POST /v1/domains/:id/verify.
type DomainVerification struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// Verified is the field to branch on, not Status: Checks reports SPF and
	// DMARC too, and neither of them failing stops the domain being usable.
	Verified bool          `json:"verified"`
	Checks   []RecordCheck `json:"checks"`
}

// DomainSetup is GET /v1/domains/:id/setup — who runs this domain's DNS.
type DomainSetup struct {
	// Host is the detected DNS provider, when we could work it out.
	Host json.RawMessage `json:"host"`
	// OneClick is present only when the provider supports one-click publishing.
	OneClick json.RawMessage `json:"oneClick"`
}

// ConnectCloudflareParams is the body of POST /v1/domains/:id/cloudflare.
type ConnectCloudflareParams struct {
	Token    string `json:"token,omitempty"`
	Remember *bool  `json:"remember,omitempty"`
}

// CloudflarePublishResult is what came of publishing DKIM on the customer's
// behalf.
type CloudflarePublishResult struct {
	Published []json.RawMessage `json:"published"`
	Zone      string            `json:"zone"`
	Verified  bool              `json:"verified"`
	Message   string            `json:"message"`
	// NotPublished is SPF and DMARC — deliberately left alone, and said so.
	NotPublished []map[string]string `json:"notPublished"`
}

// ---------------------------------------------------------------------------
// Sending
// ---------------------------------------------------------------------------

// LintFinding is one thing the pre-send lint noticed, with the evidence behind
// it.
type LintFinding struct {
	Check    string `json:"check"`
	Severity string `json:"severity"`
	// Message is always a sentence you can put in front of a person.
	Message string `json:"message"`
}

// SentCopy is what happened to one recipient of a multi-recipient send.
type SentCopy struct {
	// ID is empty when the recipient was skipped.
	ID string `json:"id,omitempty"`
	To string `json:"to"`
	// Kind is which field the address was taken from, after de-duplication.
	Kind   string `json:"kind"`
	Status string `json:"status"`
	// Reason says why it was skipped: hard_bounce, complaint, spam_trap, manual.
	Reason string `json:"reason,omitempty"`
}

// SendEmailResult is the answer to a send.
//
// TWO success statuses, and they mean different things:
//
//	202 {"status": "queued"}    — accepted, a new message exists.
//	200 {"status": "duplicate"} — an idempotency replay. No new message was
//	                              created; the id is the original.
//
// Both come back here with Duplicate set rather than collapsed into "it worked".
// A caller that bills, logs or counts per send needs to know which of the two
// happened, and finding out from an HTTP status they never see is not a
// reasonable ask.
type SendEmailResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`

	// Duplicate is added by this SDK, read off the BODY rather than off the HTTP
	// status — the body is the authoritative answer and survives a proxy that
	// normalises a 202 to a 200.
	Duplicate bool `json:"-"`

	ScheduledAt string `json:"scheduledAt,omitempty"`
	// GroupID ties the copies of a multi-recipient send together.
	GroupID string `json:"groupId,omitempty"`
	// Emails is every requested recipient, exactly once — present only when there
	// was more than one.
	Emails []SentCopy `json:"emails,omitempty"`
	// Suppressed is the recipients skipped because they are on the suppression
	// list. Repeated here as well as in Emails deliberately: a recipient we did
	// not send to is the one outcome that must be impossible to miss.
	Suppressed []map[string]string `json:"suppressed,omitempty"`
	// Warnings is what the lint thought of a message it let through. One per
	// call, not one per recipient.
	Warnings []LintFinding `json:"warnings,omitempty"`
}

// BatchItemResult is one item's outcome in a batch, reported by Index in request
// order.
type BatchItemResult struct {
	Index  int             `json:"index"`
	Status string          `json:"status"`
	ID     string          `json:"id,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
	Emails []SentCopy      `json:"emails,omitempty"`
}

// BatchResult is the answer to POST /v1/emails/batch.
//
// Partial success is the contract: one refused item does not take the rest down,
// and the accepted ones are durably accepted rather than rolled back alongside
// it. Read Data by Index — the order matches your request.
type BatchResult struct {
	Accepted int               `json:"accepted"`
	Rejected int               `json:"rejected"`
	Data     []BatchItemResult `json:"data"`
}

// CancelScheduleResult is the answer to DELETE /v1/emails/:id/schedule.
type CancelScheduleResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// ---------------------------------------------------------------------------
// Messages
// ---------------------------------------------------------------------------

// MessageSummary is one row of the message log.
type MessageSummary struct {
	ID        string  `json:"id"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	Subject   *string `json:"subject"`
	Status    string  `json:"status"`
	Attempts  int     `json:"attempts"`
	SMTPCode  *int    `json:"smtpCode"`
	CreatedAt string  `json:"createdAt"`
	// Empty rather than absent when the message carried none.
	Tags     []string          `json:"tags"`
	Metadata map[string]string `json:"metadata"`
}

// AttachmentMeta is metadata only — download the bytes with
// MessagesService.DownloadAttachment.
type AttachmentMeta struct {
	// ID is a bare uuid, used in the download URL.
	ID          string  `json:"id"`
	Filename    string  `json:"filename"`
	ContentType string  `json:"contentType"`
	Disposition string  `json:"disposition"`
	CID         *string `json:"cid"`
	SizeBytes   int     `json:"sizeBytes"`
}

// MessageContent is what the message said, while it is still within the plan's
// retention window.
type MessageContent struct {
	Text *string `json:"text"`
	HTML *string `json:"html"`
	// Raw is the composed, signed message as it went on the wire.
	Raw         *string           `json:"raw"`
	ReplyTo     *string           `json:"replyTo"`
	Headers     map[string]string `json:"headers"`
	Attachments []AttachmentMeta  `json:"attachments"`
}

// WaybillEntry is one hand the message passed through, with its hash linkage.
type WaybillEntry struct {
	Seq      int             `json:"seq"`
	Type     string          `json:"type"`
	At       string          `json:"at"`
	Detail   json.RawMessage `json:"detail"`
	Hash     string          `json:"hash"`
	PrevHash string          `json:"prevHash"`
}

// Message is the waybill: content, every event, and the hash linkage, with the
// chain re-verified on read.
type Message struct {
	ID        string            `json:"id"`
	From      string            `json:"from"`
	To        string            `json:"to"`
	Subject   *string           `json:"subject"`
	Status    string            `json:"status"`
	Attempts  int               `json:"attempts"`
	SMTP      json.RawMessage   `json:"smtp"`
	CreatedAt string            `json:"createdAt"`
	UpdatedAt string            `json:"updatedAt"`
	Tags      []string          `json:"tags"`
	Metadata  map[string]string `json:"metadata"`
	// RecordIntact is the hash chain over this message's own events, re-verified
	// on read.
	RecordIntact bool `json:"recordIntact"`
	// Content is nil once the body has aged out of the plan's retention window.
	Content *MessageContent `json:"content"`
	Waybill []WaybillEntry  `json:"waybill"`
}

// StatsTotals is one window's totals.
type StatsTotals struct {
	Delivered  int `json:"delivered"`
	Bounced    int `json:"bounced"`
	Complained int `json:"complained"`
	Failed     int `json:"failed"`
	Rejected   int `json:"rejected"`
	Pending    int `json:"pending"`
	Total      int `json:"total"`
	// Settled is everything that has finished. The rates are over this, not over
	// Total.
	Settled       int      `json:"settled"`
	DeliveryRate  *float64 `json:"deliveryRate"`
	BounceRate    *float64 `json:"bounceRate"`
	ComplaintRate *float64 `json:"complaintRate"`
}

// MessageStats is GET /v1/stats/messages — daily volume, with the previous
// window.
//
// The rates here are PERCENTAGES over settled mail (Total minus Pending). Usage
// reports its rates as fractions over everything sent.
type MessageStats struct {
	Data   []json.RawMessage `json:"data"`
	Totals StatsTotals       `json:"totals"`
	// Previous is the same window immediately before this one, for comparison.
	Previous   StatsTotals         `json:"previous"`
	Change     map[string]*float64 `json:"change"`
	Busiest    json.RawMessage     `json:"busiest"`
	Thresholds map[string]float64  `json:"thresholds"`
	Range      json.RawMessage     `json:"range"`
}

// DownloadedAttachment is what MessagesService.DownloadAttachment returns.
//
// Not an API shape — the API answers with bytes and headers, and this is the
// three things worth keeping off that response.
type DownloadedAttachment struct {
	Content     []byte
	ContentType string
	// Filename is empty when the server sent no Content-Disposition we could read
	// one from.
	Filename string
}

// ---------------------------------------------------------------------------
// Suppressions
// ---------------------------------------------------------------------------

// Suppression is one entry on the suppression list.
type Suppression struct {
	ID      string  `json:"id"`
	Address string  `json:"address"`
	Reason  string  `json:"reason"`
	Detail  *string `json:"detail"`
	// SMTPStatus is the RFC 3463 enhanced status the receiving server gave, e.g.
	// 5.1.1.
	SMTPStatus *string `json:"smtpStatus"`
	// Message is the message whose bounce or complaint caused this. Nil for an
	// entry added by hand, and for one whose message has aged out of retention —
	// a suppression outlives the evidence for it, deliberately.
	Message   json.RawMessage `json:"message"`
	CreatedAt string          `json:"createdAt"`
	// Scope is "platform" or "account". A platform entry is not the account's to
	// remove.
	Scope string `json:"scope"`
}

// CreatedSuppression is the 201 from POST /v1/suppressions.
type CreatedSuppression struct {
	// Address is normalised — lower-cased and trimmed by the server.
	Address string `json:"address"`
	Reason  string `json:"reason"`
}

// ---------------------------------------------------------------------------
// Webhooks
// ---------------------------------------------------------------------------

// Webhook is one registered endpoint.
type Webhook struct {
	ID         string   `json:"id"`
	URL        string   `json:"url"`
	EventTypes []string `json:"eventTypes"`
	Status     string   `json:"status"`
	CreatedAt  string   `json:"createdAt"`
}

// CreatedWebhook is the 201 from POST /v1/webhooks, carrying the signing secret.
type CreatedWebhook struct {
	ID         string   `json:"id"`
	URL        string   `json:"url"`
	EventTypes []string `json:"eventTypes"`
	Status     string   `json:"status"`
	// SigningSecret is shown exactly ONCE, on creation, and is never retrievable
	// afterwards — a signing secret that can be re-read is one that anybody with
	// a stolen API key can read too. Store it before you do anything else with
	// the response; nobody, including us, can recover it.
	SigningSecret string `json:"signingSecret"`
}

// WebhookEvent is the JSON body delivered to a webhook endpoint.
type WebhookEvent struct {
	// ID is identical to the posthaste-delivery-id header. Deduplicate on it.
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	CreatedAt string          `json:"createdAt"`
	Data      json.RawMessage `json:"data"`
}

// ---------------------------------------------------------------------------
// API keys, streams, templates
// ---------------------------------------------------------------------------

// APIKey is one key on the account. Revoked keys are listed too.
type APIKey struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Environment string   `json:"environment"`
	Scopes      []string `json:"scopes"`
	// Hint is enough to recognise which key this is, not enough to use it.
	Hint       string  `json:"hint"`
	CreatedAt  string  `json:"createdAt"`
	LastUsedAt *string `json:"lastUsedAt"`
	RevokedAt  *string `json:"revokedAt"`
}

// MessageStream separates traffic that shares a sending IP.
type MessageStream struct {
	ID string `json:"id"`
	// Slug is what a send names. The id is the handle; this is the name in your
	// code.
	Slug string `json:"slug"`
	Name string `json:"name"`
	// IsDefault marks the one stream per account that a send with no stream lands
	// in.
	IsDefault bool   `json:"isDefault"`
	CreatedAt string `json:"createdAt"`
}

// TemplateVersion is one published version. A published version never changes.
type TemplateVersion struct {
	Version     int                `json:"version"`
	Subject     *string            `json:"subject"`
	HTML        *string            `json:"html"`
	Text        *string            `json:"text"`
	Variables   []TemplateVariable `json:"variables"`
	PublishedAt *string            `json:"publishedAt"`
	CreatedAt   string             `json:"createdAt"`
}

// Template is stored content, sent by name.
type Template struct {
	ID string `json:"id"`
	// Slug is what a send names.
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	// LatestVersion is the version a send would use right now.
	LatestVersion *TemplateVersion `json:"latestVersion"`
}

// TemplatePreview is a rendered template. Nothing was sent.
type TemplatePreview struct {
	Version   int                `json:"version"`
	Subject   *string            `json:"subject"`
	HTML      *string            `json:"html"`
	Text      *string            `json:"text"`
	Variables []TemplateVariable `json:"variables"`
	// Lint.blocked says the send would be refused — the one thing an editor has
	// to show before somebody schedules a campaign on it.
	Lint json.RawMessage `json:"lint"`
}

// ---------------------------------------------------------------------------
// Billing
// ---------------------------------------------------------------------------

// Billing is GET /v1/billing. Money is always in minor units.
type Billing struct {
	Plan         json.RawMessage   `json:"plan"`
	Subscription json.RawMessage   `json:"subscription"`
	Profile      json.RawMessage   `json:"profile"`
	Payments     []json.RawMessage `json:"payments"`
	Plans        []json.RawMessage `json:"plans"`
	// Configured is false when the deployment has no payment provider set up.
	Configured bool `json:"configured"`
}

// BillingEvent is one entry of the hash-chained commercial record.
type BillingEvent struct {
	Seq        int             `json:"seq"`
	Type       string          `json:"type"`
	Actor      string          `json:"actor"`
	Reason     *string         `json:"reason"`
	Detail     json.RawMessage `json:"detail"`
	OccurredAt string          `json:"occurredAt"`
	Hash       string          `json:"hash"`
}

// BillingHistory is one page of the hash-chained record.
type BillingHistory struct {
	// Data is OLDEST first — the opposite of every other list.
	Data []BillingEvent `json:"data"`
	// NextCursor is the seq of the last event on this page, as a string. Pass it
	// as After.
	NextCursor *string `json:"nextCursor"`
	// Chain is verified over the WHOLE account history, not over the page, so it
	// means the same thing on page four as on page one.
	Chain json.RawMessage `json:"chain"`
}

// Invoice is one issued invoice. Money is in minor units.
type Invoice struct {
	ID string `json:"id"`
	// Number is the one quoted to an accountant, e.g. PH-2026-27-0001.
	Number        string          `json:"number"`
	IssuedAt      string          `json:"issuedAt"`
	Currency      string          `json:"currency"`
	SubtotalMinor int             `json:"subtotalMinor"`
	TaxMinor      int             `json:"taxMinor"`
	TaxRateBp     *int            `json:"taxRateBp"`
	TotalMinor    int             `json:"totalMinor"`
	PaidMinor     int             `json:"paidMinor"`
	Plan          string          `json:"plan"`
	PeriodStart   *string         `json:"periodStart"`
	PeriodEnd     *string         `json:"periodEnd"`
	Buyer         json.RawMessage `json:"buyer"`
	Payment       json.RawMessage `json:"payment"`
}

// InvoiceDetail is the single-invoice fetch, which carries the supplier block
// the list omits.
type InvoiceDetail struct {
	Invoice
	Supplier json.RawMessage `json:"supplier"`
}
