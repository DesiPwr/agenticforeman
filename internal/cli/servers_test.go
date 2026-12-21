package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// connectedTo records the server name each API command connected to.
func connectedTo(t *testing.T, a *App) *[]string {
	t.Helper()
	var names []string
	inner := a.Connect
	a.Connect = func(server string) (*api.Client, error) {
		names = append(names, server)
		return inner(server)
	}
	return &names
}

func TestEveryAPICommandTakesServer(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no flag is the default server", []string{"status"}, ""},
		{"after the command", []string{"status", "--server", "team"}, "team"},
		{"with an equals sign", []string{"status", "--server=team"}, "team"},
		{"before the command", []string{"--server", "team", "status"}, "team"},
		{"among the command's flags", []string{"status", "--run", "latest", "--server", "team"}, "team"},
		{"afm ui names one", []string{"ui", "team"}, "team"},
		{"afm ui with no name", []string{"ui"}, ""},
		{"afm ui with the flag", []string{"ui", "--server", "team"}, "team"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _, stderr := apiApp(t, &apiBackend{})
			a.OpenURL = func(context.Context, string) error { return nil }
			got := connectedTo(t, &a)
			if code := a.Run(context.Background(), tt.args); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if len(*got) != 1 || (*got)[0] != tt.want {
				t.Fatalf("connected to %q, want [%q]", *got, tt.want)
			}
		})
	}
}

func TestServerFlagMisuse(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"no name after the flag", []string{"status", "--server"}},
		{"an empty name", []string{"status", "--server="}},
		{"two names for afm ui", []string{"ui", "team", "--server", "me"}},
		{"a flag before an unknown command", []string{"--server", "team", "nope"}},
		{"the flag before a command that runs alone", []string{"--server", "team", "version"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, _, _ := apiApp(t, &apiBackend{})
			got := connectedTo(t, &a)
			if code := a.Run(context.Background(), tt.args); code != exitUsage {
				t.Fatalf("exit %d, want usage", code)
			}
			if len(*got) != 0 {
				t.Fatalf("connected to %q, want no call", *got)
			}
		})
	}
}

func TestAnUnknownServerListsTheKnownOnes(t *testing.T) {
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr,
		Connect: func(string) (*api.Client, error) { return nil, errors.New(`unknown server "nope"; known: me, team`) }}
	if code := a.Run(context.Background(), []string{"inbox", "--server", "nope"}); code != exitFailed {
		t.Fatalf("exit %d, want failed", code)
	}
	if !strings.Contains(stderr.String(), "known: me, team") {
		t.Fatalf("stderr %q, want the known servers", stderr.String())
	}
}

func TestServersListsTheNamedServers(t *testing.T) {
	var stdout, stderr bytes.Buffer
	a := App{Stdout: &stdout, Stderr: &stderr, ServersFn: func(context.Context) ([]ServerState, error) {
		return []ServerState{
			{Name: "me", Addr: "127.0.0.1:7765", Up: true, Version: "v0.1.40", Channel: "latest"},
			{Name: "team", Addr: "127.0.0.1:7766", Why: "connection refused", Channel: "proven", Version: "v0.1.38"},
			{Name: "new", Addr: "127.0.0.1:7767", Why: "connection refused", Channel: "latest"},
		}, nil
	}}
	if code := a.Run(context.Background(), []string{"servers"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("stdout %q, want a header and three servers", stdout.String())
	}
	// A server that is down shows the version its binary would run.
	for i, want := range [][]string{
		{"NAME", "STATE", "VERSION", "CHANNEL", "UI"},
		{"me", "up", "v0.1.40", "latest", "http://127.0.0.1:7765/"},
		{"team", "down", "v0.1.38", "proven", "http://127.0.0.1:7766/", "connection refused"},
		{"new", "down", "-", "latest", "http://127.0.0.1:7767/"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[i], w) {
				t.Errorf("line %d = %q, want it to contain %q", i, lines[i], w)
			}
		}
	}
}

func TestServersWithNoneNamedSaysWhereToNameThem(t *testing.T) {
	var stdout bytes.Buffer
	a := App{Stdout: &stdout, Stderr: &bytes.Buffer{}, ServersFn: func(context.Context) ([]ServerState, error) { return nil, nil }}
	if code := a.Run(context.Background(), []string{"servers"}); code != exitOK || !strings.Contains(stdout.String(), "~/.afm/servers.toml") {
		t.Fatalf("exit %d, stdout %q", code, stdout.String())
	}
}

func TestServersReportsAnUnreadableFile(t *testing.T) {
	var stderr bytes.Buffer
	a := App{Stdout: &bytes.Buffer{}, Stderr: &stderr, ServersFn: func(context.Context) ([]ServerState, error) {
		return nil, errors.New("servers.toml: line 2: bad")
	}}
	if code := a.Run(context.Background(), []string{"servers"}); code != exitFailed || !strings.Contains(stderr.String(), "afm servers: servers.toml: line 2") {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if code := a.Run(context.Background(), []string{"servers", "extra"}); code != exitUsage {
		t.Fatalf("exit %d, want usage", code)
	}
}

func TestServeTakesANamedServer(t *testing.T) {
	var got ServeOptions
	a := App{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Version: "v9",
		ServeFn: func(_ context.Context, o ServeOptions) error { got = o; return nil }}
	if code := a.Run(context.Background(), []string{"serve", "--server", "team"}); code != exitOK || got.Server != "team" {
		t.Fatalf("exit %d, options %+v; want server team", code, got)
	}
	env := map[string]string{"AFM_SERVER": "team"}
	a.Getenv = func(k string) string { return env[k] }
	if code := a.Run(context.Background(), []string{"serve"}); code != exitOK || got.Server != "" {
		t.Fatalf("exit %d, options %+v; AFM_SERVER picks a server to call, not one to start", code, got)
	}
}
