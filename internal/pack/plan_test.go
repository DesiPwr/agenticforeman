package pack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadReadsSharedAppendFiles(t *testing.T) {
	t.Parallel()
	tests := []struct {
		body    string
		want    []string
		wantErr string
	}{
		{body: "", want: nil},
		{body: "[plan]\nshared_append = [\"docs/**\", \"api/swagger.json\", \"**/CLAUDE.md\"]\n", want: []string{"docs/**", "api/swagger.json", "**/CLAUDE.md"}},
		{body: "[plan]\nshared_append = [\" \"]\n", wantErr: "blank"},
		{body: "[plan]\nshared_append = [\"/etc/passwd\"]\n", wantErr: "relative"},
		{body: "[plan]\nappend = [\"docs/**\"]\n", wantErr: "unknown key"},
	}
	for _, tt := range tests {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+tt.body)
		p, err := Load(dir)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("%q: err = %v, want one about %s", tt.body, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Fatalf("Load %q: %v", tt.body, err)
		}
		if !slices.Equal(p.Plan.SharedAppend, tt.want) {
			t.Errorf("%q: shared_append = %q, want %q", tt.body, p.Plan.SharedAppend, tt.want)
		}
	}
}

// [plan] foundation_chain sets how long a chain grows before the architect
// looks for a foundation to split out; none is afm's default.
func TestLoadReadsTheFoundationChain(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]int{"": 0, "[plan]\nfoundation_chain = 4\n": 4, "[plan]\nfoundation_chain = -1\n": -1, "[plan]\nfoundation_chain = 1\n": -1} {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, FileName), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n"+body)
		p, err := Load(dir)
		if want < 0 {
			if err == nil || !strings.Contains(err.Error(), "foundation_chain") {
				t.Errorf("%q: err = %v, want one about foundation_chain", body, err)
			}
			continue
		}
		if err != nil || p.Plan.FoundationChain != want {
			t.Errorf("%q: foundation_chain = %d, err %v, want %d", body, p.Plan.FoundationChain, err, want)
		}
	}
}
