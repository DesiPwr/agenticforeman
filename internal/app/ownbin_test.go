package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/servers"
)

// standInBinaries writes stand-ins for the default afm, the team server's
// own, and a link to the team's, under home.
func standInBinaries(t *testing.T, home string) (exe, teamBin, link string) {
	t.Helper()
	exe = filepath.Join(home, ".afm", "bin", "afm")
	teamBin = filepath.Join(home, ".afm", "team", "afm")
	for _, p := range []string{exe, teamBin} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(p), 0o700); err != nil { //nolint:gosec // a test's stand-in binary
			t.Fatal(err)
		}
	}
	link = filepath.Join(home, "afm-link")
	if err := os.Symlink(teamBin, link); err != nil {
		t.Fatal(err)
	}
	return exe, teamBin, link
}

// checkOwnBinary checks ownBinary gave want, or, with wantErr, an error
// saying it.
func checkOwnBinary(t *testing.T, got string, err error, want, wantErr string) {
	t.Helper()
	if wantErr != "" {
		if err == nil || !strings.Contains(err.Error(), wantErr) {
			t.Fatalf("ownBinary = %q, %v; want an error saying %q", got, err, wantErr)
		}
		return
	}
	if err != nil || got != want {
		t.Fatalf("ownBinary = %q, %v; want %q", got, err, want)
	}
}

func TestOwnBinaryIsTheServersBinWhenThisIsNotIt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	exe, teamBin, link := standInBinaries(t, home)
	writeServers(t, home, "[servers.me]\naddr = \"127.0.0.1:7765\"\n"+
		"[servers.team]\naddr = \"127.0.0.1:7766\"\nbin = \"~/.afm/team/afm\"\nchannel = \"proven\"\n"+
		"[servers.gone]\naddr = \"127.0.0.1:7767\"\nbin = \"~/.afm/gone/afm\"\nchannel = \"proven\"\n")
	none := func(string) string { return "" }
	tests := []struct {
		name, server, exe, want string
		getenv                  func(string) string
		wantErr                 string
	}{
		{name: "no server named", exe: exe, getenv: none},
		{name: "a server with no bin", server: "me", exe: exe, getenv: none},
		{name: "another binary", server: "team", exe: exe, getenv: none, want: teamBin},
		{name: "already its binary", server: "team", exe: teamBin, getenv: none},
		{name: "its binary through a link", server: "team", exe: link, getenv: none},
		{name: "handed off already", server: "team", exe: exe, getenv: func(k string) string {
			if k == handOffEnv {
				return "1"
			}
			return ""
		}},
		{name: "its bin is missing", server: "gone", exe: exe, getenv: none, wantErr: "afm self-update --server gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ownBinary(tt.server, home, tt.exe, tt.getenv)
			checkOwnBinary(t, got, err, tt.want, tt.wantErr)
		})
	}
}

func TestStartCommandRunsTheServersBinary(t *testing.T) {
	t.Parallel()
	got := startCommand(servers.Server{Name: "team", Bin: "/home/op/.afm/team/afm"}, "/usr/local/bin/afm")
	if want := []string{"/home/op/.afm/team/afm", "serve", "--server", "team"}; !reflect.DeepEqual(got, want) {
		t.Errorf("startCommand = %q, want %q", got, want)
	}
	got = startCommand(servers.Server{Name: "me"}, "/usr/local/bin/afm")
	if want := []string{"/usr/local/bin/afm", "serve", "--server", "me"}; !reflect.DeepEqual(got, want) {
		t.Errorf("startCommand with no bin = %q, want %q", got, want)
	}
}
