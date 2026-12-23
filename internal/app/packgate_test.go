package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// gatePack is a file pack with a team-review plugin providing
// branch-review, whose [review] holds section.
func gatePack(t *testing.T, section string) string {
	t.Helper()
	dir := filePack(t, "")
	skill := filepath.Join(dir, "plugins", "team-review", "skills", "branch-review")
	if err := os.MkdirAll(skill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, pack.FileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString("\n[review]\n" + section); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPackCheckRefusesAGateSkillNoPluginProvides(t *testing.T) {
	t.Parallel()
	// The operator's own Claude Code has a review-elsewhere skill, which
	// is not the pack's: the gate must come from the pack's plugins.
	config := t.TempDir()
	if err := os.MkdirAll(filepath.Join(config, "skills", "review-elsewhere"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, "skills", "review-elsewhere", "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": config}[k] }
	tests := []struct {
		name, section string
		refused       bool
	}{
		{"provided", "gate_skill = \"team-review:branch-review --unattended\"\n", false},
		{"provided bare", "gate_skill = \"branch-review\"\n", false},
		{"unknown skill", "gate_skill = \"team-review:pr-review\"\n", true},
		{"unknown plugin", "gate_skill = \"other:branch-review\"\n", true},
		{"operator's own only", "gate_skill = \"review-elsewhere\"\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := packCheck(context.Background(), gatePack(t, tt.section), env, &composeConfig{}, &out)
			switch {
			case !tt.refused && err != nil:
				t.Fatalf("packCheck: %v", err)
			case tt.refused && (err == nil || !strings.Contains(err.Error(), "gate_skill")):
				t.Fatalf("packCheck err = %v, want it to refuse the gate_skill", err)
			}
		})
	}
}

// Pack check names a gate_tools pattern it refuses, and accepts the
// commands a review skill needs.
func TestPackCheckRefusesAWritingGatePattern(t *testing.T) {
	t.Parallel()
	skill := "gate_skill = \"team-review:branch-review --unattended\"\n"
	var out bytes.Buffer
	ok := skill + "gate_tools = [\"Bash(go test *)\", \"Bash(git fetch *)\", \"Bash(gh pr view *)\"]\n"
	if err := packCheck(context.Background(), gatePack(t, ok), func(string) string { return "" }, &composeConfig{}, &out); err != nil {
		t.Fatalf("packCheck with read-only gate commands: %v", err)
	}
	for _, refused := range []string{"Bash(git push *)", "Bash(git reset --hard *)", "Bash(rm -rf *)", "Bash(go test * > out.txt)"} {
		section := skill + "gate_tools = [\"Bash(go test *)\", \"" + refused + "\"]\n"
		err := packCheck(context.Background(), gatePack(t, section), func(string) string { return "" }, &composeConfig{}, &out)
		if err == nil || !strings.Contains(err.Error(), refused) {
			t.Errorf("packCheck with %s: err = %v, want it named", refused, err)
		}
	}
}

func TestReviewerArgsAddOnlyTheGatesTools(t *testing.T) {
	t.Parallel()
	plain := reviewerArgs("", nil, true)
	if s := strings.Join(plain, " "); strings.Contains(s, "Skill") || strings.Contains(s, "stack_test") {
		t.Errorf("reviewer with no gate skill may invoke skills or stack tests: %v", plain)
	}
	gated := strings.Join(reviewerArgs("rt:branch-review", []string{"mcp__postgres-stage__query", "Bash(go test *)"}, false), " ")
	// A skill's allowed-tools cannot add a write tool past the deny list;
	// the hub's hook holds Bash to the git reads and the gate's commands.
	want := "--permission-mode dontAsk --allowedTools Read,Grep,Glob,Bash(git diff *),Bash(git log *),Bash(git show *),mcp__afm__contract_get,Skill,mcp__postgres-stage__query,Bash(go test *) " +
		"--disallowedTools Write,Edit,MultiEdit,NotebookEdit"
	if gated != want {
		t.Errorf("gated reviewer args =\n%s\nwant\n%s", gated, want)
	}
	// A ticket whose stack runs its tests inside gets the hub's stack test.
	if inStack := strings.Join(reviewerArgs("rt:branch-review", nil, true), " "); !strings.Contains(inStack, ",mcp__afm__stack_test ") {
		t.Errorf("gated reviewer args with an in-stack test = %s, want the hub's stack_test", inStack)
	}
}

func TestGateConfigTakesThePacksGate(t *testing.T) {
	t.Parallel()
	o := cli.RunOptions{Checks: []string{"make test"}, Base: "develop", GateSkill: "rt:branch-review", GateTools: []string{"mcp__pg__query"},
		GateMaySkip: []string{"tickets.py"}, GateMustRun: []string{"go test"}, StackTestCommand: "go test -run {test} {package}"}
	cfg := gateConfig(o, nil, nil, 0, nil)
	if cfg.GateSkill != "rt:branch-review" || cfg.GateBase != "develop" || !slices.Contains(cfg.ReviewerArgs, "Read,Grep,Glob,Bash(git diff *),Bash(git log *),Bash(git show *),mcp__afm__contract_get,Skill,mcp__pg__query,mcp__afm__stack_test") {
		t.Errorf("gate config = skill %q base %q args %v", cfg.GateSkill, cfg.GateBase, cfg.ReviewerArgs)
	}
	if !slices.Equal(cfg.GateMaySkip, o.GateMaySkip) || !slices.Equal(cfg.GateMustRun, o.GateMustRun) || !cfg.StackTest {
		t.Errorf("gate config = may skip %v must run %v stack test %v, want the pack's and the run's", cfg.GateMaySkip, cfg.GateMustRun, cfg.StackTest)
	}
	// A lane takes the run's gate.
	lo := withRunSettings(o, cli.RunOptions{Base: "main"})
	if lo.GateSkill != o.GateSkill || !slices.Equal(lo.GateTools, o.GateTools) ||
		!slices.Equal(lo.GateMaySkip, o.GateMaySkip) || !slices.Equal(lo.GateMustRun, o.GateMustRun) {
		t.Errorf("lane options = %+v, want the run's gate", lo)
	}
	// The run takes the pack's gate.
	var p pack.Pack
	p.Review = pack.Review{GateSkill: "rt:branch-review", GateTools: []string{"x"}, GateMaySkip: []string{"tickets.py"}, GateMustRun: []string{"go test"}}
	if po := withPackGate(cli.RunOptions{}, p); po.GateSkill != p.Review.GateSkill || !slices.Equal(po.GateTools, p.Review.GateTools) ||
		!slices.Equal(po.GateMaySkip, p.Review.GateMaySkip) || !slices.Equal(po.GateMustRun, p.Review.GateMustRun) {
		t.Errorf("run options = %+v, want the pack's gate", po)
	}
	// No gate skill keeps afm's reviewer.
	if cfg := gateConfig(cli.RunOptions{Checks: []string{"make test"}}, nil, nil, 0, nil); cfg.GateSkill != "" ||
		!slices.Equal(cfg.ReviewerArgs, reviewerArgs("", nil, false)) {
		t.Errorf("gate config with no gate = %+v", cfg)
	}
}
