package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// AccountService reads who this key belongs to and where the account stands.
type AccountService struct{ http *httpClient }

// Me reports who this key belongs to, its scopes, plan and caps.
func (s *AccountService) Me(ctx context.Context, opts *RequestOptions) (*Account, error) {
	out := &Account{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/me",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Verify replays the account's ENTIRE event chain.
//
// The strong claim, not the per-message one: nothing in the whole delivery
// history has been altered or removed. Expensive by design; not a health check to
// run on every request.
func (s *AccountService) Verify(ctx context.Context, opts *RequestOptions) (*ChainVerification, error) {
	out := &ChainVerification{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/account/verify",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Usage reports the current UTC month, with the daily series.
func (s *AccountService) Usage(ctx context.Context, opts *RequestOptions) (*Usage, error) {
	out := &Usage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/usage",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// APIKeysService lists the keys on the account. Read only, and that is the whole
// resource.
//
// Creating and revoking keys requires a signed-in owner or admin and refuses a
// bearer key outright: a server-side credential that could mint more credentials
// would make every narrow key one request away from a full one.
type APIKeysService struct{ http *httpClient }

// ListAPIKeysParams pages GET /v1/api-keys.
type ListAPIKeysParams struct {
	Limit  int
	Before string
}

func (p *ListAPIKeysParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	return q
}

// APIKeyPage is one keyset page of keys, revoked ones included.
//
// Revoked keys count towards the limit, so an account that has rotated its
// credentials a few times will have more than one page. There is no hasMore;
// NextCursor is the end-of-list signal.
type APIKeyPage struct {
	Data       []APIKey `json:"data"`
	NextCursor *string  `json:"nextCursor"`
}

// List fetches one page.
func (s *APIKeysService) List(
	ctx context.Context,
	params *ListAPIKeysParams,
	opts *RequestOptions,
) (*APIKeyPage, error) {
	out := &APIKeyPage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/api-keys",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every key.
func (s *APIKeysService) All(
	ctx context.Context,
	params *ListAPIKeysParams,
	opts *RequestOptions,
) iter.Seq2[APIKey, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[APIKey], error) {
		out := &page[APIKey]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/api-keys",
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
func (s *APIKeysService) ListAll(
	ctx context.Context,
	params *ListAPIKeysParams,
	maxItems int,
	opts *RequestOptions,
) ([]APIKey, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}
