package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// ContactsService is the address book, for operational mail to the account's
// own users — outage notices, terms changes, release notes. Not newsletters,
// and not bought lists: every contact records where permission to mail them
// came from, and there is no way to create one without saying.
//
// Whether a contact may be mailed is NOT stored on the contact. It is the
// suppression list's answer, read on every request, so Contact.Suppressed can
// never disagree with what a send would do.
type ContactsService struct{ http *httpClient }

// ListContactsParams filters GET /v1/contacts.
type ListContactsParams struct {
	// Limit defaults to 50 and caps at 200.
	Limit int
	// Before is the cursor.
	Before string
	// Search matches anywhere in the address or the name.
	Search string
	// ListID narrows it to one list's members. Sent as `list`.
	ListID string
}

func (p *ListContactsParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	setQuery(q, "search", p.Search)
	setQuery(q, "list", p.ListID)
	return q
}

// ContactPage is one keyset page of contacts.
type ContactPage struct {
	Data       []Contact `json:"data"`
	HasMore    bool      `json:"hasMore"`
	NextCursor *string   `json:"nextCursor"`
	// Total is every contact on the account, whatever the filters — the number
	// the plan's contact limit counts.
	Total int `json:"total"`
}

// CreateContactParams is the body of POST /v1/contacts.
type CreateContactParams struct {
	Email  string            `json:"email"`
	Name   string            `json:"name,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	// Consent is one of ConsentSources, and is required.
	Consent string `json:"consent"`
	// ListIDs puts the new contact on up to 20 lists. Sent as `lists`.
	ListIDs []string `json:"lists,omitempty"`
}

// ImportContactRow is one row of an import.
type ImportContactRow struct {
	Email  string            `json:"email"`
	Name   string            `json:"name,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
}

// ImportContactsParams is the body of POST /v1/contacts/import.
type ImportContactsParams struct {
	// Contacts is 1 to 1,000 rows.
	Contacts []ImportContactRow `json:"contacts"`
	Consent  string             `json:"consent"`
	// ListID is a list to add every imported contact to, new and existing
	// alike. Sent as `list`.
	ListID string `json:"list,omitempty"`
}

// UpdateContactParams is the body of PATCH /v1/contacts/:id.
//
// A NIL POINTER LEAVES A FIELD ALONE. The address is the identity: delete and
// re-add to change it.
type UpdateContactParams struct {
	Name *string
	// ClearName removes the name. Separate from Name for the reason
	// UpdateVerificationSettings.ClearLogo is: a nil pointer means "leave it
	// alone", and JSON has no third state for one.
	ClearName bool
	// Fields REPLACES the whole set when non-nil. Send the ones you want to keep.
	Fields map[string]string
}

// List fetches one page, newest first.
func (s *ContactsService) List(
	ctx context.Context,
	params *ListContactsParams,
	opts *RequestOptions,
) (*ContactPage, error) {
	out := &ContactPage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/contacts",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every contact matching the filter.
func (s *ContactsService) All(
	ctx context.Context,
	params *ListContactsParams,
	opts *RequestOptions,
) iter.Seq2[Contact, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[Contact], error) {
		out := &page[Contact]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/contacts",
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
func (s *ContactsService) ListAll(
	ctx context.Context,
	params *ListContactsParams,
	maxItems int,
	opts *RequestOptions,
) ([]Contact, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}

// Create adds one contact. 201.
//
// Safe to repeat: an address already in the book is refused with
// contact_exists (ErrConflict), carrying the existing contact's id, so a retry
// after a lost response cannot leave a duplicate behind.
func (s *ContactsService) Create(
	ctx context.Context,
	params CreateContactParams,
	opts *RequestOptions,
) (*Contact, error) {
	out := &Contact{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/contacts",
		body:       params,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Import merges up to 1,000 rows by address.
//
// PER-ROW OUTCOMES, NOT ALL-OR-NOTHING. A mistyped address comes back in
// Invalid with its index and the other rows go in. An address already in the
// book is updated rather than duplicated and keeps its original consent record.
// New rows past the plan's limit are counted in OverLimit rather than refused
// with the batch — check it.
//
// Safe to repeat, because it is an upsert by address: a replayed import reports
// its rows as Updated rather than Created.
func (s *ContactsService) Import(
	ctx context.Context,
	params ImportContactsParams,
	opts *RequestOptions,
) (*ImportContactsResult, error) {
	out := &ImportContactsResult{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/contacts/import",
		body:       params,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Get fetches one contact, with the lists it is on.
func (s *ContactsService) Get(
	ctx context.Context,
	contactID string,
	opts *RequestOptions,
) (*ContactDetail, error) {
	out := &ContactDetail{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/contacts/" + pathSegment(contactID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update changes the name and the fields.
func (s *ContactsService) Update(
	ctx context.Context,
	contactID string,
	params UpdateContactParams,
	opts *RequestOptions,
) (*Contact, error) {
	// A map, not a struct: `omitempty` cannot express "send an explicit null",
	// and clearing a name needs exactly that.
	body := map[string]any{}
	if params.ClearName {
		body["name"] = nil
	} else if params.Name != nil {
		body["name"] = *params.Name
	}
	if params.Fields != nil {
		body["fields"] = params.Fields
	}

	out := &Contact{}
	err := s.http.decode(ctx, request{
		method: http.MethodPatch,
		path:   "/v1/contacts/" + pathSegment(contactID),
		body:   body,
		// It sets values rather than adding to them, so a repeat lands on the
		// same state.
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a contact from the book and from every list. 204.
//
// It does NOT remove a suppression: deleting somebody who unsubscribed and
// importing them again is not a way to mail them again.
func (s *ContactsService) Delete(ctx context.Context, contactID string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/contacts/" + pathSegment(contactID),
		idempotent: true,
		opts:       opts,
	}, nil)
}
