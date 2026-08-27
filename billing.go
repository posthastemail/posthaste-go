package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// BillingService reads the commercial record.
//
// All four billing reads accept billing:read OR account:read; an API key cannot
// hold billing:read, so in practice account:read is the one that gets you in.
// Money is always in minor units.
type BillingService struct{ http *httpClient }

// Get reads plan, subscription, profile, payments and the price list.
func (s *BillingService) Get(ctx context.Context, opts *RequestOptions) (*Billing, error) {
	out := &Billing{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/billing",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ListHistoryParams pages GET /v1/billing/history.
type ListHistoryParams struct {
	Limit int
	// After is a SEQUENCE NUMBER, not a prefixed id. Passing an id gets 400
	// invalid_request. NextCursor is that number rendered as a string, so passing
	// it straight back is correct.
	After string
}

func (p *ListHistoryParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "after", p.After)
	return q
}

// History fetches one page of the hash-chained commercial record.
//
// THE ODD ONE OUT, in two ways a caller who assumes the house style will get
// wrong:
//
//   - It reads FORWARD. Events come back oldest first and the page resumes from
//     After, not Before. That is not stylistic: a hash chain is verified from its
//     start, and a record that renders in a different order than it verifies in
//     is one people stop trusting.
//   - After is a sequence number rather than a prefixed id.
func (s *BillingService) History(
	ctx context.Context,
	params *ListHistoryParams,
	opts *RequestOptions,
) (*BillingHistory, error) {
	out := &BillingHistory{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/billing/history",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AllHistory walks every page and yields every billing event, oldest first.
//
// It yields the EVENTS only. Chain is per-response, so if you need the
// verification as well, call History and read it from there.
func (s *BillingService) AllHistory(
	ctx context.Context,
	params *ListHistoryParams,
	opts *RequestOptions,
) iter.Seq2[BillingEvent, error] {
	base := params.query()
	// `after`, not `before` — the whole reason this endpoint needs its own
	// walker.
	return paginate(ctx, base.Get("after"), func(ctx context.Context, cursor string) (*page[BillingEvent], error) {
		out := &page[BillingEvent]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/billing/history",
			query:      cursorQuery(base, "after", cursor),
			idempotent: true,
			opts:       opts,
		}, out)
		if err != nil {
			return nil, err
		}
		return out, nil
	})
}

// ListAllHistory drains AllHistory into a slice, up to maxItems.
func (s *BillingService) ListAllHistory(
	ctx context.Context,
	params *ListHistoryParams,
	maxItems int,
	opts *RequestOptions,
) ([]BillingEvent, error) {
	return Collect(s.AllHistory(ctx, params, opts), maxItems)
}

// ListInvoicesParams pages GET /v1/billing/invoices.
type ListInvoicesParams struct {
	// Limit defaults to 50.
	Limit  int
	Before string
}

func (p *ListInvoicesParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	return q
}

// InvoicePage is one keyset page of invoices, newest first.
//
// There is no hasMore here. An account past its fiftieth invoice that reads only
// Data is silently short of its own financial record — follow NextCursor, or use
// AllInvoices.
type InvoicePage struct {
	Data       []Invoice `json:"data"`
	NextCursor *string   `json:"nextCursor"`
}

// Invoices fetches one page.
func (s *BillingService) Invoices(
	ctx context.Context,
	params *ListInvoicesParams,
	opts *RequestOptions,
) (*InvoicePage, error) {
	out := &InvoicePage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/billing/invoices",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AllInvoices walks every page and yields every invoice.
func (s *BillingService) AllInvoices(
	ctx context.Context,
	params *ListInvoicesParams,
	opts *RequestOptions,
) iter.Seq2[Invoice, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[Invoice], error) {
		out := &page[Invoice]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/billing/invoices",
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

// ListAllInvoices drains AllInvoices into a slice, up to maxItems.
func (s *BillingService) ListAllInvoices(
	ctx context.Context,
	params *ListInvoicesParams,
	maxItems int,
	opts *RequestOptions,
) ([]Invoice, error) {
	return Collect(s.AllInvoices(ctx, params, opts), maxItems)
}

// Invoice fetches the same document as the list, plus the supplier block.
func (s *BillingService) Invoice(
	ctx context.Context,
	invoiceID string,
	opts *RequestOptions,
) (*InvoiceDetail, error) {
	out := &InvoiceDetail{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/billing/invoices/" + pathSegment(invoiceID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}
