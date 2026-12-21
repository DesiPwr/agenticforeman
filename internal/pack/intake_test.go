package pack

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadReadsIntake(t *testing.T) {
	tests := []struct {
		name, section string
		want          Intake
		err           string
	}{
		{"none", "", Intake{}, ""},
		{"both", "[intake]\nreview = \"team:req-review\"\ndraft = \"team:ticket-drafting\"\n", Intake{Review: "team:req-review", Draft: "team:ticket-drafting"}, ""},
		{"review only", "[intake]\nreview = \"req-review\"\n", Intake{Review: "req-review"}, ""},
		{"draft only", "[intake]\ndraft = \"ticket-drafting\"\n", Intake{Draft: "ticket-drafting"}, ""},
		{"unknown key", "[intake]\nledger = \"x\"\n", Intake{}, "ledger"},
		{"blank", "[intake]\nreview = \" \"\n", Intake{}, "[intake] review"},
		{"not a skill name", "[intake]\ndraft = \"/draft tickets\"\n", Intake{}, "[intake] draft"},
		{"a number", "[intake]\nreview = 3\n", Intake{}, "review"},
		{"questions in the tracker", "[intake]\nquestions = \"tracker\"\n", Intake{Questions: QuestionsTracker}, ""},
		{"questions in afm", "[intake]\nquestions = \"afm\"\n", Intake{}, ""},
		{"questions elsewhere", "[intake]\nquestions = \"email\"\n", Intake{}, "[intake] questions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n\n"+tt.section)
			p, err := Load(dir)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("Load err = %v, want one naming %q", err, tt.err)
				}
				return
			}
			if err != nil || p.Intake != tt.want {
				t.Errorf("Load = %+v, %v; want %+v", p.Intake, err, tt.want)
			}
		})
	}
}

func TestLoadReadsDecisionsInTracker(t *testing.T) {
	all := []string{"product", "ticket-request", "operator"}
	tests := []struct {
		name, section string
		want          []string
		err           string
	}{
		// By default no kind is filed: only a decision the product owner
		// alone can decide, or one a person asks there, reaches the tracker.
		{"none", "", nil, ""},
		{"empty section", "[decisions]\n", nil, ""},
		{"product", "[decisions]\nin_tracker = [\"product\"]\n", []string{"product"}, ""},
		{"two kinds", "[decisions]\nin_tracker = [\"product\", \"operator\"]\n", []string{"product", "operator"}, ""},
		{"none in the tracker", "[decisions]\nin_tracker = []\n", []string{}, ""},
		{"all", "[decisions]\nin_tracker = \"all\"\n", all, ""},
		{"all in a list", "[decisions]\nin_tracker = [\"all\"]\n", all, ""},
		{"unknown kind", "[decisions]\nin_tracker = [\"legal\"]\n", nil, "[decisions] in_tracker"},
		{"a string kind", "[decisions]\nin_tracker = \"product\"\n", nil, "[decisions] in_tracker"},
		{"unknown key", "[decisions]\nwebhook = \"x\"\n", nil, "webhook"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "pack.toml"), "[tracker]\nkind = \"linear\"\nteam = \"J\"\n\n"+tt.section)
			p, err := Load(dir)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("Load err = %v, want one naming %q", err, tt.err)
				}
				return
			}
			if got := p.Decisions.TrackerKinds(); err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("Load = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}
