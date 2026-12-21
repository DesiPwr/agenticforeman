package app

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestHookEventsMatchTheHub(t *testing.T) {
	t.Parallel()
	want := []string{hub.HookPreToolUse, hub.HookPostToolUse, hub.HookStop, hub.HookPostToolUseFailure}
	if got := cli.HookEvents(); !slices.Equal(got, want) {
		t.Errorf("cli.HookEvents() = %v, want the hub's %v", got, want)
	}
}

func TestHookAnswersForTheTokensAgent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, st, run, _ := newHubStore(t)
	if err := st.SaveSurface(ctx, store.Surface{RunID: run.ID, Name: "invoice-api", Paths: []string{"api/"}}); err != nil {
		t.Fatal(err)
	}
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "builder", Agent: "builder-DEV-1", Ticket: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	in := `{"tool_name":"Edit","tool_input":{"file_path":"` + filepath.Join(root, "api", "x.go") + `"}}`
	var out bytes.Buffer
	o := cli.HookOptions{Event: hub.HookPreToolUse, Store: path, RunID: run.ID, Root: root, Token: token}
	if err := Hook(ctx, o, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Hook: %v", err)
	}
	if !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), "invoice-api") {
		t.Errorf("Hook wrote %q, want a deny naming the surface", out.String())
	}

	if err := st.RevokeHubToken(ctx, run.ID, token); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err = Hook(ctx, o, strings.NewReader(in), &out)
	if err == nil || !strings.Contains(err.Error(), "revoked") || out.Len() != 0 {
		t.Errorf("Hook with a revoked token = %v, wrote %q; want a refusal and nothing written", err, out.String())
	}
	checkRefusalLogged(t, st, run.ID, token, "revoked")
}

// QA's hook, given its turn's grants, refuses a command the pack did not
// grant with afm's text, and leaves a granted one to QA's tools.
func TestHookRefusesQAACommandThePackDidNotGrant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, st, run, _ := newHubStore(t)
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "qa", Agent: "qa-DEV-1", Ticket: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	o := cli.HookOptions{Event: hub.HookPreToolUse, Store: path, RunID: run.ID, Root: t.TempDir(), Token: token,
		Granted: []string{"git diff *", "make test", "make test *"}}
	for cmd, want := range map[string]string{"git status": "afm refused this command: git status", "make test": ""} {
		var out bytes.Buffer
		in := `{"tool_name":"Bash","tool_input":{"command":"` + cmd + `"}}`
		if err := Hook(ctx, o, strings.NewReader(in), &out); err != nil {
			t.Fatalf("Hook: %v", err)
		}
		if (want == "" && out.Len() != 0) || !strings.Contains(out.String(), want) {
			t.Errorf("Hook for %q wrote %q, want %q", cmd, out.String(), want)
		}
	}
}

// The hook refuses an edit under the reference copies' directory it is
// given, as the edit guard of a builder reading a reference repo.
func TestHookRefusesAnEditUnderItsReadOnlyDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path, st, run, _ := newHubStore(t)
	token, err := st.IssueHubToken(ctx, store.HubToken{RunID: run.ID, Role: "builder", Agent: "builder-DEV-1", Ticket: "DEV-1"})
	if err != nil {
		t.Fatal(err)
	}
	refs := t.TempDir()
	in := `{"tool_name":"Write","tool_input":{"file_path":"` + filepath.Join(refs, "acme", "proto", "abc", "x.md") + `"}}`
	var out bytes.Buffer
	o := cli.HookOptions{Event: hub.HookPreToolUse, Store: path, RunID: run.ID, Root: t.TempDir(), Token: token, ReadOnly: refs}
	if err := Hook(ctx, o, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Hook: %v", err)
	}
	if !strings.Contains(out.String(), `"permissionDecision":"deny"`) || !strings.Contains(out.String(), "read-only") {
		t.Errorf("Hook wrote %q, want a deny saying the copy is read-only", out.String())
	}
}

func TestHookNeedsAStore(t *testing.T) {
	t.Parallel()
	o := cli.HookOptions{Event: hub.HookStop, Store: filepath.Join(t.TempDir(), "missing.db"), RunID: 1, Token: "x"}
	if err := Hook(context.Background(), o, strings.NewReader(`{}`), &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "no store") {
		t.Errorf("Hook = %v, want no store", err)
	}
}

// The command the CLI's settings run must survive a shell: paths with spaces
// and quotes reach afm as one argument each.
func TestHookCommandLine(t *testing.T) {
	t.Parallel()
	command := hookCommand("/opt/my afm/afm", "/data/it's.db", 7, "go test -run {test} {package}", "/data/ref copies",
		[]string{"Read", "Bash(go test *)", "mcp__pg__query", "Bash(git -C * pull --ff-only)"})
	line := command(hub.HookStop, "/work/tree one")
	out, err := exec.CommandContext(context.Background(), "sh", "-c", "printf '%s\\n' "+strings.TrimPrefix(line, shellQuote("/opt/my afm/afm"))).Output()
	if err != nil {
		t.Fatalf("sh: %v", err)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	want := []string{"hook", "stop", "--store", "/data/it's.db", "--run", "7", "--root", "/work/tree one",
		"--test-command", "go test -run {test} {package}", "--read-only", "/data/ref copies",
		"--gate-command", "go test *", "--gate-command", "git -C * pull --ff-only"}
	if !slices.Equal(got, want) {
		t.Errorf("arguments = %q, want %q", got, want)
	}
	bare := hookCommand("afm", "s.db", 7, "", "", nil)(hub.HookStop, "/w")
	if strings.Contains(bare, "--test-command") || strings.Contains(bare, "--read-only") || strings.Contains(bare, "--gate-command") {
		t.Errorf("command %q names a test command, read-only dir or gate command when there is none", bare)
	}
	if !strings.HasPrefix(line, "'/opt/my afm/afm' ") {
		t.Errorf("command %q does not start with the quoted afm path", line)
	}
}
