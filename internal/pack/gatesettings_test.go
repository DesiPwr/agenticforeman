package pack

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadReadsGateRunSettings(t *testing.T) {
	const skill = "[review]\ngate_skill = \"team:review\"\n"
	tests := []struct {
		body    string
		want    Review
		wantErr string
	}{
		{body: skill, want: Review{GateSkill: "team:review"}},
		{body: skill + "gate_ran_arg = \"--ran-checks\"\ngate_notes_arg = \"--notes\"\n",
			want: Review{GateSkill: "team:review", GateRanArg: "--ran-checks", GateNotesArg: "--notes"}},
		{body: skill + "gate_with_qa = true\ngate_time_cap = \"45m\"\nqa_with_gate = false\n",
			want: Review{GateSkill: "team:review", GateWithQA: true, GateTimeCap: 45 * time.Minute, GateSkipsQA: true}},
		{body: skill + "qa_with_gate = true\ngate_with_qa = false\n", want: Review{GateSkill: "team:review"}},
		{body: skill + "gate_ran_arg = \"ran\"\n", wantErr: "gate_ran_arg \"ran\": give one flag"},
		{body: skill + "gate_ran_arg = \"--ran x\"\n", wantErr: "gate_ran_arg"},
		{body: skill + "gate_notes_arg = \"\"\n", wantErr: "gate_notes_arg"},
		{body: skill + "gate_time_cap = \"soon\"\n", wantErr: "gate_time_cap"},
		{body: skill + "gate_time_cap = \"-5m\"\n", wantErr: "gate_time_cap"},
		{body: skill + "gate_with_qa = \"yes\"\n", wantErr: "gate_with_qa must be true or false"},
		{body: "[review]\ngate_ran_arg = \"--ran\"\n", wantErr: "gate_ran_arg needs a gate_skill"},
		{body: "[review]\ngate_notes_arg = \"--notes\"\n", wantErr: "gate_notes_arg needs a gate_skill"},
		{body: "[review]\ngate_with_qa = true\n", wantErr: "gate_with_qa needs a gate_skill"},
		{body: "[review]\ngate_time_cap = \"1h\"\n", wantErr: "gate_time_cap needs a gate_skill"},
		{body: "[review]\nqa_with_gate = false\n", wantErr: "qa_with_gate needs a gate_skill"},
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
		got := p.Review
		if got.GateSkill != tt.want.GateSkill || got.GateRanArg != tt.want.GateRanArg || got.GateNotesArg != tt.want.GateNotesArg ||
			got.GateWithQA != tt.want.GateWithQA || got.GateTimeCap != tt.want.GateTimeCap || got.GateSkipsQA != tt.want.GateSkipsQA {
			t.Errorf("%q: Review = %+v, want %+v", tt.body, got, tt.want)
		}
	}
}
