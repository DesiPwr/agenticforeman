package app

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// The gate reviewer's servers are exactly those the pack's gate_tools
// name, found as a builder's are; a pack with no gate_skill gives it none.
// A server either list names that the operator has not added is missing,
// with the setting that names it.
func TestPackServersSplitsBuilderAndGateServers(t *testing.T) {
	t.Parallel()
	config, repo := t.TempDir(), t.TempDir()
	claudeJSON := `{"mcpServers":{"pg":{"command":"pg-mcp"},"staging":{"command":"staging-mcp"},"other":{"command":"other-mcp"}}}`
	if err := os.WriteFile(filepath.Join(config, ".claude.json"), []byte(claudeJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": config}[k] }
	o := cli.RunOptions{Repo: repo, BuilderTools: []string{"mcp__pg__query", "mcp__gone__query"},
		GateSkill: "team:branch-review", GateTools: []string{"mcp__staging__query", "Bash(go test *)", "mcp__vpn-db__explain"}}
	got, err := packServers(env, "", o)
	if err != nil {
		t.Fatalf("packServers: %v", err)
	}
	if names := slices.Sorted(maps.Keys(got.builder)); !slices.Equal(names, []string{"pg"}) {
		t.Errorf("builder servers = %q, want pg", names)
	}
	if names := slices.Sorted(maps.Keys(got.gate)); !slices.Equal(names, []string{"staging"}) {
		t.Errorf("gate servers = %q, want staging only", names)
	}
	want := []scheduler.MissingServer{{Server: "gone", Setting: "builder_tools"}, {Server: "vpn-db", Setting: "gate_tools"}}
	if !slices.Equal(got.missing, want) {
		t.Errorf("missing = %+v, want %+v", got.missing, want)
	}

	o.GateSkill = ""
	got, err = packServers(env, "", o)
	if err != nil {
		t.Fatalf("packServers: %v", err)
	}
	if len(got.gate) != 0 {
		t.Errorf("gate servers with no gate_skill = %v, want none", got.gate)
	}
}

// Servers missing in several repos of a run are asked about once each.
func TestMissingServersOfARunAreEachOnce(t *testing.T) {
	t.Parallel()
	a := []scheduler.MissingServer{{Server: "gone", Setting: "builder_tools"}}
	b := []scheduler.MissingServer{{Server: "gone", Setting: "builder_tools"}, {Server: "vpn-db", Setting: "gate_tools"}}
	got := mergeMissing(a, b)
	if !slices.Equal(got, b) {
		t.Errorf("merged = %+v, want %+v", got, b)
	}
}
