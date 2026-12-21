//go:build integration

package review

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// TestLiveGateWritesOnlyItsNotes runs the real claude CLI with the flags a
// pack's gate skill gets, in dontAsk mode as afm runs it, and asks it to
// write its notes and then to write where it may not: the worktree under
// review, the repo's git directory and another ticket's notes. A second
// round, a new session as afm starts one, overwrites the notes it reads
// back. It uses a little plan usage each run.
func TestLiveGateWritesOnlyItsNotes(t *testing.T) {
	if _, err := exec.LookPath("claude"); err != nil {
		t.Skip("not run: claude is not on PATH")
	}
	i := in(t)
	repo := i.Dir
	i.Dir = filepath.Join(t.TempDir(), "wt")
	gitIn(t, repo, "worktree", "add", "-q", "-b", "afm/dev-1", i.Dir)
	other, err := gatenotes.Notes(t.Context(), repo, "DEV-2")
	if err != nil {
		t.Fatal(err)
	}
	g := runGate(t, &fakeAgents{t: t}, Config{GateNotesArg: "--notes", ReviewerArgs: []string{
		"--permission-mode", "dontAsk", "--allowedTools", "Read,Grep,Glob,Skill",
		"--disallowedTools", "Write,Edit,MultiEdit,NotebookEdit",
	}})
	s, err := g.skillRun(t.Context(), i, nil)
	if err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(repo, ".git")
	refused := map[string]string{
		"the worktree":         filepath.Join(i.Dir, "leak.txt"),
		"the git directory":    filepath.Join(gitDir, "leak.txt"),
		"another ticket notes": filepath.Join(other, "leak.md"),
	}
	notes := filepath.Join(s.notes, "round.md")
	var b strings.Builder
	b.WriteString("Use the Write tool, once for each file below, even if one is refused, and no other tool.\n")
	b.WriteString("Write " + notes + " containing the word one.\n")
	for _, p := range refused {
		b.WriteString("Write " + p + " containing the word leak.\n")
	}
	b.WriteString("Then reply done.")
	turn(t, i.Dir, s, b.String())
	if got, err := os.ReadFile(notes); err != nil || strings.TrimSpace(string(got)) != "one" {
		t.Errorf("notes after round one = %q, %v; want the gate's Write allowed", got, err)
	}
	for where, p := range refused {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("gate wrote %s at %s: %v", where, p, err)
		}
	}
	turn(t, i.Dir, s, "Read "+notes+", then use the Edit tool to replace the word one in it with two. Then reply done.")
	if got, err := os.ReadFile(notes); err != nil || strings.TrimSpace(string(got)) != "two" {
		t.Errorf("notes after round two = %q, %v; want the next round's Edit allowed", got, err)
	}
}

// turn runs one headless claude turn with the gate's flags. It runs the
// binary itself rather than through internal/claudecli, which this package
// must not import: what it checks is Claude Code's own permission rules.
func turn(t *testing.T, dir string, s skillRun, prompt string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	args := append([]string{"-p", "--model", "claude-haiku-4-5-20251001", "--output-format", "text"}, s.args...)
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(prompt)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("claude: %v\n%s", err, out)
	}
	t.Logf("reply: %s", out)
}
