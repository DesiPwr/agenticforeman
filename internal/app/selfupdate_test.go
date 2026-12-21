package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/servers"
)

// fakeInstaller records where and what self-update asked to install.
type fakeInstaller struct {
	path, current, tag string
	called             bool
}

func (f *fakeInstaller) UpdateTo(_ context.Context, current, tag string) (release.Outcome, error) {
	f.called, f.current, f.tag = true, current, tag
	to := tag
	if to == "" {
		to = "v0.1.115"
	}
	return release.Outcome{From: current, To: to, Path: f.path, Installed: true, UI: true}, nil
}

var updateNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// updateFixture writes servers.toml under a new home and returns the
// dependencies self-update runs with: each binary reports the version in
// versions, and each latest server's trial is trials[name].
func updateFixture(t *testing.T, toml string, versions map[string]string, trials map[string]release.Trial) (updateDeps, *fakeInstaller) {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".afm"), 0o700); err != nil {
		t.Fatal(err)
	}
	if toml != "" {
		if err := os.WriteFile(servers.Path(home), []byte(toml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	inst := &fakeInstaller{}
	return updateDeps{
		home: home,
		now:  func() time.Time { return updateNow },
		binVersion: func(_ context.Context, path string) string {
			return versions[strings.TrimPrefix(path, home)]
		},
		trial: func(_ context.Context, s servers.Server) release.Trial {
			tr := trials[s.Name]
			tr.Server = s.Name
			return tr
		},
		installer: func(o cli.SelfUpdateOptions) (installer, error) {
			inst.path = o.To
			return inst, nil
		},
	}, inst
}

const twoChannels = `[servers.me]
addr = "127.0.0.1:7765"
bin = "~/.afm/me/afm"

[servers.team]
addr = "127.0.0.1:7766"
bin = "~/.afm/team/afm"
channel = "proven"
`

func TestSelfUpdateALatestServerInstallsTheNewestIntoItsOwnBinary(t *testing.T) {
	t.Parallel()
	d, inst := updateFixture(t, twoChannels, map[string]string{"/.afm/me/afm": "v0.1.114", "/.afm/team/afm": "v0.1.108"}, nil)
	var out strings.Builder
	if err := selfUpdate(context.Background(), cli.SelfUpdateOptions{Server: "me", Current: "v0.1.100"}, &out, d); err != nil {
		t.Fatalf("selfUpdate: %v", err)
	}
	// The server's own binary, from the version it reports, not the one
	// running self-update; the proven server's binary is not touched.
	if inst.path != filepath.Join(d.home, ".afm/me/afm") || inst.current != "v0.1.114" || inst.tag != "" {
		t.Errorf("installed %+v, want the newest into me's binary from v0.1.114", inst)
	}
	if !strings.Contains(out.String(), "Installed afm v0.1.115 at "+inst.path) {
		t.Errorf("output = %q", out.String())
	}
}

func TestSelfUpdateAProvenServerTakesOnlyAProvenRelease(t *testing.T) {
	t.Parallel()
	day := updateNow.Add(-25 * time.Hour)
	tests := []struct {
		name    string
		trial   release.Trial
		wantTag string
		wantErr string
	}{
		{name: "proven", trial: release.Trial{Version: "v0.1.114", Since: day, Finished: 2}, wantTag: "v0.1.114"},
		{
			name:    "under a day",
			trial:   release.Trial{Version: "v0.1.114", Since: updateNow.Add(-2 * time.Hour), Finished: 2},
			wantErr: "me has run v0.1.114 for 2h0m0s, not yet 24h0m0s",
		},
		{
			name:    "no run finished",
			trial:   release.Trial{Version: "v0.1.114", Since: day},
			wantErr: "no run on me has finished since it took v0.1.114",
		},
		{
			name:    "a run stalled",
			trial:   release.Trial{Version: "v0.1.114", Since: day, Finished: 2, Failed: 1},
			wantErr: "1 run on me ended stalled or with an afm error",
		},
		{
			name:    "the latest server is down",
			trial:   release.Trial{Err: errors.New("no answer at 127.0.0.1:7765")},
			wantErr: "could not ask me",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d, inst := updateFixture(t, twoChannels, map[string]string{"/.afm/team/afm": "v0.1.108"},
				map[string]release.Trial{"me": tt.trial})
			err := selfUpdate(context.Background(), cli.SelfUpdateOptions{Server: "team"}, &strings.Builder{}, d)
			checkProvenUpdate(t, err, inst, filepath.Join(d.home, ".afm/team/afm"), tt.wantTag, tt.wantErr)
		})
	}
}

// checkProvenUpdate checks a proven server's self-update installed wantTag
// into bin from v0.1.108, or, with wantErr, installed nothing and said it.
func checkProvenUpdate(t *testing.T, err error, inst *fakeInstaller, bin, wantTag, wantErr string) {
	t.Helper()
	if wantErr != "" {
		if !errors.Is(err, release.ErrNotProven) || !strings.Contains(err.Error(), wantErr) || inst.called {
			t.Fatalf("selfUpdate = %v, installed %v; want nothing installed and %q", err, inst.called, wantErr)
		}
		return
	}
	if err != nil {
		t.Fatalf("selfUpdate: %v", err)
	}
	if inst.path != bin || inst.tag != wantTag || inst.current != "v0.1.108" {
		t.Errorf("installed %+v, want %s into %s from v0.1.108", inst, wantTag, bin)
	}
}

// With no --server, a host whose servers share one binary and name no
// channel updates ~/.afm/bin/afm as it always has.
func TestSelfUpdateWithNoServerKeepsTodaysBehaviour(t *testing.T) {
	t.Parallel()
	for _, toml := range []string{"", "[servers.me]\naddr = \"127.0.0.1:7765\"\n[servers.team]\naddr = \"127.0.0.1:7766\"\n"} {
		d, inst := updateFixture(t, toml, nil, nil)
		var out strings.Builder
		if err := selfUpdate(context.Background(), cli.SelfUpdateOptions{Current: "v0.1.108"}, &out, d); err != nil {
			t.Fatalf("selfUpdate: %v", err)
		}
		if inst.path != servers.DefaultBin(d.home) || inst.current != "v0.1.108" || inst.tag != "" {
			t.Errorf("installed %+v, want the newest into the default binary from the running version", inst)
		}
	}
}

// A plain self-update would replace a proven server's binary with the
// newest release, which is what the channel is there to stop.
func TestSelfUpdateWithNoServerRefusesAProvenServersBinary(t *testing.T) {
	t.Parallel()
	d, inst := updateFixture(t, "[servers.me]\naddr = \"127.0.0.1:7765\"\nbin = \"~/.afm/me/afm\"\n"+
		"[servers.team]\naddr = \"127.0.0.1:7766\"\nchannel = \"proven\"\n", nil, nil)
	err := selfUpdate(context.Background(), cli.SelfUpdateOptions{Current: "v0.1.108"}, &strings.Builder{}, d)
	if err == nil || !strings.Contains(err.Error(), "afm self-update --server team") || inst.called {
		t.Fatalf("selfUpdate = %v, installed %v; want refused, naming the command for team", err, inst.called)
	}
}

func TestServerTrialAsksTheServer(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tok := filepath.Join(dir, "token")
	if err := os.WriteFile(tok, []byte("tk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"me","version":"v0.1.114","ui":true,"servers":[],"release":{"since":"2026-12-09T08:00:00Z","finished":2,"failed":1}}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	t.Cleanup(ts.Close)
	got := serverTrial(t.Context(), servers.Server{Name: "me", Addr: addrOf(ts), TokenFile: tok})
	want := release.Trial{Server: "me", Version: "v0.1.114", Since: time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC), Finished: 2, Failed: 1}
	if got != want {
		t.Errorf("serverTrial = %+v, want %+v", got, want)
	}

	body = `{"name":"me","version":"v0.1.114","ui":true,"servers":[]}`
	if got := serverTrial(t.Context(), servers.Server{Name: "me", Addr: addrOf(ts), TokenFile: tok}); got.Err == nil ||
		!strings.Contains(got.Err.Error(), "recorded no release") {
		t.Errorf("serverTrial of an older server = %+v, want it to say no release is recorded", got)
	}
	if got := serverTrial(t.Context(), servers.Server{Name: "off", Addr: deadAddr(t), TokenFile: tok}); got.Err == nil {
		t.Errorf("serverTrial of a server that is down = %+v, want an error", got)
	}
}

func TestBinVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "afm")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nprintf 'afm v0.1.114\\nweb UI: built in\\n'\n"), 0o700); err != nil { //nolint:gosec // a test's executable
		t.Fatal(err)
	}
	if got := binVersion(t.Context(), bin); got != "v0.1.114" {
		t.Errorf("binVersion = %q, want v0.1.114", got)
	}
	if got := binVersion(t.Context(), filepath.Join(dir, "none")); got != "" {
		t.Errorf("binVersion of no binary = %q, want empty", got)
	}
}

func TestSelfUpdateUnknownServer(t *testing.T) {
	t.Parallel()
	d, inst := updateFixture(t, twoChannels, nil, nil)
	err := selfUpdate(context.Background(), cli.SelfUpdateOptions{Server: "nope"}, &strings.Builder{}, d)
	if !errors.Is(err, servers.ErrUnknown) || inst.called {
		t.Fatalf("selfUpdate = %v, want ErrUnknown and nothing installed", err)
	}
}
