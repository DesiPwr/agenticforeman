package pack

import (
	"reflect"
	"strings"
	"testing"
)

func TestStringTables(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    map[string]map[string]string
		wantErr string
	}{
		{name: "empty", data: "", want: map[string]map[string]string{}},
		{
			name: "dotted section names and comments",
			data: "# mine\n[servers.team]\naddr = \"127.0.0.1:7766\" # the team's\ntoken_file = '~/t'\n\n[servers.me]\naddr = \"127.0.0.1:7765\"\n",
			want: map[string]map[string]string{
				"servers.team": {"addr": "127.0.0.1:7766", "token_file": "~/t"},
				"servers.me":   {"addr": "127.0.0.1:7765"},
			},
		},
		{name: "a list is refused", data: "[a]\nk = [\"x\"]\n", wantErr: `[a] key "k": want a string`},
		{name: "a number is refused", data: "[a]\nk = 7\n", wantErr: `[a] key "k": want a string`},
		{name: "an array of tables is refused", data: "[[a]]\nk = \"x\"\n", wantErr: "[[a]]"},
		{name: "bad syntax names its line", data: "[a]\nk\n", wantErr: "line 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := StringTables(tt.data)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
