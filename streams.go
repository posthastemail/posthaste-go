package posthaste

import (
	"context"
	"net/http"
)

// StreamsService separates traffic that shares a sending IP.
//
// The stream a message is sent on decides which suppressions apply to it. A
// complaint or an unsubscribe is confined to the stream that earned it, so
// somebody who reports your newsletter still receives their password reset. A
// hard bounce or a spam trap is account-wide regardless — a dead mailbox is a
// fact about the address, and no stream is a way around it.
type StreamsService struct{ http *httpClient }

// List returns every stream on the account, default first.
//
// Not paged by the API, so there is no All or ListAll here.
func (s *StreamsService) List(ctx context.Context, opts *RequestOptions) ([]MessageStream, error) {
	var out struct {
		Data []MessageStream `json:"data"`
	}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/streams",
		idempotent: true,
		opts:       opts,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Create adds a stream. 201.
//
// NOT auto-retried: a 409 for a slug that is already taken is the answer, not a
// transient failure to paper over.
func (s *StreamsService) Create(
	ctx context.Context,
	slug, name string,
	opts *RequestOptions,
) (*MessageStream, error) {
	out := &MessageStream{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/streams",
		body:       map[string]string{"slug": slug, "name": name},
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}
