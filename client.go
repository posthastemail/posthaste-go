package posthaste

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is the Posthaste API client.
//
//	ph, err := posthaste.New(os.Getenv("POSTHASTE_API_KEY"))
//	if err != nil {
//	    return err
//	}
//
//	sent, err := ph.Emails.Send(ctx, &posthaste.SendEmailParams{
//	    From:           "Acme <billing@acme.example>",
//	    To:             []string{"customer@example.com"},
//	    Subject:        "Your receipt",
//	    HTML:           "<p>Thanks for your order.</p>",
//	    IdempotencyKey: "receipt-" + orderID,
//	})
//
// A Client is safe for concurrent use by multiple goroutines, and is meant to be
// built once and shared — it holds an *http.Client, whose connection pool is the
// thing you want reused.
//
// Scope: the API-KEY surface only. Endpoints that require a browser session
// (sign-in, checkout, profile, minting keys) are deliberately absent, because
// they refuse a bearer token and a method that can only ever return
// ErrPermissionDenied is worse than no method. /admin/v1/* is absent for the
// same reason, and /v1/inbound/* is absent because a customer cannot use it: the
// DNS records handed out on domain verification contain no MX, so nothing would
// arrive.
type Client struct {
	Account       *AccountService
	Addresses     *AddressesService
	APIKeys       *APIKeysService
	Billing       *BillingService
	Broadcasts    *BroadcastsService
	Contacts      *ContactsService
	Domains       *DomainsService
	Emails        *EmailsService
	Lists         *ListsService
	Messages      *MessagesService
	Streams       *StreamsService
	Suppressions  *SuppressionsService
	Templates     *TemplatesService
	Verifications *VerificationsService
	Webhooks      *WebhooksService

	http *httpClient
}

// Option configures a Client. Options are applied in order.
type Option func(*httpClient)

// WithBaseURL points the client at a different deployment. Trailing slashes are
// stripped. Use this when self-hosting.
func WithBaseURL(baseURL string) Option {
	return func(c *httpClient) { c.baseURL = trimTrailingSlashes(baseURL) }
}

// WithHTTPClient supplies the *http.Client to send with — a proxy-aware one, a
// traced one, or one with a tuned connection pool.
//
// The client is COPIED and its CheckRedirect is replaced, because following a
// redirect would re-send the Authorization header to whatever host the Location
// names. A misconfigured proxy, a hijacked DNS answer or a compromised edge
// could otherwise collect the API key with a single 302. Everything else about
// the client — Transport, Jar, Timeout — is kept.
func WithHTTPClient(client *http.Client) Option {
	return func(c *httpClient) {
		if client == nil {
			return
		}
		copied := *client
		copied.CheckRedirect = refuseRedirects
		c.http = &copied
	}
}

// WithTimeout sets the per-ATTEMPT timeout, not the per-call one: a call that
// retries twice may take longer than this. 30 seconds by default; zero disables
// it, in which case the context is the only bound.
func WithTimeout(d time.Duration) Option {
	return func(c *httpClient) { c.timeout = d }
}

// WithMaxRetries sets how many retries happen AFTER the first attempt. Two by
// default; zero turns retrying off entirely.
func WithMaxRetries(n int) Option {
	return func(c *httpClient) {
		if n < 0 {
			n = 0
		}
		c.maxRetries = n
	}
}

// WithMaxRetryDelay caps the longest server-requested wait this SDK will
// actually sit through. 60 seconds by default.
//
// A Retry-After beyond this is honoured by NOT retrying: a quota that frees at
// midnight is not something to block a request handler on, and sleeping through
// it would look like a hang.
func WithMaxRetryDelay(d time.Duration) Option {
	return func(c *httpClient) { c.maxRetryDelay = d }
}

// WithHeader adds a header to every request. It cannot override Authorization.
func WithHeader(name, value string) Option {
	return func(c *httpClient) { c.header.Set(name, value) }
}

// WithUserAgent appends to the SDK's own User-Agent.
func WithUserAgent(ua string) Option {
	return func(c *httpClient) {
		if ua != "" {
			c.userAgent = "posthaste-go/" + Version + " " + ua
		}
	}
}

// New builds a client for the hosted API.
//
// apiKey is a ph_live_… key, sent as a bearer token. It is
// server-side only: a key carries no user identity and must never reach a
// browser.
func New(apiKey string, opts ...Option) (*Client, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, &Error{
			Status:  0,
			Type:    "invalid_request",
			Message: "a Posthaste API key is required: posthaste.New(key).",
		}
	}

	transport := &httpClient{
		apiKey:        apiKey,
		keyLabel:      describeKey(apiKey),
		baseURL:       DefaultBaseURL,
		http:          &http.Client{CheckRedirect: refuseRedirects},
		timeout:       defaultTimeout,
		maxRetries:    defaultMaxRetries,
		maxRetryDelay: defaultMaxRetryDelay,
		header:        make(http.Header),
		userAgent:     "posthaste-go/" + Version,
		sleep:         sleepContext,
		random:        defaultRandom,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(transport)
		}
	}

	// Applied after the options so a caller-supplied header cannot replace it,
	// and stripped from the per-client set entirely rather than merely
	// overwritten later.
	transport.header.Del("Authorization")

	if _, err := url.Parse(transport.baseURL); err != nil || transport.baseURL == "" {
		return nil, &Error{
			Status:  0,
			Type:    "invalid_request",
			Message: fmt.Sprintf("the Posthaste base URL %q is not a URL.", transport.baseURL),
		}
	}

	client := &Client{http: transport}
	client.Account = &AccountService{http: transport}
	client.Addresses = &AddressesService{http: transport}
	client.APIKeys = &APIKeysService{http: transport}
	client.Billing = &BillingService{http: transport}
	client.Broadcasts = &BroadcastsService{http: transport}
	client.Contacts = &ContactsService{http: transport}
	client.Domains = &DomainsService{http: transport}
	client.Emails = &EmailsService{http: transport}
	client.Lists = &ListsService{http: transport}
	client.Messages = &MessagesService{http: transport}
	client.Streams = &StreamsService{http: transport}
	client.Suppressions = &SuppressionsService{http: transport}
	client.Templates = &TemplatesService{http: transport}
	client.Verifications = &VerificationsService{http: transport}
	client.Webhooks = &WebhooksService{http: transport}
	return client, nil
}

// BaseURL reports where this client sends.
func (c *Client) BaseURL() string { return c.http.baseURL }

// String keeps the key out of a %v on the client.
//
// There is no exported accessor for the key anywhere on this type, and this
// method is why: a default struct format would have printed it, and a
// credential escapes through a debug print pasted into a ticket far more often
// than through a deliberate log line.
func (c *Client) String() string {
	return fmt.Sprintf("posthaste.Client{baseURL: %q, apiKey: %q}", c.http.baseURL, c.http.keyLabel)
}

// refuseRedirects stops net/http following a 3xx.
//
// Not a stylistic choice. net/http re-sends the Authorization header to the
// redirect target when it is the same host and drops it otherwise — but "same
// host" is decided by the Location header, which is the attacker's input in
// exactly the scenario this guards against. Returning ErrUseLastResponse hands
// the 3xx back to us, where it surfaces to the caller as an error rather than as
// a credential someone else now holds.
func refuseRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// setQuery adds a value to a url.Values only when it is set.
//
// An empty string means "not asked for". The API has no filter for which an
// empty value is meaningful, so this is a safe rule rather than a lossy one.
func setQuery(q url.Values, key, value string) {
	if value != "" {
		q.Set(key, value)
	}
}

func setQueryInt(q url.Values, key string, value int) {
	if value > 0 {
		q.Set(key, fmt.Sprint(value))
	}
}

// pathSegment percent-encodes one path segment.
//
// Load-bearing rather than tidy: a suppression is addressed by ADDRESS, and an
// address can contain a slash in its local part. Leaving it unencoded would send
// the request to a different route entirely.
func pathSegment(s string) string {
	return url.PathEscape(s)
}
