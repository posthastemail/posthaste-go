package posthaste

import (
	"context"
	"iter"
	"net/http"
	"net/url"
)

// BroadcastsService sends one message to every contact on a list, for
// operational mail to the account's own users.
//
// Every recipient goes through the same checks as a single send — suppressions,
// the daily and monthly allowance, content lint — and each message carries a
// one-click unsubscribe. Send only moves a broadcast out of draft; the mail goes
// out in the background, and Get is how you follow it.
//
// RETRIES. Every state change is guarded server-side, so nothing here can send
// a broadcast twice. The split is about what a caller sees after a lost
// response: the calls that START mail (Send, Resume) are not retried, so an
// uncertain outcome surfaces and the state can be read with Get; the calls that
// STOP it (Pause, Cancel) are, because giving up on one of those over a timeout
// is the worse failure.
type BroadcastsService struct{ http *httpClient }

// ListBroadcastsParams filters GET /v1/broadcasts.
type ListBroadcastsParams struct {
	// Limit defaults to 25 and caps at 100.
	Limit int
	// Before is the cursor.
	Before string
}

func (p *ListBroadcastsParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	return q
}

// BroadcastPage is one keyset page of broadcasts.
type BroadcastPage struct {
	Data       []Broadcast `json:"data"`
	HasMore    bool        `json:"hasMore"`
	NextCursor *string     `json:"nextCursor"`
}

// CreateBroadcastParams is the body of POST /v1/broadcasts.
//
// Give a Template, or a Subject with HTML or Text — not both. {{email}},
// {{name}} and any contact field can be merged.
type CreateBroadcastParams struct {
	Name string `json:"name"`
	// ListID is the lst_ id of the list to send to. Sent as `list`.
	ListID string `json:"list"`
	// Stream is a stream slug. Defaults to announcements; the transactional
	// stream is refused.
	Stream  string `json:"stream,omitempty"`
	From    string `json:"from"`
	ReplyTo string `json:"replyTo,omitempty"`
	// Template is a tpl_ id or a slug.
	Template string `json:"template,omitempty"`
	Subject  string `json:"subject,omitempty"`
	HTML     string `json:"html,omitempty"`
	Text     string `json:"text,omitempty"`
}

// UpdateBroadcastParams is the body of PATCH /v1/broadcasts/:id. Empty fields
// are left alone. Setting Template clears inline content, and setting inline
// content clears the template, so the result is always one or the other.
type UpdateBroadcastParams struct {
	Name     string `json:"name,omitempty"`
	ListID   string `json:"list,omitempty"`
	Stream   string `json:"stream,omitempty"`
	From     string `json:"from,omitempty"`
	ReplyTo  string `json:"replyTo,omitempty"`
	Template string `json:"template,omitempty"`
	Subject  string `json:"subject,omitempty"`
	HTML     string `json:"html,omitempty"`
	Text     string `json:"text,omitempty"`
}

// SendBroadcastParams is the body of POST /v1/broadcasts/:id/send.
type SendBroadcastParams struct {
	// ScheduledAt is ISO-8601, at most 30 days ahead. Empty starts now.
	ScheduledAt string `json:"scheduledAt,omitempty"`
}

// List fetches one page, newest first.
func (s *BroadcastsService) List(
	ctx context.Context,
	params *ListBroadcastsParams,
	opts *RequestOptions,
) (*BroadcastPage, error) {
	out := &BroadcastPage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/broadcasts",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every broadcast.
func (s *BroadcastsService) All(
	ctx context.Context,
	params *ListBroadcastsParams,
	opts *RequestOptions,
) iter.Seq2[Broadcast, error] {
	base := params.query()
	return paginate(ctx, base.Get("before"), func(ctx context.Context, cursor string) (*page[Broadcast], error) {
		out := &page[Broadcast]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/broadcasts",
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
func (s *BroadcastsService) ListAll(
	ctx context.Context,
	params *ListBroadcastsParams,
	maxItems int,
	opts *RequestOptions,
) ([]Broadcast, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}

// Create stores a draft. 201. Nothing is sent until Send.
//
// NOT auto-retried: each call creates another draft.
func (s *BroadcastsService) Create(
	ctx context.Context,
	params CreateBroadcastParams,
	opts *RequestOptions,
) (*Broadcast, error) {
	out := &Broadcast{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/broadcasts",
		body:       params,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Get fetches a broadcast, its Progress, and its Delivery.
func (s *BroadcastsService) Get(
	ctx context.Context,
	broadcastID string,
	opts *RequestOptions,
) (*BroadcastDetail, error) {
	out := &BroadcastDetail{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/broadcasts/" + pathSegment(broadcastID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Update edits a draft. Anything else is refused with not_a_draft.
func (s *BroadcastsService) Update(
	ctx context.Context,
	broadcastID string,
	params UpdateBroadcastParams,
	opts *RequestOptions,
) (*Broadcast, error) {
	out := &Broadcast{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPatch,
		path:       "/v1/broadcasts/" + pathSegment(broadcastID),
		body:       params,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Delete removes a draft, or a canceled broadcast that sent nothing. 204.
//
// A broadcast that sent mail keeps its record (broadcast_has_history); cancel it
// instead.
func (s *BroadcastsService) Delete(ctx context.Context, broadcastID string, opts *RequestOptions) error {
	return s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/broadcasts/" + pathSegment(broadcastID),
		idempotent: true,
		opts:       opts,
	}, nil)
}

// Send starts a broadcast now, or at params.ScheduledAt. 202.
//
// Everything that would fail the whole send is checked here, while you are
// looking: an empty list (list_empty), an unverified sender
// (domain_not_verified), a template with nothing published. An account's first
// broadcast to more than 1,000 people comes back with ReviewState "pending" and
// does not start until it is approved.
//
// NOT auto-retried. A repeat is refused with not_a_draft, so it cannot send
// twice — but that refusal would hide the success. Read Get instead.
func (s *BroadcastsService) Send(
	ctx context.Context,
	broadcastID string,
	params SendBroadcastParams,
	opts *RequestOptions,
) (*Broadcast, error) {
	out := &Broadcast{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/broadcasts/" + pathSegment(broadcastID) + "/send",
		body:       params,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Pause stops a broadcast within one recipient.
func (s *BroadcastsService) Pause(ctx context.Context, broadcastID string, opts *RequestOptions) (*Broadcast, error) {
	return s.transition(ctx, broadcastID, "pause", true, opts)
}

// Resume restarts a paused broadcast.
//
// Refused with quality_pause (ErrConflict) when the pause was for high bounce
// or complaint rates: sending the rest would harm delivery for everyone on the
// platform. Cancel it, remove the addresses that bounced, and send a new one.
func (s *BroadcastsService) Resume(ctx context.Context, broadcastID string, opts *RequestOptions) (*Broadcast, error) {
	return s.transition(ctx, broadcastID, "resume", false, opts)
}

// Cancel stops a broadcast for good. Mail already sent stays sent.
func (s *BroadcastsService) Cancel(ctx context.Context, broadcastID string, opts *RequestOptions) (*Broadcast, error) {
	return s.transition(ctx, broadcastID, "cancel", true, opts)
}

func (s *BroadcastsService) transition(
	ctx context.Context,
	broadcastID, action string,
	idempotent bool,
	opts *RequestOptions,
) (*Broadcast, error) {
	out := &Broadcast{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/broadcasts/" + pathSegment(broadcastID) + "/" + action,
		idempotent: idempotent,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Test sends the broadcast to up to five people on the account's own team.
// Anybody else is refused with not_a_team_member.
//
// Per-address outcomes: a merge field with no value is reported against that
// address, not blanked. Not counted in the broadcast's progress. NOT
// auto-retried — each call mails the test again.
func (s *BroadcastsService) Test(
	ctx context.Context,
	broadcastID string,
	to []string,
	opts *RequestOptions,
) ([]BroadcastTestResult, error) {
	var out struct {
		Data []BroadcastTestResult `json:"data"`
	}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/broadcasts/" + pathSegment(broadcastID) + "/test",
		body:       map[string][]string{"to": to},
		idempotent: false,
		opts:       opts,
	}, &out)
	if err != nil {
		return nil, err
	}
	return out.Data, nil
}
