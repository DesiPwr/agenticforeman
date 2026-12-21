// Package notify tells a Slack or Google Chat incoming webhook what waits
// on a person.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// defaultRetryAfter is how long a 429 that gives no Retry-After is waited
// out.
const defaultRetryAfter = 5 * time.Second

// RateLimitError is a webhook's 429 Too Many Requests: it takes the
// message again after RetryAfter.
type RateLimitError struct {
	Status, Answer string
	RetryAfter     time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("the webhook answered %s: %s", e.Status, e.Answer)
}

// Post sends text to the incoming webhook at hook with client, as
// {"text": ...}, which Slack and Google Chat both take. A webhook's URL is
// its secret, so errors never name it.
func Post(ctx context.Context, client *http.Client, hook, text string) error {
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return fmt.Errorf("webhook message: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("webhook request: the URL does not parse")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		// A *url.Error says the URL; its inner error says what went wrong.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("post to the webhook: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 300 {
		return nil
	}
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	said := strings.TrimSpace(string(answer))
	if resp.StatusCode == http.StatusTooManyRequests {
		return &RateLimitError{Status: resp.Status, Answer: said, RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	}
	return fmt.Errorf("the webhook answered %s: %s", resp.Status, said)
}

// retryAfter reads a Retry-After header, in seconds or as a date, and is
// defaultRetryAfter when it says neither.
func retryAfter(h string) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(h)); err == nil {
		return time.Duration(max(s, 0)) * time.Second
	}
	if at, err := http.ParseTime(h); err == nil {
		return max(time.Until(at), 0)
	}
	return defaultRetryAfter
}
