package hub

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// The gate skill may keep notes in its ticket's notes folder, and write
// nowhere else: not the worktree, not the ran-checks file beside the
// folder, not another ticket's notes.
func TestPreToolUseLetsTheReviewerWriteOnlyItsNotes(t *testing.T) {
	t.Setenv(gatenotes.BaseEnv, t.TempDir())
	f := newFixture(t)
	root := t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	notes, err := gatenotes.Notes(t.Context(), root, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	other, err := gatenotes.Notes(t.Context(), root, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1")
	cases := []struct {
		tool, path string
		blocked    bool
	}{
		{"Write", filepath.Join(notes, "round1.md"), false},
		{"Edit", filepath.Join(notes, "sub", "a.md"), false},
		{"MultiEdit", filepath.Join(notes, "a.md"), false},
		{"Write", filepath.Join(notes, "..", "ran-checks.json"), true},
		{"Write", filepath.Join(other, "a.md"), true},
		{"Write", filepath.Join(root, "a.go"), true},
		{"Write", filepath.Join(root, ".git", "afm", "gate", "dev-1", "notes", "a.md"), true},
		{"Edit", "notes/a.md", true},
		{"NotebookEdit", filepath.Join(notes, "a.ipynb"), true},
	}
	for _, c := range cases {
		input := map[string]string{"file_path": c.path}
		if c.tool == "NotebookEdit" {
			input = map[string]string{"notebook_path": c.path}
		}
		in, _ := json.Marshal(map[string]any{"tool_name": c.tool, "cwd": root, "tool_input": input})
		out := hook(t, reviewer, HookPreToolUse, root, string(in))
		if denied := specific(out)["permissionDecision"] == "deny"; denied != c.blocked {
			t.Errorf("reviewer %s %s: out = %v, want blocked %v", c.tool, c.path, out, c.blocked)
		}
	}
}

// The gate reads the run's reference repos through --add-dir, but a write
// into one is refused like any write outside its notes.
func TestPreToolUseRefusesTheReviewerWritingAReference(t *testing.T) {
	t.Setenv(gatenotes.BaseEnv, t.TempDir())
	f := newFixture(t)
	root, ref := t.TempDir(), t.TempDir()
	if out, err := exec.CommandContext(t.Context(), "git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if _, err := gatenotes.Notes(t.Context(), root, "DEV-1"); err != nil {
		t.Fatal(err)
	}
	reviewer := f.server(t, RoleReviewer, "reviewer-DEV-1", "DEV-1")
	for _, tool := range []string{"Write", "Edit", "MultiEdit", "NotebookEdit"} {
		input := map[string]string{"file_path": filepath.Join(ref, "docs", "prd.md")}
		if tool == "NotebookEdit" {
			input = map[string]string{"notebook_path": filepath.Join(ref, "a.ipynb")}
		}
		in, _ := json.Marshal(map[string]any{"tool_name": tool, "cwd": root, "tool_input": input})
		if out := hook(t, reviewer, HookPreToolUse, root, string(in)); specific(out)["permissionDecision"] != "deny" {
			t.Errorf("reviewer %s into the reference: out = %v, want refused", tool, out)
		}
	}
}
