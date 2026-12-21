package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHookCommand(t *testing.T) {
	var got HookOptions
	var stdout, stderr bytes.Buffer
	in := strings.NewReader("{}")
	env := map[string]string{HubTokenEnv: "s3cret"}
	app := App{Stdin: in, Stdout: &stdout, Stderr: &stderr, Getenv: func(k string) string { return env[k] },
		HookFn: func(_ context.Context, o HookOptions, r io.Reader, w io.Writer) error {
			got = o
			if r != in {
				t.Error("hook did not get stdin")
			}
			_, _ = io.WriteString(w, `{"decision":"block"}`)
			return nil
		}}

	code := app.Run(context.Background(), []string{"hook", "stop", "--store", "/tmp/afm.db", "--run", "7", "--root", "/w",
		"--test-command", "go test -run {test} {package}", "--read-only", "/refs", "--gate-command", "go test *", "--gate-command", "git fetch *"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	want := HookOptions{Event: "stop", Store: "/tmp/afm.db", RunID: 7, Root: "/w", Token: "s3cret", TestCommand: "go test -run {test} {package}",
		ReadOnly: "/refs", GateCommands: []string{"go test *", "git fetch *"}}
	if !reflect.DeepEqual(got, want) || stdout.String() != `{"decision":"block"}` {
		t.Errorf("hook got %+v, wrote %q; want %+v writing to stdout", got, stdout.String(), want)
	}
}

// On a worker, afm hook takes the conductor, machine, lease, role and
// ticket, and the conductor's credential through the file the agent's
// environment names, never a flag.
func TestHookCommandOnAWorker(t *testing.T) {
	tokenFile := filepath.Join(t.TempDir(), "conductor.token")
	if err := os.WriteFile(tokenFile, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var got HookOptions
	env := map[string]string{ConductorTokenFileEnv: tokenFile, HookGrantedEnv: "make test"}
	app := App{Stdin: strings.NewReader("{}"), Stdout: io.Discard, Stderr: io.Discard, Getenv: func(k string) string { return env[k] },
		HookFn: func(_ context.Context, o HookOptions, _ io.Reader, _ io.Writer) error {
			got = o
			return nil
		}}
	code := app.Run(context.Background(), []string{"hook", "pre-tool-use", "--conductor", "http://c:7070", "--machine", "ann",
		"--lease", "L1", "--role", "qa", "--ticket", "DEV-7", "--root", "/w", "--test-command", "go test -run {test} {package}"})
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !got.Network() || got.Machine != "ann" || got.Lease != "L1" || got.Role != "qa" || got.Ticket != "DEV-7" || got.Root != "/w" ||
		got.Credential == nil || !reflect.DeepEqual(got.Granted, []string{"make test"}) {
		t.Errorf("hook got %+v; want the network mode with every flag, the credential and the grants", got)
	}
	if h, err := got.Credential.Authorization(context.Background()); err != nil || h != "Bearer tok" {
		t.Errorf("credential = %q, %v; want the token file's", h, err)
	}
}

// The hook reads the shell command patterns its turn was granted from the
// environment afm started the turn with, one per line.
func TestHookReadsItsTurnsGrantsFromTheEnvironment(t *testing.T) {
	var got HookOptions
	env := map[string]string{HubTokenEnv: "s3cret", HookGrantedEnv: "git diff *\n\nmake test *\n"}
	app := App{Stdin: strings.NewReader("{}"), Stdout: io.Discard, Stderr: io.Discard, Getenv: func(k string) string { return env[k] },
		HookFn: func(_ context.Context, o HookOptions, _ io.Reader, _ io.Writer) error {
			got = o
			return nil
		}}
	if code := app.Run(context.Background(), []string{"hook", "pre-tool-use", "--run", "7"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := []string{"git diff *", "make test *"}; !reflect.DeepEqual(got.Granted, want) {
		t.Errorf("Granted = %q, want %q", got.Granted, want)
	}
}

// A hook call that fails adds why to the turn's failure file, which the
// server logs under the turn's ticket and role; one that does not
// adds nothing.
func TestHookWritesItsFailureForTheServer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hook-failures.log")
	env := map[string]string{HookLogEnv: path}
	run := func(fn HookFunc) {
		app := App{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, HookFn: fn,
			Getenv: func(k string) string { return env[k] }}
		app.Run(context.Background(), []string{"hook", "pre-tool-use", "--run", "1"})
	}
	run(func(context.Context, HookOptions, io.Reader, io.Writer) error { return nil })
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a hook that worked wrote its failure file: %v", err)
	}
	run(func(context.Context, HookOptions, io.Reader, io.Writer) error {
		return errors.New("hook pre-tool-use: read input: unexpected EOF")
	})
	got, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(got), "afm hook pre-tool-use: hook pre-tool-use: read input: unexpected EOF") {
		t.Errorf("failure file = %q, %v; want the hook's error", got, err)
	}
}

// A failed lease check exits 2, which the CLI treats as blocking the tool
// call, so an edit afm could not check does not go through. A failed message
// hook exits 1, which the CLI reports and moves past, so a broken hub cannot
// hold an agent forever.
func TestHookCommandErrors(t *testing.T) {
	ok := func(context.Context, HookOptions, io.Reader, io.Writer) error { return nil }
	failing := func(context.Context, HookOptions, io.Reader, io.Writer) error { return errors.New("boom") }
	tests := []struct {
		name string
		fn   HookFunc
		args []string
		code int
		want string
	}{
		{"no event", ok, []string{}, exitUsage, "event"},
		{"unknown event", ok, []string{"session-start", "--run", "1"}, exitUsage, "session-start"},
		{"no run", ok, []string{"stop"}, exitUsage, "--run"},
		{"bad flag", ok, []string{"stop", "--colour", "x"}, exitUsage, "colour"},
		{"both modes", ok, []string{"stop", "--run", "1", "--conductor", "http://c"}, exitUsage, "not both"},
		{"a network flag missing", ok, []string{"stop", "--conductor", "http://c", "--machine", "ann", "--lease", "L1", "--role", "qa"},
			exitUsage, "--ticket"},
		{"a network edit check missing a flag", ok, []string{"pre-tool-use", "--conductor", "http://c"}, exitBlock, "--machine"},
		{"no conductor credential", ok, []string{"pre-tool-use", "--conductor", "http://c", "--machine", "ann", "--lease", "L1",
			"--role", "qa", "--ticket", "DEV-7"}, exitBlock, ConductorTokenFileEnv},
		{"extra args", ok, []string{"stop", "--run", "1", "x"}, exitUsage, "unexpected"},
		{"lease check fails", failing, []string{"pre-tool-use", "--run", "1"}, exitBlock, "boom"},
		{"delivery fails", failing, []string{"post-tool-use", "--run", "1"}, exitFailed, "boom"},
		{"stop fails", failing, []string{"stop", "--run", "1"}, exitFailed, "boom"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stderr bytes.Buffer
			app := App{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: &stderr, HookFn: tt.fn}
			if code := app.Run(context.Background(), append([]string{"hook"}, tt.args...)); code != tt.code {
				t.Errorf("exit %d, want %d; stderr %q", code, tt.code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr %q, want it to mention %q", stderr.String(), tt.want)
			}
		})
	}
}
