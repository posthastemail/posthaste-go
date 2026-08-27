package posthaste

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// TRAP ONE: a cursor that stays non-null on the final page.
//
// `for cursor != ""` asks for the page after the last, gets an empty page
// carrying the same cursor, and spins for ever without erroring. Nothing about
// it looks wrong in a log.
func TestAWalkTerminatesWhenTheCursorNeverGoesNull(t *testing.T) {
	pages := []string{
		`{"data":[{"id":"msg_1"},{"id":"msg_2"}],"hasMore":true,"nextCursor":"msg_2"}`,
		`{"data":[{"id":"msg_3"}],"hasMore":false,"nextCursor":"msg_3"}`,
		// If the walker asked again it would get this for ever.
		`{"data":[],"hasMore":false,"nextCursor":"msg_3"}`,
	}
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt >= len(pages) {
			t.Errorf("the walker asked for page %d — it did not terminate", attempt+1)
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(pages[attempt]))
	})
	client, _ := newTestClient(t, s)

	var ids []string
	for message, err := range client.Messages.All(context.Background(), nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, message.ID)
	}

	if len(ids) != 3 {
		t.Fatalf("ids = %v, want three messages across two pages", ids)
	}
	if s.count() != 2 {
		t.Fatalf("requests = %d, want 2 — hasMore:false is the stopping rule here", s.count())
	}
}

// TRAP TWO: an endpoint that sends no hasMore at all.
//
// `if !page.HasMore { break }` reads Go's zero value, false, which looks exactly
// like "that was everything". This is the failure that shipped on another
// client: an account with sixty invoices got fifty and no indication that ten
// were missing.
func TestAWalkDoesNotStopAfterOnePageOnEndpointsWithoutHasMore(t *testing.T) {
	pages := []string{
		`{"data":[{"id":"in_1"},{"id":"in_2"}],"nextCursor":"in_2"}`,
		`{"data":[{"id":"in_3"}],"nextCursor":null}`,
	}
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt >= len(pages) {
			t.Errorf("the walker asked for page %d", attempt+1)
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(pages[attempt]))
	})
	client, _ := newTestClient(t, s)

	invoices, err := client.Billing.ListAllInvoices(context.Background(), nil, DefaultMaxItems, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(invoices) != 3 {
		t.Fatalf("invoices = %d, want all three — this is the sixty-invoices bug", len(invoices))
	}
	if s.at(1).Query == "" {
		t.Fatal("the second request carried no cursor")
	}
}

func TestAWalkStopsWhenTheCursorDoesNotMove(t *testing.T) {
	// A server that keeps handing back the same cursor. The belt to the
	// hasMore braces.
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt > 3 {
			t.Errorf("the walker made %d requests against a stuck cursor", attempt+1)
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"data":[{"id":"dom_1"}],"nextCursor":"stuck"}`))
	})
	client, _ := newTestClient(t, s)

	var seen int
	for _, err := range client.Domains.All(context.Background(), nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		seen++
	}
	if s.count() != 2 {
		t.Fatalf("requests = %d, want 2 — the second cursor equalled the first", s.count())
	}
	if seen != 2 {
		t.Fatalf("yielded %d items", seen)
	}
}

func TestAWalkStopsOnAnEmptyPage(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt > 1 {
			t.Errorf("the walker asked for page %d after an empty one", attempt+1)
		}
		w.WriteHeader(200)
		if attempt == 0 {
			_, _ = w.Write([]byte(`{"data":[{"id":"dom_1"}],"nextCursor":"dom_1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[],"nextCursor":"dom_1"}`))
	})
	client, _ := newTestClient(t, s)

	count := 0
	for _, err := range client.Domains.All(context.Background(), nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		count++
	}
	if count != 1 {
		t.Fatalf("count = %d", count)
	}
}

func TestBreakingOutOfTheLoopStopsFetching(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"data":[{"id":"msg_%da"},{"id":"msg_%db"}],"hasMore":true,"nextCursor":"msg_%db"}`,
			attempt, attempt, attempt)))
	})
	client, _ := newTestClient(t, s)

	seen := 0
	for _, err := range client.Messages.All(context.Background(), nil, nil) {
		if err != nil {
			t.Fatal(err)
		}
		seen++
		if seen == 3 {
			break
		}
	}
	if seen != 3 {
		t.Fatalf("seen = %d", seen)
	}
	// Two pages fetched to yield three items, and then nothing more. A walker
	// that kept going here would run for ever on this server.
	if s.count() != 2 {
		t.Fatalf("requests = %d, want 2", s.count())
	}
}

func TestAWalkSurfacesAnErrorRatherThanTruncating(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt == 0 {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"data":[{"id":"msg_1"}],"hasMore":true,"nextCursor":"msg_1"}`))
			return
		}
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"error":{"type":"forbidden","message":"scope revoked mid-walk"}}`))
	})
	client, _ := newTestClient(t, s)

	var got []string
	var walkErr error
	for message, err := range client.Messages.All(context.Background(), nil, nil) {
		if err != nil {
			walkErr = err
			break
		}
		got = append(got, message.ID)
	}

	// The distinction that matters: a caller must never mistake "we stopped" for
	// "that was all of them".
	if walkErr == nil {
		t.Fatal("the walk ended silently on a 403")
	}
	if !errors.Is(walkErr, ErrPermissionDenied) {
		t.Fatalf("walkErr = %v", walkErr)
	}
	if len(got) != 1 {
		t.Fatalf("got = %v", got)
	}
}

func TestCollectReturnsWhatItHadAlongsideTheError(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt == 0 {
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"data":[{"id":"msg_1"},{"id":"msg_2"}],"hasMore":true,"nextCursor":"msg_2"}`))
			return
		}
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"boom"}}`))
	})
	client, _ := newTestClient(t, s, WithMaxRetries(0))

	got, err := client.Messages.ListAll(context.Background(), nil, DefaultMaxItems, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if len(got) != 2 {
		t.Fatalf("got = %d items, want the two that did arrive", len(got))
	}
}

func TestListAllRespectsItsCeiling(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"data":[{"id":"msg_%da"},{"id":"msg_%db"}],"hasMore":true,"nextCursor":"msg_%db"}`,
			attempt, attempt, attempt)))
	})
	client, _ := newTestClient(t, s)

	// Draining an unbounded list into memory is how a convenience helper becomes
	// an incident on the one account with four million messages.
	got, err := client.Messages.ListAll(context.Background(), nil, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d items, want 3", len(got))
	}
}

func TestCollectWithANonPositiveCeilingFetchesNothing(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		t.Error("a zero ceiling still made a request")
		w.WriteHeader(200)
	})
	client, _ := newTestClient(t, s)

	got, err := client.Messages.ListAll(context.Background(), nil, 0, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("got = %v, err = %v", got, err)
	}
}

func TestAWalkHonoursContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt >= 1 {
			t.Errorf("the walker made request %d after the context was cancelled", attempt+1)
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"data":[{"id":"msg_1"}],"hasMore":true,"nextCursor":"msg_1"}`))
	})
	client, _ := newTestClient(t, s)

	var walkErr error
	for _, err := range client.Messages.All(ctx, nil, nil) {
		if err != nil {
			walkErr = err
			break
		}
		cancel()
	}
	if !errors.Is(walkErr, context.Canceled) {
		t.Fatalf("walkErr = %v, want context.Canceled", walkErr)
	}
}

func TestBillingHistoryPagesForwardOnAfter(t *testing.T) {
	// THE ODD ONE OUT. A hash chain is verified from its start, so the record
	// reads oldest first and resumes from `after` — a sequence number, not a
	// prefixed id.
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.WriteHeader(200)
		if attempt == 0 {
			_, _ = w.Write([]byte(`{"data":[{"seq":1},{"seq":2}],"nextCursor":"2","chain":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"seq":3}],"nextCursor":null,"chain":{}}`))
	})
	client, _ := newTestClient(t, s)

	events, err := client.Billing.ListAllHistory(context.Background(), nil, DefaultMaxItems, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Seq != 1 || events[2].Seq != 3 {
		t.Fatalf("events = %+v, want oldest first", events)
	}
	if got := s.at(1).Query; got != "after=2" {
		t.Fatalf("second request query = %q, want after=2 (never before=)", got)
	}
}

func TestAWalkKeepsTheOtherFilters(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		w.WriteHeader(200)
		if attempt == 0 {
			_, _ = w.Write([]byte(`{"data":[{"id":"msg_1"}],"hasMore":true,"nextCursor":"msg_1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[],"hasMore":false}`))
	})
	client, _ := newTestClient(t, s)

	for _, err := range client.Messages.All(context.Background(), &ListMessagesParams{
		Status: "bounced", Tags: []string{"welcome"},
	}, nil) {
		if err != nil {
			t.Fatal(err)
		}
	}

	if s.count() < 2 {
		t.Fatalf("requests = %d", s.count())
	}
	for i, req := range s.requests {
		if got := req.Query; got == "" {
			t.Fatalf("request %d carried no filters", i)
		}
	}
	// The filters survive the second page; only the cursor changes.
	second := s.at(1).Query
	for _, want := range []string{"status=bounced", "tag=welcome", "before=msg_1"} {
		if !strings.Contains(second, want) {
			t.Errorf("second request query %q is missing %q", second, want)
		}
	}
}
