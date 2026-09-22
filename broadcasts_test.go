package posthaste

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
)

// Contacts, lists and broadcasts, at the wire.
//
// Mostly URLs and bodies, plus the one decision per method this client makes on
// the caller's behalf: whether a failed request is repeated. A broadcast is one
// request that mails a whole list, so the retry choices are the part worth
// pinning down.

// failOnceThen answers the first attempt with a 500 and every later one with
// status and body.
func failOnceThen(t *testing.T, status int, body string) *stub {
	t.Helper()
	return newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

func bodyOf(t *testing.T, r recorded) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
		t.Fatalf("body %q: %v", r.Body, err)
	}
	return body
}

func wantBody(t *testing.T, r recorded, want map[string]any) {
	t.Helper()
	if got := bodyOf(t, r); !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %v, want %v", got, want)
	}
}

// ---------------------------------------------------------------------------
// Contacts
// ---------------------------------------------------------------------------

func TestListContactsSendsTheListFilterUnderItsWireName(t *testing.T) {
	s := jsonStub(t, 200, `{"data":[],"hasMore":false,"nextCursor":null,"total":7}`)
	client, _ := newTestClient(t, s)

	page, err := client.Contacts.List(context.Background(), &ListContactsParams{
		Limit: 10, Search: "ada", ListID: "lst_a",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 7 {
		t.Fatalf("Total = %d", page.Total)
	}
	req := s.at(0)
	if req.Method != http.MethodGet || req.Path != "/v1/contacts" {
		t.Fatalf("sent %s %s", req.Method, req.Path)
	}
	if req.Query != "limit=10&list=lst_a&search=ada" {
		t.Fatalf("query = %q", req.Query)
	}
}

func TestContactsAllFollowsBeforeUntilHasMoreIsFalse(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			_, _ = w.Write([]byte(`{"data":[{"id":"con_b"},{"id":"con_a"}],"hasMore":true,"nextCursor":"con_a"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"con_0"}],"hasMore":false,"nextCursor":null}`))
	})
	client, _ := newTestClient(t, s)

	all, err := client.Contacts.ListAll(context.Background(), &ListContactsParams{Limit: 2}, DefaultMaxItems, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range all {
		ids = append(ids, c.ID)
	}
	if !reflect.DeepEqual(ids, []string{"con_b", "con_a", "con_0"}) {
		t.Fatalf("ids = %v", ids)
	}
	if s.count() != 2 || s.at(1).Query != "before=con_a&limit=2" {
		t.Fatalf("second request query = %q", s.at(1).Query)
	}
}

func TestCreateContactMapsListIDsAndIsRetried(t *testing.T) {
	// Safe to repeat: a second create for the same address is a 409, never a
	// second contact.
	s := failOnceThen(t, 201, `{"id":"con_x","email":"ada@example.com"}`)
	client, _ := newTestClient(t, s)

	got, err := client.Contacts.Create(context.Background(), CreateContactParams{
		Email: "ada@example.com", Consent: "signed_up", ListIDs: []string{"lst_a"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "con_x" || s.count() != 2 {
		t.Fatalf("Create() = %+v after %d requests", got, s.count())
	}
	wantBody(t, s.at(0), map[string]any{
		"email": "ada@example.com", "consent": "signed_up", "lists": []any{"lst_a"},
	})
}

func TestContactExistsIsAConflict(t *testing.T) {
	s := jsonStub(t, 409, `{"error":{"type":"contact_exists","message":"exists","id":"con_old"}}`)
	client, _ := newTestClient(t, s)

	_, err := client.Contacts.Create(context.Background(), CreateContactParams{
		Email: "ada@example.com", Consent: "customer",
	}, nil)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	var perr *Error
	if !errors.As(err, &perr) || perr.Type != "contact_exists" {
		t.Fatalf("err = %#v", err)
	}
	if !IsKnownErrorType("contact_exists") || !IsKnownErrorType("quality_pause") {
		t.Fatal("the new refusal types are not registered")
	}
}

func TestImportPostsRowsAndDecodesTheReport(t *testing.T) {
	s := jsonStub(t, 200, `{"created":1,"updated":0,"invalid":[{"index":1,"email":"nope","reason":"not an email address"}],"overLimit":0,"suppressed":0,"addedToList":1}`)
	client, _ := newTestClient(t, s)

	got, err := client.Contacts.Import(context.Background(), ImportContactsParams{
		Contacts: []ImportContactRow{
			{Email: "ada@example.com", Fields: map[string]string{"plan": "pro"}},
			{Email: "nope"},
		},
		Consent: "imported_with_consent",
		ListID:  "lst_a",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Created != 1 || len(got.Invalid) != 1 || got.Invalid[0].Index != 1 ||
		got.AddedToList == nil || *got.AddedToList != 1 {
		t.Fatalf("Import() = %+v", got)
	}
	req := s.at(0)
	if req.Method != http.MethodPost || req.Path != "/v1/contacts/import" {
		t.Fatalf("sent %s %s", req.Method, req.Path)
	}
	wantBody(t, req, map[string]any{
		"contacts": []any{
			map[string]any{"email": "ada@example.com", "fields": map[string]any{"plan": "pro"}},
			map[string]any{"email": "nope"},
		},
		"consent": "imported_with_consent",
		"list":    "lst_a",
	})
}

func TestAnImportWithNoListDecodesAddedToListAsNil(t *testing.T) {
	s := jsonStub(t, 200, `{"created":0,"updated":1,"invalid":[],"overLimit":0,"suppressed":0,"addedToList":null}`)
	client, _ := newTestClient(t, s)

	got, err := client.Contacts.Import(context.Background(), ImportContactsParams{
		Contacts: []ImportContactRow{{Email: "ada@example.com"}}, Consent: "customer",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.AddedToList != nil {
		t.Fatalf("AddedToList = %v, want nil", *got.AddedToList)
	}
	if _, sent := bodyOf(t, s.at(0))["list"]; sent {
		t.Fatal("an empty ListID reached the wire")
	}
}

func TestUpdateContactDistinguishesOmittedFromCleared(t *testing.T) {
	s := jsonStub(t, 200, `{"id":"con_x"}`)
	client, _ := newTestClient(t, s)
	ctx := context.Background()

	if _, err := client.Contacts.Update(ctx, "con_x", UpdateContactParams{
		Fields: map[string]string{"plan": "pro"},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Contacts.Update(ctx, "con_x", UpdateContactParams{ClearName: true}, nil); err != nil {
		t.Fatal(err)
	}

	if s.at(0).Method != http.MethodPatch || s.at(0).Path != "/v1/contacts/con_x" {
		t.Fatalf("sent %s %s", s.at(0).Method, s.at(0).Path)
	}
	// Omitted: the name is left alone, so it must not reach the wire.
	wantBody(t, s.at(0), map[string]any{"fields": map[string]any{"plan": "pro"}})
	// Cleared: an explicit null.
	wantBody(t, s.at(1), map[string]any{"name": nil})
}

func TestGetAndDeleteContactEscapeTheID(t *testing.T) {
	// r.URL.Path is DECODED, so it cannot tell "con_x%2F.." from two segments.
	// The escaped form is what shows the id stayed one segment.
	var escaped []string
	s := newStub(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		escaped = append(escaped, r.URL.EscapedPath())
		if r.Method == http.MethodDelete {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"con_x","lists":[{"id":"lst_a","name":"Customers"}]}`))
	})
	client, _ := newTestClient(t, s)
	ctx := context.Background()

	got, err := client.Contacts.Get(ctx, "con_x/..", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lists) != 1 || got.Lists[0].ID != "lst_a" {
		t.Fatalf("Get() = %+v", got)
	}
	if err := client.Contacts.Delete(ctx, "con_x", nil); err != nil {
		t.Fatal(err)
	}
	if escaped[0] != "/v1/contacts/con_x%2F.." {
		t.Fatalf("escaped path = %q", escaped[0])
	}
	if s.at(1).Method != http.MethodDelete || s.at(1).Path != "/v1/contacts/con_x" {
		t.Fatalf("sent %s %s", s.at(1).Method, s.at(1).Path)
	}
}

// ---------------------------------------------------------------------------
// Lists
// ---------------------------------------------------------------------------

func TestListsAreReturnedWhole(t *testing.T) {
	s := jsonStub(t, 200, `{"data":[{"id":"lst_a","name":"Customers","memberCount":2}]}`)
	client, _ := newTestClient(t, s)

	got, err := client.Lists.List(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].MemberCount != 2 || s.at(0).Path != "/v1/lists" {
		t.Fatalf("List() = %+v", got)
	}
}

func TestCreateListIsNotRetried(t *testing.T) {
	// A repeat after a lost response would be name_taken about the list the
	// first attempt made — a failure report carrying no id to recover it by.
	s := failOnceThen(t, 201, `{"id":"lst_x"}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Lists.Create(context.Background(), CreateListParams{Name: "Customers"}, nil); err == nil {
		t.Fatal("Create() succeeded through a retry it should not have made")
	}
	if s.count() != 1 {
		t.Fatalf("sent %d requests, want 1", s.count())
	}
	wantBody(t, s.at(0), map[string]any{"name": "Customers"})
}

func TestUpdateListCanClearTheDescription(t *testing.T) {
	s := jsonStub(t, 200, `{"id":"lst_a"}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Lists.Update(context.Background(), "lst_a", UpdateListParams{ClearDescription: true}, nil); err != nil {
		t.Fatal(err)
	}
	wantBody(t, s.at(0), map[string]any{"description": nil})
}

func TestAddMembersIsRetriedBecauseItIsIdempotent(t *testing.T) {
	s := failOnceThen(t, 200, `{"added":1,"alreadyMembers":1,"notFound":["con_gone"]}`)
	client, _ := newTestClient(t, s)

	got, err := client.Lists.AddMembers(context.Background(), "lst_a", []string{"con_a", "con_b", "con_gone"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.count() != 2 || !reflect.DeepEqual(got.NotFound, []string{"con_gone"}) {
		t.Fatalf("AddMembers() = %+v after %d requests", got, s.count())
	}
	if s.at(0).Path != "/v1/lists/lst_a/members" {
		t.Fatalf("path = %q", s.at(0).Path)
	}
	wantBody(t, s.at(0), map[string]any{"contacts": []any{"con_a", "con_b", "con_gone"}})
}

func TestRemoveMemberAndDeleteList(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(204) })
	client, _ := newTestClient(t, s)
	ctx := context.Background()

	if err := client.Lists.RemoveMember(ctx, "lst_a", "con_b", nil); err != nil {
		t.Fatal(err)
	}
	if err := client.Lists.Delete(ctx, "lst_a", nil); err != nil {
		t.Fatal(err)
	}
	if s.at(0).Method != http.MethodDelete || s.at(0).Path != "/v1/lists/lst_a/members/con_b" {
		t.Fatalf("sent %s %s", s.at(0).Method, s.at(0).Path)
	}
	if s.at(1).Path != "/v1/lists/lst_a" {
		t.Fatalf("path = %q", s.at(1).Path)
	}
}

// ---------------------------------------------------------------------------
// Broadcasts
// ---------------------------------------------------------------------------

func TestCreateBroadcastUsesWireNamesAndIsNeverRetried(t *testing.T) {
	s := failOnceThen(t, 201, `{"id":"brd_x"}`)
	client, _ := newTestClient(t, s)

	_, err := client.Broadcasts.Create(context.Background(), CreateBroadcastParams{
		Name:    "September outage notice",
		ListID:  "lst_a",
		From:    "Acme <status@example.com>",
		ReplyTo: "support@example.com",
		Subject: "We were down for 20 minutes",
		Text:    "Hi {{name}}, here is what happened.",
	}, nil)
	if err == nil {
		t.Fatal("Create() succeeded through a retry it should not have made")
	}
	// Each call is another draft, so a retry would leave a duplicate behind.
	if s.count() != 1 || s.at(0).Path != "/v1/broadcasts" {
		t.Fatalf("sent %d requests to %q", s.count(), s.at(0).Path)
	}
	wantBody(t, s.at(0), map[string]any{
		"name":    "September outage notice",
		"list":    "lst_a",
		"from":    "Acme <status@example.com>",
		"replyTo": "support@example.com",
		"subject": "We were down for 20 minutes",
		"text":    "Hi {{name}}, here is what happened.",
	})
}

func TestSendNowPostsAnEmptyObjectAndIsNotRetried(t *testing.T) {
	s := failOnceThen(t, 202, `{"id":"brd_x"}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Broadcasts.Send(context.Background(), "brd_x", SendBroadcastParams{}, nil); err == nil {
		t.Fatal("Send() succeeded through a retry it should not have made")
	}
	if s.count() != 1 || s.at(0).Path != "/v1/broadcasts/brd_x/send" {
		t.Fatalf("sent %d requests to %q", s.count(), s.at(0).Path)
	}
	wantBody(t, s.at(0), map[string]any{})
}

func TestSendLaterCarriesScheduledAt(t *testing.T) {
	s := jsonStub(t, 202, `{"id":"brd_x","status":"scheduled","scheduledAt":"2026-10-01T09:00:00Z"}`)
	client, _ := newTestClient(t, s)

	got, err := client.Broadcasts.Send(context.Background(), "brd_x", SendBroadcastParams{
		ScheduledAt: "2026-10-01T09:00:00Z",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "scheduled" || got.ScheduledAt == nil {
		t.Fatalf("Send() = %+v", got)
	}
	wantBody(t, s.at(0), map[string]any{"scheduledAt": "2026-10-01T09:00:00Z"})
}

func TestTheCallsThatStopMailAreRetriedAndResumeIsNot(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(*Client) (*Broadcast, error){
		"pause":  func(c *Client) (*Broadcast, error) { return c.Broadcasts.Pause(ctx, "brd_x", nil) },
		"cancel": func(c *Client) (*Broadcast, error) { return c.Broadcasts.Cancel(ctx, "brd_x", nil) },
	}
	for action, call := range calls {
		s := failOnceThen(t, 200, `{"id":"brd_x"}`)
		client, _ := newTestClient(t, s)
		if _, err := call(client); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if s.count() != 2 || s.at(0).Method != http.MethodPost || s.at(0).Path != "/v1/broadcasts/brd_x/"+action {
			t.Fatalf("%s: sent %d requests to %s %q", action, s.count(), s.at(0).Method, s.at(0).Path)
		}
	}

	s := failOnceThen(t, 200, `{"id":"brd_x"}`)
	client, _ := newTestClient(t, s)
	if _, err := client.Broadcasts.Resume(ctx, "brd_x", nil); err == nil {
		t.Fatal("Resume() succeeded through a retry it should not have made")
	}
	if s.count() != 1 || s.at(0).Path != "/v1/broadcasts/brd_x/resume" {
		t.Fatalf("resume: sent %d requests to %q", s.count(), s.at(0).Path)
	}
}

func TestAQualityPauseIsAConflictWithItsType(t *testing.T) {
	s := jsonStub(t, 409, `{"error":{"type":"quality_pause","message":"too many bounces"}}`)
	client, _ := newTestClient(t, s)

	_, err := client.Broadcasts.Resume(context.Background(), "brd_x", nil)
	var perr *Error
	if !errors.Is(err, ErrConflict) || !errors.As(err, &perr) || perr.Type != "quality_pause" {
		t.Fatalf("err = %#v", err)
	}
}

func TestGetDecodesProgressAndDelivery(t *testing.T) {
	s := jsonStub(t, 200, `{
		"id":"brd_x","status":"sending","pauseReason":null,
		"list":{"id":"lst_a","name":"Customers","memberCount":3},
		"progress":{"targeted":3,"accepted":2,"suppressed":1,"failed":0,"failures":{}},
		"delivery":{"inFlight":1,"delivered":1,"bounced":0,"complained":0,"failed":0,"unsubscribed":0}
	}`)
	client, _ := newTestClient(t, s)

	got, err := client.Broadcasts.Get(context.Background(), "brd_x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Progress.Accepted != 2 || got.Progress.Targeted != 3 || got.Delivery.InFlight != 1 ||
		got.List == nil || got.List.MemberCount != 3 || got.PauseReason != nil {
		t.Fatalf("Get() = %+v", got)
	}
	if s.at(0).Path != "/v1/broadcasts/brd_x" {
		t.Fatalf("path = %q", s.at(0).Path)
	}
}

func TestBroadcastsListAllPagesNewestFirst(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.Header().Set("Content-Type", "application/json")
		if attempt == 0 {
			_, _ = w.Write([]byte(`{"data":[{"id":"brd_b"}],"hasMore":true,"nextCursor":"brd_b"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"brd_a"}],"hasMore":false,"nextCursor":null}`))
	})
	client, _ := newTestClient(t, s)

	all, err := client.Broadcasts.ListAll(context.Background(), &ListBroadcastsParams{Limit: 1}, DefaultMaxItems, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != "brd_b" || all[1].ID != "brd_a" {
		t.Fatalf("ListAll() = %+v", all)
	}
	if s.at(1).Query != "before=brd_b&limit=1" {
		t.Fatalf("second request query = %q", s.at(1).Query)
	}
}

func TestUpdateAndDeleteADraft(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"brd_x"}`))
	})
	client, _ := newTestClient(t, s)
	ctx := context.Background()

	if _, err := client.Broadcasts.Update(ctx, "brd_x", UpdateBroadcastParams{Template: "outage-notice"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := client.Broadcasts.Delete(ctx, "brd_x", nil); err != nil {
		t.Fatal(err)
	}
	if s.at(0).Method != http.MethodPatch {
		t.Fatalf("method = %s", s.at(0).Method)
	}
	wantBody(t, s.at(0), map[string]any{"template": "outage-notice"})
	if s.at(1).Method != http.MethodDelete || s.at(1).Path != "/v1/broadcasts/brd_x" {
		t.Fatalf("sent %s %s", s.at(1).Method, s.at(1).Path)
	}
}

func TestTestSendGoesOnceToTheNamedTeammates(t *testing.T) {
	s := failOnceThen(t, 200, `{"data":[{"to":"you@example.com","id":"msg_t"}]}`)
	client, _ := newTestClient(t, s)

	if _, err := client.Broadcasts.Test(context.Background(), "brd_x", []string{"you@example.com"}, nil); err == nil {
		t.Fatal("Test() succeeded through a retry it should not have made")
	}
	// Each call mails the test again, so it is never repeated for you.
	if s.count() != 1 || s.at(0).Path != "/v1/broadcasts/brd_x/test" {
		t.Fatalf("sent %d requests to %q", s.count(), s.at(0).Path)
	}
	wantBody(t, s.at(0), map[string]any{"to": []any{"you@example.com"}})
}
