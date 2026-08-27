package posthaste

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func refuse(status int, errType string) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"type":"` + errType + `","message":"refused"}}`))
	}
}

func TestRetriesOnServerErrorsAndSucceeds(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt < 2 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"type":"internal","message":"upstream"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"acct_1"}`))
	})
	client, waits := newTestClient(t, s)

	account, err := client.Account.Me(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if account.ID != "acct_1" {
		t.Fatalf("account = %+v", account)
	}
	if s.count() != 3 {
		t.Fatalf("attempts = %d, want 3 (one plus two retries)", s.count())
	}
	// Exponential, with full jitter. random is pinned to 1.0 in the test client,
	// so these are the ceilings.
	want := []time.Duration{500 * time.Millisecond, time.Second}
	if len(waits.waits) != len(want) {
		t.Fatalf("waits = %v, want %v", waits.waits, want)
	}
	for i := range want {
		if waits.waits[i] != want[i] {
			t.Fatalf("waits = %v, want %v — the backoff is not doubling", waits.waits, want)
		}
	}
}

func TestBackoffIsCappedAtEightSeconds(t *testing.T) {
	client, _ := newTestClient(t, jsonStub(t, 200, `{}`), WithMaxRetries(10))
	// 500ms doubling would reach 256s by attempt 9. Without a cap, one blip
	// would park a request handler for four minutes.
	if got := client.http.jitteredBackoff(9); got != maxBackoff {
		t.Fatalf("jitteredBackoff(9) = %v, want the %v cap", got, maxBackoff)
	}
}

func TestFullJitterScalesTheCeiling(t *testing.T) {
	client, _ := newTestClient(t, jsonStub(t, 200, `{}`))
	client.http.random = func() float64 { return 0.25 }
	// Without jitter, every client that failed on the same upstream blip retries
	// in the same millisecond and the recovery is itself a thundering herd.
	if got := client.http.jitteredBackoff(0); got != 125*time.Millisecond {
		t.Fatalf("jitteredBackoff(0) with random=0.25 = %v, want 125ms", got)
	}
}

func TestQuotaIsNeverRetriedInProcess(t *testing.T) {
	for _, errType := range []string{"daily_limit_reached", "monthly_limit_reached"} {
		t.Run(errType, func(t *testing.T) {
			s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
				// A short Retry-After on purpose: the rule is about the TYPE, not
				// about how long the wait happens to be.
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(429)
				_, _ = w.Write([]byte(`{"error":{"type":"` + errType + `","message":"spent"}}`))
			})
			client, _ := newTestClient(t, s)

			_, err := client.Account.Me(context.Background(), nil)
			if !errors.Is(err, ErrQuotaExhausted) {
				t.Fatalf("err = %v", err)
			}
			if s.count() != 1 {
				t.Fatalf("attempts = %d — retrying spent quota hammers a wall the calendar has to move", s.count())
			}
		})
	}
}

func TestTransientThrottlesAreRetried(t *testing.T) {
	for _, errType := range []string{"rate_limited", "platform_paused"} {
		t.Run(errType, func(t *testing.T) {
			s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 0 {
					w.WriteHeader(429)
					_, _ = w.Write([]byte(`{"error":{"type":"` + errType + `","message":"slow","retryAfterSeconds":2}}`))
					return
				}
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"id":"acct_1"}`))
			})
			client, waits := newTestClient(t, s)

			if _, err := client.Account.Me(context.Background(), nil); err != nil {
				t.Fatal(err)
			}
			if s.count() != 2 {
				t.Fatalf("attempts = %d, want 2", s.count())
			}
			if len(waits.waits) != 1 || waits.waits[0] != 2*time.Second {
				t.Fatalf("waits = %v, want the server's own 2s", waits.waits)
			}
		})
	}
}

func TestARetryAfterBeyondTheCapIsHonouredByNotRetrying(t *testing.T) {
	// A quota that frees at midnight is not something to block a request handler
	// on, and sleeping through it would look like a hang. platform_paused is the
	// interesting case: it is RETRYABLE by type, and still comes back to the
	// caller because the honest wait is too long.
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(429)
		_, _ = w.Write([]byte(`{"error":{"type":"platform_paused","message":"ceiling","retryAfterSeconds":600}}`))
	})
	client, waits := newTestClient(t, s)

	_, err := client.Account.Me(context.Background(), nil)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err = %v, want ErrRateLimited", err)
	}
	if s.count() != 1 {
		t.Fatalf("attempts = %d, want 1", s.count())
	}
	if len(waits.waits) != 0 {
		t.Fatalf("the SDK slept for %v instead of handing the wait back", waits.waits)
	}
	var phErr *Error
	if errors.As(err, &phErr); phErr.RetryAfter != 10*time.Minute {
		t.Fatalf("RetryAfter = %v — the caller needs the wait to schedule with", phErr.RetryAfter)
	}
}

func TestPermanentRefusalsAreNeverRetried(t *testing.T) {
	cases := []struct {
		status  int
		errType string
	}{
		{400, "invalid_request"},
		{401, "unauthorized"},
		{403, "forbidden"},
		{404, "not_found"},
		{409, "conflict"},
		{422, "suppressed"},
		{422, "domain_not_verified"},
		{422, "content_blocked"},
	}
	for _, tc := range cases {
		t.Run(tc.errType, func(t *testing.T) {
			s := newStub(t, refuse(tc.status, tc.errType))
			client, _ := newTestClient(t, s)

			if _, err := client.Account.Me(context.Background(), nil); err == nil {
				t.Fatal("want an error")
			}
			if s.count() != 1 {
				t.Fatalf("attempts = %d — the same bytes get the same answer", s.count())
			}
		})
	}
}

func TestA408IsRetried(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, _ *http.Request, attempt int) {
		if attempt == 0 {
			w.WriteHeader(http.StatusRequestTimeout)
			_, _ = w.Write([]byte(`{"error":{"type":"unknown_error","message":"slow"}}`))
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"id":"acct_1"}`))
	})
	client, _ := newTestClient(t, s)

	if _, err := client.Account.Me(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if s.count() != 2 {
		t.Fatalf("attempts = %d, want 2", s.count())
	}
}

func TestMaxRetriesZeroTurnsRetryingOff(t *testing.T) {
	s := newStub(t, refuse(500, "internal"))
	client, _ := newTestClient(t, s, WithMaxRetries(0))

	if _, err := client.Account.Me(context.Background(), nil); err == nil {
		t.Fatal("want an error")
	}
	if s.count() != 1 {
		t.Fatalf("attempts = %d, want 1", s.count())
	}
}

func TestRetriesGiveUpAfterMaxRetries(t *testing.T) {
	s := newStub(t, refuse(500, "internal"))
	client, _ := newTestClient(t, s, WithMaxRetries(3))

	if _, err := client.Account.Me(context.Background(), nil); !errors.Is(err, ErrServer) {
		t.Fatalf("err = %v", err)
	}
	if s.count() != 4 {
		t.Fatalf("attempts = %d, want 4 (one plus three retries)", s.count())
	}
}

func TestConnectionFailuresAreRetriedOnlyForIdempotentRequests(t *testing.T) {
	// A server that closes without answering. Nothing reached the application,
	// so there is no status to classify — this is the transport path.
	s := newStub(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Skip("the test server does not support hijacking")
		}
		conn, _, err := hijacker.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	})
	client, _ := newTestClient(t, s)

	_, err := client.Account.Me(context.Background(), nil)
	if !errors.Is(err, ErrConnection) {
		t.Fatalf("err = %v, want ErrConnection", err)
	}
	if s.count() != 3 {
		t.Fatalf("a GET was attempted %d times, want 3", s.count())
	}

	before := s.count()
	_, err = client.Emails.Send(context.Background(), &SendEmailParams{
		From: "billing@acme.example", To: []string{"customer@example.com"}, Text: "hi",
	}, nil)
	if err == nil {
		t.Fatal("want an error")
	}
	if got := s.count() - before; got != 1 {
		t.Fatalf("a keyless send was attempted %d times after a dropped connection — that is how mail goes twice", got)
	}
}

func TestACancelledContextIsNotRetried(t *testing.T) {
	s := newStub(t, refuse(500, "internal"))
	client, _ := newTestClient(t, s)
	// The real sleep, so cancelling during the backoff is what ends it.
	client.http.sleep = sleepContext

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Let the first attempt land, then withdraw. count() rather than the
		// field: this reads the log while a request is still in flight.
		for s.count() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()

	_, err := client.Account.Me(ctx, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want it to unwrap to context.Canceled", err)
	}
}

func TestThePerAttemptTimeoutIsPerAttempt(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request, attempt int) {
		if attempt == 0 {
			// Longer than the per-attempt timeout below, so the first attempt
			// gives up and the second gets a fresh budget.
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"id":"acct_1"}`))
	})
	client, _ := newTestClient(t, s, WithTimeout(150*time.Millisecond))

	account, err := client.Account.Me(context.Background(), nil)
	if err != nil {
		t.Fatalf("a call that retried past one timed-out attempt failed: %v", err)
	}
	if account.ID != "acct_1" {
		t.Fatalf("account = %+v", account)
	}
}

func TestAPerCallTimeoutOverridesTheClientOne(t *testing.T) {
	s := newStub(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	client, _ := newTestClient(t, s, WithTimeout(time.Minute), WithMaxRetries(0))

	_, err := client.Account.Me(context.Background(), &RequestOptions{Timeout: 100 * time.Millisecond})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	var phErr *Error
	if errors.As(err, &phErr); phErr.Status != 0 {
		t.Fatalf("Status = %d, want 0 — nothing reached the server", phErr.Status)
	}
}
