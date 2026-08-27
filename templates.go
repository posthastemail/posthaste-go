package posthaste

import (
	"context"
	"net/http"
)

// TemplatesService manages stored content, sent by name.
//
// A published version never changes: editing publishes a new one, and a send
// records which version it used. That is what lets a delivery record still say
// what a message contained after the template has moved on.
type TemplatesService struct{ http *httpClient }

// List returns every template on the account.
//
// Not paged by the API — the whole set comes back in one response — so there is
// no All or ListAll here, and adding a fake one would imply a cursor that does
// not exist.
func (s *TemplatesService) List(ctx context.Context, opts *RequestOptions) ([]Template, error) {
	var out struct {
		Data []Template `json:"data"`
	}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/templates",
		idempotent: true,
		opts:       opts,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Get fetches one template.
func (s *TemplatesService) Get(
	ctx context.Context,
	templateID string,
	opts *RequestOptions,
) (*Template, error) {
	out := &Template{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/templates/" + pathSegment(templateID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Versions lists a template's published versions, newest first.
func (s *TemplatesService) Versions(
	ctx context.Context,
	templateID string,
	opts *RequestOptions,
) ([]TemplateVersion, error) {
	var out struct {
		Data []TemplateVersion `json:"data"`
	}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/templates/" + pathSegment(templateID) + "/versions",
		idempotent: true,
		opts:       opts,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Preview renders a template. It sends nothing.
//
// It fails exactly the way a send fails, with the same error type and the same
// list of missing variables, so a preview that passes means the send will. To
// test for real, send it to yourself with Emails.Send and a Template — that path
// is the one with the suppression check, the throttle and the signing on it.
func (s *TemplatesService) Preview(
	ctx context.Context,
	templateID string,
	params *PreviewTemplateParams,
	opts *RequestOptions,
) (*TemplatePreview, error) {
	if params == nil {
		params = &PreviewTemplateParams{}
	}
	out := &TemplatePreview{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/templates/" + pathSegment(templateID) + "/preview",
		body:       params,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Create stores a template, published at version 1. 201.
//
// Not auto-retried: a 409 for a slug already taken is the answer, not a
// transient failure to paper over.
func (s *TemplatesService) Create(
	ctx context.Context,
	params *CreateTemplateParams,
	opts *RequestOptions,
) (*Template, error) {
	if params == nil {
		return nil, &Error{Status: 0, Type: "invalid_request", Message: "Create needs parameters."}
	}
	out := &Template{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/templates",
		body:       params,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update edits a template. Anything touching content publishes a NEW version; a
// name on its own is a rename.
//
// A published version is never edited — a delivery record points at it, and
// "what did this message say" has to keep having an answer.
func (s *TemplatesService) Update(
	ctx context.Context,
	templateID string,
	params *UpdateTemplateParams,
	opts *RequestOptions,
) (*Template, error) {
	if params == nil {
		return nil, &Error{Status: 0, Type: "invalid_request", Message: "Update needs parameters."}
	}
	out := &Template{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPatch,
		path:       "/v1/templates/" + pathSegment(templateID),
		body:       params,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a template. Refused once anything has been sent from it.
func (s *TemplatesService) Delete(ctx context.Context, templateID string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/templates/" + pathSegment(templateID),
		idempotent: true,
		opts:       opts,
	}, nil)
}
