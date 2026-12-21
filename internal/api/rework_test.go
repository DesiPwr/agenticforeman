package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type reworkBackend struct {
	*fakeBackend
	run  RunRef
	key  string
	opts ReworkOptions
	err  error
}

func (b *reworkBackend) Rework(_ context.Context, run RunRef, key string, o ReworkOptions) (ReworkResult, error) {
	b.run, b.key, b.opts = run, key, o
	if b.err != nil {
		return ReworkResult{}, b.err
	}
	return ReworkResult{Ticket: key, RunID: 4, PR: 12, By: o.By, Note: o.Note, Round: 1, Rounds: 2}, nil
}

func TestReworkSendsTheNoteOn(t *testing.T) {
	b := &reworkBackend{fakeBackend: &fakeBackend{}}
	a := call(t, newTestServer(t, b), "POST", "/tickets/DEV-7/rework?run=4", `{"note":"rename the flag","by":"ana"}`)
	if a.code != http.StatusOK {
		t.Fatalf("POST rework = %d %s", a.code, a.body)
	}
	if b.run != 4 || b.key != "DEV-7" || b.opts.Note != "rename the flag" || b.opts.By != "ana" {
		t.Errorf("asked run %d, %s, %+v; want run 4, DEV-7 and the note", b.run, b.key, b.opts)
	}
	for _, want := range []string{`"ticket":"DEV-7"`, `"pr":12`, `"round":1`} {
		if !strings.Contains(a.body, want) {
			t.Errorf("body lacks %s: %s", want, a.body)
		}
	}
}

func TestReworkRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		err        error
		code       int
	}{
		{"no note", `{"note":"  "}`, nil, http.StatusBadRequest},
		{"merged", `{"note":"x"}`, fmt.Errorf("DEV-7's pull request 12 is merged: %w", ErrConflict), http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &reworkBackend{fakeBackend: &fakeBackend{}, err: tc.err}
			a := call(t, newTestServer(t, b), "POST", "/tickets/DEV-7/rework", tc.body)
			if a.code != tc.code {
				t.Errorf("POST rework = %d %s, want %d", a.code, a.body, tc.code)
			}
		})
	}
}

func TestReworkFromAServerThatCannot(t *testing.T) {
	a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/tickets/DEV-7/rework", `{"note":"x"}`)
	if a.code != http.StatusNotFound {
		t.Errorf("POST rework = %d %s, want 404", a.code, a.body)
	}
}

func TestClientRework(t *testing.T) {
	b := &reworkBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.Rework(context.Background(), Latest, "DEV-7", ReworkOptions{Note: "rename the flag", By: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	if got.PR != 12 || got.Note != "rename the flag" || b.run != Latest {
		t.Errorf("Rework = %+v (run %d), want pull request 12 on the latest run", got, b.run)
	}
}
