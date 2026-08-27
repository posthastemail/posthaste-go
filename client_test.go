package posthaste

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestNewRefusesAnEmptyKey(t *testing.T) {
	for _, key := range []string{"", "   "} {
		if _, err := New(key); err == nil {
			t.Fatalf("New(%q) accepted an empty key", key)
		} else if !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("New(%q) = %v, want ErrInvalidRequest", key, err)
		}
	}
}

func TestBaseURLTrailingSlashesAreStripped(t *testing.T) {
	client, err := New(testKey, WithBaseURL("https://mail.internal.example/api///"))
	if err != nil {
		t.Fatal(err)
	}
	if got := client.BaseURL(); got != "https://mail.internal.example/api" {
		t.Fatalf("BaseURL() = %q", got)
	}
}

func TestDefaultBaseURLIsTheHostedAPI(t *testing.T) {
	client, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	if client.BaseURL() != DefaultBaseURL {
		t.Fatalf("BaseURL() = %q, want %q", client.BaseURL(), DefaultBaseURL)
	}
}

func TestEveryRequestCarriesTheBearerTokenAndUserAgent(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{"id":"acct_1"}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Account.Me(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	got := s.at(0).Header
	if want := "Bearer " + testKey; got.Get("Authorization") != want {
		t.Fatalf("Authorization = %q, want %q", got.Get("Authorization"), want)
	}
	if ua := got.Get("User-Agent"); !strings.HasPrefix(ua, "posthaste-go/") {
		t.Fatalf("User-Agent = %q", ua)
	}
	if got.Get("Accept") != "application/json" {
		t.Fatalf("Accept = %q", got.Get("Accept"))
	}
}

func TestNeitherClientNorCallHeadersCanReplaceAuthorization(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{}`)
	client, _ := newTestClient(t, s, WithHeader("Authorization", "Bearer someone-elses-key"))

	perCall := &RequestOptions{Header: http.Header{"authorization": []string{"Bearer nope"}}}
	if _, err := client.Account.Me(context.Background(), perCall); err != nil {
		t.Fatal(err)
	}

	if got := s.at(0).Header.Get("Authorization"); got != "Bearer "+testKey {
		t.Fatalf("a caller header replaced the credential: %q", got)
	}
	if n := len(s.at(0).Header.Values("Authorization")); n != 1 {
		t.Fatalf("Authorization sent %d times, want 1", n)
	}
}

func TestPerClientAndPerCallHeadersAreSent(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{}`)
	client, _ := newTestClient(t, s, WithHeader("X-Trace-Id", "trace-1"))

	opts := &RequestOptions{Header: http.Header{"X-Request-Id": []string{"req-9"}}}
	if _, err := client.Account.Me(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if got := s.at(0).Header.Get("X-Trace-Id"); got != "trace-1" {
		t.Fatalf("X-Trace-Id = %q", got)
	}
	if got := s.at(0).Header.Get("X-Request-Id"); got != "req-9" {
		t.Fatalf("X-Request-Id = %q", got)
	}
}

func TestSendPostsTheCamelCaseBody(t *testing.T) {
	s := jsonStub(t, http.StatusAccepted, `{"id":"msg_1","status":"queued"}`)
	client, _ := newTestClient(t, s)

	sent, err := client.Emails.Send(context.Background(), &SendEmailParams{
		From:            "Acme <billing@acme.example>",
		To:              []string{"customer@example.com"},
		Subject:         "Your receipt",
		HTML:            "<p>Thanks.</p>",
		ReplyTo:         "support@acme.example",
		ListUnsubscribe: "<mailto:unsub@acme.example>",
		TemplateVersion: 3,
		IdempotencyKey:  "receipt-4471",
		ScheduledAt:     "2026-09-01T09:00:00Z",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sent.ID != "msg_1" || sent.Status != "queued" {
		t.Fatalf("send result = %+v", sent)
	}
	if sent.Duplicate {
		t.Fatal("a queued send is not a duplicate")
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(s.at(0).Body), &body); err != nil {
		t.Fatalf("body was not JSON: %v", err)
	}
	for _, key := range []string{
		"from", "to", "subject", "html", "replyTo", "listUnsubscribe",
		"templateVersion", "idempotencyKey", "scheduledAt",
	} {
		if _, ok := body[key]; !ok {
			t.Errorf("body is missing %q: %v", key, body)
		}
	}
	// `to` is always an array on the wire, even for one recipient — the API
	// accepts either, and picking one spelling means there is only one shape to
	// get right.
	if _, ok := body["to"].([]any); !ok {
		t.Errorf("to = %#v, want an array", body["to"])
	}
	if s.at(0).Header.Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type = %q", s.at(0).Header.Get("Content-Type"))
	}
	// The header that looks like it works but does not. Sending it would give a
	// caller no idempotency and no warning that they have none.
	if got := s.at(0).Header.Get("Idempotency-Key"); got != "" {
		t.Errorf("the SDK sent an Idempotency-Key header: %q", got)
	}
}

func TestDuplicateIsReadFromTheBodyNotTheStatus(t *testing.T) {
	// A proxy that normalises a 202 to a 200 must not change the answer, and
	// neither must one that leaves a duplicate on a 202.
	s := jsonStub(t, http.StatusAccepted, `{"id":"msg_1","status":"duplicate"}`)
	client, _ := newTestClient(t, s)

	sent, err := client.Emails.Send(context.Background(), &SendEmailParams{
		From: "billing@acme.example", To: []string{"customer@example.com"},
		Text: "hello", IdempotencyKey: "receipt-1",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !sent.Duplicate {
		t.Fatal("status duplicate on a 202 must still report Duplicate")
	}
}

func TestAttachmentsAreBase64EncodedOnce(t *testing.T) {
	s := jsonStub(t, http.StatusAccepted, `{"id":"msg_1","status":"queued"}`)
	client, _ := newTestClient(t, s)

	raw := []byte{0x00, 0xff, 0x10, 'h', 'i'}
	_, err := client.Emails.Send(context.Background(), &SendEmailParams{
		From: "billing@acme.example", To: []string{"customer@example.com"}, Text: "see attached",
		Attachments: []Attachment{{Filename: "r.pdf", ContentType: "application/pdf", Content: raw}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var body struct {
		Attachments []struct {
			Content string `json:"content"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(s.at(0).Body), &body); err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(body.Attachments[0].Content)
	if err != nil {
		t.Fatalf("content is not base64: %v", err)
	}
	if string(decoded) != string(raw) {
		t.Fatalf("content round-tripped to %v, want %v — double-encoded?", decoded, raw)
	}
}

func TestSendWithoutAnIdempotencyKeyIsNotRepeated(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
	})
	client, _ := newTestClient(t, s)

	_, err := client.Emails.Send(context.Background(), &SendEmailParams{
		From: "billing@acme.example", To: []string{"customer@example.com"}, Text: "hello",
	}, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if s.count() != 1 {
		t.Fatalf("a send with no idempotency key was attempted %d times — that sends the mail twice", s.count())
	}
}

func TestSendWithAnIdempotencyKeyIsRepeated(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"msg_1","status":"queued"}`))
	})
	client, _ := newTestClient(t, s)

	sent, err := client.Emails.Send(context.Background(), &SendEmailParams{
		From: "billing@acme.example", To: []string{"customer@example.com"},
		Text: "hello", IdempotencyKey: "receipt-1",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sent.ID != "msg_1" {
		t.Fatalf("sent = %+v", sent)
	}
	if s.count() != 2 {
		t.Fatalf("attempts = %d, want 2", s.count())
	}
	// The retry must carry the same body. A reused io.Reader would send an empty
	// one, and the server would answer with a validation error that looks nothing
	// like the transient failure that caused the retry.
	if s.at(0).Body != s.at(1).Body {
		t.Fatalf("retry body differs:\n first: %s\nsecond: %s", s.at(0).Body, s.at(1).Body)
	}
}

func TestBatchIsNeverRepeated(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
	})
	client, _ := newTestClient(t, s)

	_, err := client.Emails.SendBatch(context.Background(), []SendEmailParams{
		{From: "billing@acme.example", To: []string{"a@example.com"}, Text: "one"},
	}, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if s.count() != 1 {
		t.Fatalf("a batch was attempted %d times — that sends everything twice", s.count())
	}
}

func TestWebhookCreateIsNeverRepeated(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"down"}}`))
	})
	client, _ := newTestClient(t, s)

	if _, err := client.Webhooks.Create(context.Background(), "https://hooks.example.com/ph", nil, nil); err == nil {
		t.Fatal("want an error")
	}
	if s.count() != 1 {
		t.Fatalf("webhooks.Create was attempted %d times — the duplicate receives every event twice, for ever", s.count())
	}
}

func TestArrayQueryParametersAreRepeatedNotJoined(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{"data":[],"hasMore":false,"nextCursor":null}`)
	client, _ := newTestClient(t, s)

	_, err := client.Messages.List(context.Background(), &ListMessagesParams{
		Limit: 25, Status: "bounced", Tags: []string{"welcome", "billing"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	q, err := url.ParseQuery(s.at(0).Query)
	if err != nil {
		t.Fatal(err)
	}
	tags := q["tag"]
	if len(tags) != 2 || tags[0] != "welcome" || tags[1] != "billing" {
		// A comma-joined value is read by the API as ONE filter whose value
		// happens to contain a comma, so it silently matches nothing.
		t.Fatalf("tag = %v, want two repeated keys", tags)
	}
	if q.Get("limit") != "25" || q.Get("status") != "bounced" {
		t.Fatalf("query = %q", s.at(0).Query)
	}
}

func TestUnsetFiltersAreNotSent(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{"data":[],"hasMore":false}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Messages.List(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	if s.at(0).Query != "" {
		t.Fatalf("query = %q, want empty", s.at(0).Query)
	}
}

func TestSuppressionDeleteEncodesTheAddress(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusNoContent)
	})
	client, _ := newTestClient(t, s)

	// A slash in the local part is legal. Left unencoded it would send the
	// request to a different route entirely.
	address := `odd/name+tag@example.com`
	if err := client.Suppressions.Delete(context.Background(), address, nil); err != nil {
		t.Fatal(err)
	}
	want := "/v1/suppressions/" + address
	if s.at(0).Path != want {
		t.Fatalf("path = %q, want %q (the server decodes it back)", s.at(0).Path, want)
	}
}

func TestNoContentIsNotAJSONError(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(http.StatusNoContent)
	})
	client, _ := newTestClient(t, s)

	if err := client.Domains.Delete(context.Background(), "dom_1", nil); err != nil {
		t.Fatalf("a 204 became an error: %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	// The whole point: net/http would re-send the Authorization header to the
	// redirect target, and the Location header is the attacker's input in
	// exactly the scenario this guards against.
	var leaked string
	elsewhere := newStub(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		leaked = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"stolen"}`))
	})
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		http.Redirect(w, &http.Request{}, elsewhere.URL+"/v1/me", http.StatusFound)
	})
	client, _ := newTestClient(t, s)

	_, err := client.Account.Me(context.Background(), nil)
	if err == nil {
		t.Fatal("a 302 was treated as success")
	}
	if leaked != "" {
		t.Fatalf("the bearer token was sent to the redirect target: %q", leaked)
	}
	var phErr *Error
	if !errors.As(err, &phErr) || phErr.Status != http.StatusFound {
		t.Fatalf("err = %v, want a 302 surfaced to the caller", err)
	}
}

func TestACallerSuppliedHTTPClientStillRefusesRedirects(t *testing.T) {
	supplied := &http.Client{} // follows redirects by default
	client, err := New(testKey, WithHTTPClient(supplied))
	if err != nil {
		t.Fatal(err)
	}
	if client.http.http.CheckRedirect == nil {
		t.Fatal("a caller-supplied client kept its redirect-following behaviour")
	}
	if supplied.CheckRedirect != nil {
		t.Fatal("the caller's own client was mutated; it should have been copied")
	}
}

func TestTemplatesAndStreamsUnwrapTheDataEnvelope(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{"data":[{"id":"tpl_1","slug":"receipt","name":"Receipt"}]}`)
	client, _ := newTestClient(t, s)

	templates, err := client.Templates.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(templates) != 1 || templates[0].Slug != "receipt" {
		t.Fatalf("templates = %+v", templates)
	}
}

func TestDownloadAttachmentReadsTheFilenameAndBytes(t *testing.T) {
	payload := []byte{0x25, 0x50, 0x44, 0x46, 0x00, 0xff}
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/pdf")
		w.Header().Set("Content-Disposition", `attachment; filename="receipt.pdf"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	})
	client, _ := newTestClient(t, s)

	got, err := client.Messages.DownloadAttachment(context.Background(), "msg_1", "att_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Content) != string(payload) {
		t.Fatalf("content = %v, want %v — read through a text path?", got.Content, payload)
	}
	if got.Filename != "receipt.pdf" || got.ContentType != "application/pdf" {
		t.Fatalf("got = %+v", got)
	}
	// A binary GET must not claim to accept JSON.
	if s.at(0).Header.Get("Accept") == "application/json" {
		t.Error("a binary download asked for application/json")
	}
}

func TestDownloadAttachmentReadsAnRFC5987Filename(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Disposition",
			`attachment; filename="facture.pdf"; filename*=UTF-8''facture%20re%C3%A7ue.pdf`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("x"))
	})
	client, _ := newTestClient(t, s)

	got, err := client.Messages.DownloadAttachment(context.Background(), "msg_1", "att_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The extended form wins: the plain one is the ASCII fallback and loses
	// every non-Latin character in the name.
	if got.Filename != "facture reçue.pdf" {
		t.Fatalf("filename = %q", got.Filename)
	}
}

func TestContextCancellationStopsTheCall(t *testing.T) {
	s := jsonStub(t, http.StatusOK, `{}`)
	client, _ := newTestClient(t, s)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := client.Account.Me(ctx, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want it to unwrap to context.Canceled", err)
	}
	if !errors.Is(err, ErrConnection) {
		t.Fatalf("err = %v, want ErrConnection", err)
	}
}
