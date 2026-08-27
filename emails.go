package posthaste

import (
	"context"
	"encoding/json"
	"net/http"
)

// EmailsService sends mail.
type EmailsService struct{ http *httpClient }

// Send posts one message to POST /v1/emails.
//
// RETRIES. A send is only repeated automatically when params.IdempotencyKey is
// set, because without one a retry after a lost response sends the email twice.
// Setting it is the single most useful thing you can do here.
func (s *EmailsService) Send(
	ctx context.Context,
	params *SendEmailParams,
	opts *RequestOptions,
) (*SendEmailResult, error) {
	if params == nil {
		return nil, &Error{Status: 0, Type: "invalid_request", Message: "Send needs parameters."}
	}

	response, err := s.http.do(ctx, request{
		method: http.MethodPost,
		path:   "/v1/emails",
		body:   params,
		// The whole rule, in one expression.
		idempotent: params.IdempotencyKey != "",
		opts:       opts,
	})
	if err != nil {
		return nil, err
	}

	result := &SendEmailResult{}
	if len(response.body) > 0 {
		if err := json.Unmarshal(response.body, result); err != nil {
			return nil, &Error{
				Status:  response.status,
				Type:    "unknown_error",
				Message: "Posthaste accepted the send but answered with a body this SDK could not read.",
				Body:    json.RawMessage(response.body),
				Err:     err,
			}
		}
	}
	// Read from the BODY, not from status == 200. The body is the authoritative
	// answer and survives a proxy that normalises a 202 to a 200; the status is a
	// corroborating signal, not the source of truth.
	result.Duplicate = result.Status == "duplicate"
	return result, nil
}

// SendBatch posts up to 100 messages to POST /v1/emails/batch, with per-item
// outcomes.
//
// 202 when at least one was accepted, 422 when none were. NOT auto-retried:
// repeating a batch without per-item idempotency keys sends everything twice.
// With them, a retry replays instead.
func (s *EmailsService) SendBatch(
	ctx context.Context,
	messages []SendEmailParams,
	opts *RequestOptions,
) (*BatchResult, error) {
	body := struct {
		Messages []SendEmailParams `json:"messages"`
	}{Messages: messages}

	out := &BatchResult{}
	err := s.http.decode(ctx, request{
		method:     http.MethodPost,
		path:       "/v1/emails/batch",
		body:       body,
		idempotent: false,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CancelSchedule cancels a scheduled send.
//
// Succeeds until the message is released to delivery, which happens within about
// a minute of its scheduled time. A message that already released returns an
// error matching ErrSchedule carrying its current status; a cancel retried after
// a lost response returns success again rather than erroring.
func (s *EmailsService) CancelSchedule(
	ctx context.Context,
	messageID string,
	opts *RequestOptions,
) (*CancelScheduleResult, error) {
	out := &CancelScheduleResult{}
	err := s.http.decode(ctx, request{
		method:     http.MethodDelete,
		path:       "/v1/emails/" + pathSegment(messageID) + "/schedule",
		idempotent: true,
		opts:       opts,
	}, out)
	if err != nil {
		return nil, err
	}
	return out, nil
}
