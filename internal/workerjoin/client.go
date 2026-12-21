package workerjoin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// The states of a join request as Answer gives them.
const (
	StateAsked    = "asked"
	StateApproved = "approved"
	StateDeclined = "declined"
)

// ErrDeclined is a join request the conductor's operator declined.
var ErrDeclined = errors.New("the conductor's operator declined this machine")

// Client calls a conductor at the first of its addresses that answers.
type Client struct {
	Addresses []string
	HTTP      *http.Client
}

func (c Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Hello asks the conductor to prove itself on nonce.
func (c Client) Hello(ctx context.Context, code, nonce string) (Hello, error) {
	var h Hello
	err := c.call(ctx, http.MethodPost, PathHello, HelloRequest{Code: code, Nonce: nonce}, &h)
	return h, err
}

// Submit sends a join request.
func (c Client) Submit(ctx context.Context, s Submission) (Asked, error) {
	var a Asked
	err := c.call(ctx, http.MethodPost, PathJoin, s, &a)
	return a, err
}

// Poll reads where a join request stands.
func (c Client) Poll(ctx context.Context, requestID string) (Answer, error) {
	var a Answer
	err := c.call(ctx, http.MethodGet, PathAnswer+url.PathEscape(requestID), nil, &a)
	return a, err
}

func (c Client) call(ctx context.Context, method, path string, in, out any) error {
	var errs []error
	for _, addr := range c.Addresses {
		err := c.callAt(ctx, strings.TrimRight(addr, "/")+path, method, in, out)
		var refused *RefusedError
		if err == nil || errors.As(err, &refused) {
			return err
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return errors.New("no address to call the conductor at")
	}
	return errors.Join(errs...)
}

func (c Client) callAt(ctx context.Context, u, method string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("call %s: %w", u, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return fmt.Errorf("call %s: %w", u, err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("call %s: %w", u, err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read %s: %w", u, err)
	}
	if res.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &RefusedError{Status: res.StatusCode, Message: firstOf(e.Error, strings.TrimSpace(string(raw)), res.Status)}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("read %s: %w", u, err)
	}
	return nil
}

func firstOf(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// Wait reads the request's answer every every until the operator answers
// or ctx ends. Approved, it opens the machine's API key with key and
// returns it with the approval; declined, it answers ErrDeclined.
func Wait(ctx context.Context, c ConductorAPI, requestID string, key MachineKey, every time.Duration) (*workerproto.Approval, string, error) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		a, err := c.Poll(ctx, requestID)
		if err != nil {
			return nil, "", fmt.Errorf("read the join request's answer: %w", err)
		}
		switch a.State {
		case StateApproved:
			return opened(a, key)
		case StateDeclined:
			return nil, "", fmt.Errorf("%w: %s", ErrDeclined, firstOf(a.Why, "no reason given"))
		}
		select {
		case <-ctx.Done():
			return nil, "", fmt.Errorf("wait for the conductor's operator: %w", ctx.Err())
		case <-t.C:
		}
	}
}

func opened(a Answer, key MachineKey) (*workerproto.Approval, string, error) {
	m, err := workerproto.Decode(a.Approval)
	if err != nil {
		return nil, "", fmt.Errorf("read the approval: %w", err)
	}
	ap, ok := m.(*workerproto.Approval)
	if !ok {
		return nil, "", fmt.Errorf("read the approval: a %s", m.Kind())
	}
	secret, err := key.Open(a.SealedKey)
	if err != nil {
		return nil, "", err
	}
	return ap, secret, nil
}
