package servers

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSaveAddsAServerToAMissingFile(t *testing.T) {
	home := t.TempDir()
	path := Path(home)
	s := Server{Name: "team", Addr: "127.0.0.1:7766", TokenFile: filepath.Join(home, ".afm/team/api.token"), Pack: "/packs/team"}
	if err := Save(path, home, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `token_file = "~/.afm/team/api.token"`) {
		t.Errorf("servers.toml =\n%s\nwant paths under home written with ~", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("servers.toml mode = %v, %v; want 0600", info.Mode().Perm(), err)
	}
	got, err := Load(path, home)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], s) {
		t.Errorf("Load after Save = %+v, %v; want [%+v]", got, err, s)
	}
}

// Saving one server replaces its own section and keeps the rest of the
// file as the operator wrote it, comments included.
func TestSaveReplacesOnlyItsOwnSection(t *testing.T) {
	home := "/home/op"
	path := writeFile(t, t.TempDir(), sample)
	s := Server{Name: "team", Addr: "127.0.0.1:7767", TokenFile: "/home/op/.afm/team/api.token",
		Pack: "/elsewhere/pack", FollowEvery: 30 * time.Minute}
	if err := Save(path, home, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.HasPrefix(text, "# The operator's servers.\n") || !strings.Contains(text, "[servers.me]\naddr = \"127.0.0.1:7765\"") {
		t.Errorf("servers.toml =\n%s\nwant the comment and the other server kept", text)
	}
	if strings.Count(text, "[servers.team]") != 1 || strings.Contains(text, "7766") {
		t.Errorf("servers.toml =\n%s\nwant one team section, with the new address", text)
	}
	got, err := Load(path, home)
	if err != nil {
		t.Fatal(err)
	}
	team, err := got.Find("team")
	if err != nil || !reflect.DeepEqual(team, s) {
		t.Errorf("team after Save = %+v, %v; want %+v", team, err, s)
	}
}

func TestSaveRefusesAServerWithNoAddress(t *testing.T) {
	if err := Save(filepath.Join(t.TempDir(), "servers.toml"), "/h", Server{Name: "x"}); err == nil {
		t.Error("Save with no addr = nil, want an error")
	}
}
