package servers

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoadReadsBinAndChannel(t *testing.T) {
	home := "/home/op"
	path := writeFile(t, t.TempDir(), `[servers.team]
addr = "127.0.0.1:7766"
bin = "~/.afm/team/bin/afm"
channel = "proven"

[servers.me]
addr = "127.0.0.1:7765"
bin = "~/.afm/me/bin/afm"
channel = "latest"

[servers.old]
addr = "127.0.0.1:7767"
`)
	got, err := Load(path, home)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, bin, binary string
		proven            bool
	}{
		{name: "me", bin: "/home/op/.afm/me/bin/afm", binary: "/home/op/.afm/me/bin/afm"},
		{name: "old", bin: "", binary: "/home/op/.afm/bin/afm"},
		{name: "team", bin: "/home/op/.afm/team/bin/afm", binary: "/home/op/.afm/team/bin/afm", proven: true},
	}
	for _, tt := range tests {
		s, err := got.Find(tt.name)
		if err != nil {
			t.Fatal(err)
		}
		if s.Bin != tt.bin || s.Binary(home) != tt.binary || s.Proven() != tt.proven {
			t.Errorf("%s: bin %q, binary %q, proven %v; want %q, %q, %v", tt.name, s.Bin, s.Binary(home), s.Proven(), tt.bin, tt.binary, tt.proven)
		}
	}
	if c := got[1].ChannelName(); c != ChannelLatest {
		t.Errorf("a server naming no channel is on %q, want %q", c, ChannelLatest)
	}
}

func TestLoadRefusesBadChannels(t *testing.T) {
	tests := []struct {
		name, data, wantErr string
	}{
		{
			name:    "unknown channel",
			data:    "[servers.a]\naddr = \"127.0.0.1:1\"\nchannel = \"beta\"\n",
			wantErr: `server "a": channel "beta": want latest or proven`,
		},
		{
			name: "proven sharing a latest server's binary",
			data: "[servers.a]\naddr = \"127.0.0.1:1\"\nchannel = \"proven\"\n" +
				"[servers.b]\naddr = \"127.0.0.1:2\"\n",
			wantErr: `server "a" is on the proven channel but shares its binary /home/op/.afm/bin/afm with server "b"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeFile(t, t.TempDir(), tt.data), "/home/op")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestSaveKeepsBinAndChannel(t *testing.T) {
	home := t.TempDir()
	path := Path(home)
	s := Server{Name: "team", Addr: "127.0.0.1:7766", TokenFile: DefaultTokenFile(home), Bin: home + "/.afm/team/bin/afm", Channel: ChannelProven}
	if err := Save(path, home, s); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path, home)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0], s) {
		t.Errorf("Load after Save = %+v, %v; want [%+v]", got, err, s)
	}
}
