package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// afm worker run reads its flags into the options it runs the loop with
// (cli.commands v2).
func TestWorkerRun(t *testing.T) {
	t.Parallel()
	var got WorkerRunOptions
	var stderr bytes.Buffer
	env := map[string]string{"HOME": "/home/ann"}
	app := App{Stdout: io.Discard, Stderr: &stderr, Getenv: func(k string) string { return env[k] },
		WorkerRunFn: func(_ context.Context, o WorkerRunOptions) error { got = o; return nil }}
	code := app.Run(context.Background(), []string{"worker", "run", "--conductor", "http://10.0.0.1:7070", "--name", "ann-mbp",
		"--slots", "2", "--repo", "acme/web", "--repo", "acme/api", "--connector", "pg", "--poll", "2s", "--pack", "/p"})
	if code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if got.Conductor != "http://10.0.0.1:7070" || got.Name != "ann-mbp" || got.Slots != 2 || got.Poll != 2*time.Second || got.Pack != "/p" ||
		!slices.Equal(got.Repos, []string{"acme/web", "acme/api"}) || !slices.Equal(got.Connectors, []string{"pg"}) ||
		got.Home != filepath.Join("/home/ann", ".afm", "worker") || got.TokenFile != filepath.Join("/home/ann", ".afm", "conductor.token") {
		t.Errorf("options = %+v", got)
	}
}

func TestWorkerRunExits(t *testing.T) {
	t.Parallel()
	refused := fmt.Errorf("worker ann: %w", ErrConductorRefused)
	for _, c := range []struct {
		name string
		args []string
		err  error
		code int
		want string
	}{
		{"no conductor", []string{"--name", "a"}, nil, exitUsage, "--conductor"},
		{"no name", []string{"--conductor", "http://c"}, nil, exitUsage, "--name"},
		{"unknown flag", []string{"--conductor", "http://c", "--name", "a", "--fly"}, nil, exitUsage, "fly"},
		{"extra args", []string{"--conductor", "http://c", "--name", "a", "x"}, nil, exitUsage, "unexpected"},
		{"refused", []string{"--conductor", "http://c", "--name", "a"}, refused, exitFailed, "refuses"},
		{"stopped", []string{"--conductor", "http://c", "--name", "a"}, nil, exitOK, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			app := App{Stdout: io.Discard, Stderr: &stderr, WorkerRunFn: func(context.Context, WorkerRunOptions) error { return c.err }}
			code := app.Run(context.Background(), append([]string{"worker", "run"}, c.args...))
			if code != c.code || !strings.Contains(stderr.String(), c.want) {
				t.Errorf("exit %d, stderr %q; want %d with %q", code, stderr.String(), c.code, c.want)
			}
		})
	}
	var stdout bytes.Buffer
	App{Stdout: &stdout, Stderr: io.Discard}.Run(context.Background(), []string{"worker", "help"})
	if !strings.Contains(stdout.String(), "run ") || !strings.Contains(stdout.String(), "join") {
		t.Errorf("afm worker help = %q; want run listed with the others", stdout.String())
	}
}

// afm hub has a second mode, for an agent on a worker: its calls go to the
// conductor under the worker's lease. One mode at a time, given whole.
func TestHubCommandOverTheNetwork(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "conductor.token")
	if err := os.WriteFile(tokenFile, []byte("t0ken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{ConductorTokenFileEnv: tokenFile}
	var got HubOptions
	app := App{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Getenv: func(k string) string { return env[k] },
		HubFn: func(_ context.Context, o HubOptions, _ io.Reader, _ io.Writer) error { got = o; return nil }}
	code := app.Run(context.Background(), []string{"hub", "--conductor", "http://c:7070", "--machine", "ann", "--lease", "L1", "--role", "builder"})
	if code != exitOK || got.Conductor != "http://c:7070" || got.Machine != "ann" || got.Lease != "L1" || got.Role != "builder" || got.Credential == nil {
		t.Fatalf("exit %d, options %+v", code, got)
	}
	if auth, err := got.Credential.Authorization(context.Background()); err != nil || auth != "Bearer t0ken" {
		t.Errorf("Authorization = %q, %v; want the token file's bearer", auth, err)
	}
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"both modes", []string{"--run", "1", "--conductor", "http://c", "--machine", "ann", "--lease", "L1", "--role", "builder"}, "role"},
		{"partial", []string{"--conductor", "http://c", "--machine", "ann"}, "--lease"},
		{"no credential", []string{"--conductor", "http://c", "--machine", "ann", "--lease", "L1", "--role", "builder"}, ConductorTokenFileEnv},
	} {
		var stderr bytes.Buffer
		a := app
		a.Stderr = &stderr
		if c.name == "no credential" {
			a.Getenv = func(string) string { return "" }
		}
		if code := a.Run(context.Background(), append([]string{"hub"}, c.args...)); code != exitUsage || !strings.Contains(stderr.String(), c.want) {
			t.Errorf("%s: exit %d, stderr %q; want %d naming %q", c.name, code, stderr.String(), exitUsage, c.want)
		}
	}
}

// The credential is read from its file, never from a flag or an argument,
// and a missing or empty file says so.
func TestCredentialFrom(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	good, empty := filepath.Join(dir, "good"), filepath.Join(dir, "empty")
	if err := os.WriteFile(good, []byte(" abc \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	none := func(string) string { return "" }
	c, err := CredentialFrom(none, good)
	if err != nil {
		t.Fatal(err)
	}
	if auth, err := c.Authorization(context.Background()); auth != "Bearer abc" || err != nil {
		t.Errorf("Authorization = %q, %v", auth, err)
	}
	fromEnv, err := CredentialFrom(func(k string) string { return map[string]string{ConductorTokenFileEnv: good}[k] }, "")
	if err != nil || fromEnv == nil {
		t.Errorf("from the environment: %v", err)
	}
	for _, f := range []string{"", empty, filepath.Join(dir, "missing")} {
		if _, err := CredentialFrom(none, f); err == nil {
			t.Errorf("CredentialFrom(%q) gave a credential", f)
		}
	}
	if !errors.Is(fmt.Errorf("x: %w", ErrConductorRefused), ErrConductorRefused) {
		t.Error("ErrConductorRefused does not wrap")
	}
}
