package openrouter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPErrorRetryabilityAndRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		status    int
		retryable bool
	}{
		{http.StatusBadRequest, false},
		{http.StatusUnauthorized, false},
		{http.StatusPaymentRequired, false},
		{http.StatusForbidden, false},
		{http.StatusNotFound, false},
		{http.StatusUnprocessableEntity, false},
		{http.StatusRequestTimeout, true},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
		{http.StatusBadGateway, true},
		{http.StatusServiceUnavailable, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if tc.status == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "3")
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte("boom"))
		}))
		c := New(srv.URL, "k", "app", time.Second)
		_, err := c.ChatJSON(context.Background(), ChatRequest{Model: "m"}, &map[string]any{})
		srv.Close()

		var httpErr *HTTPError
		if !errors.As(err, &httpErr) {
			t.Fatalf("status %d: expected *HTTPError, got %v", tc.status, err)
		}
		if httpErr.Retryable() != tc.retryable {
			t.Errorf("status %d: retryable=%v want %v", tc.status, httpErr.Retryable(), tc.retryable)
		}
		if tc.status == http.StatusTooManyRequests && httpErr.RetryDelay() != 3*time.Second {
			t.Errorf("429 retry delay=%v want 3s", httpErr.RetryDelay())
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	if got := ParseRetryAfter("4", now); got != 4*time.Second {
		t.Errorf("seconds: got %v want 4s", got)
	}
	if got := ParseRetryAfter("Wed, 02 Dec 2026 10:00:05 GMT", now); got != 5*time.Second {
		t.Errorf("http-date: got %v want 5s", got)
	}
	if got := ParseRetryAfter("0", now); got != 0 {
		t.Errorf("zero: got %v want 0", got)
	}
	if got := ParseRetryAfter("invalid", now); got != 0 {
		t.Errorf("invalid: got %v want 0", got)
	}
}
