package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// SuppressionsService reads and edits the suppression list.
//
// Never work around an entry on it. Sending to a suppressed address is how a
// sending IP gets blocklisted, and the block lands on every other customer
// sharing it — which is why the API refuses rather than warns.
type SuppressionsService struct{ http *httpClient }

// ListSuppressionsParams filters GET /v1/suppressions.
type ListSuppressionsParams struct {
	// Limit defaults to 50 and caps at 200.
	Limit int
	// Before is the cursor.
	Before string
	// Search matches on the address.
	Search string
	// Reason is one of SuppressionReasons, spelled exactly — guessing at "bounce"
	// produces a filter that silently matches nothing rather than an error.
	Reason string
}

func (p *ListSuppressionsParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	setQuery(q, "search", p.Search)
	setQuery(q, "reason", p.Reason)
	return q
}

// SuppressionPage is one keyset page of suppressions.
type SuppressionPage struct {
	Data       []Suppression `json:"data"`
	HasMore    bool          `json:"hasMore"`
	NextCursor *string       `json:"nextCursor"`
}

// List fetches one page.
func (s *SuppressionsService) List(
	ctx context.Context,
	params *ListSuppressionsParams,
	opts *RequestOptions,
) (*SuppressionPage, error) {
	out := &SuppressionPage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/suppressions",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every suppression matching the filter.
func (s *SuppressionsService) All(
	ctx context.Context,
	params *ListSuppressionsParams,
	opts *RequestOptions,
) iter.Seq2[Suppression, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[Suppression], error) {
		out := &page[Suppression]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/suppressions",
			query:      cursorQuery(base, "before", cursor),
			idempotent: true,
			opts:       opts,
		}, out)
		if err != nil {
			return nil, err
		}
		return out, nil
	})
}

// ListAll drains All into a slice, up to maxItems.
func (s *SuppressionsService) ListAll(
	ctx context.Context,
	params *ListSuppressionsParams,
	maxItems int,
	opts *RequestOptions,
) ([]Suppression, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}

// Create adds an address by hand. 201.
//
// detail here is free text and is stored as the entry's DETAIL. The entry's own
// reason is always "manual"; only the platform creates hard_bounce, complaint,
// unsubscribe and spam_trap entries.
//
// Safe to repeat: the insert is on-conflict-do-nothing, and re-adding an address
// answers 201 again.
func (s *SuppressionsService) Create(
	ctx context.Context,
	address, detail string,
	opts *RequestOptions,
) (*CreatedSuppression, error) {
	body := map[string]string{"address": address}
	if detail != "" {
		body["reason"] = detail
	}
	out := &CreatedSuppression{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/suppressions",
		body:       body,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes an entry. 204.
//
// Addressed by ADDRESS, not by sup_ id, and this SDK percent-encodes it for you
// — an address can contain a slash in its local part, and leaving it unencoded
// would send the request to a different route entirely.
//
// Two entries are refused: a complaint (suppression_protected — sending again is
// what gets an IP blocklisted) and a platform-wide entry
// (suppression_platform). Both match ErrUnprocessable.
func (s *SuppressionsService) Delete(ctx context.Context, address string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/suppressions/" + pathSegment(address),
		idempotent: true,
		opts:       opts,
	}, nil)
}
