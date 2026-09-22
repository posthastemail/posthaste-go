package posthaste

import (
	"context"
	"net/http"
)

// ListsService manages contact lists: named groupings of contacts, and what a
// broadcast is sent to.
type ListsService struct{ http *httpClient }

// CreateListParams is the body of POST /v1/lists.
type CreateListParams struct {
	// Name is unique per account, ignoring case.
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// UpdateListParams is the body of PATCH /v1/lists/:id. A nil pointer leaves a
// field alone.
type UpdateListParams struct {
	Name        *string
	Description *string
	// ClearDescription removes the description — see UpdateContactParams.ClearName.
	ClearDescription bool
}

// List returns every list, by name, with its member count.
//
// Not paged by the API — the plan caps how many lists an account holds — so
// there is no All or ListAll here.
func (s *ListsService) List(ctx context.Context, opts *RequestOptions) ([]ContactList, error) {
	var out struct {
		Data []ContactList `json:"data"`
	}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/lists",
		idempotent: true,
		opts:       opts,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Data, nil
}

// Create makes a list. 201.
//
// NOT auto-retried: a repeat after a lost response would come back name_taken
// — about the list the first attempt created — which reads as a failure and
// carries no id to recover it by.
func (s *ListsService) Create(
	ctx context.Context,
	params CreateListParams,
	opts *RequestOptions,
) (*ContactList, error) {
	out := &ContactList{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/lists",
		body:       params,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Get fetches one list.
func (s *ListsService) Get(ctx context.Context, listID string, opts *RequestOptions) (*ContactList, error) {
	out := &ContactList{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/lists/" + pathSegment(listID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update renames a list or changes its description.
func (s *ListsService) Update(
	ctx context.Context,
	listID string,
	params UpdateListParams,
	opts *RequestOptions,
) (*ContactList, error) {
	body := map[string]any{}
	if params.Name != nil {
		body["name"] = *params.Name
	}
	if params.ClearDescription {
		body["description"] = nil
	} else if params.Description != nil {
		body["description"] = *params.Description
	}

	out := &ContactList{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPatch,
		path:       "/v1/lists/" + pathSegment(listID),
		body:       body,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes the list only. Its contacts stay in the book. 204.
func (s *ListsService) Delete(ctx context.Context, listID string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/lists/" + pathSegment(listID),
		idempotent: true,
		opts:       opts,
	}, nil)
}

// AddMembers adds existing contacts by con_ id, up to 1,000.
//
// Idempotent by contract: a contact already on the list is counted in
// AlreadyMembers, and an id that names no contact comes back in NotFound rather
// than failing the rest.
func (s *ListsService) AddMembers(
	ctx context.Context,
	listID string,
	contactIDs []string,
	opts *RequestOptions,
) (*AddListMembersResult, error) {
	out := &AddListMembersResult{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/lists/" + pathSegment(listID) + "/members",
		body:       map[string][]string{"contacts": contactIDs},
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RemoveMember takes one contact off a list. It stays in the book. 204.
func (s *ListsService) RemoveMember(
	ctx context.Context,
	listID, contactID string,
	opts *RequestOptions,
) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/lists/" + pathSegment(listID) + "/members/" + pathSegment(contactID),
		idempotent: true,
		opts:       opts,
	}, nil)
}
