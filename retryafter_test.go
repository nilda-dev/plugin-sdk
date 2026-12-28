package nilda

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A WAIT THAT DOES NOT FIT IS NOT WAITED. Core's rate limit answers with the rest of its window, which may be minutes;
// the client used to cut that to ten seconds, sleep it and ask again, three times — up to thirty seconds inside a hook
// Core stops after five, each try one more call against the spent limit. A Retry-After longer than the call can still
// wait (its context's deadline, or the ten seconds it waits at most) is answered at once, with the server's own figure.

// refusing answers 429 with retryAfter (none when "") the first n times, then 200.
func refusing(t *testing.T, n int32, retryAfter string) (*API, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= n {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":"RATE_LIMITED","message":"slow down"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(srv.Close)
	return newAPI(srv.URL, "tok", nil), calls
}

func TestARetryAfterThatDoesNotFitIsReturnedAtOnce(t *testing.T) {
	for _, c := range []struct {
		name       string
		retryAfter string
		deadline   time.Duration // 0: none
		said       time.Duration
	}{
		{"past the cap, no deadline", "60", 0, time.Minute},
		{"past the cap, a long deadline", "1800", time.Hour, 30 * time.Minute},
		{"past the deadline, under the cap", "3", time.Second, 3 * time.Second},
		{"past a hook's deadline", "10", 5 * time.Second, 10 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			api, calls := refusing(t, 100, c.retryAfter)
			ctx := context.Background()
			if c.deadline > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, c.deadline)
				defer cancel()
			}
			start := time.Now()
			err := api.Get(ctx, "/content/product", nil, nil)
			took := time.Since(start)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || !apiErr.RateLimited() || apiErr.RetryAfter != c.said {
				t.Fatalf("err = %v, want a 429 saying %v", err, c.said)
			}
			if calls.Load() != 1 || took > 500*time.Millisecond {
				t.Errorf("asked %d times in %v, want once, at once", calls.Load(), took)
			}
		})
	}
}

// A wait that fits is waited, with a deadline or without one, as before.
func TestARetryAfterThatFitsIsWaited(t *testing.T) {
	for name, deadline := range map[string]time.Duration{"no deadline": 0, "within the deadline": 5 * time.Second} {
		t.Run(name, func(t *testing.T) {
			api, calls := refusing(t, 1, "1")
			ctx := context.Background()
			if deadline > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, deadline)
				defer cancel()
			}
			start := time.Now()
			if err := api.Get(ctx, "/content/product", nil, nil); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 2 || time.Since(start) < time.Second {
				t.Errorf("asked %d times in %v, want twice, a second apart", calls.Load(), time.Since(start))
			}
		})
	}
}

// With no figure, or a date (not read), the client backs off and asks again.
func TestARefusalWithoutSecondsBacksOff(t *testing.T) {
	for name, header := range map[string]string{"none": "", "a date": "Wed, 21 Oct 2026 07:28:00 GMT", "nonsense": "soon"} {
		t.Run(name, func(t *testing.T) {
			api, calls := refusing(t, 1, header)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := api.Get(ctx, "/content/product", nil, nil); err != nil || calls.Load() != 2 {
				t.Errorf("asked %d times: %v", calls.Load(), err)
			}
		})
	}
}

// A context cancelled while a short wait runs ends it with Core's refusal; and a figure past a day is kept at a day.
func TestACancelledWaitAnswersTheRefusal(t *testing.T) {
	api, calls := refusing(t, 100, "5")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	err := api.Get(ctx, "/content/product", nil, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.RateLimited() || calls.Load() != 1 || time.Since(start) > 2*time.Second {
		t.Errorf("asked %d times, %v after %v", calls.Load(), err, time.Since(start))
	}
	if got := parseRetryAfter("99999999999"); got != 24*time.Hour {
		t.Errorf("a figure past a day reads %v", got)
	}
}
