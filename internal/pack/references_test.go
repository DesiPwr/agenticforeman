package pack

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/reference"
)

func TestLoadReadsReferenceRepos(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, FileName), `[tracker]
kind = "linear"
team = "J"

[[reference]]
repo = "acme/prototypes"
path = "clones/prototypes"
ref = "ff0a78ee"

[[reference]]
repo = "acme/docs"
path = "/src/docs"
`)
	p, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	abs, _ := filepath.Abs(dir)
	want := []reference.Repo{
		{Repo: "acme/prototypes", Path: filepath.Join(abs, "clones", "prototypes"), Ref: "ff0a78ee"},
		{Repo: "acme/docs", Path: "/src/docs"},
	}
	if !reflect.DeepEqual(p.References, want) {
		t.Errorf("References = %+v, want %+v", p.References, want)
	}
}

func TestLoadRefusesABadReferenceRepo(t *testing.T) {
	tests := []struct{ name, entry, want string }{
		{"no repo", `path = "/src/x"`, "no repo"},
		{"not owner/name", "repo = \"prototypes\"\npath = \"/src/x\"", "owner/name"},
		{"no path", `repo = "acme/x"`, "no path"},
		{"unknown key", "repo = \"acme/x\"\npath = \"/x\"\nbranch = \"main\"", "unknown key"},
		{"twice", "repo = \"acme/x\"\npath = \"/x\"\n\n[[reference]]\nrepo = \"ACME/x\"\npath = \"/y\"", "twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n\n[[reference]]\n"+tt.entry+"\n")
			_, err := Load(dir)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one saying %q", err, tt.want)
			}
		})
	}
}
