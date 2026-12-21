package servers

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const sample = `# The operator's servers.
[servers.team]
addr = "127.0.0.1:7766"
token_file = "~/.afm/team/api.token"
pack = "~/packs/team"
store = "~/.afm/team/afm.db"
env_file = "~/.afm/team/env"

[servers.me]
addr = "127.0.0.1:7765"
`

func writeFile(t *testing.T, dir, data string) string {
	t.Helper()
	path := filepath.Join(dir, "servers.toml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	home := "/home/op"
	path := writeFile(t, t.TempDir(), sample)
	got, err := Load(path, home)
	if err != nil {
		t.Fatal(err)
	}
	want := List{
		{Name: "me", Addr: "127.0.0.1:7765", TokenFile: "/home/op/.afm/api.token"},
		{
			Name: "team", Addr: "127.0.0.1:7766", TokenFile: "/home/op/.afm/team/api.token",
			Pack: "/home/op/packs/team", Store: "/home/op/.afm/team/afm.db", EnvFile: "/home/op/.afm/team/env",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v\nwant %+v", got, want)
	}
}

func TestLoadMissingFileIsNoServers(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "servers.toml"), "/home/op")
	if err != nil || len(got) != 0 {
		t.Fatalf("Load = %v, %v; want no servers and no error", got, err)
	}
}

func TestLoadRefuses(t *testing.T) {
	tests := []struct {
		name, data, wantErr string
	}{
		{name: "no addr", data: "[servers.a]\ntoken_file = \"/t\"\n", wantErr: `server "a" has no addr`},
		{name: "unknown key", data: "[servers.a]\naddr = \"127.0.0.1:1\"\nport = \"1\"\n", wantErr: `server "a": unknown key "port"`},
		{name: "section outside servers", data: "[other]\naddr = \"x\"\n", wantErr: "[other]"},
		{name: "bare servers section", data: "[servers]\naddr = \"x\"\n", wantErr: "[servers]"},
		{name: "bad toml", data: "[servers.a]\naddr\n", wantErr: "line 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, t.TempDir(), tt.data)
			_, err := Load(path, "/home/op")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("err = %v, want it to name %s", err, path)
			}
		})
	}
}

func TestFind(t *testing.T) {
	l := List{{Name: "me"}, {Name: "team"}}
	s, err := l.Find("team")
	if err != nil || s.Name != "team" {
		t.Fatalf("Find(team) = %+v, %v", s, err)
	}
	_, err = l.Find("nope")
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("Find(nope) err = %v, want ErrUnknown", err)
	}
	if !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "me, team") {
		t.Errorf("Find(nope) err = %v, want the name and the known ones", err)
	}
	_, err = List{}.Find("team")
	if !errors.Is(err, ErrUnknown) || !strings.Contains(err.Error(), "no servers are named") {
		t.Errorf("Find on no servers err = %v, want it to say none are named", err)
	}
}

func TestResolve(t *testing.T) {
	home := "/home/op"
	l := List{{Name: "team", Addr: "127.0.0.1:7766", TokenFile: "/team.token"}}
	def := Target{Addr: api.DefaultAddr, TokenFile: "/home/op/.afm/api.token"}
	tests := []struct {
		name    string
		flag    string
		env     map[string]string
		want    Target
		wantErr string
	}{
		{name: "nothing is the default server", want: def},
		{name: "the flag names a server", flag: "team", want: Target{Name: "team", Addr: "127.0.0.1:7766", TokenFile: "/team.token"}},
		{name: "AFM_SERVER names one for a shell", env: map[string]string{"AFM_SERVER": "team"}, want: Target{Name: "team", Addr: "127.0.0.1:7766", TokenFile: "/team.token"}},
		{name: "the flag beats AFM_SERVER", flag: "team", env: map[string]string{"AFM_SERVER": "nope"}, want: Target{Name: "team", Addr: "127.0.0.1:7766", TokenFile: "/team.token"}},
		{
			name: "AFM_API_ADDR wins over a named server", flag: "team",
			env:  map[string]string{"AFM_API_ADDR": "127.0.0.1:9"},
			want: Target{Name: "team", Addr: "127.0.0.1:9", TokenFile: "/team.token"},
		},
		{
			name: "AFM_API_TOKEN_FILE wins over a named server", flag: "team",
			env:  map[string]string{"AFM_API_TOKEN_FILE": "/env.token"},
			want: Target{Name: "team", Addr: "127.0.0.1:7766", TokenFile: "/env.token"},
		},
		{
			name: "the variables alone still work",
			env:  map[string]string{"AFM_API_ADDR": "127.0.0.1:9", "AFM_API_TOKEN_FILE": "/env.token"},
			want: Target{Addr: "127.0.0.1:9", TokenFile: "/env.token"},
		},
		{name: "an unknown name lists the known ones", flag: "nope", wantErr: `unknown server "nope"; known: team`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Resolve(l, tt.flag, func(k string) string { return tt.env[k] }, home)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("Resolve = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestReadEnvFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env")
	data := "# keys\nLINEAR_API_KEY=lin_1\n\nexport GH_TOKEN = \"gh 2\"\nQUOTED='a=b'\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"LINEAR_API_KEY", "lin_1"}, {"GH_TOKEN", "gh 2"}, {"QUOTED", "a=b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ReadEnvFile = %v, want %v", got, want)
	}
	if err := os.WriteFile(path, []byte("A=1\nnot a line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEnvFile(path); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("bad line err = %v, want it to name line 2", err)
	}
	if _, err := ReadEnvFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("missing env file: want an error")
	}
}
