package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPostSendsSlackText(t *testing.T) {
	var got map[string]string
	var ctype string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctype = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()
	if err := Post(context.Background(), srv.Client(), srv.URL, "PR #8 waits on review"); err != nil {
		t.Fatal(err)
	}
	if got["text"] != "PR #8 waits on review" || ctype != "application/json" {
		t.Errorf("webhook got %v as %q", got, ctype)
	}
}

func TestPostReadsA429sRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name, header string
		want         time.Duration
	}{
		{"seconds", "12", 12 * time.Second},
		{"none", "", 5 * time.Second},
		{"unreadable", "soon", 5 * time.Second},
		{"a date", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat), time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.header != "" {
					w.Header().Set("Retry-After", tc.header)
				}
				http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			}))
			defer srv.Close()
			err := Post(context.Background(), srv.Client(), srv.URL, "x")
			var rl *RateLimitError
			if !errors.As(err, &rl) || !strings.Contains(err.Error(), "429") {
				t.Fatalf("err = %v, want a 429", err)
			}
			if d := rl.RetryAfter - tc.want; d < -2*time.Second || d > 0 {
				t.Errorf("retry after %v, want %v", rl.RetryAfter, tc.want)
			}
		})
	}
}

func TestPostSaysWhenTheWebhookRefuses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "invalid_token", http.StatusForbidden)
	}))
	defer srv.Close()
	err := Post(context.Background(), srv.Client(), srv.URL, "x")
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "invalid_token") {
		t.Errorf("err = %v, want the status and the answer", err)
	}
	if strings.Contains(err.Error(), srv.URL) {
		t.Errorf("err %v names the webhook, which is a secret", err)
	}
}
