package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeIn(t *testing.T, dir, name, body string) {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// worktreeWithCheckLog is a git worktree in which a check, recorded on the
// run for DEV-1, wrote tests/.logs/api.log, and the builder wrote mine.go.
func (f fixture) worktreeWithCheckLog(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.com")
	writeIn(t, dir, "README.md", "base\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	files, err := checkoutput.Around(context.Background(), dir, func() { writeIn(t, dir, "tests/.logs/api.log", "log\n") })
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(checkoutput.Wrote{Check: "make test", Files: files})
	if _, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: checkoutput.EventWrote, Subject: "DEV-1", Body: string(body)}); err != nil {
		t.Fatal(err)
	}
	writeIn(t, dir, "mine.go", "package mine\n")
	return dir
}

func bash(t *testing.T, s *Server, root, command string) map[string]any {
	t.Helper()
	in, _ := json.Marshal(map[string]any{"tool_name": "Bash", "cwd": root, "tool_input": map[string]string{"command": command}})
	return hook(t, s, HookPreToolUse, root, string(in))
}

func TestACommitWhileCheckOutputIsInTheWorktreeIsRefusedNamingItAndAfmPutsItBack(t *testing.T) {
	f := newFixture(t)
	dir := f.worktreeWithCheckLog(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")

	out := bash(t, s, dir, "git add -A && git commit -m 'feat(api): mine (DEV-1)'")
	sp := specific(out)
	if sp["permissionDecision"] != "deny" {
		t.Fatalf("commit = %v, want a deny", out)
	}
	reason, _ := sp["permissionDecisionReason"].(string)
	for _, want := range []string{"tests/.logs/api.log", "check", "again"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q lacks %q", reason, want)
		}
	}
	if strings.Contains(reason, "git rm") || strings.Contains(reason, "remove them") {
		t.Errorf("reason %q asks the builder to remove the files", reason)
	}
	if _, err := os.Stat(filepath.Join(dir, "tests/.logs/api.log")); !os.IsNotExist(err) {
		t.Errorf("the check's log is still in the worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "mine.go")); err != nil {
		t.Errorf("the builder's file went: %v", err)
	}

	// The same commit again goes ahead, and carries only the builder's file.
	if out := bash(t, s, dir, "git add -A && git commit -m 'feat(api): mine (DEV-1)'"); out != nil {
		t.Fatalf("commit again = %v, want it to go ahead", out)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "feat(api): mine (DEV-1)")
	if files := gitIn(t, dir, "show", "--name-only", "--format=", "HEAD"); files != "mine.go" {
		t.Errorf("commit carries %q, want only mine.go", files)
	}
}

func TestOtherCommandsAndCommitsWithoutCheckOutputGoAhead(t *testing.T) {
	f := newFixture(t)
	dir := f.worktreeWithCheckLog(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	for _, cmd := range []string{"git status --short", "go test ./...", "git log --format=commit"} {
		if out := bash(t, s, dir, cmd); out != nil {
			t.Errorf("%q = %v, want it to go ahead", cmd, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "tests/.logs/api.log")); err != nil {
		t.Errorf("a command other than a commit put the log back: %v", err)
	}
	// The builder writes over the log: it is the builder's work now.
	writeIn(t, dir, "tests/.logs/api.log", "the builder's own\n")
	if out := bash(t, s, dir, "git commit -am x"); out != nil {
		t.Errorf("commit of the builder's own file = %v, want it to go ahead", out)
	}
	other := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	writeIn(t, dir, "tests/.logs/api.log", "log\n")
	if out := bash(t, other, dir, "git commit -m x"); out != nil {
		t.Errorf("another ticket's commit = %v, want it to go ahead", out)
	}
}

// writingDocker is a stack whose test run writes a service log in the
// worktree, as a mounted service would.
type writingDocker struct {
	t   *testing.T
	dir string
}

func (d writingDocker) Run(context.Context, string, ...string) (string, error) {
	writeIn(d.t, d.dir, "tests/.logs/svc.log", "service log\n")
	return "ok", nil
}

func TestAStackTestRecordsTheFilesItsStackWroteInTheWorktree(t *testing.T) {
	f := newFixture(t)
	dir := f.worktreeWithCheckLog(t)
	st := upStack
	st.Dir = dir
	f.stack(t, "DEV-1", st)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1").WithDocker(writingDocker{t: t, dir: dir})
	if res := s.Call(context.Background(), "stack_test", json.RawMessage(`{"test": "TestLogin", "package": "./convoy"}`)); res.IsError {
		t.Fatalf("stack_test: %s", res.Text())
	}
	written, err := checkoutput.Written(context.Background(), f.st, f.run.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := checkoutput.Names(written); got != "tests/.logs/api.log, tests/.logs/svc.log" {
		t.Errorf("recorded %q, want the stack's log too", got)
	}
}

func TestIsCommit(t *testing.T) {
	cases := map[string]bool{
		"git commit -m x":                    true,
		"git add -A && git commit -m x":      true,
		"git -C . commit -am x":              true,
		"cd sub; git  commit --amend":        true,
		"git status":                         false,
		"git log --format=commit":            false,
		"go test ./internal/commitcheck/...": false,
	}
	for cmd, want := range cases {
		if got := isCommit(cmd); got != want {
			t.Errorf("isCommit(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// baseWorktree is a git worktree on main with a committed Go file.
func baseWorktree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.com")
	writeIn(t, dir, "internal/scheduler/strays.go", "package scheduler\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "base")
	return dir
}

// recordCheck runs fn as the check name in dir and records what it wrote for
// DEV-1, returning the record's event id.
func (f fixture) recordCheck(t *testing.T, dir, name string, fn func()) int64 {
	t.Helper()
	w, err := checkoutput.Run(context.Background(), dir, name, fn)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(w)
	e, err := f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: checkoutput.EventWrote, Subject: "DEV-1", Body: string(body)})
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

func toolHook(t *testing.T, s *Server, event, root string, input map[string]any) {
	t.Helper()
	in, _ := json.Marshal(input)
	hook(t, s, event, root, string(in))
}

func readIn(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestABuilderEditToAFileACheckTouchedIsCommitted(t *testing.T) {
	const path = "internal/scheduler/strays.go"
	const mine = "package scheduler\n\nfunc helper() {}\n"
	edit := func(t *testing.T, s *Server, dir string) {
		t.Helper()
		writeIn(t, dir, path, mine)
		toolHook(t, s, HookPostToolUse, dir, map[string]any{
			"tool_name": "Edit", "cwd": dir, "tool_input": map[string]string{"file_path": filepath.Join(dir, path)},
		})
	}
	command := func(t *testing.T, s *Server, dir string) {
		t.Helper()
		input := map[string]any{"tool_name": "Bash", "cwd": dir, "tool_use_id": "toolu_9",
			"tool_input": map[string]string{"command": "gofmt -w ."}}
		toolHook(t, s, HookPreToolUse, dir, input)
		writeIn(t, dir, path, mine)
		toolHook(t, s, HookPostToolUse, dir, input)
	}
	cases := map[string]struct {
		during bool // the builder works while the check runs, so the check sees the change
		work   func(*testing.T, *Server, string)
	}{
		"an edit while the check runs":       {during: true, work: edit},
		"an edit after the check wrote it":   {work: edit},
		"a command after the check wrote it": {work: command},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			dir := baseWorktree(t)
			s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
			f.recordCheck(t, dir, "make lint", func() {
				if tc.during {
					tc.work(t, s, dir)
					return
				}
				writeIn(t, dir, path, "package scheduler\n\n// formatted by the check\n")
			})
			if !tc.during {
				tc.work(t, s, dir)
			}
			if out := bash(t, s, dir, "git add -A && git commit -m 'refactor(scheduler): helpers (DEV-1)'"); out != nil {
				t.Fatalf("commit = %v, want it to go ahead", out)
			}
			if got := readIn(t, dir, path); got != mine {
				t.Errorf("%s = %q, want the builder's edit kept", path, got)
			}
		})
	}
}

func TestACommitIsRefusedOnlyForAFileACheckAloneWroteNamingTheCheckRun(t *testing.T) {
	f := newFixture(t)
	dir := baseWorktree(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	id := f.recordCheck(t, dir, "make test", func() { writeIn(t, dir, "coverage.out", "mode: atomic\n") })
	writeIn(t, dir, "internal/scheduler/strays.go", "package scheduler\n\n// mine\n")

	reason, _ := specific(bash(t, s, dir, "git commit -am x"))["permissionDecisionReason"].(string)
	for _, want := range []string{"coverage.out", "make test", fmt.Sprintf("check run %d", id)} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q lacks %q", reason, want)
		}
	}
	if strings.Contains(reason, "strays.go") {
		t.Errorf("reason %q names the builder's file", reason)
	}
	if got := readIn(t, dir, "internal/scheduler/strays.go"); got != "package scheduler\n\n// mine\n" {
		t.Errorf("the builder's file was reverted to %q", got)
	}
}

func TestABuilderCommandIsHeldWhileACheckRunsAndTheChecksOutputStaysRefused(t *testing.T) {
	f := newFixture(t)
	dir := baseWorktree(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	input := map[string]any{"tool_name": "Bash", "cwd": dir, "tool_use_id": "toolu_3",
		"tool_input": map[string]string{"command": "gofmt -w ."}}
	var held map[string]any
	f.recordCheck(t, dir, "make test", func() {
		writeIn(t, dir, "coverage.out", "mode: atomic\n")
		in, _ := json.Marshal(input)
		held = hook(t, s, HookPreToolUse, dir, string(in))
	})
	reason, _ := specific(held)["permissionDecisionReason"].(string)
	if specific(held)["permissionDecision"] != "deny" || !strings.Contains(reason, "make test") || !strings.Contains(reason, "again") {
		t.Fatalf("command during the check = %v, want it held naming the check", held)
	}
	// The check has finished: the command goes ahead now.
	if out := bash(t, s, dir, "gofmt -w ."); out != nil {
		t.Errorf("command after the check = %v, want it to go ahead", out)
	}
	reason, _ = specific(bash(t, s, dir, "git add -A && git commit -m x"))["permissionDecisionReason"].(string)
	if !strings.Contains(reason, "coverage.out") {
		t.Errorf("commit reason = %q, want coverage.out refused", reason)
	}
}

func TestAWritingCommandAlreadyRunningWhenACheckStartsIsCommitted(t *testing.T) {
	const path = "internal/scheduler/strays.go"
	const mine = "package scheduler\n\nfunc helper() {}\n"
	f := newFixture(t)
	dir := baseWorktree(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	input := map[string]any{"tool_name": "Bash", "cwd": dir, "tool_use_id": "toolu_4",
		"tool_input": map[string]string{"command": "sed -i '' s/x/y/ internal/scheduler/strays.go"}}
	toolHook(t, s, HookPreToolUse, dir, input)
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		// The check starts while the command runs, so it waits for it.
		// Without that wait it would see the command's write as its own.
		w, err := checkoutput.Run(context.Background(), dir, "make lint", func() { time.Sleep(time.Second) })
		if err != nil {
			t.Error(err)
			return
		}
		body, _ := json.Marshal(w)
		_, _ = f.st.AppendEvent(context.Background(), store.Event{RunID: f.run.ID, Kind: checkoutput.EventWrote, Subject: "DEV-1", Body: string(body)})
	}()
	time.Sleep(300 * time.Millisecond)
	writeIn(t, dir, path, mine)
	toolHook(t, s, HookPostToolUse, dir, input)
	<-checked
	if out := bash(t, s, dir, "git add -A && git commit -m 'refactor(scheduler): helpers (DEV-1)'"); out != nil {
		t.Fatalf("commit = %v, want it to go ahead", out)
	}
	if got := readIn(t, dir, path); got != mine {
		t.Errorf("%s = %q, want the command's edit kept", path, got)
	}
}

func TestWithNoCheckOutputRecordedACommitRevertsNothing(t *testing.T) {
	f := newFixture(t)
	dir := baseWorktree(t)
	s := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	writeIn(t, dir, "internal/scheduler/strays.go", "package scheduler\n\n// mine\n")
	writeIn(t, dir, "internal/runtime/builderlock.go", "package runtime\n")
	if out := bash(t, s, dir, "git add -A && git commit -m x"); out != nil {
		t.Fatalf("commit = %v, want it to go ahead", out)
	}
	if got := readIn(t, dir, "internal/runtime/builderlock.go"); got != "package runtime\n" {
		t.Errorf("builderlock.go = %q, want it kept", got)
	}
	for _, e := range f.events(t) {
		if e.Kind == EventCommitRefused {
			t.Errorf("a commit was refused: %s", e.Body)
		}
	}
}
