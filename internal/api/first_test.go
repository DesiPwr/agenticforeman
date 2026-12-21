package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

type firstBackend struct {
	*fakeBackend
	run RunRef
	got FirstOptions
	err error
}

func (b *firstBackend) MarkFirst(_ context.Context, run RunRef, o FirstOptions) (FirstResult, error) {
	b.run, b.got = run, o
	if b.err != nil {
		return FirstResult{}, b.err
	}
	return FirstResult{RunID: int64(run), First: o.Tickets}, nil
}

func TestMarkFirstMarksTheNamedTickets(t *testing.T) {
	b := &firstBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.MarkFirst(context.Background(), 6, FirstOptions{Tickets: []string{" DEV-7 "}, Clear: true, By: "naresh"})
	if err != nil || got.RunID != 6 || b.run != 6 || !slices.Equal(b.got.Tickets, []string{"DEV-7"}) || !b.got.Clear || b.got.By != "naresh" {
		t.Errorf("MarkFirst = %+v, %v; backend got run %d %+v", got, err, b.run, b.got)
	}
}

func TestMarkFirstRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		b    Backend
		body string
		code int
	}{
		{"no ticket", &firstBackend{fakeBackend: &fakeBackend{}}, `{"tickets": []}`, http.StatusBadRequest},
		{"a bad key", &firstBackend{fakeBackend: &fakeBackend{}}, `{"tickets": ["a b"]}`, http.StatusBadRequest},
		{"not in the run", &firstBackend{fakeBackend: &fakeBackend{}, err: fmt.Errorf("DEV-7 is not in run 6: %w", ErrNotFound)},
			`{"tickets": ["DEV-7"]}`, http.StatusNotFound},
		{"run ended", &firstBackend{fakeBackend: &fakeBackend{}, err: fmt.Errorf("run 6 is finished: %w", ErrConflict)},
			`{"tickets": ["DEV-7"]}`, http.StatusConflict},
		{"server cannot", &fakeBackend{}, `{"tickets": ["DEV-7"]}`, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if a := call(t, newTestServer(t, tc.b), "POST", "/runs/6/first", tc.body); a.code != tc.code {
				t.Errorf("POST first = %d %s, want %d", a.code, a.body, tc.code)
			}
		})
	}
}

func TestAddRunTicketsCarriesFirst(t *testing.T) {
	b := &addBackend{fakeBackend: &fakeBackend{}}
	if a := call(t, newTestServer(t, b), "POST", "/runs/6/tickets", `{"tickets": ["DEV-7"], "first": true}`); a.code != http.StatusOK || !b.got.First {
		t.Errorf("POST tickets = %d %s, backend got %+v, want first", a.code, a.body, b.got)
	}
}
