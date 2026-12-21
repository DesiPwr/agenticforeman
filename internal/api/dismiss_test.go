package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type dismissBackend struct {
	*fakeBackend
	id   string
	opts DismissOptions
	err  error
}

func (b *dismissBackend) DismissInbox(_ context.Context, id string, o DismissOptions) (DismissResult, error) {
	b.id, b.opts = id, o
	if b.err != nil {
		return DismissResult{}, b.err
	}
	return DismissResult{ID: id, RunID: 4, Ticket: "DEV-7", By: o.By, Reason: o.Reason}, nil
}

func TestDismissSendsTheReasonOn(t *testing.T) {
	b := &dismissBackend{fakeBackend: &fakeBackend{}}
	a := call(t, newTestServer(t, b), "POST", "/inbox/4:DEV-7/dismiss", `{"reason":"built by hand","by":"ana"}`)
	if a.code != http.StatusOK {
		t.Fatalf("POST dismiss = %d %s", a.code, a.body)
	}
	if b.id != "4:DEV-7" || b.opts.Reason != "built by hand" || b.opts.By != "ana" {
		t.Errorf("asked %q, %+v; want 4:DEV-7 and the reason", b.id, b.opts)
	}
	if !strings.Contains(a.body, `"ticket":"DEV-7"`) {
		t.Errorf("body lacks the ticket: %s", a.body)
	}
}

func TestDismissRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		err        error
		code       int
	}{
		{"no reason", `{"reason":"  "}`, nil, http.StatusBadRequest},
		{"not held", `{"reason":"x"}`, fmt.Errorf("DEV-7 is building: %w", ErrConflict), http.StatusConflict},
		{"unknown", `{"reason":"x"}`, fmt.Errorf("no such item: %w", ErrNotFound), http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &dismissBackend{fakeBackend: &fakeBackend{}, err: tc.err}
			a := call(t, newTestServer(t, b), "POST", "/inbox/4:DEV-7/dismiss", tc.body)
			if a.code != tc.code {
				t.Errorf("POST dismiss = %d %s, want %d", a.code, a.body, tc.code)
			}
		})
	}
	a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/inbox/4:DEV-7/dismiss", `{"reason":"x"}`)
	if a.code != http.StatusNotFound {
		t.Errorf("POST dismiss to a server that cannot = %d %s, want 404", a.code, a.body)
	}
}

func TestClientDismissInbox(t *testing.T) {
	b := &dismissBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DismissInbox(context.Background(), "4:DEV-7", DismissOptions{Reason: "built by hand", By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Ticket != "DEV-7" || b.id != "4:DEV-7" || got.Reason != "built by hand" {
		t.Errorf("DismissInbox = %+v (asked %q), want DEV-7 dismissed", got, b.id)
	}
}
