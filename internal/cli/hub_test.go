package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestHubCommand(t *testing.T) {
	var got HubOptions
	var gotIn io.Reader
	var stdout, stderr bytes.Buffer
	in := strings.NewReader("{}")
	env := map[string]string{HubTokenEnv: "s3cret"}
	app := App{Stdin: in, Stdout: &stdout, Stderr: &stderr, Getenv: func(k string) string { return env[k] },
		HubFn: func(_ context.Context, o HubOptions, r io.Reader, w io.Writer) error {
			got, gotIn = o, r
			_, _ = io.WriteString(w, "served")
			return nil
		}}

	code := app.Run(context.Background(), []string{"hub", "--store", "/tmp/afm.db", "--run", "7"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	want := HubOptions{Store: "/tmp/afm.db", RunID: 7, Token: "s3cret"}
	if got != want || gotIn != in || stdout.String() != "served" {
		t.Errorf("hub got %+v on %v, wrote %q; want %+v on stdin, writing to stdout", got, gotIn, stdout.String(), want)
	}
}

// The agent's identity comes from the conductor's token only, so the flags
// that once named it are gone: an agent cannot start a hub as another role.
func TestHubCommandErrors(t *testing.T) {
	ok := func(context.Context, HubOptions, io.Reader, io.Writer) error { return nil }
	failing := func(context.Context, HubOptions, io.Reader, io.Writer) error { return errors.New("boom") }
	tests := []struct {
		name string
		fn   HubFunc
		args []string
		code int
		want string
	}{
		{"no run", ok, []string{}, exitUsage, "--run"},
		{"role flag", ok, []string{"--run", "1", "--role", "architect"}, exitUsage, "role"},
		{"agent flag", ok, []string{"--run", "1", "--agent", "architect"}, exitUsage, "agent"},
		{"ticket flag", ok, []string{"--run", "1", "--ticket", "DEV-1"}, exitUsage, "ticket"},
		{"extra args", ok, []string{"--run", "1", "x"}, exitUsage, "unexpected"},
		{"failure", failing, []string{"--run", "1"}, exitFailed, "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := App{Stdout: io.Discard, Stderr: &stderr, HubFn: tt.fn}
			if code := app.Run(context.Background(), append([]string{"hub"}, tt.args...)); code != tt.code {
				t.Errorf("exit %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr %q, want it to mention %q", stderr.String(), tt.want)
			}
		})
	}
}
