package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// A builder session's command line carries the pack's builder tools after
// afm's own and the run's patterns; QA and the reviewer get none of them.
func TestBuilderArgsCarryThePacksBuilderTools(t *testing.T) {
	t.Parallel()
	got := strings.Join(builderArgs([]string{"Bash(npm *)"}, []string{"mcp__postgres-stage__query"}, nil), " ")
	if !strings.Contains(got, "Bash(git show *),Bash(npm *),mcp__postgres-stage__query --disallowedTools Bash(git push *)") {
		t.Errorf("builder args = %s, want the pack's tool allowed", got)
	}
	var p pack.Pack
	p.Build.BuilderTools = []string{"mcp__pg__query"}
	o := withPackGate(cli.RunOptions{Checks: []string{"make test"}}, p)
	if !slices.Equal(o.BuilderTools, p.Build.BuilderTools) {
		t.Fatalf("run options builder tools = %q, want the pack's", o.BuilderTools)
	}
	lo := withRunSettings(o, cli.RunOptions{})
	cfg := gateConfig(lo, nil, nil, 0, nil)
	if !strings.Contains(strings.Join(cfg.BuilderArgs, " "), ",mcp__pg__query ") {
		t.Errorf("a lane's fix-round builder args = %q, want the pack's tool", cfg.BuilderArgs)
	}
	for _, a := range [][]string{cfg.ReviewerArgs, cfg.QAArgs} {
		if strings.Contains(strings.Join(a, " "), "mcp__pg") {
			t.Errorf("args %q take the builder's tools", a)
		}
	}
}

// A builder is given the operator's own servers its tools belong to, as
// the operator configured them for the repo or for every project, and
// none of the operator's other servers.
func TestOperatorMCPServersTakesOnlyTheToolsServers(t *testing.T) {
	t.Parallel()
	config, repo := t.TempDir(), t.TempDir()
	claudeJSON := map[string]any{
		"mcpServers": map[string]any{
			"pg":    map[string]any{"command": "pg-mcp", "args": []string{"user"}},
			"other": map[string]any{"command": "other-mcp"},
		},
		"projects": map[string]any{repo: map[string]any{"mcpServers": map[string]any{
			"pg":   map[string]any{"command": "pg-mcp", "args": []string{"local"}},
			"docs": map[string]any{"command": "docs-mcp"},
		}}},
	}
	b, _ := json.Marshal(claudeJSON)
	if err := os.WriteFile(filepath.Join(config, ".claude.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"wiki":{"command":"wiki-mcp"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string { return map[string]string{"CLAUDE_CONFIG_DIR": config}[k] }
	got, missing, err := operatorMCPServers(env, "", repo, []string{"pg", "docs", "wiki", "gone"})
	if err != nil {
		t.Fatalf("operatorMCPServers: %v", err)
	}
	var names []string
	for n := range got {
		names = append(names, n)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"docs", "pg", "wiki"}) {
		t.Errorf("servers = %q, want docs, pg and wiki only", names)
	}
	// The repo's own setting comes before the operator's every-project one.
	if !strings.Contains(string(got["pg"]), "local") {
		t.Errorf("pg = %s, want the repo's own", got["pg"])
	}
	if !slices.Equal(missing, []string{"gone"}) {
		t.Errorf("missing = %q, want gone", missing)
	}
	// With no CLAUDE_CONFIG_DIR, the config is in the home directory.
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".claude.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	got, _, err = operatorMCPServers(func(string) string { return "" }, home, t.TempDir(), []string{"other"})
	if err != nil || got["other"] == nil {
		t.Errorf("servers from the home directory = %v, %v; want other", got, err)
	}
}

// Pack check prints what a builder may call: afm's own tools and the
// pack's builder_tools.
func TestPackCheckPrintsTheBuilderTools(t *testing.T) {
	t.Parallel()
	dir := filePack(t, "")
	f, err := os.OpenFile(filepath.Join(dir, pack.FileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n[build]\nbuilder_tools = [\"mcp__postgres-stage__query\"]\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	var out bytes.Buffer
	if err := packCheck(context.Background(), dir, func(string) string { return "" }, &composeConfig{}, &out); err != nil {
		t.Fatalf("packCheck: %v", err)
	}
	want := "Builders may call: mcp__afm, Bash(go *), Bash(gofmt *), Bash(make *), Bash(git add *), Bash(git commit *), " +
		"Bash(git status *), Bash(git diff *), Bash(git log *), Bash(git show *), mcp__postgres-stage__query\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("pack check said %q, want %q", out.String(), want)
	}
}
