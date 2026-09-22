package posthaste

import (
	"context"
	"net/http"
)

// AddressesService answers whether an address is worth sending to.
//
// Two shapes, and CheckMany is the one to reach for. Lookups are deduplicated
// by domain server-side, so a hundred addresses across two providers are two
// DNS queries; cleaning a list one address at a time is slower for the caller
// and worse for everybody.
//
// A verdict of "unknown" means DNS could not be reached. It is NOT a reason to
// drop an address, it is never billed, and asking again later may well answer.
type AddressesService struct{ http *httpClient }

// AddressCheck is one address, assessed.
//
// There is deliberately no CatchAll field: answering it requires probing a
// stranger's mail server with RCPT TO, which is indistinguishable from
// directory harvesting, does not work against Gmail, Outlook or Yahoo, and
// would make the endpoint a public mailbox oracle. Absent rather than
// permanently "unknown", because a field with no possible answer reads as a bug
// for as long as it exists.
type AddressCheck struct {
	Address   string `json:"address"`
	LocalPart string `json:"localPart"`
	Domain    string `json:"domain"`
	// One of: deliverable, risky, undeliverable, unknown.
	Verdict string `json:"verdict"`
	// Machine-readable, most significant first. Stable; safe to branch on.
	Reasons []string `json:"reasons"`
	Checks  struct {
		Syntax     string `json:"syntax"`
		Domain     string `json:"domain"`
		MX         string `json:"mx"`
		Disposable string `json:"disposable"`
		Role       string `json:"role"`
		// Whether the address is on YOUR suppression list.
		Suppressed string `json:"suppressed"`
	} `json:"checks"`
	// Set only when the domain cannot receive mail at all.
	DidYouMean string   `json:"didYouMean,omitempty"`
	MXHosts    []string `json:"mxHosts,omitempty"`
	// Retryable is true on "unknown": DNS did not answer, so ask again later.
	Retryable bool `json:"retryable,omitempty"`
}

// AddressCheckBatch is many addresses, in the order they were sent.
type AddressCheckBatch struct {
	Data    []AddressCheck `json:"data"`
	Summary struct {
		Deliverable   int `json:"deliverable"`
		Risky         int `json:"risky"`
		Undeliverable int `json:"undeliverable"`
		Unknown       int `json:"unknown"`
	} `json:"summary"`
}

// Check assesses one address.
//
// POST rather than GET because an address in a query string is personal data in
// every access log between the caller and us.
func (s *AddressesService) Check(
	ctx context.Context,
	address string,
	opts *RequestOptions,
) (*AddressCheck, error) {
	out := &AddressCheck{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/address-checks",
		body:       map[string]string{"address": address},
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CheckMany assesses up to 100 addresses at once, returning them in order along
// with a count of each verdict — because counting them is the first thing every
// caller would otherwise write.
func (s *AddressesService) CheckMany(
	ctx context.Context,
	addresses []string,
	opts *RequestOptions,
) (*AddressCheckBatch, error) {
	out := &AddressCheckBatch{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/address-checks",
		body:       map[string][]string{"addresses": addresses},
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}
