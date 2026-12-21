package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Call sends one REST request through gh: method on path (relative to the
// API root, as "repos/o/r/issues/4"), with in, when not nil, as its JSON
// body on stdin, and the answer decoded into out, when not nil. A GET goes
// through the ETag cache as every read does. Errors are api's: a 404 wraps
// ErrNotFound and a rate limit is a *RateLimitError, which the caller waits
// out; afm never retries a write on its own, as it may have landed.
func (c *Client) Call(ctx context.Context, method, path string, in, out any) error {
	if method == http.MethodGet && in == nil {
		var raw json.RawMessage
		if _, err := c.getJSON(ctx, path, &raw); err != nil {
			return err
		}
		return decodeAnswer(method, path, raw, out)
	}
	args := []string{"api", "-i", "-X", method}
	stdin := ""
	if in != nil {
		body, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("%s %s: encode: %w", method, path, err)
		}
		stdin = string(body)
		args = append(args, "--input", "-")
	}
	r, err := c.apiIn(ctx, stdin, append(args, path)...)
	if err != nil {
		return err
	}
	return decodeAnswer(method, path, []byte(r.body), out)
}

func decodeAnswer(method, path string, body []byte, out any) error {
	if out == nil || strings.TrimSpace(string(body)) == "" {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s %s: decode: %w", method, path, err)
	}
	return nil
}
