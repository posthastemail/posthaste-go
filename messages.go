package posthaste

import (
	"context"
	"iter"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// MessagesService reads the delivery record back.
type MessagesService struct{ http *httpClient }

// ListMessagesParams filters the message log. A zero field means "not asked
// for".
type ListMessagesParams struct {
	// Limit defaults to 50 server-side and caps at 100.
	Limit int
	// Before is the cursor: the id of the last row you received.
	Before string

	Status string
	Stream string
	// Tags is NARROWING, never widening: two tags means messages carrying both.
	Tags []string
	// Metadata is one exact key:value pair.
	Metadata string
	To       string
	Search   string
	Domain   string
	// From and Until bound the created-at window, RFC 3339.
	From  string
	Until string
}

func (p *ListMessagesParams) query() url.Values {
	q := url.Values{}
	if p == nil {
		return q
	}
	setQueryInt(q, "limit", p.Limit)
	setQuery(q, "before", p.Before)
	setQuery(q, "status", p.Status)
	setQuery(q, "stream", p.Stream)
	setQuery(q, "metadata", p.Metadata)
	setQuery(q, "to", p.To)
	setQuery(q, "search", p.Search)
	setQuery(q, "domain", p.Domain)
	setQuery(q, "from", p.From)
	setQuery(q, "until", p.Until)
	for _, tag := range p.Tags {
		if tag != "" {
			// Added, not set: an array parameter is REPEATED on the wire.
			q.Add("tag", tag)
		}
	}
	return q
}

// MessagePage is one keyset page of the message log, newest first.
type MessagePage struct {
	Data []MessageSummary `json:"data"`
	// HasMore is sent by this endpoint and is the correct loop condition here.
	// NextCursor is populated from the last row of a page and stays non-nil on
	// the final one.
	HasMore    bool    `json:"hasMore"`
	NextCursor *string `json:"nextCursor"`
}

// List fetches one page.
func (s *MessagesService) List(
	ctx context.Context,
	params *ListMessagesParams,
	opts *RequestOptions,
) (*MessagePage, error) {
	out := &MessagePage{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/messages",
		query:      params.query(),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// All walks every page and yields every message matching the filter.
//
//	for message, err := range ph.Messages.All(ctx, &posthaste.ListMessagesParams{
//	    Status: "bounced",
//	}, nil) {
//	    if err != nil {
//	        return err
//	    }
//	    suppress(message.To)
//	}
//
// One page is in memory at a time, and breaking out of the loop stops fetching.
func (s *MessagesService) All(
	ctx context.Context,
	params *ListMessagesParams,
	opts *RequestOptions,
) iter.Seq2[MessageSummary, error] {
	base := params.query()
	start := base.Get("before")
	return paginate(ctx, start, func(ctx context.Context, cursor string) (*page[MessageSummary], error) {
		out := &page[MessageSummary]{}
		err := s.http.decode(ctx, request{
			method:     http.MethodGet,
			path:       "/v1/messages",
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

// ListAll drains All into a slice, up to maxItems. Pass DefaultMaxItems if you
// have no opinion.
func (s *MessagesService) ListAll(
	ctx context.Context,
	params *ListMessagesParams,
	maxItems int,
	opts *RequestOptions,
) ([]MessageSummary, error) {
	return Collect(s.All(ctx, params, opts), maxItems)
}

// Get fetches the waybill: content, every event, and the hash linkage, with the
// chain re-verified on read (RecordIntact).
func (s *MessagesService) Get(
	ctx context.Context,
	messageID string,
	opts *RequestOptions,
) (*Message, error) {
	out := &Message{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/messages/" + pathSegment(messageID),
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DownloadAttachment fetches the stored bytes of one attachment.
//
// The attachment id comes from Get(id).Content.Attachments[n].ID. The server
// serves the file with Content-Disposition: attachment and only ever an inert
// content type, both echoed here for callers who re-serve it.
func (s *MessagesService) DownloadAttachment(
	ctx context.Context,
	messageID, attachmentID string,
	opts *RequestOptions,
) (*DownloadedAttachment, error) {
	response, err := s.http.do(ctx, request{
		method: http.MethodGet,
		path: "/v1/messages/" + pathSegment(messageID) +
			"/attachments/" + pathSegment(attachmentID),
		idempotent: true,
		binary:     true,
		opts:       opts,
	})
	if err != nil {
		return nil, err
	}

	contentType := response.header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	return &DownloadedAttachment{
		Content:     response.body,
		ContentType: contentType,
		Filename:    filenameFromDisposition(response.header.Get("Content-Disposition")),
	}, nil
}

// MessageStatsParams narrows GET /v1/stats/messages.
type MessageStatsParams struct {
	// Days is the window length. Defaults to 30 server-side.
	Days int
	// Domain narrows to one sending domain.
	Domain string
	// TZ is an IANA zone name, e.g. Europe/London, deciding where a day starts.
	TZ string
}

// Stats fetches daily volume, with the previous window for comparison.
//
// The rates here are PERCENTAGES over settled mail (Total minus Pending).
// Account.Usage reports its rates as FRACTIONS over everything sent — the two
// endpoints genuinely differ, and dividing one by 100 to compare them is not
// enough.
func (s *MessagesService) Stats(
	ctx context.Context,
	params *MessageStatsParams,
	opts *RequestOptions,
) (*MessageStats, error) {
	q := url.Values{}
	if params != nil {
		setQueryInt(q, "days", params.Days)
		setQuery(q, "domain", params.Domain)
		setQuery(q, "tz", params.TZ)
	}
	out := &MessageStats{}
	err := s.http.decode(ctx, request{
		method:     http.MethodGet,
		path:       "/v1/stats/messages",
		query:      q,
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// filenameFromDisposition reads the filename out of a Content-Disposition
// header.
//
// filename*= (RFC 5987) is preferred over filename= when both are present,
// because the plain one is the ASCII fallback and loses every non-Latin
// character in the name. mime.ParseMediaType decodes the percent-encoding and
// the charset for us; a hand-rolled split on ';' gets the quoting wrong on the
// first filename containing a semicolon.
func filenameFromDisposition(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	if extended, ok := params["filename*"]; ok && extended != "" {
		return extended
	}
	return strings.TrimSpace(params["filename"])
}
