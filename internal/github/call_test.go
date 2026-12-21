package github

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCallSendsTheBodyOnStdinAndDecodesTheAnswer(t *testing.T) {
	t.Parallel()
	cases := []callCase{
		{name: "a write with a body", method: "POST", in: map[string]any{"title": "T"},
			answer: "HTTP/2.0 201 Created\n\n{\"number\":7}", wantArgs: []string{"api", "-i", "-X", "POST", "--input", "-", "repos/o/r/issues"},
			wantIn: `{"title":"T"}`, wantN: 7},
		{name: "a read", method: "GET", answer: "HTTP/2.0 200 OK\n\n{\"number\":3}",
			wantArgs: []string{"api", "-i", "-X", "GET", "repos/o/r/issues"}, wantN: 3},
		{name: "a delete with no answer", method: "DELETE", answer: "HTTP/2.0 204 No Content\n\n",
			wantArgs: []string{"api", "-i", "-X", "DELETE", "repos/o/r/issues"}},
		{name: "a miss", method: "GET", answer: "HTTP/2.0 404 Not Found\n\n{\"message\":\"Not Found\"}", wantErr: ErrNotFound},
		{name: "a rate limit", method: "POST", in: map[string]any{}, answer: "HTTP/2.0 429 Too Many\nRetry-After: 3\n\n{\"message\":\"slow down\"}",
			wantErr: ErrRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t)
		})
	}
}

type callCase struct {
	name     string
	method   string
	in       any
	answer   string
	wantArgs []string
	wantIn   string
	wantN    int
	wantErr  error
}

func (tc callCase) run(t *testing.T) {
	t.Helper()
	var args []string
	var stdin string
	c, err := New(Config{Repo: "o/r", Exec: func(_ context.Context, in string, a []string) (string, string, error) {
		args, stdin = a, in
		return tc.answer, "", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Number int }
	err = c.Call(context.Background(), tc.method, "repos/o/r/issues", tc.in, &out)
	if tc.wantErr != nil || err != nil {
		if !errors.Is(err, tc.wantErr) || tc.wantErr == nil {
			t.Fatalf("Call = %v, want %v", err, tc.wantErr)
		}
		return
	}
	if !slices.Equal(args, tc.wantArgs) || stdin != tc.wantIn || out.Number != tc.wantN {
		t.Errorf("gh got %q with stdin %q, decoded %d; want %q with %q, %d", args, stdin, out.Number, tc.wantArgs, tc.wantIn, tc.wantN)
	}
}

func TestCallFailsOnAnAnswerItCannotDecode(t *testing.T) {
	t.Parallel()
	c, err := New(Config{Repo: "o/r", Exec: func(context.Context, string, []string) (string, string, error) {
		return "HTTP/2.0 200 OK\n\nnot json", "", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	var out struct{}
	if err := c.Call(context.Background(), "PATCH", "repos/o/r/issues/1", map[string]any{}, &out); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("Call = %v, want a decode error", err)
	}
	if err := c.Call(context.Background(), "GET", "repos/o/r/issues/1", nil, &out); err == nil {
		t.Fatal("GET of a bad answer succeeded")
	}
}
