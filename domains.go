package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// DomainsService manages sending domains and their DNS.
type DomainsService struct{ http *httpClient }

// ListDomainsParams pages GET /v1/domains.
type ListDomainsParams struct {
	// Limit defaults to 100, which is also its maximum.
	Limit int
	// Before is the cursor.
	Before string
}

func (p *ListDomainsParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	return q
}

// DomainPage is one keyset page of domains, newest first.
//
// There is no hasMore on this endpoint; NextCursor is the end-of-list signal. On
// most accounts the first page is every domain — it is still a page, and past a
// hundred domains the rest are behind the cursor with nothing here to tell you
// so. Use All or ListAll and the question does not arise.
type DomainPage struct {
	Data       []Domain `json:"data"`
	NextCursor *string  `json:"nextCursor"`
}

// Create registers a domain and answers 201 with the DNS records to publish.
//
// Safe to repeat: a second create for the same name is refused with 409 conflict
// rather than producing a second domain, so a retry after a lost response cannot
// leave duplicates behind.
func (s *DomainsService) Create(
	ctx context.Context,
	name string,
	opts *RequestOptions,
) (*CreatedDomain, error) {
	out := &CreatedDomain{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/domains",
		body:       map[string]string{"name": name},
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// List fetches one page.
func (s *DomainsService) List(
	ctx context.Context,
	params *ListDomainsParams,
	opts *RequestOptions,
) (*DomainPage, error) {
	out := &DomainPage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/domains",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every domain.
func (s *DomainsService) All(
	ctx context.Context,
	params *ListDomainsParams,
	opts *RequestOptions,
) iter.Seq2[Domain, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[Domain], error) {
		out := &page[Domain]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/domains",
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
func (s *DomainsService) ListAll(
	ctx context.Context,
	params *ListDomainsParams,
	maxItems int,
	opts *RequestOptions,
) ([]Domain, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}

// Verify looks for the records and records the result.
//
// Branch on Verified, not on Status: Checks reports SPF and DMARC too, and
// neither of them failing stops the domain being usable.
func (s *DomainsService) Verify(
	ctx context.Context,
	domainID string,
	opts *RequestOptions,
) (*DomainVerification, error) {
	out := &DomainVerification{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/domains/" + pathSegment(domainID) + "/verify",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a domain. 204 on success.
//
// Refused with 409 domain_in_use while any message references it. That is
// deliberate: the delivery record is the product, and deleting the domain would
// take its history with it.
func (s *DomainsService) Delete(ctx context.Context, domainID string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/domains/" + pathSegment(domainID),
		idempotent: true,
		opts:       opts,
	}, nil)
}

// Setup reports who runs this domain's DNS.
func (s *DomainsService) Setup(
	ctx context.Context,
	domainID string,
	opts *RequestOptions,
) (*DomainSetup, error) {
	out := &DomainSetup{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/domains/" + pathSegment(domainID) + "/setup",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ConnectCloudflare publishes DKIM on the customer's behalf.
//
// Only DKIM is written. SPF and DMARC come back under NotPublished, untouched,
// because overwriting either is worse than asking somebody to copy a string by
// hand.
//
// Safe to repeat: the record write is an upsert and the token store is an
// on-conflict-do-update.
func (s *DomainsService) ConnectCloudflare(
	ctx context.Context,
	domainID string,
	params *ConnectCloudflareParams,
	opts *RequestOptions,
) (*CloudflarePublishResult, error) {
	if params == nil {
		params = &ConnectCloudflareParams{}
	}
	out := &CloudflarePublishResult{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/domains/" + pathSegment(domainID) + "/cloudflare",
		body:       params,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DisconnectCloudflare forgets the stored Cloudflare token.
//
// Account-scoped rather than domain-scoped (one token serves every domain), but
// it lives here because it is part of the DNS story. Always 204, whether a token
// was stored or not.
func (s *DomainsService) DisconnectCloudflare(ctx context.Context, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/account/cloudflare",
		idempotent: true,
		opts:       opts,
	}, nil)
}
