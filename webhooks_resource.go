package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// WebhooksService registers endpoints that receive delivery events.
type WebhooksService struct{ http *httpClient }

// ListWebhooksParams pages GET /v1/webhooks.
type ListWebhooksParams struct {
	Limit  int
	Before string
}

func (p *ListWebhooksParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	return q
}

// WebhookPage is one keyset page of webhooks, newest first. Never any secrets.
//
// There is no hasMore on this endpoint; NextCursor is the end-of-list signal.
type WebhookPage struct {
	Data       []Webhook `json:"data"`
	NextCursor *string   `json:"nextCursor"`
}

// Create registers an endpoint and answers 201 carrying the signing secret.
//
// The secret is shown exactly ONCE and is not retrievable afterwards, because a
// signing secret that can be re-read is one that anybody with a stolen API key
// can read too. Store it before you do anything else with the response.
//
// NOT auto-retried: repeating this creates a second webhook, and the duplicate
// would then receive every event twice, for ever.
func (s *WebhooksService) Create(
	ctx context.Context,
	endpointURL string,
	eventTypes []string,
	opts *RequestOptions,
) (*CreatedWebhook, error) {
	body := map[string]any{"url": endpointURL}
	if len(eventTypes) > 0 {
		body["eventTypes"] = eventTypes
	}
	out := &CreatedWebhook{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/webhooks",
		body:       body,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// List fetches one page.
func (s *WebhooksService) List(
	ctx context.Context,
	params *ListWebhooksParams,
	opts *RequestOptions,
) (*WebhookPage, error) {
	out := &WebhookPage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/webhooks",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every webhook.
func (s *WebhooksService) All(
	ctx context.Context,
	params *ListWebhooksParams,
	opts *RequestOptions,
) iter.Seq2[Webhook, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[Webhook], error) {
		out := &page[Webhook]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/webhooks",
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
func (s *WebhooksService) ListAll(
	ctx context.Context,
	params *ListWebhooksParams,
	maxItems int,
	opts *RequestOptions,
) ([]Webhook, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}

// Delete removes an endpoint. 204, or 404 for an unknown id.
func (s *WebhooksService) Delete(ctx context.Context, webhookID string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/webhooks/" + pathSegment(webhookID),
		idempotent: true,
		opts:       opts,
	}, nil)
}
