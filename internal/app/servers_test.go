package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// writeServers writes the operator's servers.toml under home.
func writeServers(t *testing.T, home, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".afm"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".afm", "servers.toml"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fakeServer is an afm server's GET /server, answering only with token.
func fakeServer(t *testing.T, name, token string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"name":"` + name + `","version":"v7","ui":true,"servers":[]}`))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func addrOf(ts *httptest.Server) string { return strings.TrimPrefix(ts.URL, "http://") }

// deadAddr is a loopback address nothing listens on.
func deadAddr(t *testing.T) string {
	l := listen(t)
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

func TestNamedFillsTheServeOptions(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	writeServers(t, home, `[servers.team]
addr = "127.0.0.1:7766"
token_file = "~/.afm/team/api.token"
store = "~/.afm/team/afm.db"
pack = "/packs/team"
env_file = "~/.afm/team/env"
`)
	o, env, err := named(cli.ServeOptions{Server: "team", Version: "v1"}, home)
	if err != nil {
		t.Fatal(err)
	}
	want := cli.ServeOptions{
		Addr: "127.0.0.1:7766", Store: filepath.Join(home, ".afm/team/afm.db"), TokenFile: filepath.Join(home, ".afm/team/api.token"),
		Version: "v1", Pack: "/packs/team", Name: "team", Server: "team",
	}
	if o != want || env != filepath.Join(home, ".afm/team/env") {
		t.Fatalf("named = %+v, %q\nwant %+v", o, env, want)
	}
	// A flag given on the command line wins over the saved value.
	o, _, err = named(cli.ServeOptions{Server: "team", Addr: "127.0.0.1:9", Name: "studio"}, home)
	if err != nil || o.Addr != "127.0.0.1:9" || o.Name != "studio" || o.Store == "" {
		t.Fatalf("named with flags = %+v, %v", o, err)
	}
	// No server named is afm serve as it was.
	if o, env, err := named(cli.ServeOptions{Addr: "127.0.0.1:9"}, home); err != nil || o != (cli.ServeOptions{Addr: "127.0.0.1:9"}) || env != "" {
		t.Fatalf("named with none = %+v, %q, %v", o, env, err)
	}
	if _, _, err := named(cli.ServeOptions{Server: "nope"}, home); err == nil || !strings.Contains(err.Error(), "known: team") {
		t.Fatalf("named(nope) = %v, want the known servers", err)
	}
}

func TestLoadEnvSetsEachKey(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(path, []byte("A=1\nB=two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	set := func(k, v string) error { got[k] = v; return nil }
	if err := loadEnv(path, set); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]string{"A": "1", "B": "two"}) {
		t.Fatalf("set %v", got)
	}
	failing := func(string, string) error { return errors.New("no") }
	if err := loadEnv(path, failing); err == nil || !strings.Contains(err.Error(), "A") {
		t.Fatalf("loadEnv with a failing set = %v, want it to name the key", err)
	}
}

func TestConnectByName(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	team := fakeServer(t, "team", "team-token")
	tok := filepath.Join(home, "team.token")
	if err := os.WriteFile(tok, []byte("team-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeServers(t, home, "[servers.team]\naddr = \""+addrOf(team)+"\"\ntoken_file = \""+tok+"\"\n")
	tests := []struct {
		name   string
		server string
		env    map[string]string
	}{
		{name: "the flag", server: "team"},
		{name: "AFM_SERVER", env: map[string]string{"AFM_SERVER": "team"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := connect(func(k string) string { return tt.env[k] }, home, tt.server)
			if err != nil {
				t.Fatal(err)
			}
			info, err := c.Server(t.Context())
			if err != nil || info.Name != "team" {
				t.Fatalf("Server = %+v, %v; want the team server", info, err)
			}
		})
	}
	if _, err := connect(func(string) string { return "" }, home, "nope"); err == nil || !strings.Contains(err.Error(), "known: team") {
		t.Fatalf("connect(nope) = %v, want the known servers", err)
	}
	// A named server's address is held to loopback like any other.
	writeServers(t, home, "[servers.far]\naddr = \"10.0.0.1:7766\"\ntoken_file = \""+tok+"\"\n")
	if _, err := connect(func(string) string { return "" }, home, "far"); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("connect(far) = %v, want a loopback refusal", err)
	}
}

func TestOtherServersAreTheNamedOnesThatAreUp(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	team := fakeServer(t, "team", "x")
	self := fakeServer(t, "me", "x")
	writeServers(t, home, "[servers.team]\naddr = \""+addrOf(team)+"\"\n"+
		"[servers.me]\naddr = \""+addrOf(self)+"\"\n"+
		"[servers.off]\naddr = \""+deadAddr(t)+"\"\n")
	got := otherServers(home, addrOf(self), nil)(t.Context())
	want := []api.ServerLink{{Name: "team", UI: "http://" + addrOf(team) + "/"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("otherServers = %+v, want %+v", got, want)
	}
	// An unreadable servers.toml lists none rather than failing the header.
	writeServers(t, home, "[servers.team\n")
	if got := otherServers(home, addrOf(self), nil)(t.Context()); len(got) != 0 {
		t.Fatalf("otherServers with a bad file = %+v, want none", got)
	}
}

// The feed's peers are every named server but this one, each with a
// client from its token file, or why it has none; they are not probed, as
// reading each one's feed is the probe.
func TestFeedPeersAreTheOtherNamedServers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	tok := filepath.Join(home, "team.token")
	if err := os.WriteFile(tok, []byte("team-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeServers(t, home, "[servers.team]\naddr = \"127.0.0.1:7801\"\ntoken_file = \""+tok+"\"\n"+
		"[servers.me]\naddr = \"127.0.0.1:7802\"\n"+
		"[servers.lost]\naddr = \"127.0.0.1:7803\"\ntoken_file = \""+filepath.Join(home, "none")+"\"\n")
	got := feedPeers(home, "127.0.0.1:7802")(t.Context())
	if len(got) != 2 || got[0].Name != "lost" || got[0].Err == nil || got[1].Name != "team" || got[1].Client == nil || got[1].Err != nil {
		t.Fatalf("peers = %+v, want lost (no token) and team (a client)", got)
	}
	writeServers(t, home, "[servers.team\n")
	if got := feedPeers(home, "127.0.0.1:7802")(t.Context()); len(got) != 0 {
		t.Fatalf("peers with a bad file = %+v, want none", got)
	}
}

func TestServerStates(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	team := fakeServer(t, "team", "team-token")
	tok := filepath.Join(home, "team.token")
	if err := os.WriteFile(tok, []byte("team-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	off := deadAddr(t)
	offBin := filepath.Join(home, "off-afm")
	if err := os.WriteFile(offBin, []byte("#!/bin/sh\necho afm v0.1.108\n"), 0o700); err != nil { //nolint:gosec // a test's executable
		t.Fatal(err)
	}
	writeServers(t, home, "[servers.team]\naddr = \""+addrOf(team)+"\"\ntoken_file = \""+tok+"\"\n"+
		"[servers.off]\naddr = \""+off+"\"\nbin = \""+offBin+"\"\nchannel = \"proven\"\n"+
		"[servers.notoken]\naddr = \""+addrOf(team)+"\"\ntoken_file = \""+filepath.Join(home, "none")+"\"\n")
	got, err := serverStates(t.Context(), home)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("states = %+v, want three", got)
	}
	byName := map[string]cli.ServerState{}
	for _, s := range got {
		byName[s.Name] = s
	}
	if s := byName["team"]; !s.Up || s.Version != "v7" || s.Addr != addrOf(team) || s.Channel != "latest" {
		t.Errorf("team = %+v, want up at v7 on latest", s)
	}
	// Down, it shows the version its own binary would run.
	if s := byName["off"]; s.Up || s.Why == "" || s.Version != "v0.1.108" || s.Channel != "proven" {
		t.Errorf("off = %+v, want down with a reason, at its binary's v0.1.108 on proven", s)
	}
	if s := byName["notoken"]; !s.Up || !strings.Contains(s.Why, "token") {
		t.Errorf("notoken = %+v, want up, saying its token cannot be read", s)
	}
	writeServers(t, home, "[servers.team\n")
	if _, err := serverStates(t.Context(), home); err == nil {
		t.Error("a bad servers.toml: want an error")
	}
}

// afm serve --server starts the named server with its saved settings, and
// the UI's GET /server says its name.
func TestServeStartsANamedServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("AFM_NAMED_TEST", "")
	addr := deadAddr(t)
	envFile := filepath.Join(home, "team.env")
	if err := os.WriteFile(envFile, []byte("AFM_NAMED_TEST=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeServers(t, home, "[servers.team]\naddr = \""+addr+"\"\ntoken_file = \"~/.afm/team/api.token\"\n"+
		"store = \"~/.afm/team/afm.db\"\nenv_file = \""+envFile+"\"\n")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, cli.ServeOptions{Server: "team", Version: "v1"}) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	}()
	var info api.ServerInfo
	waitUntil(t, "the named server to answer", func() bool {
		c, err := connect(func(string) string { return "" }, home, "team")
		if err != nil {
			return false
		}
		info, err = c.Server(ctx)
		return err == nil
	})
	if info.Name != "team" || info.Server != "team" {
		t.Fatalf("GET /server = %+v, want name and server team", info)
	}
	if _, err := os.Stat(filepath.Join(home, ".afm", "team", "afm.db")); err != nil {
		t.Errorf("the saved store was not used: %v", err)
	}
	if got := os.Getenv("AFM_NAMED_TEST"); got != "from-file" {
		t.Errorf("AFM_NAMED_TEST = %q, want the env file's value", got)
	}
}
