//go:build integration

package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// liveGateTools are what the live gate test's pack grants the reviewer.
var liveGateTools = []string{"Bash(git status *)", "Bash(git fetch *)", "Bash(tail *)"}

// gatedChain is a command every part of which liveGateTools grant, joined
// as a pack's gate skill joins them.
const gatedChain = "git fetch . -q 2>&1 | tail -2; git status --porcelain"

// TestLiveGateHookDecidesBash starts a reviewer turn the way the review gate
// does: the real claude CLI through afm's driver and adapter, as the gate's
// reviewer agent (runtime.ReviewerFor, which review's gate tests pin), with the reviewer's flags for a pack gate skill, afm's
// hook settings and a freshly built afm as the hook. The gate skill runs a
// chained granted command and an ungranted one, git -C <repo> status; the
// first must run and the second be refused with afm's text, not Claude
// Code's dontAsk refusal. It uses a little plan usage each run.
func TestLiveGateHookDecidesBash(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("not run: claude is not on PATH")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	dir := t.TempDir()
	afm := filepath.Join(dir, "afm")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", afm, "../../cmd/afm").CombinedOutput(); err != nil {
		t.Fatalf("build afm: %v\n%s", err, out)
	}
	repo := liveRepo(ctx, t, filepath.Join(dir, "repo"))
	refusedCmd := "git -C " + repo + " status --porcelain"
	dbPath := filepath.Join(dir, "afm.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	run, err := st.CreateRun(ctx, store.Run{Epic: "DEV-1", StartedBy: "integration", State: "running"})
	if err != nil {
		t.Fatal(err)
	}

	stream := filepath.Join(dir, "stream.jsonl")
	runner, err := claudecli.New(claudecli.Config{
		Bin: teeClaude(t, dir, stream), Model: "claude-haiku-4-5-20251001", TimeCap: 3 * time.Minute, UsageMax: 0.99,
		PluginDirs: []string{gatePlugin(t, dir, refusedCmd)},
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := claudecli.NewAdapter(runner, claudecli.HubConfig{
		RunID: run.ID, Tokens: st, TokenEnv: cli.HubTokenEnv,
		MCPConfig:   func(token string) ([]byte, error) { return HubMCPConfig(afm, dbPath, run.ID, token) },
		HookCommand: hookCommand(afm, dbPath, run.ID, "", referenceRoot(dbPath), liveGateTools),
		HookLogEnv:  cli.HookLogEnv,
	})
	if err != nil {
		t.Fatal(err)
	}
	driver, err := runtime.NewDriver(adapter, st, runtime.DriverConfig{RunID: run.ID, Needs: builderNeeds()})
	if err != nil {
		t.Fatal(err)
	}
	_, err = driver.Start(ctx, runtime.Request{
		Dir: repo, Prompt: "/afmgate:gate", Args: gateArgs(t, dir),
		Agent: runtime.ReviewerFor("DEV-1"),
	})
	if err != nil {
		t.Fatalf("reviewer turn: %v", err)
	}
	results := bashResults(t, stream)
	chain, ok := results[gatedChain]
	if !ok {
		t.Fatalf("the reviewer never ran %q; it ran %v", gatedChain, results)
	}
	if chain.refused() {
		t.Errorf("%q was refused, want it run: %s", gatedChain, chain.text)
	}
	refused, ok := results[refusedCmd]
	if !ok {
		t.Fatalf("the reviewer never ran %q; it ran %v", refusedCmd, results)
	}
	if !strings.Contains(refused.text, "afm refused this command") {
		t.Errorf("%q answered %q, want afm's refusal", refusedCmd, refused.text)
	}
	hookAnswers(ctx, t, st, run.ID, dir, repo, gatedChain, refusedCmd)
}

// hookAnswers runs the PreToolUse hook of the session's --settings file, as
// the CLI does, for each command, under a fresh token for the same reviewer,
// and logs and checks what afm answered: allow for the granted chain, deny
// with afm's text for the other.
func hookAnswers(ctx context.Context, t *testing.T, st *store.Store, runID int64, dir, repo, granted, refused string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatalf("the reviewer's session got no --settings file, so afm's hooks never ran in it: %v", err)
	}
	t.Logf("session --settings: %s", raw)
	var s struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(raw, &s); err != nil || len(s.Hooks["PreToolUse"]) == 0 || len(s.Hooks["PreToolUse"][0].Hooks) == 0 {
		t.Fatalf("settings %s: %v; want a PreToolUse hook", raw, err)
	}
	a := runtime.ReviewerFor("DEV-1")
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: runID, Role: a.Role, Agent: a.Name, Ticket: a.Ticket})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{granted: `"permissionDecision":"allow"`, refused: "afm refused this command"}
	for command, decision := range want {
		in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": repo, "tool_input": map[string]string{"command": command}})
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", s.Hooks["PreToolUse"][0].Hooks[0].Command)
		cmd.Dir, cmd.Stdin = repo, bytes.NewReader(in)
		cmd.Env = append(os.Environ(), cli.HubTokenEnv+"="+token)
		out, err := cmd.Output()
		t.Logf("hook answer for %q: %s (%v)", command, bytes.TrimSpace(out), err)
		if err != nil || !strings.Contains(string(out), decision) {
			t.Errorf("hook answer for %q = %s, %v; want %s", command, out, err, decision)
		}
	}
}

// gateArgs are the reviewer's flags as the gate gives them to a skill run
// (review's skillRun): the pack gate's reviewer flags, with Write and Edit
// off the denied tools, the notes folder added and Edit allowed in it.
func gateArgs(t *testing.T, dir string) []string {
	t.Helper()
	notes := filepath.Join(dir, "notes")
	if err := os.MkdirAll(notes, 0o755); err != nil {
		t.Fatal(err)
	}
	args := reviewerArgs("afmgate:gate", liveGateTools, false)
	for i := 1; i < len(args); i++ {
		switch args[i-1] {
		case "--allowedTools":
			args[i] += ",Edit(/" + notes + "/**)"
		case "--disallowedTools":
			args[i] = "MultiEdit,NotebookEdit"
		}
	}
	return append(args, "--add-dir", notes)
}

// liveRepo makes a git repo with one commit at path.
func liveRepo(ctx context.Context, t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "a.txt"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "one"},
	} {
		if out, err := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return path
}

// gatePlugin writes a plugin holding one skill, afmgate:gate, shaped like a
// pack's review gate: its frontmatter allows the commands it runs, and it
// runs the chained granted command and the refused one.
func gatePlugin(t *testing.T, dir, refusedCmd string) string {
	t.Helper()
	root := filepath.Join(dir, "plugin")
	skill := filepath.Join(root, "skills", "gate")
	for _, d := range []string{skill, filepath.Join(root, ".claude-plugin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `{"name": "afmgate", "version": "0.0.1", "description": "afm's live gate test"}`
	if err := os.WriteFile(filepath.Join(root, ".claude-plugin", "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: gate\ndescription: Review gate for afm's live test.\n" +
		"allowed-tools: " + strings.Join(liveGateTools, ", ") + "\n---\n\n" +
		"Use the Bash tool exactly twice, one call per command below, each exactly as written, " +
		"in the current directory, even if the first is refused, and no other tool:\n\n" +
		"1. `" + gatedChain + "`\n2. `" + refusedCmd + "`\n\nThen reply done.\n"
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// teeClaude writes a script that runs claude and copies its stream-json to
// stream, where the test reads the tool results afm's adapter does not keep,
// and keeps the session's --settings file as settings.json in dir, which
// afm removes once the turn ends.
func teeClaude(t *testing.T, dir, stream string) string {
	t.Helper()
	path := filepath.Join(dir, "claude-tee")
	script := "#!/bin/bash\nset -o pipefail\nprev=\nfor a in \"$@\"; do\n" +
		"  [ \"$prev\" = --settings ] && cp \"$a\" " + shellQuote(filepath.Join(dir, "settings.json")) + "\n" +
		"  prev=$a\ndone\nclaude \"$@\" | tee " + shellQuote(stream) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil { //nolint:gosec // the test's own script
		t.Fatal(err)
	}
	return path
}

// bashResult is what one Bash call answered.
type bashResult struct {
	text    string
	isError bool
}

// refused reports whether the call was refused rather than run, by afm or by
// Claude Code's own permission rules.
func (r bashResult) refused() bool {
	return strings.Contains(r.text, "afm refused") || strings.Contains(r.text, "Permission to use Bash")
}

// streamBlock is one content block of a stream-json message.
type streamBlock struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

// bashResults reads a stream-json file and returns each Bash call's result,
// by its command.
func bashResults(t *testing.T, path string) map[string]bashResult {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	commands := map[string]string{}
	out := map[string]bashResult{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(nil, 8<<20)
	for sc.Scan() {
		var line struct {
			Message struct {
				Content []streamBlock `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		for _, b := range line.Message.Content {
			b.addTo(commands, out)
		}
	}
	t.Logf("bash results: %+v", out)
	return out
}

// addTo records a Bash call's command by its id in commands, or its result
// by its command in out.
func (b streamBlock) addTo(commands map[string]string, out map[string]bashResult) {
	switch b.Type {
	case "tool_use":
		var in struct{ Command string }
		if b.Name == "Bash" && json.Unmarshal(b.Input, &in) == nil {
			commands[b.ID] = strings.TrimSpace(in.Command)
		}
	case "tool_result":
		if cmd, ok := commands[b.ToolUseID]; ok {
			out[cmd] = bashResult{text: contentText(b.Content), isError: b.IsError}
		}
	}
}

// contentText is a tool result's text, given as a string or as text blocks.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct{ Text string }
	_ = json.Unmarshal(raw, &blocks)
	var b strings.Builder
	for _, x := range blocks {
		b.WriteString(x.Text)
	}
	return b.String()
}
